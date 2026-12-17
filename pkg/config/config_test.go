package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/directionless/photo-frame-server/pkg/mode"
	"github.com/directionless/photo-frame-server/pkg/photos"
)

func TestLoadExample(t *testing.T) {
	c, err := Load("../../config.example.yaml", "../../secrets.example")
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
	want := []mode.Slot{{Days: 0b0111110, From: 390, To: 510, View: mode.Today}}
	if got := f.Slots(); !slices.Equal(got, want) {
		t.Errorf("Slots = %+v, want %+v", got, want)
	}
	if got := c.Frames["office"].Slots(); len(got) != 0 {
		t.Errorf("office Slots = %+v, want none", got)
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
	c, err := Load(write(t, good), "")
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
	if ph[2].ICloudShared() {
		t.Error("old-style link reported as new style")
	}
}

func TestICloudNewStyleLink(t *testing.T) {
	for _, link := range []string{
		"https://photos.icloud.com/shared/album/C0aNewStyleTok",
		"https://photos.icloud.com/shared/album/C0aNewStyleTok/",
	} {
		body := strings.Replace(good, "https://www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn", link, 1)
		c, err := Load(write(t, body), "")
		if err != nil {
			t.Fatalf("%s: %v", link, err)
		}
		ph := c.Frames["den"].Photos[2]
		if got := ph.ICloudToken(); got != "C0aNewStyleTok" {
			t.Errorf("%s: ICloudToken = %q", link, got)
		}
		if !ph.ICloudShared() {
			t.Errorf("%s: not reported as new style", link)
		}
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
		{"icloud new style bad token", "www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn", "photos.icloud.com/shared/album/B0aGW/ZuqDGy2Jn", "photos[2]"},
		{"icloud new style empty token", "www.icloud.com/sharedalbum/#B0aGWZuqDGy2Jn", "photos.icloud.com/shared/album/", "photos[2]"},
		{"no timezone", "timezone: America/New_York", "", "timezone"},
		{"bad timezone", "timezone: America/New_York", "timezone: Mars/Olympus", "timezone"},
		{"too many rules", `photo_schedule: ["0 * *"]`, `photo_schedule: ["0 * *","1 * *","2 * *","3 * *","4 * *","5 * *","6 * *"]`, "photo_schedule"},
		{"bad rule", `photo_schedule: ["0 * *"]`, `photo_schedule: ["61 * *"]`, "photo_schedule"},
		{"no rules", `photo_schedule: ["0 * *"]`, "", "photo_schedule"},
		{"no token", "token: t", "", "token"},
		{"frame name", "  den:", "  Living Room:", "Living Room"},
		{"bad days", "", sched(`"8"`, "06:30", "08:30", "today"), "calendar_schedule[0]"},
		{"bad from", "", sched(`"1-5"`, "6:30", "08:30", "today"), "from"},
		{"24:00", "", sched(`"1-5"`, "06:30", "24:00", "today"), "23:59"},
		{"from after to", "", sched(`"1-5"`, "09:00", "08:30", "today"), "calendar_schedule[0]"},
		{"from equals to", "", sched(`"1-5"`, "08:30", "08:30", "today"), "calendar_schedule[0]"},
		{"bad view", "", sched(`"1-5"`, "06:30", "08:30", "month"), "view"},
		{"overlap", "", sched(`"1-5"`, "06:30", "08:30", "today") + slot(`"3"`, "08:00", "09:00", "week"), "calendar_schedule[0]"},
		{"overlap names second", "", sched(`"1-5"`, "06:30", "08:30", "today") + slot(`"3"`, "08:00", "09:00", "week"), "calendar_schedule[1]"},
		{"sunday 0 and 7", "", sched(`"0"`, "08:00", "09:00", "week") + slot(`"7"`, "08:30", "09:30", "week"), "overlap"},
		{"unknown field", "- directory: /p", "- directory: /p\n        colour: blue", "colour"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := good
			if c.old == "" { // append c.new to the fixture
				body += c.new
			} else {
				if !strings.Contains(good, c.old) {
					t.Fatalf("fixture lacks %q", c.old)
				}
				body = strings.Replace(good, c.old, c.new, 1)
			}
			_, err := Load(write(t, body), "")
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
	_, err := Load(write(t, "photo_cache_max_mb: -1\n"+good), "")
	if err == nil || !strings.Contains(err.Error(), "photo_cache_max_mb") {
		t.Errorf("negative photo_cache_max_mb: err = %v", err)
	}
}

func TestLoadNoFrames(t *testing.T) {
	if _, err := Load(write(t, "listen: \":9000\"\n"), ""); err == nil {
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
	c, err := Load(write(t, good), "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Frames["den"].Chyron {
		t.Error("chyron is on by default")
	}
	c, err = Load(write(t, good+"    chyron: true\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Frames["den"].Chyron {
		t.Error("chyron: true did not parse")
	}
}

func TestMisfitDefault(t *testing.T) {
	c, err := Load(write(t, good), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Frames["den"].MisfitMode(); got != photos.MisfitCrop {
		t.Errorf("default misfit = %v, want crop", got)
	}
}

func TestMisfitValues(t *testing.T) {
	for v, want := range map[string]photos.Misfit{"crop": photos.MisfitCrop, "skip": photos.MisfitSkip, "pair": photos.MisfitPair} {
		c, err := Load(write(t, good+"    misfit: "+v+"\n"), "")
		if err != nil {
			t.Fatalf("misfit %s: %v", v, err)
		}
		if got := c.Frames["den"].MisfitMode(); got != want {
			t.Errorf("misfit %s = %v, want %v", v, got, want)
		}
	}
}

func TestMisfitInvalid(t *testing.T) {
	_, err := Load(write(t, good+"    misfit: fill\n"), "")
	if err == nil || !strings.Contains(err.Error(), "must be crop, skip or pair") || !strings.Contains(err.Error(), "frames.den") {
		t.Errorf("misfit fill: err = %v, want one naming frames.den and the choices", err)
	}
}

func slot(days, from, to, view string) string {
	return "      - days: " + days + "\n        from: \"" + from + "\"\n        to: \"" + to + "\"\n        view: " + view + "\n"
}

// sched is a calendar_schedule block with one slot, to append to good.
func sched(days, from, to, view string) string {
	return "    calendar_schedule:\n" + slot(days, from, to, view)
}

func TestLoadCalendarSchedule(t *testing.T) {
	body := good + "    calendar_schedule:\n" +
		slot(`"1-5"`, "06:30", "08:30", "today") +
		slot(`"1-5"`, "08:30", "09:00", "week")
	c, err := Load(write(t, body), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []mode.Slot{
		{Days: 0b0111110, From: 390, To: 510, View: mode.Today},
		{Days: 0b0111110, From: 510, To: 540, View: mode.Week},
	}
	if got := c.Frames["den"].Slots(); !slices.Equal(got, want) {
		t.Errorf("Slots = %+v, want %+v", got, want)
	}
}

func TestLoadNoCalendarSchedule(t *testing.T) {
	c, err := Load(write(t, good), "")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Frames["den"].Slots(); len(got) != 0 {
		t.Errorf("Slots = %+v, want none", got)
	}
}

func TestLoadCalendarURLs(t *testing.T) {
	cases := []struct {
		name, url, wantInErr string // wantInErr empty: Load succeeds
	}{
		{"google secret ical", "https://calendar.google.com/calendar/ical/x%40group.calendar.google.com/private-replace-me/basic.ics", ""},
		{"google public ical", "https://calendar.google.com/calendar/ical/x%40group.calendar.google.com/public/basic.ics", ""},
		{"other host", "https://p01-caldav.icloud.com/published/2/SeKrEt", ""},
		{"webcal", "webcal://p01-caldav.icloud.com/published/2/SeKrEt", "calendars[0]"},
		{"google embed", "https://calendar.google.com/calendar/embed?src=x%40group.calendar.google.com&SeKrEt", "iCal"},
		{"google embed names index", "https://calendar.google.com/calendar/embed?src=SeKrEt", "calendars[0]"},
		{"google html view", "https://calendar.google.com/calendar/u/0/r?cid=SeKrEt", "iCal"},
		{"not a url", "SeKrEt", "calendars[0]"},
		{"no host", "https:///SeKrEt", "calendars[0]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := good + "    calendars:\n      - \"" + c.url + "\"\n"
			_, err := Load(write(t, body), "")
			if c.wantInErr == "" {
				if err != nil {
					t.Fatalf("Load: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("Load ok, want error")
			}
			if !strings.Contains(err.Error(), c.wantInErr) {
				t.Errorf("error %q does not mention %q", err, c.wantInErr)
			}
			if strings.Contains(err.Error(), "SeKrEt") {
				t.Errorf("error leaks the calendar URL: %q", err)
			}
		})
	}
}

func TestCycleAdvancesByType(t *testing.T) {
	c, err := Load(write(t, good), "")
	if err != nil {
		t.Fatal(err)
	}
	// esp32-photoframe has one button, so pressing through the cycle skips.
	if !c.Frames["den"].CycleAdvances() {
		t.Error("esp32-photoframe: CycleAdvances = false, want true")
	}
}
