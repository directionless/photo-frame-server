// Package places turns a GPS position into the name of a nearby town, using
// compact GeoNames data embedded in the binary (see internal/gen for the
// format). The data is GeoNames (https://www.geonames.org), CC BY 4.0.
package places

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
)

//go:embed data/cities.tsv.gz data/regions.tsv.gz data/countries.tsv.gz data/zones.tsv.gz
var dataFS embed.FS

// dataFiles lists the embedded files in the fixed order Version hashes them.
var dataFiles = []string{
	"data/cities.tsv.gz",
	"data/regions.tsv.gz",
	"data/countries.tsv.gz",
	"data/zones.tsv.gz",
}

// Kind says how close a position is to a known town.
type Kind int

const (
	// None means no town is within range and the position is not in Antarctica.
	None Kind = iota
	// City means a town is within 50 km.
	City
	// Area means the nearest town is 50 to 200 km away; City is empty.
	Area
	// Antarctica means no town is within 200 km and the latitude is south of -60.
	Antarctica
)

const (
	earthRadiusKm = 6371.0
	cityRangeKm   = 50.0
	areaRangeKm   = 200.0
	antarcticLat  = -60.0

	// Within cityRangeKm the town is chosen by weighted distance
	// (distance_km + weightOffsetKm) / population^weightExponent, so a big
	// city beats a nearer small one. See "Place" in
	// docs/superpowers/specs/2026-11-30-chyron-design.md.
	weightOffsetKm = 0.05
	weightExponent = 0.3
	minPopulation  = 1000
)

// Match is the result of a Lookup.
type Match struct {
	Kind        Kind
	City        string
	Region      string // may be empty
	RegionCode  string // admin1 code, e.g. "MA"; may be numeric
	Country     string // e.g. "Portugal"
	CountryCode string // ISO, e.g. "PT"
}

type region struct{ country, code, name string }

type country struct{ code, name string }

type city struct {
	name            string
	region, country int // indexes, or -1
	latRad, lonRad  float64
	cosLat          float64
	popWeight       float64 // population^weightExponent
}

type db struct {
	cities    []city
	regions   []region
	countries []country
}

var load = sync.OnceValue(func() *db {
	d, err := decode()
	if err != nil {
		// The data is embedded and checked by the tests; a failure here is a
		// build defect, not a runtime condition.
		panic(fmt.Sprintf("places: bad embedded data: %v", err))
	}
	return d
})

// loadZones decodes only the small zone table, so CountryForZone never pays
// for the city table.
var loadZones = sync.OnceValue(func() map[string]string {
	zones := map[string]string{}
	if err := rows("data/zones.tsv.gz", 2, func(f []string) error {
		zones[f[0]] = f[1]
		return nil
	}); err != nil {
		panic(fmt.Sprintf("places: bad embedded data: %v", err))
	}
	return zones
})

func rows(name string, fields int, fn func(f []string) error) error {
	raw, err := dataFS.ReadFile(name)
	if err != nil {
		return err
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	defer zr.Close()
	sc := bufio.NewScanner(zr)
	for n := 1; sc.Scan(); n++ {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != fields {
			return fmt.Errorf("%s:%d: got %d fields, want %d", name, n, len(f), fields)
		}
		if err := fn(f); err != nil {
			return fmt.Errorf("%s:%d: %w", name, n, err)
		}
	}
	return sc.Err()
}

// index parses an optional row index; empty means none (-1).
func index(s string, n int) (int, error) {
	if s == "" {
		return -1, nil
	}
	i, err := strconv.Atoi(s)
	if err != nil || i < 0 || i >= n {
		return 0, fmt.Errorf("bad index %q", s)
	}
	return i, nil
}

func decode() (*db, error) {
	d := &db{}
	if err := rows("data/countries.tsv.gz", 2, func(f []string) error {
		d.countries = append(d.countries, country{code: f[0], name: f[1]})
		return nil
	}); err != nil {
		return nil, err
	}
	if err := rows("data/regions.tsv.gz", 3, func(f []string) error {
		d.regions = append(d.regions, region{country: f[0], code: f[1], name: f[2]})
		return nil
	}); err != nil {
		return nil, err
	}
	if err := rows("data/cities.tsv.gz", 6, func(f []string) error {
		r, err := index(f[1], len(d.regions))
		if err != nil {
			return err
		}
		c, err := index(f[2], len(d.countries))
		if err != nil {
			return err
		}
		lat, err := strconv.Atoi(f[3])
		if err != nil {
			return err
		}
		lon, err := strconv.Atoi(f[4])
		if err != nil {
			return err
		}
		thousands, err := strconv.Atoi(f[5])
		if err != nil {
			return err
		}
		pop := math.Max(float64(thousands)*1000, minPopulation)
		latRad := float64(lat) / 100 * math.Pi / 180
		d.cities = append(d.cities, city{
			name: f[0], region: r, country: c,
			latRad: latRad, lonRad: float64(lon) / 100 * math.Pi / 180,
			cosLat: math.Cos(latRad), popWeight: math.Pow(pop, weightExponent),
		})
		return nil
	}); err != nil {
		return nil, err
	}
	return d, nil
}

// Lookup finds the town nearest to (lat, lon), in degrees.
func Lookup(lat, lon float64) Match {
	d := load()
	latRad := lat * math.Pi / 180
	lonRad := lon * math.Pi / 180
	cosLat := math.Cos(latRad)
	// Cities outside this latitude band are farther than the search range.
	band := areaRangeKm / earthRadiusKm

	best, bestDist := -1, math.Inf(1)  // nearest town
	pick, pickScore := -1, math.Inf(1) // best weighted town within cityRangeKm
	for i := range d.cities {
		c := &d.cities[i]
		if math.Abs(c.latRad-latRad) > band {
			continue
		}
		dl := math.Mod(c.lonRad-lonRad, 2*math.Pi)
		if dl > math.Pi {
			dl -= 2 * math.Pi
		} else if dl < -math.Pi {
			dl += 2 * math.Pi
		}
		// Haversine: sin²(Δφ/2) + cosφ1·cosφ2·sin²(Δλ/2).
		sdl := math.Sin(dl / 2)
		sdp := math.Sin((c.latRad - latRad) / 2)
		h := sdp*sdp + cosLat*c.cosLat*sdl*sdl
		dist := 2 * earthRadiusKm * math.Asin(math.Min(1, math.Sqrt(h)))
		if dist < bestDist {
			best, bestDist = i, dist
		}
		if dist <= cityRangeKm {
			if score := (dist + weightOffsetKm) / c.popWeight; score < pickScore {
				pick, pickScore = i, score
			}
		}
	}

	if best < 0 || bestDist > areaRangeKm {
		if lat < antarcticLat {
			return Match{Kind: Antarctica}
		}
		return Match{}
	}
	if pick >= 0 {
		best = pick
	}
	c := d.cities[best]
	m := Match{Kind: Area}
	if bestDist <= cityRangeKm {
		m.Kind = City
		m.City = c.name
	}
	if c.region >= 0 {
		m.Region, m.RegionCode = d.regions[c.region].name, d.regions[c.region].code
	}
	if c.country >= 0 {
		m.Country, m.CountryCode = d.countries[c.country].name, d.countries[c.country].code
	}
	return m
}

// CountryForZone returns the ISO code of the one country an IANA time zone is
// listed under, or "" if the zone is unknown or belongs to several countries.
func CountryForZone(zone string) string {
	return loadZones()[zone]
}

// Version is a hex SHA-256 of the embedded data, so callers can tell when
// cached results came from different data.
func Version() string { return version() }

var version = sync.OnceValue(func() string {
	h := sha256.New()
	for _, name := range dataFiles {
		b, err := dataFS.ReadFile(name)
		if err != nil {
			panic(err) // embedded by go:embed; cannot be missing
		}
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
})
