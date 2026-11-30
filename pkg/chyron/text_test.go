package chyron

import (
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/image/font"

	"github.com/directionless/photo-frame-server/pkg/chyron/places"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/render"
)

var (
	cambridge = &photos.GPS{Lat: 42.3736, Lon: -71.1097}
	lisbon    = &photos.GPS{Lat: 38.7130, Lon: -9.1337}
	vancouver = &photos.GPS{Lat: 49.3164, Lon: -123.1400}
	iceland   = &photos.GPS{Lat: 64.75, Lon: -18.5}
	antarctic = &photos.GPS{Lat: -75.0, Lon: 0.0}
	dec2025   = time.Date(2025, 12, 5, 12, 0, 0, 0, time.UTC)
)

func TestNewLabel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		taken time.Time
		gps   *photos.GPS
		home  string
		date  string
		first string // first (longest) place form, "" for none
	}{
		{"both at home", dec2025, cambridge, "US", "December 2025", "Cambridge, Massachusetts"},
		{"abroad", dec2025, lisbon, "US", "December 2025", "Baixa, Portugal"},
		{"no home means abroad", dec2025, cambridge, "", "December 2025", "Cambridge, United States"},
		{"date only", dec2025, nil, "US", "December 2025", ""},
		{"place only", time.Time{}, cambridge, "US", "", "Cambridge, Massachusetts"},
		{"Area at home", dec2025, iceland, "IS", "December 2025", "Northeast"},
		{"Area abroad", dec2025, iceland, "US", "December 2025", "Iceland"},
		{"Antarctica", dec2025, antarctic, "US", "December 2025", "Antarctica"},
		{"wall clock month", time.Date(2026, 1, 1, 0, 30, 0, 0, time.FixedZone("x", 14*3600)), nil, "", "January 2026", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := NewLabel(tt.taken, tt.gps, tt.home)
			if l.Date != tt.date {
				t.Errorf("Date = %q, want %q", l.Date, tt.date)
			}
			got := ""
			if len(l.Places) > 0 {
				got = l.Places[0]
			}
			if got != tt.first {
				t.Errorf("Places[0] = %q, want %q (all %q)", got, tt.first, l.Places)
			}
		})
	}
}

func TestNewLabelBritishColumbiaCodeIsNumeric(t *testing.T) {
	t.Parallel()
	l := NewLabel(dec2025, vancouver, "CA")
	// The data's region code for BC is numeric, so there is no abbreviation.
	want := []string{"West Vancouver, British Columbia", "British Columbia"}
	if !slices.Equal(l.Places, want) {
		t.Errorf("Places = %q, want %q", l.Places, want)
	}
}

func TestEmpty(t *testing.T) {
	t.Parallel()
	l := NewLabel(time.Time{}, nil, "US")
	if !l.Empty() {
		t.Error("Empty() = false, want true")
	}
	if got := l.Fit(render.Faces(18, true), 800); got != "" {
		t.Errorf("Fit = %q, want empty", got)
	}
	if NewLabel(dec2025, nil, "US").Empty() {
		t.Error("date-only label is Empty")
	}
	if NewLabel(time.Time{}, &photos.GPS{Lat: 30, Lon: -40}, "US").Empty() == false {
		t.Error("open ocean, no date should be Empty")
	}
}

func TestPlaceForms(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		m    places.Match
		home string
		want []string
	}{
		{"none", places.Match{}, "US", nil},
		{"city at home", places.Match{Kind: places.City, City: "Cambridge", Region: "Massachusetts", RegionCode: "MA", Country: "United States", CountryCode: "US"}, "US",
			[]string{"Cambridge, Massachusetts", "Cambridge, MA", "Massachusetts"}},
		{"city at home numeric code", places.Match{Kind: places.City, City: "Cork", Region: "Munster", RegionCode: "04", Country: "Ireland", CountryCode: "IE"}, "IE",
			[]string{"Cork, Munster", "Munster"}},
		{"city abroad", places.Match{Kind: places.City, City: "Baixa", Region: "Lisbon", RegionCode: "14", Country: "Portugal", CountryCode: "PT"}, "US",
			[]string{"Baixa, Portugal", "Baixa, PT", "Portugal"}},
		{"region equals city", places.Match{Kind: places.City, City: "Luxembourg", Region: "Luxembourg", Country: "Luxembourg", CountryCode: "LU"}, "LU",
			[]string{"Luxembourg"}},
		{"city-state", places.Match{Kind: places.City, City: "Singapore", Country: "Singapore", CountryCode: "SG"}, "US",
			[]string{"Singapore"}},
		{"city-state at home, case-insensitive", places.Match{Kind: places.City, City: "MONACO", Country: "Monaco", CountryCode: "MC"}, "MC",
			[]string{"MONACO"}},
		{"region missing at home", places.Match{Kind: places.City, City: "Baixa", Country: "Portugal", CountryCode: "PT"}, "PT",
			[]string{"Baixa, Portugal", "Baixa, PT", "Portugal"}},
		{"area at home", places.Match{Kind: places.Area, Region: "Alaska", RegionCode: "AK", Country: "United States", CountryCode: "US"}, "US",
			[]string{"Alaska", "AK"}},
		{"area at home numeric", places.Match{Kind: places.Area, Region: "Northeast", RegionCode: "40", Country: "Iceland", CountryCode: "IS"}, "IS",
			[]string{"Northeast"}},
		{"area abroad", places.Match{Kind: places.Area, Region: "Alaska", RegionCode: "AK", Country: "United States", CountryCode: "US"}, "CA",
			[]string{"United States", "US"}},
		{"area no region", places.Match{Kind: places.Area, Country: "Tuvalu", CountryCode: "TV"}, "TV",
			[]string{"Tuvalu", "TV"}},
		{"antarctica", places.Match{Kind: places.Antarctica}, "US", []string{"Antarctica"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := placeForms(tt.m, tt.home); !slices.Equal(got, tt.want) {
				t.Errorf("placeForms = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFitSteps(t *testing.T) {
	t.Parallel()
	face := render.Faces(18, true)
	l := Label{Date: "December 2025", Places: []string{"Cambridge, Massachusetts", "Cambridge, MA", "Massachusetts"}}
	w := func(s string) int { return font.MeasureString(face, s).Ceil() }

	steps := []struct {
		maxW int
		want string
	}{
		{w("December 2025 · Cambridge, Massachusetts"), "December 2025 · Cambridge, Massachusetts"},
		{w("December 2025 · Cambridge, Massachusetts") - 1, "December 2025 · Cambridge, MA"},
		{w("December 2025 · Cambridge, MA") - 1, "December 2025 · Massachusetts"},
	}
	for _, s := range steps {
		if got := l.Fit(face, s.maxW); got != s.want {
			t.Errorf("Fit(%d) = %q, want %q", s.maxW, got, s.want)
		}
	}

	// Nothing fits: the last form is ellipsized and the whole thing fits.
	maxW := w("December 2025 · Massachusetts") - 1
	got := l.Fit(face, maxW)
	if !strings.HasPrefix(got, "December 2025 · ") || !strings.HasSuffix(got, "…") || w(got) > maxW {
		t.Errorf("Fit(%d) = %q (width %d)", maxW, got, w(got))
	}
	// Date is never cut, even if no room for any place.
	if got := l.Fit(face, 10); got != "December 2025" {
		t.Errorf("Fit(10) = %q, want date alone", got)
	}
	// Date only.
	if got := (Label{Date: "May 2024"}).Fit(face, 800); got != "May 2024" {
		t.Errorf("date only = %q", got)
	}
	// Place only, no separator, ellipsized when needed.
	p := Label{Places: []string{"Cambridge, Massachusetts", "Massachusetts"}}
	if got := p.Fit(face, 800); got != "Cambridge, Massachusetts" {
		t.Errorf("place only = %q", got)
	}
	if got := p.Fit(face, w("Massachusetts")-1); !strings.HasSuffix(got, "…") || w(got) > w("Massachusetts")-1 {
		t.Errorf("place only narrow = %q", got)
	}
}

func TestFitNonASCII(t *testing.T) {
	t.Parallel()
	face := render.Faces(18, true)
	w := func(s string) int { return font.MeasureString(face, s).Ceil() }
	for _, place := range []string{"São Paulo, Brazil", "Kraków, Poland"} {
		l := Label{Date: "May 2024", Places: []string{place}}
		full := "May 2024 · " + place
		if got := l.Fit(face, w(full)); got != full {
			t.Errorf("Fit full = %q, want %q", got, full)
		}
		// The accented rune counts as one rune but is wider than a plain
		// ASCII byte count suggests; cut at every width and check validity.
		for maxW := w(full) - 1; maxW >= w("May 2024 · …"); maxW-- {
			got := l.Fit(face, maxW)
			if got == "May 2024" {
				continue // a lone ellipsis isn't worth showing
			}
			if !utf8.ValidString(got) || w(got) > maxW || !strings.HasPrefix(got, "May 2024 · ") {
				t.Fatalf("Fit(%d) = %q (width %d)", maxW, got, w(got))
			}
		}
		if got := l.Fit(face, w("May 2024 · São")); strings.Contains(place, "São") && !strings.Contains(got, "…") {
			t.Errorf("Fit = %q, want ellipsis", got)
		}
	}
}
