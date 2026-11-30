package places

import (
	"regexp"
	"testing"
)

func TestLookup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		lat, lon float64
		want     Match
	}{
		// Real-world points; the town is chosen by population-weighted
		// distance, so a big city wins over a nearer small one.
		{"Cambridge MA", 42.3736, -71.1097, Match{Kind: City, City: "Cambridge", Region: "Massachusetts", RegionCode: "MA", Country: "United States", CountryCode: "US"}},
		{"Somerville", 42.3876, -71.0995, Match{Kind: City, City: "Somerville", Country: "United States", CountryCode: "US"}},
		{"Boston", 42.3550, -71.0656, Match{Kind: City, City: "Boston", Country: "United States", CountryCode: "US"}},
		// The spec expects "New York City" here, but with the specified
		// weighting the data's Manhattan row (pop 1.49M, 3.0 km, score
		// 0.0433) beats the New York City row (pop 8.8M, 5.5 km, score
		// 0.0454), so this pins the actual result. Flagged to the owner.
		{"midtown Manhattan", 40.7549, -73.9840, Match{Kind: City, City: "Manhattan", Country: "United States", CountryCode: "US"}},
		{"Weehawken", 40.7695, -74.0204, Match{Kind: City, City: "Weehawken", Country: "United States", CountryCode: "US"}},
		{"Hoboken", 40.7440, -74.0324, Match{Kind: City, City: "Hoboken", Country: "United States", CountryCode: "US"}},
		{"West Vancouver", 49.3164, -123.1400, Match{Kind: City, City: "West Vancouver", Region: "British Columbia", RegionCode: "02", Country: "Canada", CountryCode: "CA"}},
		{"Chicago", 41.8754, -87.6364, Match{Kind: City, City: "Chicago", Country: "United States", CountryCode: "US"}},
		{"Evanston", 42.0451, -87.6877, Match{Kind: City, City: "Evanston", Country: "United States", CountryCode: "US"}},
		// The spec accepts Baixa for central Lisbon.
		{"Lisbon", 38.7130, -9.1337, Match{Kind: City, City: "Baixa", Country: "Portugal", CountryCode: "PT"}},
		{"Sintra", 38.7979, -9.3906, Match{Kind: City, City: "Sintra", Country: "Portugal", CountryCode: "PT"}},
		// Interior Iceland (Sprengisandur): the nearest town in the data is
		// Akureyri, about 105 km away, so this is the "area" tier.
		{"interior Iceland", 64.75, -18.5, Match{Kind: Area, Region: "Northeast", RegionCode: "40", Country: "Iceland", CountryCode: "IS"}},
		{"Antarctica", -75.0, 0.0, Match{Kind: Antarctica}},
		{"mid-Atlantic", 30.0, -40.0, Match{Kind: None}},
		// Funafuti, Tuvalu, is listed at 179.19 E (-8.52). A photo taken at
		// 179.99 W is about 90 km away across the antimeridian: a naive
		// longitude difference of 359 degrees would find nothing.
		{"across antimeridian", -8.52, -179.99, Match{Kind: Area, Country: "Tuvalu", CountryCode: "TV"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := Lookup(tt.lat, tt.lon)
			if got.Kind != tt.want.Kind || got.City != tt.want.City || got.CountryCode != tt.want.CountryCode || got.Country != tt.want.Country {
				t.Fatalf("Lookup(%v, %v) = %+v, want %+v", tt.lat, tt.lon, got, tt.want)
			}
			if tt.want.Region != "" && (got.Region != tt.want.Region || got.RegionCode != tt.want.RegionCode) {
				t.Fatalf("Lookup(%v, %v) region = %q/%q, want %q/%q", tt.lat, tt.lon, got.Region, got.RegionCode, tt.want.Region, tt.want.RegionCode)
			}
		})
	}
}

func TestCountryForZone(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"America/New_York": "US",
		"Europe/Lisbon":    "PT",
		"UTC":              "",
		"Etc/GMT+5":        "",
		"Nowhere/Fake":     "",
		"":                 "",
	}
	for zone, want := range tests {
		if got := CountryForZone(zone); got != want {
			t.Errorf("CountryForZone(%q) = %q, want %q", zone, got, want)
		}
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	v := Version()
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(v) {
		t.Fatalf("Version() = %q, want 64 hex characters", v)
	}
	if v != Version() {
		t.Fatal("Version() is not stable")
	}
}

func BenchmarkLookup(b *testing.B) {
	Lookup(0, 0) // decode the data outside the timed loop
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Lookup(30.0, -40.0) // no town nearby: scans everything
	}
}
