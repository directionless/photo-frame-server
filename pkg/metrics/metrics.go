// Package metrics holds the server's Prometheus metrics, following the
// homelab's shared service metrics.
package metrics

import (
	"fmt"
	"net/http"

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

// Timing metrics are named in layers: http_* is every request, by route, in
// the usual Prometheus HTTP shape; frame_request_* is time a frame spends
// waiting for its answer; background_* is work no frame waits on. Within a
// frame request, the photo stages don't overlap, so summing them over stage
// gives the photo's share of the request.

// Timing stages.
const (
	TimingList  = "list"  // waiting for the photo sources' listings
	TimingFetch = "fetch" // opening (downloading) a screen's photos
	TimingDraw  = "draw"  // decoding, resizing, the chyron and encoding
)

// timingBuckets suit everything from a cache hit to a slow download.
var timingBuckets = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2, 4, 8, 15, 30}

// FrameRequestSeconds is how long answering a frame request took, by frame and
// the screen answered with (photo, today or week), 304s included.
var FrameRequestSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_frame_request_seconds",
	Help:    "Time to answer a frame request, by frame and screen (photo, today or week).",
	Buckets: timingBuckets,
}, []string{"frame", "screen"})

// FrameRequestPhotoSeconds is the photo screen's part of a request, by frame and
// stage (list, fetch or draw). fetch and draw are observed once per screen
// drawn, including failed tries; a screen found ready has neither.
var FrameRequestPhotoSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_frame_request_photo_seconds",
	Help:    "Time a frame request spent on its photo screen, by frame and stage (list, fetch or draw).",
	Buckets: timingBuckets,
}, []string{"frame", "stage"})

// BackgroundPrefetchSeconds is time spent preparing a frame's next screens
// after its request was answered, by frame and stage (fetch or draw).
var BackgroundPrefetchSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_background_prefetch_seconds",
	Help:    "Time spent preparing a frame's next screens in the background, by frame and stage (fetch or draw).",
	Buckets: timingBuckets,
}, []string{"frame", "stage"})

// Album APIs, for BackgroundAlbumListSeconds: older-style links are read
// through Apple's sharedstreams service, newer-style ones through CloudKit.
const (
	AlbumAPISharedStreams = "sharedstreams"
	AlbumAPICloudKit      = "cloudkit"
)

// BackgroundAlbumListSeconds is how long listing an iCloud album took, by
// album, api and result (ok or error). album is where the album is
// configured (e.g. "frames.living-room.photos[1]"), never its link, which is
// a secret. Listings always run in the background; a request that waits on
// one counts the wait as its list stage.
var BackgroundAlbumListSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_background_album_list_seconds",
	Help:    "Time to list an iCloud album in the background, by album (where it is configured), api (sharedstreams or cloudkit) and result (ok or error).",
	Buckets: timingBuckets,
}, []string{"album", "api", "result"})

// HTTPRequestDuration is how long each HTTP request took, by the route
// pattern that matched ("none" if none did), method and status code: the
// usual Prometheus HTTP histogram, whose _count is the request count.
var HTTPRequestDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
	Name:    "photo_frame_server_http_request_duration_seconds",
	Help:    "HTTP request duration, by route pattern (none if no route matched), method and status code.",
	Buckets: timingBuckets,
}, []string{"handler", "method", "code"})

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
	// LostAnswers counts answers a frame never showed, found when its next
	// fetch comes back with an older ETag.
	LostAnswers = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "photo_frame_server_lost_answers_total",
		Help: "Answers a frame never showed: its next fetch came back with the ETag of an earlier one.",
	}, []string{"frame"})
	CacheEvictions = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "photo_frame_server_photo_cache_evictions_total",
		Help: "Entries the disk cache deleted to stay under its cap.",
	})
)

func init() {
	prometheus.MustRegister(versioncollector.NewCollector("service"), lastActivity, Wakes, PhotoErrors, PhotoCache, BatteryPercent, BatteryLow, SecretsRejected,
		FrameRequestSeconds, FrameRequestPhotoSeconds, BackgroundPrefetchSeconds, BackgroundAlbumListSeconds, CacheBytes, CacheMaxBytes, CacheEntries, CacheEvictions, LostAnswers, HTTPRequestDuration)
	// So rate() works from the start on the route that matters.
	HTTPRequestDuration.WithLabelValues("GET /frame/{name}", http.MethodGet, "200")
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

// InitFrame creates a frame's wake, photo error, photo cache and lost answer
// counters so rate() works from the start.
func InitFrame(frame string) {
	LostAnswers.WithLabelValues(frame)
	Wakes.WithLabelValues(frame, "button")
	Wakes.WithLabelValues(frame, "timer")
	for _, stage := range photoStages {
		PhotoErrors.WithLabelValues(frame, stage)
	}
	for _, result := range cacheResults {
		PhotoCache.WithLabelValues(frame, result)
	}
}

// HistogramCount is how many observations the registered histogram name
// holds in its series whose labels include labels, or 0 if there is none.
// For tests.
func HistogramCount(name string, labels map[string]string) uint64 {
	mfs, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		return 0
	}
	for _, mf := range mfs {
		if mf.GetName() != name {
			continue
		}
	series:
		for _, m := range mf.GetMetric() {
			have := map[string]string{}
			for _, l := range m.GetLabel() {
				have[l.GetName()] = l.GetValue()
			}
			for k, v := range labels {
				if have[k] != v {
					continue series
				}
			}
			return m.GetHistogram().GetSampleCount()
		}
	}
	return 0
}
