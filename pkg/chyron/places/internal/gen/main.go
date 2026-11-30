// Command gen downloads the GeoNames dumps and writes the compact city data
// that package places embeds. `make generate-placesdb` runs it.
//
// The data is GeoNames (https://www.geonames.org), licensed CC BY 4.0.
//
// # Output format
//
// Four files are written to the -out directory. Each is a gzip stream (no
// file name or timestamp in the header) of UTF-8 text: one record per line,
// each line ending in "\n", fields separated by a single tab. Fields never
// contain tabs or newlines (the generator turns them into spaces). There is
// no header line and no quoting. The files contain no dates, so the output
// is the same for the same GeoNames input.
//
// Indexes are 0-based: the index of a row is its position among the lines
// of its file, counting from 0. Rows are sorted as below, so an index is
// only stable within one set of files; always read them together.
//
//	countries.tsv.gz  one row per country, sorted by ISO code:
//	                    ISO code (2 letters, e.g. "CH")
//	                    country name (e.g. "Switzerland")
//
//	regions.tsv.gz    one row per first-level division (GeoNames "admin1"),
//	                  sorted by country code, then region code:
//	                    country code (e.g. "US")
//	                    region code (GeoNames admin1 code, e.g. "NY")
//	                    region name (e.g. "New York")
//
//	cities.tsv.gz     one row per GeoNames city with 5000+ people, sorted by
//	                  country index, then region index (cities without a
//	                  region first), then name, then latitude, then longitude:
//	                    name
//	                    region index into regions.tsv.gz, or empty when the
//	                      city's admin1 code has no region row
//	                    country index into countries.tsv.gz, or empty when
//	                      the country code has no country row
//	                    latitude, in hundredths of a degree (decimal
//	                      integer, rounded to nearest, negative for south:
//	                      47.36667 is 4737)
//	                    longitude, same scale (negative for west)
//	                    population in thousands (decimal integer, the
//	                      GeoNames population rounded to the nearest
//	                      thousand, halves up, and at least 1: 12765 is 13,
//	                      400 and unknown are 1)
//	                  Rows whose GeoNames feature code is PPLX (section of a
//	                  populated place), PPLH, PPLQ, PPLW or PPLCH are
//	                  left out: they are neighbourhoods and historical
//	                  places, not towns.
//
//	zones.tsv.gz      one row per IANA time zone GeoNames lists, sorted by
//	                  zone ID:
//	                    zone ID (e.g. "Europe/Zurich")
//	                    country code the zone is listed under
//	                  A zone that GeoNames lists under more than one country
//	                  is ambiguous and has no row at all, so looking it up
//	                  finds nothing, the same as an unknown zone.
//
// Every output file must be under 900 KB: the repo's guard rejects files
// over 1 MB.
package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	baseURL   = "https://download.geonames.org/export/dump/"
	userAgent = "photo-frame-server-placesdb-generator"
	// maxFileSize is the most any output file may be.
	maxFileSize = 900 * 1024
)

// inputs is the content of the four GeoNames downloads.
type inputs struct {
	citiesZip []byte // cities5000.zip
	admin1    string // admin1CodesASCII.txt
	countries string // countryInfo.txt
	zones     string // timeZones.txt
}

type city struct {
	name, country, admin1 string
	lat, lon              int
	pop                   int // thousands, at least 1
}

type region struct{ country, code, name string }

func main() {
	out := flag.String("out", "pkg/chyron/places/data", "directory to write the data files to")
	flag.Parse()
	if err := run(*out); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(out string) error {
	in, err := download()
	if err != nil {
		return err
	}
	files, err := build(in)
	if err != nil {
		return err
	}
	return writeFiles(out, files, maxFileSize)
}

func download() (inputs, error) {
	client := &http.Client{Timeout: 2 * time.Minute}
	get := func(name string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+name, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: %s", name, resp.Status)
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return b, nil
	}
	var in inputs
	var err error
	if in.citiesZip, err = get("cities5000.zip"); err != nil {
		return in, err
	}
	for name, dst := range map[string]*string{
		"admin1CodesASCII.txt": &in.admin1,
		"countryInfo.txt":      &in.countries,
		"timeZones.txt":        &in.zones,
	} {
		b, err := get(name)
		if err != nil {
			return in, err
		}
		*dst = string(b)
	}
	return in, nil
}

// build parses the inputs and returns the gzipped content of each output
// file, by file name.
func build(in inputs) (map[string][]byte, error) {
	cities, err := parseCities(in.citiesZip)
	if err != nil {
		return nil, err
	}
	regions := parseRegions(in.admin1)
	countries := parseCountries(in.countries)
	zones := parseZones(in.zones)

	countryIdx := map[string]int{}
	var countryText strings.Builder
	for i, c := range countries {
		countryIdx[c[0]] = i
		countryText.WriteString(c[0] + "\t" + c[1] + "\n")
	}
	regionIdx := map[string]int{}
	var regionText strings.Builder
	for i, r := range regions {
		regionIdx[r.country+"."+r.code] = i
		regionText.WriteString(r.country + "\t" + r.code + "\t" + r.name + "\n")
	}
	var zoneText strings.Builder
	for _, z := range zones {
		zoneText.WriteString(z[0] + "\t" + z[1] + "\n")
	}

	type row struct {
		name     string
		region   int // -1 when unknown
		country  int // -1 when unknown
		lat, lon int
		pop      int
	}
	rows := make([]row, len(cities))
	for i, c := range cities {
		r := row{name: c.name, region: -1, country: -1, lat: c.lat, lon: c.lon, pop: c.pop}
		if v, ok := regionIdx[c.country+"."+c.admin1]; ok {
			r.region = v
		}
		if v, ok := countryIdx[c.country]; ok {
			r.country = v
		}
		rows[i] = r
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		switch {
		case a.country != b.country:
			return a.country < b.country
		case a.region != b.region:
			return a.region < b.region
		case a.name != b.name:
			return a.name < b.name
		case a.lat != b.lat:
			return a.lat < b.lat
		}
		return a.lon < b.lon
	})
	var cityText strings.Builder
	idx := func(i int) string {
		if i < 0 {
			return ""
		}
		return strconv.Itoa(i)
	}
	for _, r := range rows {
		fmt.Fprintf(&cityText, "%s\t%s\t%s\t%d\t%d\t%d\n", r.name, idx(r.region), idx(r.country), r.lat, r.lon, r.pop)
	}

	files := map[string][]byte{}
	for name, text := range map[string]string{
		"cities.tsv.gz":    cityText.String(),
		"regions.tsv.gz":   regionText.String(),
		"countries.tsv.gz": countryText.String(),
		"zones.tsv.gz":     zoneText.String(),
	} {
		b, err := gz(text)
		if err != nil {
			return nil, err
		}
		files[name] = b
	}
	return files, nil
}

// gz compresses text with an empty header, so the output depends only on text.
func gz(text string) ([]byte, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, text); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// clean keeps a field from breaking the tab and line format.
func clean(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s))
}

// splitRows splits tab-separated text into fields, skipping blank lines and,
// if comments is true, "#" lines.
func splitRows(text string, comments bool) [][]string {
	var out [][]string
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" || (comments && strings.HasPrefix(line, "#")) {
			continue
		}
		out = append(out, strings.Split(line, "\t"))
	}
	return out
}

// skipFeature is the GeoNames feature codes left out: neighbourhoods and
// historical places.
var skipFeature = map[string]bool{"PPLX": true, "PPLH": true, "PPLQ": true, "PPLW": true, "PPLCH": true}

// thousands rounds a GeoNames population to the nearest thousand, at least 1.
// An empty or bad value is 1.
func thousands(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 1
	}
	return max(1, (n+500)/1000)
}

func parseCities(zipData []byte) ([]city, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, fmt.Errorf("cities5000.zip: %w", err)
	}
	var text []byte
	for _, f := range zr.File {
		if f.Name != "cities5000.txt" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		text, err = io.ReadAll(io.LimitReader(rc, 100<<20))
		rc.Close()
		if err != nil {
			return nil, err
		}
	}
	if text == nil {
		return nil, errors.New("cities5000.zip has no cities5000.txt")
	}
	var out []city
	for n, f := range splitRows(string(text), false) {
		if len(f) < 15 {
			return nil, fmt.Errorf("cities5000.txt row %d: %d columns, want at least 15", n+1, len(f))
		}
		if skipFeature[f[7]] {
			continue
		}
		lat, err1 := strconv.ParseFloat(f[4], 64)
		lon, err2 := strconv.ParseFloat(f[5], 64)
		if err := errors.Join(err1, err2); err != nil {
			return nil, fmt.Errorf("cities5000.txt row %d: %w", n+1, err)
		}
		out = append(out, city{
			name:    clean(f[1]),
			country: clean(f[8]),
			admin1:  clean(f[10]),
			lat:     int(math.Round(lat * 100)),
			lon:     int(math.Round(lon * 100)),
			pop:     thousands(f[14]),
		})
	}
	return out, nil
}

// parseRegions returns the admin1 rows sorted by country, then code.
func parseRegions(text string) []region {
	var out []region
	for _, f := range splitRows(text, true) {
		if len(f) < 2 {
			continue
		}
		cc, code, ok := strings.Cut(f[0], ".")
		if !ok {
			continue
		}
		out = append(out, region{clean(cc), clean(code), clean(f[1])})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].country != out[j].country {
			return out[i].country < out[j].country
		}
		return out[i].code < out[j].code
	})
	return out
}

// parseCountries returns {ISO code, name} rows sorted by code.
func parseCountries(text string) [][2]string {
	var out [][2]string
	for _, f := range splitRows(text, true) {
		if len(f) < 5 || f[0] == "" {
			continue
		}
		out = append(out, [2]string{clean(f[0]), clean(f[4])})
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// parseZones returns {zone ID, country code} rows sorted by zone, skipping
// the header line. A zone listed under more than one country is ambiguous and
// is dropped.
func parseZones(text string) [][2]string {
	var out [][2]string
	r := splitRows(text, true)
	if len(r) > 0 {
		r = r[1:] // header
	}
	for _, f := range r {
		if len(f) < 2 || f[0] == "" || f[1] == "" {
			continue
		}
		out = append(out, [2]string{clean(f[1]), clean(f[0])})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i][0] != out[j][0] {
			return out[i][0] < out[j][0]
		}
		return out[i][1] < out[j][1]
	})
	var keep [][2]string
	for i, z := range out {
		same := func(o [2]string) bool { return o[0] == z[0] }
		if (i > 0 && same(out[i-1]) && out[i-1][1] != z[1]) ||
			(i+1 < len(out) && same(out[i+1]) && out[i+1][1] != z[1]) {
			continue // another country lists this zone too
		}
		if len(keep) > 0 && keep[len(keep)-1] == z {
			continue // listed twice under the same country
		}
		keep = append(keep, z)
	}
	return keep
}

// writeFiles writes each file into dir, failing before writing anything if
// one is larger than limit bytes.
func writeFiles(dir string, files map[string][]byte, limit int) error {
	names := make([]string, 0, len(files))
	for name, b := range files {
		if len(b) > limit {
			return fmt.Errorf("%s is %d bytes, over the %d byte limit", name, len(b), limit)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), files[name], 0o600); err != nil {
			return err
		}
		fmt.Fprintf(os.Stdout, "%s: %d bytes\n", name, len(files[name]))
	}
	return nil
}
