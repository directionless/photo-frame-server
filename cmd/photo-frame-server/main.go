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
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/prometheus/common/version"

	"github.com/directionless/photo-frame-server/pkg/calendar"
	"github.com/directionless/photo-frame-server/pkg/config"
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
	check := fs.Bool("check-config", false, "validate the config and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *cfgPath == "" {
		fmt.Fprintln(stderr, "-config is required")
		fs.Usage()
		return 2
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *check {
		fmt.Fprintln(stdout, "config ok")
		return 0
	}

	logger := slog.New(slog.NewTextHandler(stderr, nil))
	slog.SetDefault(logger)
	mux, err := newMux(cfg, &http.Client{Timeout: 30 * time.Second})
	if err != nil {
		slog.Error("setup failed", "err", err)
		return 1
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("listening", "addr", cfg.Listen, "version", version.Version, "frames", len(cfg.Frames), "emulator", cfg.Emulator)
	select {
	case err := <-errc:
		slog.Error("server stopped", "err", err)
		return 1
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("shutdown", "err", err)
		return 1
	}
	return 0
}

// newMux builds the HTTP routes for a loaded config. Frames that share a
// photo folder or the same calendar URLs share its listing or fetch cache.
func newMux(cfg *config.Config, client *http.Client) (http.Handler, error) {
	frames := map[string]*screens.Frame{}
	tokens := map[string]string{}
	folders := map[string]*photos.Folder{}
	sources := map[string]*calendar.Source{}

	names := make([]string, 0, len(cfg.Frames))
	for n := range cfg.Frames {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		fc := cfg.Frames[name]
		dev, ok := device.Lookup(fc.Device)
		if !ok {
			return nil, fmt.Errorf("frame %s: unknown device %q", name, fc.Device)
		}
		folder := folders[fc.Photos]
		if folder == nil {
			folder = photos.NewFolder(fc.Photos)
			folders[fc.Photos] = folder
		}
		var src *calendar.Source
		if len(fc.Calendars) > 0 {
			key := fc.Location().String() + "\n" + strings.Join(fc.Calendars, "\n")
			if src = sources[key]; src == nil {
				src = calendar.NewSource(fc.Calendars, fc.Location(), client)
				sources[key] = src
			}
		}
		frames[name] = &screens.Frame{
			Name:     name,
			Device:   dev,
			Want:     mode.Want{Timezone: fc.POSIXTimezone(), PhotoSchedule: fc.PhotoSchedule, Loc: fc.Location()},
			Photos:   folder,
			Calendar: src,
			Loc:      fc.Location(),
		}
		tokens[name] = fc.Token
		metrics.InitFrame(name)
	}

	mux := http.NewServeMux()
	server := &esp32.Server{}
	mux.Handle("/frame/", esp32.Handler(server, frames, tokens))
	if cfg.Emulator {
		mux.Handle("/emulator/", emulator.Handler(server, frames))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "ok\n")
	})
	mux.Handle("GET /metrics", promhttp.Handler())
	return mux, nil
}
