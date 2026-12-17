package photos

// This file talks to the API behind newer-style shared-album links
// (https://photos.icloud.com/shared/album/<token>): CloudKit's web service,
// as the iCloud Photos web app uses it. It is unofficial and undocumented;
// what follows is what it was seen to do (2026-12-17).
//
//  1. POST <ckBase>/database/1/com.apple.photos.cloud/production/public/records/resolve
//     with the link's token as a "short GUID" answers the album's title, its
//     zone, and an anonymous access token (valid for tokenTTL ms) with the
//     database host ("partition") to use it on.
//  2. records/query on that host's shared database, with the access token as
//     the publicAccessAuthToken parameter, lists the zone a page at a time:
//     a CPLMaster (the file and its derivatives, each with a signed download
//     URL) and a CPLAsset (the album entry: date, masterRef) per photo.
//  3. records/lookup of one CPLMaster gives fresh download URLs.
//
// The JPEG derivatives are plain JPEGs, already turned upright, and their
// listed width and height are the file's. Not every photo has them: a JPEG
// original may have only its thumbnail beside it. The original's listed width
// and height are before its EXIF orientation (originalOrientation).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// defaultCKBase is where an album's token is resolved.
	defaultCKBase = "https://ckdatabasews.icloud.com"
	// ckDatabase is the Photos container's path on a CloudKit host.
	ckDatabase = "/database/1/com.apple.photos.cloud/production/"
	// ckPageSize is how many records one query asks for: a photo is two.
	ckPageSize = 200
	// ckMaxPages bounds a listing: 20,000 photos.
	ckMaxPages = 200
	// ckTokenMargin is how long before its expiry an access token is
	// replaced.
	ckTokenMargin = time.Minute
	// ckListType is the query that lists a shared album, oldest first.
	ckListType = "CPLAssetAndMasterByAssetDateWithoutHiddenOrDeleted"
)

// ckDerivatives are the master fields tried for a photo's file, in order:
// the medium JPEG is ample for a frame and much smaller than full size. The
// original is used only if it is a JPEG or PNG (it is often HEIC).
var ckDerivatives = []string{"resJPEGMed", "resJPEGFull", "resOriginal"}

// ckOriginalTypes are the original file types that can be shown.
var ckOriginalTypes = []string{"public.jpeg", "public.png"}

// ckSession is a resolved album: where and how to read it.
type ckSession struct {
	token   string          // access token; a secret
	base    string          // the database host, as scheme://host
	zone    json.RawMessage // the album's zoneID, passed back as is
	title   string
	expires time.Time
}

// NewICloudSharedAlbum returns the album of a newer-style link
// (https://photos.icloud.com/shared/album/<token>). label is as for
// NewICloudAlbum.
func NewICloudSharedAlbum(token, label string, client *http.Client) *ICloudAlbum {
	a := NewICloudAlbum(token, label, client)
	a.shared = true
	a.baseURL = defaultCKBase
	return a
}

// ckField is one CloudKit record field.
type ckField struct {
	Value json.RawMessage `json:"value"`
}

// ckRecord is a CloudKit record, or the error in its place.
type ckRecord struct {
	RecordName      string             `json:"recordName"`
	RecordType      string             `json:"recordType"`
	Fields          map[string]ckField `json:"fields"`
	ServerErrorCode string             `json:"serverErrorCode"`
}

// str returns a string field, "" if missing or not a string.
func (r ckRecord) str(name string) string {
	var s string
	_ = json.Unmarshal(r.Fields[name].Value, &s)
	return s
}

// num returns a number field, 0 if missing or not a number.
func (r ckRecord) num(name string) int64 {
	var n int64
	_ = json.Unmarshal(r.Fields[name].Value, &n)
	return n
}

// ckAsset is a derivative's file field.
type ckAsset struct {
	FileChecksum string `json:"fileChecksum"`
	DownloadURL  string `json:"downloadURL"`
}

// derivative returns the master's first usable file from ckDerivatives, its
// field prefix, and its displayed size (zero if unknown).
func (r ckRecord) derivative() (string, ckAsset, image.Point) {
	for _, d := range ckDerivatives {
		if d == "resOriginal" && !slices.Contains(ckOriginalTypes, r.str("resOriginalFileType")) {
			continue
		}
		var f ckAsset
		if json.Unmarshal(r.Fields[d+"Res"].Value, &f) != nil || f.FileChecksum == "" || f.DownloadURL == "" {
			continue
		}
		var size image.Point
		if w, h := r.num(d+"Width"), r.num(d+"Height"); w > 0 && h > 0 && w <= math.MaxInt32 && h <= math.MaxInt32 {
			size = image.Pt(int(w), int(h))
		}
		if o := r.num("originalOrientation"); d == "resOriginal" && o >= 5 && o <= 8 {
			size = image.Pt(size.Y, size.X) // turned a quarter
		}
		return d, f, size
	}
	return "", ckAsset{}, image.Point{}
}

// isVideo reports whether a master's item type is a video's.
func isVideo(itemType string) bool {
	t := strings.ToLower(itemType)
	for _, v := range []string{"movie", "video", "mpeg-4", "public.avi", "3gpp"} {
		if strings.Contains(t, v) {
			return true
		}
	}
	return false
}

// ckFetchList lists the album. Videos, and photos with no JPEG or PNG file,
// are skipped; each photo's fingerprint is its file's checksum.
func (a *ICloudAlbum) ckFetchList(ctx context.Context) (string, []Photo, error) {
	var (
		masters = map[string]ckRecord{}
		taken   = map[string]time.Time{} // by master
		marker  json.RawMessage
		title   string
	)
	for page := 0; ; page++ {
		if page == ckMaxPages {
			return "", nil, fmt.Errorf("listing is over %d pages", ckMaxPages)
		}
		var resp struct {
			Records            []ckRecord      `json:"records"`
			ContinuationMarker json.RawMessage `json:"continuationMarker"`
		}
		s, err := a.ckPost(ctx, "query", func(s *ckSession) any {
			q := map[string]any{
				"query": map[string]any{
					"recordType": ckListType,
					"filterBy": []any{
						map[string]any{"fieldName": "direction", "comparator": "EQUALS", "fieldValue": map[string]any{"type": "STRING", "value": "ASCENDING"}},
						map[string]any{"fieldName": "startRank", "comparator": "EQUALS", "fieldValue": map[string]any{"type": "INT64", "value": 0}},
					},
				},
				"zoneID":       s.zone,
				"resultsLimit": ckPageSize,
			}
			if marker != nil {
				q["continuationMarker"] = marker
			}
			return q
		}, &resp)
		if err != nil {
			return "", nil, err
		}
		if resp.Records == nil {
			return "", nil, errors.New("listing has no records field")
		}
		title = s.title
		for _, r := range resp.Records {
			switch r.RecordType {
			case "CPLMaster":
				masters[r.RecordName] = r
			case "CPLAsset":
				var ref struct {
					RecordName string `json:"recordName"`
				}
				if json.Unmarshal(r.Fields["masterRef"].Value, &ref) == nil && ref.RecordName != "" {
					if ms := r.num("assetDate"); ms > 0 {
						taken[ref.RecordName] = time.UnixMilli(ms).UTC()
					}
				}
			}
		}
		if len(resp.ContinuationMarker) == 0 || string(resp.ContinuationMarker) == "null" {
			break
		}
		marker = resp.ContinuationMarker
	}

	photos := []Photo{}
	for name, m := range masters {
		if isVideo(m.str("itemType")) {
			continue
		}
		d, f, size := m.derivative()
		if d == "" {
			continue
		}
		photos = append(photos, Photo{Source: a, Name: name, Fingerprint: "icloud:" + f.FileChecksum, Taken: taken[name], Size: size})
	}
	slices.SortFunc(photos, func(x, y Photo) int { return strings.Compare(x.Name, y.Name) })
	return title, photos, nil
}

// ckOpen downloads a photo from ckFetchList, asking for its master afresh as
// the listed download URLs expire.
func (a *ICloudAlbum) ckOpen(ctx context.Context, p Photo) (io.ReadCloser, error) {
	if !strings.HasPrefix(p.Fingerprint, "icloud:") {
		return nil, errors.New("not a photo from an iCloud album")
	}
	var resp struct {
		Records []ckRecord `json:"records"`
	}
	_, err := a.ckPost(ctx, "lookup", func(s *ckSession) any {
		return map[string]any{"records": []any{map[string]string{"recordName": p.Name}}, "zoneID": s.zone}
	}, &resp)
	if err != nil {
		return nil, fmt.Errorf("download link: %w", err)
	}
	if len(resp.Records) != 1 || resp.Records[0].ServerErrorCode != "" {
		return nil, errors.New("photo is no longer in the album")
	}
	_, f, _ := resp.Records[0].derivative()
	if f.DownloadURL == "" {
		return nil, errors.New("no download link for the photo")
	}
	u, err := url.Parse(strings.ReplaceAll(f.DownloadURL, "${f}", "photo"))
	if err != nil || u.Scheme != a.scheme() || u.Host == "" {
		return nil, errors.New("bad download link")
	}
	b, err := a.download(ctx, u.String())
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// ckPost calls a records API on the album's shared database and decodes the
// answer into out. body makes the request body for a session. If the access
// token is refused, it resolves the album again and retries once. It returns
// the session used.
func (a *ICloudAlbum) ckPost(ctx context.Context, api string, body func(*ckSession) any, out any) (*ckSession, error) {
	for attempt := 0; ; attempt++ {
		s, err := a.ckSession(ctx)
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(body(s))
		if err != nil {
			return nil, err
		}
		u := s.base + ckDatabase + "shared/records/" + api + "?remapEnums=true&publicAccessAuthToken=" + url.QueryEscape(s.token)
		status, err := a.ckDo(ctx, u, b, out)
		if err == nil {
			return s, nil
		}
		if attempt == 0 && (status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusMisdirectedRequest) {
			a.mu.Lock()
			if a.ck == s {
				a.ck = nil
			}
			a.mu.Unlock()
			continue
		}
		return nil, fmt.Errorf("%s: %w", api, a.ckRedact(err, s))
	}
}

// ckSession returns the album's session, resolving its token if there is
// none or it is about to expire.
func (a *ICloudAlbum) ckSession(ctx context.Context) (*ckSession, error) {
	a.mu.Lock()
	s := a.ck
	a.mu.Unlock()
	if s != nil && a.now().Before(s.expires) {
		return s, nil
	}

	body, err := json.Marshal(map[string]any{"shortGUIDs": []any{map[string]string{"value": a.token}}})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Results []struct {
			ServerErrorCode string          `json:"serverErrorCode"`
			ZoneID          json.RawMessage `json:"zoneID"`
			Share           struct {
				Fields map[string]ckField `json:"fields"`
			} `json:"share"`
			AnonymousPublicAccess *struct {
				Token             string `json:"token"`
				TokenTTL          int64  `json:"tokenTTL"` // ms
				DatabasePartition string `json:"databasePartition"`
			} `json:"anonymousPublicAccess"`
		} `json:"results"`
	}
	if _, err := a.ckDo(ctx, a.baseURL+ckDatabase+"public/records/resolve?remapEnums=true", body, &resp); err != nil {
		return nil, fmt.Errorf("resolve: %w", a.redact(err))
	}
	if len(resp.Results) != 1 {
		return nil, errors.New("resolve: no result")
	}
	r := resp.Results[0]
	if r.ServerErrorCode != "" {
		return nil, fmt.Errorf("resolve: %s", r.ServerErrorCode)
	}
	pa := r.AnonymousPublicAccess
	if pa == nil || pa.Token == "" || len(r.ZoneID) == 0 {
		return nil, errors.New("resolve: album is not public")
	}
	base, err := url.Parse(pa.DatabasePartition)
	if err != nil || base.Scheme != a.scheme() || !appleHost.MatchString(base.Host) || strings.Trim(base.Path, "/") != "" {
		return nil, errors.New("resolve: unusable database host")
	}
	ttl := time.Duration(pa.TokenTTL) * time.Millisecond
	if ttl <= ckTokenMargin {
		ttl = 2 * ckTokenMargin
	}
	var title string
	_ = json.Unmarshal(r.Share.Fields["cloudkit.title"].Value, &title)
	s = &ckSession{
		token:   pa.Token,
		base:    base.Scheme + "://" + base.Host,
		zone:    r.ZoneID,
		title:   title,
		expires: a.now().Add(ttl - ckTokenMargin),
	}
	a.mu.Lock()
	a.ck = s
	a.mu.Unlock()
	return s, nil
}

// ckDo POSTs body to u and decodes a 200 answer into out. On another status
// it returns the status and an error. Its errors never quote u.
func (a *ICloudAlbum) ckDo(ctx context.Context, u string, body []byte, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return 0, errors.New("bad album URL")
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("User-Agent", userAgent())
	resp, err := a.client.Do(req)
	if err != nil {
		// net/http's error quotes the URL, which holds secrets.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAlbumBytes)).Decode(out); err != nil {
		return resp.StatusCode, fmt.Errorf("parse: %w", err)
	}
	return resp.StatusCode, nil
}

// ckRedact is redact, also removing the session's access token.
func (a *ICloudAlbum) ckRedact(err error, s *ckSession) error {
	err = a.redact(err)
	if s != nil && s.token != "" {
		msg := strings.ReplaceAll(err.Error(), s.token, "<token>")
		err = errors.New(strings.ReplaceAll(msg, url.QueryEscape(s.token), "<token>"))
	}
	return err
}
