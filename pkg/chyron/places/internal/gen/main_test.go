package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cityRow(name, lat, lon, cc, admin1, feature, pop string) string {
	f := make([]string, 19)
	f[0], f[1], f[4], f[5], f[7], f[8], f[10], f[14] = "1", name, lat, lon, feature, cc, admin1, pop
	return strings.Join(f, "\t") + "\n"
}

func testInputs(t *testing.T) inputs {
	t.Helper()
	cities := cityRow("Zurich", "47.36667", "8.55", "CH", "ZH", "PPLA", "12765") +
		cityRow("Bern", "46.94809", "7.44744", "CH", "BE", "PPLC", "400") +
		cityRow("Lonely", "-12.345", "-0.006", "CH", "XX", "PPL", "") +
		cityRow("Albany", "42.65258", "-73.75623", "US", "NY", "PPLA2", "97856") +
		cityRow("Hood", "47.1", "8.1", "CH", "ZH", "PPLX", "9000")
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	w, err := zw.Create("cities5000.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(cities)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return inputs{
		citiesZip: zb.Bytes(),
		admin1: "US.NY\tNew York\tNew York\t5128638\n" +
			"CH.ZH\tZürich\tZurich\t2657895\n" +
			"CH.BE\tBern\tBern\t2661552\n",
		countries: "# ISO\tISO3\n#more\nUS\tUSA\t840\tUS\tUnited States\n" +
			"CH\tCHE\t756\tSZ\tSwitzerland\n",
		zones: "CountryCode\tTimeZoneId\tGMT\n" +
			"US\tAmerica/New_York\t-5\n" +
			"CH\tEurope/Zurich\t1\n" +
			"US\tAmerica/Chicago\t-6\n" +
			"CH\tEurope/Busingen\t1\n" +
			"DE\tEurope/Busingen\t1\n",
	}
}

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestBuildSortedAndRegionless(t *testing.T) {
	files, err := build(testInputs(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := gunzip(t, files["countries.tsv.gz"]), "CH\tSwitzerland\nUS\tUnited States\n"; got != want {
		t.Errorf("countries = %q, want %q", got, want)
	}
	if got, want := gunzip(t, files["regions.tsv.gz"]), "CH\tBE\tBern\nCH\tZH\tZürich\nUS\tNY\tNew York\n"; got != want {
		t.Errorf("regions = %q, want %q", got, want)
	}
	if got, want := gunzip(t, files["zones.tsv.gz"]), "America/Chicago\tUS\nAmerica/New_York\tUS\nEurope/Zurich\tCH\n"; got != want {
		t.Errorf("zones = %q, want %q", got, want)
	}
	// Sorted by country, region, name; the PPLX "Hood" is dropped. "Lonely" has an unknown admin1 code,
	// so its region is empty (and it sorts first within CH).
	want := "Lonely\t\t0\t-1235\t-1\t1\n" +
		"Bern\t0\t0\t4695\t745\t1\n" +
		"Zurich\t1\t0\t4737\t855\t13\n" +
		"Albany\t2\t1\t4265\t-7376\t98\n"
	if got := gunzip(t, files["cities.tsv.gz"]); got != want {
		t.Errorf("cities = %q, want %q", got, want)
	}
}

func TestParseZonesDropsAmbiguous(t *testing.T) {
	got := parseZones("CountryCode\tTimeZoneId\n" +
		"CH\tEurope/Busingen\n" +
		"DE\tEurope/Busingen\n" +
		"CH\tEurope/Zurich\n" +
		"CH\tEurope/Zurich\n")
	want := [][2]string{{"Europe/Zurich", "CH"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Errorf("zones = %v, want %v", got, want)
	}
}

func TestPopulationThousands(t *testing.T) {
	for in, want := range map[string]int{"12765": 13, "400": 1, "": 1, "0": 1, "1500": 2, "1499": 1} {
		if got := thousands(in); got != want {
			t.Errorf("thousands(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestBuildDeterministic(t *testing.T) {
	a, err := build(testInputs(t))
	if err != nil {
		t.Fatal(err)
	}
	b, err := build(testInputs(t))
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range a {
		if !bytes.Equal(data, b[name]) {
			t.Errorf("%s differs between runs", name)
		}
	}
}

func TestWriteFilesLimit(t *testing.T) {
	files := map[string][]byte{"a.gz": bytes.Repeat([]byte("x"), 11)}
	if err := writeFiles(t.TempDir(), files, 10); err == nil {
		t.Fatal("expected an error for a file over the limit")
	}
	dir := t.TempDir()
	if err := writeFiles(dir, files, 11); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "a.gz")); err != nil || len(b) != 11 {
		t.Errorf("read back: %d bytes, %v", len(b), err)
	}
}
