package photos

// This file talks to Apple's shared-album API: unofficial and undocumented,
// it is what the iCloud album web page uses. The design spec
// (docs/superpowers/specs/2026-11-30-photo-sources-design.md) records what it
// was seen to do. Newer-style album links use another API, in
// icloud_shared.go; the rest of the Apple-specific code is here.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/common/version"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

const (
	// albumFresh is how long a listing is used without asking Apple again.
	albumFresh = 5 * time.Minute
	// albumOld is the age past which List waits (up to albumWait) for a
	// refresh rather than answering with the old listing at once.
	albumOld = time.Hour
	// albumFetchTimeout bounds one refresh, whoever is waiting for it.
	albumFetchTimeout = 15 * time.Second
	// openTimeout bounds one Open: the link call plus the download.
	openTimeout = 15 * time.Second
	// albumRetry is the least time between a failed refresh and the next.
	albumRetry = time.Minute
	// maxAlbumBytes caps an API answer (a listing of a few thousand photos
	// is a few MB).
	maxAlbumBytes = 32 << 20
	// statusMoved is the code Apple answers with when the album lives on
	// another host.
	statusMoved = 330
	// defaultAlbumBase is where every album's requests start.
	defaultAlbumBase = "https://p23-sharedstreams.icloud.com"
)

// Variables, not constants, so tests can shrink them.
var (
	// albumWait is how long List waits for a refresh of an old listing.
	albumWait = 5 * time.Second
	// albumFirstWait is how long List waits when there is no listing at
	// all, as after a restart: a "No photos" screen lasts until the frame's
	// next wake, so it waits longer, leaving the rest of the frame's photo
	// budget for a download.
	albumFirstWait = 10 * time.Second
	// maxPhotoBytes caps one download.
	maxPhotoBytes int64 = 50 << 20
)

// appleHost is what a 330 may name as the album's host.
var appleHost = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?$`)

// ICloudAlbum is a public iCloud shared album, reached through either style
// of link. It is a Source and safe for concurrent use. Its token is a secret:
// it is never logged nor put in an error.
type ICloudAlbum struct {
	token  string // secret
	label  string // where the album is configured
	client *http.Client
	shared bool // a newer-style link, read through CloudKit

	baseURL string           // for tests
	now     func() time.Time // for tests

	mu      sync.Mutex
	name    string     // the album's title, once listed
	host    string     // the album's host, learnt from a 330; "" for baseURL
	ck      *ckSession // the resolved newer-style album; nil until resolved
	photos  []Photo
	ok      bool          // listed successfully at least once
	fetched time.Time     // last successful refresh
	tried   time.Time     // last refresh started
	lastErr error         // last refresh's error, redacted
	done    chan struct{} // closed when the running refresh ends; nil if none is
}

// NewICloudAlbum returns the album with the given token. label is where the
// album is configured, e.g. "frames.living-room.photos[2]"; it names the
// album until its title is known.
func NewICloudAlbum(token, label string, client *http.Client) *ICloudAlbum {
	return &ICloudAlbum{token: token, label: label, client: client, baseURL: defaultAlbumBase, now: time.Now}
}

// String names the album by its title, once listed, and its config entry.
func (a *ICloudAlbum) String() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stringLocked()
}

func (a *ICloudAlbum) stringLocked() string {
	if a.name == "" {
		return "iCloud album (" + a.label + ")"
	}
	return fmt.Sprintf("iCloud album %q (%s)", a.name, a.label)
}

// List returns the album's photos, sorted by name. A listing under
// albumFresh old is returned as is; an older one is returned at once while it
// refreshes in the background. Past albumOld, List waits up to albumWait for
// the refresh (with no listing yet, albumFirstWait), then returns what it has
// while the refresh carries on. A failed refresh keeps the last good listing and isn't
// retried for albumRetry. Refreshes are not tied to ctx: a frame that hangs
// up must not count as an album failure.
func (a *ICloudAlbum) List(ctx context.Context) ([]Photo, error) {
	a.mu.Lock()
	now := a.now()
	age := now.Sub(a.fetched)
	if a.ok && age < albumFresh {
		defer a.mu.Unlock()
		return a.photos, nil
	}
	a.startRefreshLocked(now)
	done := a.done
	if done == nil || (a.ok && age < albumOld) {
		defer a.mu.Unlock()
		return a.result()
	}
	wait := albumWait
	if !a.ok {
		wait = albumFirstWait
	}
	a.mu.Unlock()

	select {
	case <-done:
	case <-time.After(wait):
	case <-ctx.Done():
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.result()
}

// Warm lists the album, unless its listing is fresh or a refresh failed
// recently, and waits until that refresh (or one already running) ends or ctx
// is done. Called at startup, so the first frame to wake finds a listing. The
// refresh carries on if ctx ends first.
func (a *ICloudAlbum) Warm(ctx context.Context) {
	a.mu.Lock()
	now := a.now()
	if !a.ok || now.Sub(a.fetched) >= albumFresh {
		a.startRefreshLocked(now)
	}
	done := a.done
	a.mu.Unlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// startRefreshLocked starts a background refresh, unless one is running or
// the last started under albumRetry ago. The caller holds a.mu.
func (a *ICloudAlbum) startRefreshLocked(now time.Time) {
	if a.done == nil && (a.tried.IsZero() || now.Sub(a.tried) >= albumRetry) {
		a.tried = now
		a.done = make(chan struct{})
		go a.refresh(a.done) // not tied to any request: see List
	}
}

// result is what List returns; the caller holds a.mu.
func (a *ICloudAlbum) result() ([]Photo, error) {
	if a.ok {
		return a.photos, nil
	}
	if a.lastErr != nil {
		return nil, a.lastErr
	}
	return nil, errors.New("not listed yet")
}

// refresh lists the album without holding a.mu, so callers keep getting the
// old listing meanwhile, then closes done.
func (a *ICloudAlbum) refresh(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), albumFetchTimeout)
	defer cancel()
	start := time.Now()
	name, photos, err := a.fetchList(ctx)
	a.mu.Lock()
	a.apply(name, photos, err, time.Since(start))
	a.done = nil
	a.mu.Unlock()
	close(done)
}

// apply records a refresh's result, which took took; the caller holds a.mu.
func (a *ICloudAlbum) apply(name string, photos []Photo, err error, took time.Duration) {
	api, result := metrics.AlbumAPISharedStreams, "ok"
	if a.shared {
		api = metrics.AlbumAPICloudKit
	}
	if err != nil {
		result = "error"
	}
	metrics.BackgroundAlbumListSeconds.WithLabelValues(a.label, api, result).Observe(took.Seconds())
	took = took.Round(time.Millisecond)
	if err != nil {
		a.lastErr = err
		slog.Warn("iCloud album refresh failed", "album", a.stringLocked(), "err", err, "have_stale", a.ok, "took", took)
		return
	}
	a.name, a.photos, a.fetched, a.ok, a.lastErr = name, photos, a.now(), true, nil
	slog.Info("iCloud album listed", "album", a.stringLocked(), "photos", len(photos), "took", took)
	metrics.Activity(metrics.PhotoList)
}

// webstream is the listing, as far as it's used here.
type webstream struct {
	StreamName string `json:"streamName"`
	Photos     []struct {
		PhotoGUID      string                     `json:"photoGuid"`
		DateCreated    string                     `json:"dateCreated"`
		MediaAssetType string                     `json:"mediaAssetType"`
		Derivatives    map[string]albumDerivative `json:"derivatives"`
	} `json:"photos"`
}

// albumDerivative is one size of a photo. The map key it comes under is not
// its size: an original 6192×4128 file was keyed "2304".
type albumDerivative struct {
	Checksum string   `json:"checksum"`
	Width    flexUint `json:"width"`
	Height   flexUint `json:"height"`
}

// flexUint reads a JSON number, or a number in a string as Apple sends it.
type flexUint uint64

func (n *flexUint) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return fmt.Errorf("bad number %q", s)
	}
	*n = flexUint(v)
	return nil
}

// fetchList asks Apple for the album's listing. Videos and entries without
// derivatives are skipped; each photo's fingerprint is its largest
// derivative's checksum, a hash of that file's content.
func (a *ICloudAlbum) fetchList(ctx context.Context) (string, []Photo, error) {
	if a.shared {
		return a.ckFetchList(ctx)
	}
	var ws webstream
	if err := a.post(ctx, "webstream", []byte(`{"streamCtag":null}`), &ws); err != nil {
		return "", nil, err
	}
	if ws.Photos == nil {
		return "", nil, errors.New("listing has no photos field")
	}
	photos := []Photo{}
	for _, p := range ws.Photos {
		if p.MediaAssetType == "video" || p.PhotoGUID == "" {
			continue
		}
		var best albumDerivative
		area := uint64(0)
		for _, d := range p.Derivatives {
			if s := uint64(d.Width) * uint64(d.Height); d.Checksum != "" && (best.Checksum == "" || s > area) {
				best, area = d, s
			}
		}
		if best.Checksum == "" {
			continue
		}
		// Apple lists the displayed shape, orientation applied (verified
		// 2026-12-01; see the photo-fit spec). Unknown if either side is 0.
		var size image.Point
		if best.Width > 0 && best.Height > 0 && best.Width <= math.MaxInt32 && best.Height <= math.MaxInt32 {
			size = image.Pt(int(best.Width), int(best.Height))
		}
		taken, _ := time.Parse(time.RFC3339, p.DateCreated) // zero if missing or unparsable
		photos = append(photos, Photo{Source: a, Name: p.PhotoGUID, Fingerprint: "icloud:" + best.Checksum, Taken: taken.UTC(), Size: size})
	}
	slices.SortFunc(photos, func(x, y Photo) int { return strings.Compare(x.Name, y.Name) })
	return ws.StreamName, photos, nil
}

// webasseturls is the answer to a download-link request.
type webasseturls struct {
	Items map[string]struct {
		URLLocation string `json:"url_location"`
		URLPath     string `json:"url_path"`
	} `json:"items"`
}

// Open downloads a photo from List. The whole file is read before Open
// returns, so a slow download never holds up whoever reads it. A file over
// maxPhotoBytes is an error.
func (a *ICloudAlbum) Open(ctx context.Context, p Photo) (io.ReadCloser, error) {
	ctx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	if a.shared {
		return a.ckOpen(ctx, p)
	}
	checksum, ok := strings.CutPrefix(p.Fingerprint, "icloud:")
	if !ok {
		return nil, errors.New("not a photo from an iCloud album")
	}
	body, err := json.Marshal(map[string][]string{"photoGuids": {p.Name}})
	if err != nil {
		return nil, err
	}
	var links webasseturls
	if err := a.post(ctx, "webasseturls", body, &links); err != nil {
		return nil, fmt.Errorf("download link: %w", err)
	}
	item, ok := links.Items[checksum]
	if !ok || item.URLLocation == "" {
		return nil, errors.New("no download link for the photo")
	}
	u, err := url.Parse(a.scheme() + "://" + item.URLLocation + item.URLPath)
	if err != nil || u.Host != item.URLLocation {
		return nil, errors.New("bad download link")
	}
	b, err := a.download(ctx, u.String())
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (a *ICloudAlbum) download(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("bad download link")
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := a.client.Do(req)
	if err != nil {
		// net/http's error quotes the link, a working signed URL to a photo
		// in a private album: keep only what went wrong.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return nil, fmt.Errorf("download: %w", a.redact(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxPhotoBytes+1))
	if err != nil {
		return nil, fmt.Errorf("download: %w", a.redact(err))
	}
	if int64(len(b)) > maxPhotoBytes {
		return nil, fmt.Errorf("photo is over %d MB", maxPhotoBytes>>20)
	}
	return b, nil
}

// post calls one of the album's APIs and decodes its JSON answer into out.
// It starts at the album's remembered host, else baseURL, and follows one
// 330 to the host it names, remembering it. If the remembered host fails, the
// next call starts at baseURL again.
func (a *ICloudAlbum) post(ctx context.Context, api string, body []byte, out any) error {
	a.mu.Lock()
	host := a.host
	a.mu.Unlock()

	moved, err := a.postTo(ctx, host, api, body, out)
	if err == nil && moved != "" {
		host = moved
		moved, err = a.postTo(ctx, host, api, body, out)
		if err == nil && moved != "" {
			err = errors.New("redirected twice")
		}
		if err == nil {
			a.mu.Lock()
			a.host = host
			a.mu.Unlock()
		}
	}
	if err != nil && host != "" {
		a.mu.Lock()
		a.host = ""
		a.mu.Unlock()
	}
	return err
}

// postTo makes one call to host ("" for baseURL). On a 330 it returns the
// host named instead of decoding.
func (a *ICloudAlbum) postTo(ctx context.Context, host, api string, body []byte, out any) (string, error) {
	base := a.baseURL
	if host != "" {
		base = a.scheme() + "://" + host
	}
	u := base + "/" + url.PathEscape(a.token) + "/sharedstreams/" + api
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return "", errors.New("bad album URL")
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("User-Agent", userAgent())
	resp, err := a.client.Do(req)
	if err != nil {
		return "", a.redact(err)
	}
	defer resp.Body.Close()
	r := io.LimitReader(resp.Body, maxAlbumBytes)
	switch resp.StatusCode {
	case http.StatusOK:
	case statusMoved:
		moved := resp.Header.Get("X-Apple-MMe-Host")
		if moved == "" {
			var m struct {
				Host string `json:"X-Apple-MMe-Host"`
			}
			_ = json.NewDecoder(r).Decode(&m)
			moved = m.Host
		}
		if !appleHost.MatchString(moved) {
			return "", errors.New("HTTP 330 without a usable host")
		}
		return moved, nil
	default:
		return "", fmt.Errorf("%s: HTTP %d", api, resp.StatusCode)
	}
	if err := json.NewDecoder(r).Decode(out); err != nil {
		return "", fmt.Errorf("%s: parse: %w", api, a.redact(err))
	}
	return "", nil
}

// scheme is baseURL's: https, except against a test server.
func (a *ICloudAlbum) scheme() string {
	if u, err := url.Parse(a.baseURL); err == nil && u.Scheme != "" {
		return u.Scheme
	}
	return "https"
}

// redact removes the album's token from an error message; net/http's quote
// the URL.
func (a *ICloudAlbum) redact(err error) error {
	msg := err.Error()
	if a.token != "" {
		msg = strings.ReplaceAll(msg, a.token, "<token>")
		msg = strings.ReplaceAll(msg, url.PathEscape(a.token), "<token>")
	}
	return errors.New(msg)
}

func userAgent() string {
	v := version.Version
	if v == "" {
		v = "dev"
	}
	return "photo-frame-server/" + v
}
