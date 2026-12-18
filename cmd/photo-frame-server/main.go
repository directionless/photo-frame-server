// Command photo-frame-server serves photos and calendar screens to e-paper
// picture frames.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/version"

	"github.com/directionless/photo-frame-server/pkg/buildinfo"
	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/chyron/places"
	"github.com/directionless/photo-frame-server/pkg/config"
	"github.com/directionless/photo-frame-server/pkg/debuglog"
	"github.com/directionless/photo-frame-server/pkg/device"
	"github.com/directionless/photo-frame-server/pkg/frontend/emulator"
	"github.com/directionless/photo-frame-server/pkg/frontend/esp32"
	"github.com/directionless/photo-frame-server/pkg/metrics"
	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/screens"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("photo-frame-server", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to the YAML config file (required)")
	secretsDir := fs.String("secrets-dir", "", "directory of secret files, one per key, that the config's {secret: NAME} refs name")
	check := fs.Bool("check-config", false, "validate the config and exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	debug := fs.Bool("debug", false, "log every HTTP request and response, headers included, and each frame's decoded state (not for production)")
	cacheDir := fs.String("photo-cache-dir", "", "cache finished photos in this directory, overriding the config's photo_cache_dir")
	cacheMB := fs.Int("photo-cache-max-mb", 0, "the photo cache's size cap in MB, overriding the config's photo_cache_max_mb")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "%s\n\nUsage: photo-frame-server -config FILE [flags]\n\n", buildinfo.String("photo-frame-server"))
		fs.PrintDefaults()
		fmt.Fprintf(stderr, "\nExits with status %d when a secret the config refers to changes, so its\nsupervisor restarts it with the new value.\n", exitSecretsChanged)
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, buildinfo.String("photo-frame-server"))
		return 0
	}
	if *cfgPath == "" {
		fmt.Fprintln(stderr, "-config is required")
		fs.Usage()
		return 2
	}
	cfg, err := config.Load(*cfgPath, *secretsDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := overrideCache(cfg, *cacheDir, *cacheMB); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if *check {
		fmt.Fprintln(stdout, "config ok")
		return 0
	}

	logger := newLogger(stderr, *debug)
	slog.SetDefault(logger)
	var ready atomic.Bool
	h, frames, err := handler(cfg, &http.Client{Timeout: 30 * time.Second}, logger, *debug, ready.Load)
	if err != nil {
		slog.Error("setup failed", "err", err)
		return 1
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	go func() {
		start := time.Now()
		gaveUp := warmAll(ctx, frames, startupListLimit)
		slog.Info("ready", "took", time.Since(start).Round(time.Millisecond), "gave_up_waiting", gaveUp)
		ready.Store(true)
		keepWarm(ctx, frames, albumKeepWarm)
	}()
	// Changed secrets are only acted on if they still make a valid config.
	changed := watchSecrets(ctx, cfg, time.Minute, func() (*config.Config, error) {
		return config.Load(*cfgPath, *secretsDir)
	})
	slog.Info("listening", "addr", cfg.Listen, "version", version.Version, "frames", len(cfg.Frames), "emulator", cfg.Emulator, "debug", *debug)
	code := 0
	select {
	case err := <-errc:
		slog.Error("server stopped", "err", err)
		return 1
	case <-ctx.Done():
	case keys := <-changed:
		// The supervisor (Kubernetes) restarts the server, which then reads
		// the new values.
		slog.Warn("secrets changed; exiting to reload", "keys", keys)
		code = exitSecretsChanged
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("shutdown", "err", err)
		return 1
	}
	return code
}

// exitSecretsChanged is the exit status when a referenced secret changes, so
// a restart for new secrets can be told apart from a crash.
const exitSecretsChanged = 3

// changedRefs returns the sorted names whose values differ between old and
// next, or that only one has; nil when they match.
func changedRefs(old, next map[string]string) []string {
	var keys []string
	for k, v := range old {
		if nv, ok := next[k]; !ok || nv != v {
			keys = append(keys, k)
		}
	}
	for k := range next {
		if _, ok := old[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

// startupListLimit bounds how long the server waits for its first album
// listings before it reports ready, so a slow Apple can't hold up a rollout.
const startupListLimit = 60 * time.Second

// albumKeepWarm is how often keepWarm lists albums again. An album listed
// under an hour ago answers a wake at once (refreshing behind it if it is
// over five minutes old); an older one makes the wake wait on Apple. A third
// of that hour leaves room for a failed listing or two.
const albumKeepWarm = 20 * time.Minute

// warmAll lists every frame's iCloud albums that aren't fresh, so the first
// wake after a restart finds a listing rather than waiting on Apple, and
// returns when they have all finished, successfully or not, or after limit,
// saying whether it gave up waiting. Albums shared by frames list once.
func warmAll(ctx context.Context, frames map[string]*screens.Frame, limit time.Duration) (gaveUp bool) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var wg sync.WaitGroup
	for _, f := range frames {
		wg.Go(func() { f.Photos.Warm(ctx) })
	}
	wg.Wait()
	return ctx.Err() != nil
}

// keepWarm lists the frames' albums again every interval until ctx is done,
// so a frame that wakes rarely (hourly, say) never finds its album's listing
// too old to use without waiting.
func keepWarm(ctx context.Context, frames map[string]*screens.Frame, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			warmAll(ctx, frames, every)
		}
	}
}

// watchSecrets checks the config's referenced secrets every interval. When
// any have changed, it loads the config again with load. If that succeeds
// and its secrets differ from cfg's, it sends their names once. If it fails,
// it logs the error once per distinct error, sets the secrets_rejected
// metric, and keeps watching, so the server carries on with the old values
// until the secrets are fixed (or changed back). With no refs the channel
// never fires.
func watchSecrets(ctx context.Context, cfg *config.Config, every time.Duration, load func() (*config.Config, error)) <-chan []string {
	out := make(chan []string, 1)
	metrics.SecretsRejected.Set(0)
	if len(cfg.SecretRefs()) == 0 {
		return out
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		lastErr := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			var keys []string
			if cfg.ChangedSecrets() != nil {
				next, err := load()
				if err != nil {
					// Config errors name fields and keys, never secret values.
					metrics.SecretsRejected.Set(1)
					if msg := err.Error(); msg != lastErr {
						slog.Error("changed secrets make an invalid config; still running with the old values", "err", err)
						lastErr = msg
					}
					continue
				}
				// Named from the config just validated, not the check above:
				// a file read mid-write there must not count as a change.
				keys = changedRefs(cfg.SecretRefs(), next.SecretRefs())
			}
			if keys != nil {
				out <- keys
				return
			}
			if lastErr != "" {
				slog.Info("secrets are back to the values the server is running with", "rejected", lastErr)
				metrics.SecretsRejected.Set(0)
				lastErr = ""
			}
		}
	}()
	return out
}

// overrideCache applies the -photo-cache-dir and -photo-cache-max-mb flags
// over the config, so a deployment (the Helm chart) can give the server a
// scratch cache directory without editing the config file. Unset flags
// (empty, 0) leave the config's values alone.
func overrideCache(cfg *config.Config, dir string, maxMB int) error {
	if maxMB < 0 {
		return fmt.Errorf("-photo-cache-max-mb %d: must not be negative", maxMB)
	}
	if dir != "" {
		cfg.PhotoCacheDir = dir
	}
	if maxMB > 0 {
		cfg.PhotoCacheMaxMB = maxMB
	}
	return nil
}

func newLogger(w io.Writer, debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
}

// handler is the server's whole HTTP handler, and the frames it serves; with
// debug, every request is logged in full.
func handler(cfg *config.Config, client *http.Client, logger *slog.Logger, debug bool, ready func() bool) (http.Handler, map[string]*screens.Frame, error) {
	mux, frames, err := newMux(cfg, client, ready)
	if err != nil || !debug {
		return mux, frames, err
	}
	return debuglog.Wrap(mux, logger), frames, nil
}

// photoSources makes one photos.Source per distinct config entry (type and
// value), so frames listing the same entry share its listing and cache.
type photoSources struct {
	client  *http.Client
	cache   *photos.Cache // remembers folder photo sizes; may be nil
	folders map[string]*photos.Folder
	albums  map[string]*photos.ICloudAlbum // by link style and album token
}

// source returns the source for e. label says where e is configured; an album
// shared by several frames keeps the label of the first.
func (ps *photoSources) source(e config.PhotoSource, label string) photos.Source {
	if e.ICloud.Value != "" {
		token := e.ICloudToken()
		if ps.albums == nil {
			ps.albums = map[string]*photos.ICloudAlbum{}
		}
		key, newAlbum := "sharedalbum:"+token, photos.NewICloudAlbum
		if e.ICloudShared() {
			key, newAlbum = "shared/album:"+token, photos.NewICloudSharedAlbum
		}
		a := ps.albums[key]
		if a == nil {
			a = newAlbum(token, label, ps.client)
			ps.albums[key] = a
		}
		return a
	}
	if ps.folders == nil {
		ps.folders = map[string]*photos.Folder{}
	}
	f := ps.folders[e.Directory]
	if f == nil {
		f = photos.NewFolder(e.Directory).UseCache(ps.cache)
		ps.folders[e.Directory] = f
	}
	return f
}

// newFrames builds the frames of a loaded config, and their tokens. Frames
// that share a photo folder or the same calendar URLs share its listing or
// fetch cache, and all frames share one photo cache if photo_cache_dir is set
// and usable; if it is set but unusable, they run without one.
func newFrames(cfg *config.Config, client *http.Client) (map[string]*screens.Frame, map[string]string, error) {
	frames := map[string]*screens.Frame{}
	tokens := map[string]string{}
	sources := map[string]*calendar.Source{}
	var cache *photos.Cache
	if cfg.PhotoCacheDir != "" {
		var err error
		cache, err = photos.OpenCache(cfg.PhotoCacheDir, int64(cfg.PhotoCacheMaxMB)<<20)
		if err != nil {
			slog.Warn("photo cache unusable; running without it", "dir", cfg.PhotoCacheDir, "err", err)
		}
	}
	psrc := photoSources{client: client, cache: cache}

	names := make([]string, 0, len(cfg.Frames))
	for n := range cfg.Frames {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		fc := cfg.Frames[name]
		dev, ok := device.Lookup(fc.Device)
		if !ok {
			return nil, nil, fmt.Errorf("frame %s: unknown device %q", name, fc.Device)
		}
		var srcs []photos.Source
		for i, ps := range fc.Photos {
			srcs = append(srcs, psrc.source(ps, fmt.Sprintf("frames.%s.photos[%d]", name, i)))
		}
		var src *calendar.Source
		if len(fc.Calendars) > 0 {
			urls := fc.CalendarURLs()
			key := fc.Location().String() + "\n" + strings.Join(urls, "\n")
			if src = sources[key]; src == nil {
				src = calendar.NewSource(urls, fc.Location(), client)
				sources[key] = src
			}
		}
		country := ""
		if fc.Chyron {
			country = places.CountryForZone(fc.Timezone)
			if country == "" && fc.Timezone != "UTC" && !strings.HasPrefix(fc.Timezone, "Etc/") {
				slog.Warn("chyron: time zone has no single country, so places will show their country",
					"frame", name, "timezone", fc.Timezone)
			}
		}
		frames[name] = &screens.Frame{
			Name:     name,
			Device:   dev,
			Want:     mode.Want{Timezone: fc.POSIXTimezone(), PhotoSchedule: fc.PhotoSchedule, Slots: fc.Slots(), Loc: fc.Location(), CycleAdvances: fc.CycleAdvances()},
			Photos:   photos.NewPool(srcs...),
			Calendar: src,
			Loc:      fc.Location(),
			Cache:    cache,
			Chyron:   fc.Chyron,
			Misfit:   fc.MisfitMode(),
			Country:  country,
		}
		tokens[name] = fc.Token.Value
		metrics.InitFrame(name)
	}
	return frames, tokens, nil
}

// newMux builds the HTTP routes for a loaded config, and returns the frames
// they serve. ready says whether /readyz reports ready; nil means always.
func newMux(cfg *config.Config, client *http.Client, ready func() bool) (http.Handler, map[string]*screens.Frame, error) {
	frames, tokens, err := newFrames(cfg, client)
	if err != nil {
		return nil, nil, err
	}

	mux := http.NewServeMux()
	server := &esp32.Server{}
	mux.Handle("/frame/", esp32.Handler(server, frames, tokens))
	if cfg.Emulator {
		mux.Handle("/emulator/", emulator.Handler(server, frames))
	}
	mux.Handle("GET /{$}", indexHandler(frames, cfg.Emulator))
	// Liveness: the server is up.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok\n") // a probe that hung up: nothing to do
	})
	// Readiness: the startup album listings have finished, or given up, so a
	// rollout only moves traffic to a server that can answer frames quickly.
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if ready != nil && !ready() {
			http.Error(w, "listing albums", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n") // a probe that hung up: nothing to do
	})
	mux.Handle("GET /metrics", promhttp.Handler())
	return countRequests(mux), frames, nil
}
