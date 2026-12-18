// Package metrics holds the server's Prometheus metrics, following the
// homelab's shared service metrics.
package metrics

import (
	"fmt"

	"github.com/prometheus/client_golang/prometheus"
	versioncollector "github.com/prometheus/client_golang/prometheus/collectors/version"

	_ "github.com/directionless/photo-frame-server/pkg/buildinfo" // sets the version first
)

// Activities: the fixed list of things the service does.
const (
	Serve         = "serve"
	CalendarFetch = "calendar_fetch"
	PhotoList     = "photo_list"
	PhotoFetch    = "photo_fetch"
)

var activities = map[string]bool{Serve: true, CalendarFetch: true, PhotoList: true, PhotoFetch: true}

var lastActivity = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "service_last_activity_timestamp_seconds",
	Help: "When the service last did each part of its job, as a Unix time.",
}, []string{"activity"})

// Wakes counts frame requests by frame and wake reason. Frames are a small,
// fixed set from config.
var Wakes = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "photo_frame_server_wakes_total",
	Help: "Frame image requests, by frame and wake reason (button or timer).",
}, []string{"frame", "reason"})

// Photo error stages.
const (
	StageList   = "list"   // a photo source could not be listed
	StageRead   = "read"   // a photo could not be opened or fetched
	StageDecode = "decode" // a photo's bytes could not be decoded
	StageBudget = "budget" // the time budget ran out before a photo was drawn
)

var photoStages = []string{StageList, StageRead, StageDecode, StageBudget}

// PhotoErrors counts photo failures by frame and stage.
var PhotoErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "photo_frame_server_photo_errors_total",
	Help: "Photo failures, by frame and stage (list, read, decode or budget).",
}, []string{"frame", "stage"})

// Photo cache results.
const (
	CacheHitPrefetch = "hit_prefetch" // the photo prepared ahead of the request
	CacheHitDisk     = "hit_disk"     // a finished image from the disk cache
	CacheMiss        = "miss"         // drawn from the source
)

var cacheResults = []string{CacheHitPrefetch, CacheHitDisk, CacheMiss}

// PhotoCache counts photo lookups on the request path, failed tries included,
// by frame and result: one count per lookup, whether or not a disk cache is
// configured.
var PhotoCache = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "photo_frame_server_photo_cache_total",
	Help: "Photo lookups on the request path, one per try and failed tries included, by frame and result (hit_prefetch, hit_disk or miss).",
}, []string{"frame", "result"})

// BatteryPercent is each frame's battery level as it last reported it. A
// frame has no series until it first sends a reading.
var BatteryPercent = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "photo_frame_server_battery_percent",
	Help: "Each frame's battery level, in percent, as it last reported it.",
}, []string{"frame"})

// BatteryLow is 1 while a frame's last reading was low enough to draw the
// Battery Low bar, 0 otherwise.
var BatteryLow = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "photo_frame_server_battery_low",
	Help: "1 while a frame's last battery reading draws the Battery Low bar, 0 otherwise.",
}, []string{"frame"})

// SecretsRejected is 1 while the referenced secrets have changed to values
// that don't make a valid config, so the server keeps running with the old
// ones; 0 otherwise. It starts at 0.
var SecretsRejected = prometheus.NewGauge(prometheus.GaugeOpts{
	Name: "photo_frame_server_secrets_rejected",
	Help: "1 while changed secrets are rejected as invalid and the server runs with the old values, 0 otherwise.",
})

// WakeSeconds is how long the server took to answer each frame request, by
// frame: the time the frame stays awake waiting on the server.
var WakeSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_wake_seconds",
	Help:    "Time to answer a frame request, by frame.",
	Buckets: []float64{.01, .05, .1, .25, .5, 1, 2, 4, 8, 15, 30},
}, []string{"frame"})

// ScreenNone is the ScreenSeconds result for a "No photos" screen.
const ScreenNone = "none"

// ScreenSeconds is how long a frame request spent producing its photo
// screen, listing included, by frame and where the screen came from (a
// PhotoCache result, or none for the "No photos" screen).
var ScreenSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_photo_screen_seconds",
	Help:    "Time a frame request spent producing its photo screen, by frame and result (hit_prefetch, hit_disk, miss or none).",
	Buckets: []float64{.01, .05, .1, .25, .5, 1, 2, 4, 8, 15, 20},
}, []string{"frame", "result"})

// Photo source kinds, for PhotoFetchSeconds.
const (
	SourceFolder = "folder"
	SourceICloud = "icloud"
)

// PhotoFetchSeconds is how long opening one photo from its source took,
// whether for a request or a prefetch, by source kind. Failed opens count.
var PhotoFetchSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_photo_fetch_seconds",
	Help:    "Time to open (download) one photo, for a request or a prefetch, by source kind (folder or icloud).",
	Buckets: []float64{.01, .05, .1, .25, .5, 1, 2, 4, 8, 15},
}, []string{"source"})

// PhotoDrawSeconds is how long drawing one screen took once its photos were
// open: decoding, resizing, the chyron and encoding.
var PhotoDrawSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{
	Name:    "photo_frame_server_photo_draw_seconds",
	Help:    "Time to draw one photo screen from opened photos: decoding, resizing, the chyron and encoding.",
	Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2, 4},
})

// AlbumListSeconds is how long listing an iCloud album took, successful or
// not.
var AlbumListSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{
	Name:    "photo_frame_server_album_list_seconds",
	Help:    "Time to list an iCloud album, successful or not.",
	Buckets: []float64{.1, .25, .5, 1, 2, 4, 8, 15},
})

// The disk cache of finished screens. They stay 0 without one.
var (
	CacheBytes = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "photo_frame_server_photo_cache_bytes",
		Help: "Bytes held by the disk cache of finished photo screens.",
	})
	CacheMaxBytes = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "photo_frame_server_photo_cache_max_bytes",
		Help: "The disk cache's cap, in bytes; 0 for no cap or no cache.",
	})
	CacheEntries = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "photo_frame_server_photo_cache_entries",
		Help: "Entries in the disk cache of finished photo screens.",
	})
	CacheEvictions = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "photo_frame_server_photo_cache_evictions_total",
		Help: "Entries the disk cache deleted to stay under its cap.",
	})
)

func init() {
	prometheus.MustRegister(versioncollector.NewCollector("service"), lastActivity, Wakes, PhotoErrors, PhotoCache, BatteryPercent, BatteryLow, SecretsRejected,
		WakeSeconds, ScreenSeconds, PhotoFetchSeconds, PhotoDrawSeconds, AlbumListSeconds, CacheBytes, CacheMaxBytes, CacheEntries, CacheEvictions)
	for _, kind := range []string{SourceFolder, SourceICloud} {
		PhotoFetchSeconds.WithLabelValues(kind)
	}
}

// Activity records that an activity just succeeded. It panics on a name not
// in the fixed list, which is a programming error.
func Activity(name string) {
	if !activities[name] {
		panic(fmt.Sprintf("metrics: unknown activity %q", name))
	}
	lastActivity.WithLabelValues(name).SetToCurrentTime()
}

// Battery records a frame's battery reading and whether it counts as low.
func Battery(frame string, percent int, low bool) {
	BatteryPercent.WithLabelValues(frame).Set(float64(percent))
	v := 0.0
	if low {
		v = 1
	}
	BatteryLow.WithLabelValues(frame).Set(v)
}

// InitFrame creates a frame's wake, photo error and photo cache counters so
// rate() works from the start.
func InitFrame(frame string) {
	Wakes.WithLabelValues(frame, "button")
	Wakes.WithLabelValues(frame, "timer")
	for _, stage := range photoStages {
		PhotoErrors.WithLabelValues(frame, stage)
	}
	for _, result := range cacheResults {
		PhotoCache.WithLabelValues(frame, result)
	}
}
