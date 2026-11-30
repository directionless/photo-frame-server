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
