package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLoadExample(t *testing.T) {
	c, err := Load("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" {
		t.Errorf("Listen = %q", c.Listen)
	}
	f, ok := c.Frames["living-room"]
	if !ok {
		t.Fatal("no living-room frame")
	}
	if !slices.Equal(f.PhotoSchedule, []string{"0 * *"}) {
		t.Errorf("PhotoSchedule = %q", f.PhotoSchedule)
	}
	if got := f.POSIXTimezone(); got != "EST5EDT,M3.2.0,M11.1.0" {
		t.Errorf("POSIXTimezone = %q", got)
	}
	if got := f.Location().String(); got != "America/New_York" {
		t.Errorf("Location = %q", got)
	}
}

const good = `
frames:
  den:
    type: esp32-photoframe
    device: reterminal-e1002
    token: t
    timezone: America/New_York
    photo_schedule: ["0 * *"]
    photos:
      - directory: /p
      - directory: /q
      - icloud: "https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn"
`

func TestLoadDefaults(t *testing.T) {
	c, err := Load(write(t, good))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != ":8080" {
		t.Errorf("Listen default = %q", c.Listen)
	}
	if len(c.Frames["den"].Calendars) != 0 {
		t.Error("calendars should be empty")
	}
	if c.PhotoCacheMaxMB != 500 {
		t.Errorf("PhotoCacheMaxMB default = %d", c.PhotoCacheMaxMB)
	}
	ph := c.Frames["den"].Photos
	if len(ph) != 3 || ph[0].Directory != "/p" || ph[1].Directory != "/q" {
		t.Fatalf("Photos = %+v", ph)
	}
	if got := ph[2].ICloudToken(); got != "B0aGWZuqDGy2Jn" {
		t.Errorf("ICloudToken = %q", got)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name, old, new, wantInErr string
	}{
		{"type", "type: esp32-photoframe", "type: kindle", "type"},
		{"device", "device: reterminal-e1002", "device: toaster", "device"},
		{"photos", "photos:\n      - directory: /p\n      - directory: /q\n      - icloud: \"https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn\"\n", "photos: []\n", "photos"},
		{"neither key", "- directory: /q", "- {}", "photos[1]"},
		{"both keys", "- directory: /q", "- {directory: /q, icloud: x}", "photos[1]"},
		{"icloud host", "www.icloud.com", "example.com", "photos[2]"},
		{"icloud no hash", "sharedalbum/#B0aGWZuqDGy2Jn", "sharedalbum/B0aGWZuqDGy2Jn", "photos[2]"},
		{"icloud bad token", "B0aGWZuqDGy2Jn", "B0aGW/ZuqDGy2Jn", "photos[2]"},
		{"no timezone", "timezone: America/New_York", "", "timezone"},
		{"bad timezone", "timezone: America/New_York", "timezone: Mars/Olympus", "timezone"},
		{"too many rules", `photo_schedule: ["0 * *"]`, `photo_schedule: ["0 * *","1 * *","2 * *","3 * *","4 * *","5 * *","6 * *"]`, "photo_schedule"},
		{"bad rule", `photo_schedule: ["0 * *"]`, `photo_schedule: ["61 * *"]`, "photo_schedule"},
		{"no rules", `photo_schedule: ["0 * *"]`, "", "photo_schedule"},
		{"no token", "token: t", "", "token"},
		{"frame name", "  den:", "  Living Room:", "Living Room"},
		{"unknown field", "- directory: /p", "- directory: /p\n        colour: blue", "colour"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(good, c.old) {
				t.Fatalf("fixture lacks %q", c.old)
			}
			_, err := Load(write(t, strings.Replace(good, c.old, c.new, 1)))
			if err == nil {
				t.Fatal("Load ok, want error")
			}
			if !strings.Contains(err.Error(), c.wantInErr) {
				t.Errorf("error %q does not mention %q", err, c.wantInErr)
			}
			if strings.Contains(err.Error(), "ZuqDGy2Jn") {
				t.Errorf("error leaks the iCloud token: %q", err)
			}
		})
	}
}

func TestLoadNegativeCacheSize(t *testing.T) {
	_, err := Load(write(t, "photo_cache_max_mb: -1\n"+good))
	if err == nil || !strings.Contains(err.Error(), "photo_cache_max_mb") {
		t.Errorf("negative photo_cache_max_mb: err = %v", err)
	}
}

func TestLoadNoFrames(t *testing.T) {
	if _, err := Load(write(t, "listen: \":9000\"\n")); err == nil {
		t.Error("Load with no frames ok, want error")
	}
}

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadChyron(t *testing.T) {
	c, err := Load(write(t, good))
	if err != nil {
		t.Fatal(err)
	}
	if c.Frames["den"].Chyron {
		t.Error("chyron is on by default")
	}
	c, err = Load(write(t, good+"    chyron: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Frames["den"].Chyron {
		t.Error("chyron: true did not parse")
	}
}
