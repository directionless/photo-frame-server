package photos

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
)

// jpegWithOrientation returns a w×h JPEG carrying an EXIF orientation tag.
// orient 0 means no EXIF segment at all.
func jpegWithOrientation(t *testing.T, w, h, orient int, order binary.ByteOrder) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 6), uint8(y * 6), 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	b := buf.Bytes()
	if orient == 0 {
		return b
	}
	// TIFF: header, IFD0 with one entry (0x0112 SHORT 1 orient), no next IFD.
	tiff := make([]byte, 8+2+12+4)
	if order == binary.LittleEndian {
		copy(tiff, "II")
	} else {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:], 42)
	order.PutUint32(tiff[4:], 8)
	order.PutUint16(tiff[8:], 1)
	order.PutUint16(tiff[10:], 0x0112)
	order.PutUint16(tiff[12:], 3)
	order.PutUint32(tiff[14:], 1)
	order.PutUint16(tiff[18:], uint16(orient))
	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)
	out := append([]byte{}, b[:2]...) // SOI
	out = append(out, seg...)
	return append(out, b[2:]...)
}

func writeFile(t *testing.T, dir, name string, body []byte) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListSkipsJunk(t *testing.T) {
	dir := t.TempDir()
	j := jpegWithOrientation(t, 4, 4, 0, nil)
	for _, n := range []string{"a.jpg", "B.JPEG", "sub/e.jpg", ".DS_Store", "._a.jpg", "d.heic", ".hidden/f.jpg"} {
		writeFile(t, dir, n, j)
	}
	var pngBuf bytes.Buffer
	png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2)))
	writeFile(t, dir, "c.png", pngBuf.Bytes())
	got, err := NewFolder(dir).List()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"B.JPEG", "a.jpg", "c.png", "sub/e.jpg"}
	if !slices.Equal(got, want) {
		t.Errorf("List = %q, want %q", got, want)
	}
}

func TestListMissingDir(t *testing.T) {
	if _, err := NewFolder(filepath.Join(t.TempDir(), "nope")).List(); err == nil {
		t.Error("missing folder listed without error")
	}
}

func names(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, "p"+strconv.Itoa(i)+".jpg")
	}
	return out
}

func TestPickStable(t *testing.T) {
	files := names(30)
	if Pick(files, 42, 7)[0] != Pick(files, 42, 7)[0] {
		t.Error("same inputs, different picks")
	}
	seen := map[string]bool{}
	var first []string
	for pos := uint32(0); pos < 30; pos++ {
		p := Pick(files, 42, pos)[0]
		first = append(first, p)
		seen[p] = true
	}
	if len(seen) != 30 {
		t.Errorf("positions 0–29 showed %d distinct photos, want 30", len(seen))
	}
	var second []string
	for pos := uint32(30); pos < 60; pos++ {
		second = append(second, Pick(files, 42, pos)[0])
	}
	if slices.Equal(first, second) {
		t.Error("position 30 did not start a new order")
	}
}

func TestPickDiffersBySeed(t *testing.T) {
	files := names(30)
	diff := 0
	for pos := uint32(0); pos < 10; pos++ {
		if Pick(files, 1, pos)[0] != Pick(files, 2, pos)[0] {
			diff++
		}
	}
	if diff < 9 {
		t.Errorf("only %d of 10 positions differ between seeds", diff)
	}
}

func TestPickFallbackOrder(t *testing.T) {
	files := names(12)
	got := Pick(files, 5, 17)
	sorted := slices.Clone(got)
	slices.Sort(sorted)
	want := slices.Clone(files)
	slices.Sort(want)
	if !slices.Equal(sorted, want) {
		t.Errorf("Pick is not a permutation: %q", got)
	}
	if Pick(nil, 5, 0) != nil {
		t.Error("Pick of no files should be nil")
	}
}

func TestListHash(t *testing.T) {
	a := []string{"a.jpg", "b.jpg", "c.jpg"}
	b := []string{"c.jpg", "a.jpg", "b.jpg"}
	if ListHash(a) != ListHash(b) {
		t.Error("order changed the hash")
	}
	if ListHash(a) == ListHash(append(slices.Clone(a), "d.jpg")) {
		t.Error("adding a file did not change the hash")
	}
}

func TestOrientation(t *testing.T) {
	for _, o := range []int{1, 3, 6, 8} {
		for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
			b := jpegWithOrientation(t, 8, 4, o, order)
			if got := Orientation(bytes.NewReader(b)); got != o {
				t.Errorf("orientation %d (%v) read as %d", o, order, got)
			}
		}
	}
	if got := Orientation(bytes.NewReader(jpegWithOrientation(t, 8, 4, 0, nil))); got != 1 {
		t.Errorf("no EXIF: %d", got)
	}
	if got := Orientation(bytes.NewReader([]byte("\x89PNG\r\n\x1a\n"))); got != 1 {
		t.Errorf("PNG: %d", got)
	}
	if got := Orientation(bytes.NewReader([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0xFF})); got != 1 {
		t.Errorf("truncated EXIF: %d", got)
	}
}

func TestLoadRotates(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "r.jpg", jpegWithOrientation(t, 40, 20, 6, binary.LittleEndian))
	img, err := Load(filepath.Join(dir, "r.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 20 || b.Dy() != 40 {
		t.Errorf("loaded as %v, want 20×40", b)
	}
	// Orientation 6 means rotate 90° clockwise to display: the source's
	// top-left (dark) corner ends up top-right.
	r, _, _, _ := img.At(19, 0).RGBA()
	r2, _, _, _ := img.At(0, 0).RGBA()
	if r >= r2 {
		t.Errorf("rotation direction wrong: top-right red %d, top-left red %d", r>>8, r2>>8)
	}
}

func TestFitCovers(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1000, 1000))
	got := Fit(src, image.Pt(800, 480))
	if got.Bounds() != image.Rect(0, 0, 800, 480) {
		t.Errorf("Fit = %v", got.Bounds())
	}
	tall := Fit(image.NewRGBA(image.Rect(0, 0, 300, 900)), image.Pt(480, 800))
	if tall.Bounds() != image.Rect(0, 0, 480, 800) {
		t.Errorf("Fit portrait = %v", tall.Bounds())
	}
}

func TestTruncatedJPEG(t *testing.T) {
	dir := t.TempDir()
	b := jpegWithOrientation(t, 40, 20, 1, binary.BigEndian)
	writeFile(t, dir, "bad.jpg", b[:len(b)/2])
	if _, err := Load(filepath.Join(dir, "bad.jpg")); err == nil {
		t.Error("truncated JPEG loaded without error")
	}
}

func TestEncodeJPEG(t *testing.T) {
	var buf bytes.Buffer
	if err := EncodeJPEG(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(&buf); err != nil {
		t.Errorf("output is not a JPEG: %v", err)
	}
}
