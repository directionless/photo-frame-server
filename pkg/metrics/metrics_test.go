package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestActivity(t *testing.T) {
	Activity(CalendarFetch)
	v := testutil.ToFloat64(lastActivity.WithLabelValues(CalendarFetch))
	if v < 1.7e9 {
		t.Errorf("last activity = %v, want a current Unix time", v)
	}
}

func TestActivityUnknownPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("unknown activity did not panic")
		}
	}()
	Activity("poll-a-hostname")
}

func TestInitFrameCreatesPhotoErrorSeries(t *testing.T) {
	InitFrame("init-test")
	for _, stage := range []string{"list", "read", "decode", "budget"} {
		if v := testutil.ToFloat64(PhotoErrors.WithLabelValues("init-test", stage)); v != 0 {
			t.Errorf("stage %s = %v, want 0", stage, v)
		}
	}
	if n := testutil.CollectAndCount(PhotoErrors); n != 4 {
		t.Errorf("series = %d, want 4", n)
	}
}

func TestInitFrameCreatesPhotoCacheSeries(t *testing.T) {
	InitFrame("init-test")
	for _, result := range []string{"hit_prefetch", "hit_disk", "miss"} {
		if v := testutil.ToFloat64(PhotoCache.WithLabelValues("init-test", result)); v != 0 {
			t.Errorf("result %s = %v, want 0", result, v)
		}
	}
}

func TestBattery(t *testing.T) {
	Battery("battery-test", 7, true)
	if v := testutil.ToFloat64(BatteryPercent.WithLabelValues("battery-test")); v != 7 {
		t.Errorf("percent = %v, want 7", v)
	}
	if v := testutil.ToFloat64(BatteryLow.WithLabelValues("battery-test")); v != 1 {
		t.Errorf("low = %v, want 1", v)
	}
	Battery("battery-test", 55, false)
	if v := testutil.ToFloat64(BatteryLow.WithLabelValues("battery-test")); v != 0 {
		t.Errorf("low after charging = %v, want 0", v)
	}
}
