package photos

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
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
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "c.png", pngBuf.Bytes())
	got, err := NewFolder(dir).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"B.JPEG", "a.jpg", "c.png", "sub/e.jpg"}
	if !slices.Equal(photoNames(got), want) {
		t.Errorf("List = %q, want %q", photoNames(got), want)
	}
}

func TestListMissingDir(t *testing.T) {
	if _, err := NewFolder(filepath.Join(t.TempDir(), "nope")).List(context.Background()); err == nil {
		t.Error("missing folder listed without error")
	}
}

// photoNames returns each photo's Name.
func photoNames(ps []Photo) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

func names(n int) []Photo {
	var out []Photo
	for i := 0; i < n; i++ {
		out = append(out, Photo{Name: "p" + strconv.Itoa(i) + ".jpg"})
	}
	return out
}

func TestFolderPhotos(t *testing.T) {
	dir := t.TempDir()
	body := jpegWithOrientation(t, 4, 4, 0, nil)
	writeFile(t, dir, "sub/a.jpg", body)
	f := NewFolder(dir)
	if f.String() != dir {
		t.Errorf("String = %q, want %q", f.String(), dir)
	}
	ctx := context.Background()
	got, err := f.List(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("List = %v, %v", got, err)
	}
	p := got[0]
	if !p.Taken.IsZero() {
		t.Errorf("folder photo Taken = %v, want zero", p.Taken)
	}
	if p.Name != "sub/a.jpg" || p.Source != Source(f) {
		t.Errorf("photo = %+v", p)
	}
	path, err := filepath.Abs(filepath.Join(dir, "sub", "a.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "file:" + path + ":" + strconv.Itoa(len(body)) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	if p.Fingerprint != want {
		t.Errorf("Fingerprint = %q, want %q", p.Fingerprint, want)
	}
	rc, err := f.Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	read, err := io.ReadAll(rc)
	if cerr := rc.Close(); cerr != nil {
		t.Error(cerr)
	}
	if err != nil || !bytes.Equal(read, body) {
		t.Errorf("Open read %d bytes, %v; want the file's %d", len(read), err, len(body))
	}

	if err := os.Chtimes(path, time.Time{}, fi.ModTime().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.listed = time.Time{} // force a re-list
	again, err := f.List(ctx)
	if err != nil || len(again) != 1 {
		t.Fatalf("List = %v, %v", again, err)
	}
	if again[0].Fingerprint == p.Fingerprint {
		t.Error("touching the file did not change its fingerprint")
	}
}

func TestPickStable(t *testing.T) {
	files := names(30)
	a, b := Pick(files, 42, 7), Pick(files, 42, 7)
	if a[0] != b[0] {
		t.Error("same inputs, different picks")
	}
	seen := map[string]bool{}
	var first []string
	for pos := uint32(0); pos < 30; pos++ {
		p := Pick(files, 42, pos)[0].Name
		first = append(first, p)
		seen[p] = true
	}
	if len(seen) != 30 {
		t.Errorf("positions 0–29 showed %d distinct photos, want 30", len(seen))
	}
	var second []string
	for pos := uint32(30); pos < 60; pos++ {
		second = append(second, Pick(files, 42, pos)[0].Name)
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
	sorted := photoNames(got)
	slices.Sort(sorted)
	want := photoNames(files)
	slices.Sort(want)
	if !slices.Equal(sorted, want) {
		t.Errorf("Pick is not a permutation: %q", sorted)
	}
	if Pick(nil, 5, 0) != nil {
		t.Error("Pick of no files should be nil")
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

func TestEncodeJPEG(t *testing.T) {
	var buf bytes.Buffer
	if err := EncodeJPEG(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	if _, err := jpeg.Decode(&buf); err != nil {
		t.Errorf("output is not a JPEG: %v", err)
	}
}

func TestPrepareLargePhotoMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("encodes a 24 MP JPEG")
	}
	img := image.NewYCbCr(image.Rect(0, 0, 6000, 4000), image.YCbCrSubsampleRatio420)
	for i := range img.Y {
		img.Y[i] = uint8(i)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	body := buf.Bytes()
	img, buf = nil, bytes.Buffer{}
	runtime.GC()

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	out, _, err := Prepare(bytes.NewReader(body), image.Pt(800, 480))
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if out.Bounds() != image.Rect(0, 0, 800, 480) {
		t.Errorf("size %v", out.Bounds())
	}
	// Decoding the JPEG itself needs ~36 MB; the old pipeline needed ~270 MB.
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 100<<20 {
		t.Errorf("Prepare allocated %d MB for a 24 MP photo, want under 100 MB", alloc>>20)
	}
}

func TestPrepareRotates(t *testing.T) {
	img, _, err := Prepare(bytes.NewReader(jpegWithOrientation(t, 40, 20, 6, binary.LittleEndian)), image.Pt(480, 800))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 480, 800) {
		t.Fatalf("size %v", img.Bounds())
	}
	// Orientation 6: the source's dark left edge ends up at the top.
	r1, _, _, _ := img.At(240, 5).RGBA()
	r2, _, _, _ := img.At(240, 795).RGBA()
	_, g1, _, _ := img.At(5, 400).RGBA()
	_, g2, _, _ := img.At(475, 400).RGBA()
	if r1 >= r2 {
		t.Errorf("red top %d, bottom %d: want increasing downward", r1>>8, r2>>8)
	}
	if g1 <= g2 {
		t.Errorf("green left %d, right %d: want decreasing to the right", g1>>8, g2>>8)
	}
}

func TestPrepareRejectsHuge(t *testing.T) {
	old := maxPixels
	maxPixels = 100
	defer func() { maxPixels = old }()
	if _, _, err := Prepare(bytes.NewReader(jpegWithOrientation(t, 40, 20, 0, nil)), image.Pt(800, 480)); err == nil {
		t.Error("oversized photo accepted")
	}
}

func TestPrepareThinImage(t *testing.T) {
	img, _, err := Prepare(bytes.NewReader(jpegWithOrientation(t, 3000, 2, 0, nil)), image.Pt(800, 480))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 800, 480) {
		t.Errorf("size %v", img.Bounds())
	}
}

func TestPrepareCovers(t *testing.T) {
	bodies := map[string][]byte{
		"sq.jpg":   jpegWithOrientation(t, 1000, 1000, 0, nil),
		"tall.jpg": jpegWithOrientation(t, 300, 900, 0, nil),
	}
	for name, size := range map[string]image.Point{"sq.jpg": {800, 480}, "tall.jpg": {480, 800}} {
		img, _, err := Prepare(bytes.NewReader(bodies[name]), size)
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != (image.Rectangle{Max: size}) {
			t.Errorf("%s: %v, want %v", name, img.Bounds(), size)
		}
	}
}

// solidJPEG returns a w×h JPEG of one colour.
func solidJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		copy(img.Pix[i:], []byte{c.R, c.G, c.B, c.A})
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func isWhite(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r>>8 > 250 && g>>8 > 250 && b>>8 > 250
}

func TestPrepareContainSquare(t *testing.T) {
	body := solidJPEG(t, 100, 100, color.RGBA{255, 0, 0, 255})
	img, _, err := PrepareContain(bytes.NewReader(body), image.Pt(800, 480))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 800, 480) {
		t.Fatalf("size %v", img.Bounds())
	}
	if r, g, b, _ := img.At(400, 240).RGBA(); r>>8 < 240 || g>>8 > 15 || b>>8 > 15 {
		t.Errorf("centre %d,%d,%d, want red", r>>8, g>>8, b>>8)
	}
	for _, x := range []int{100, 700} {
		if !isWhite(img.At(x, 240)) {
			t.Errorf("(%d,240) = %v, want white", x, img.At(x, 240))
		}
	}
}

func TestPrepareContainOrientation(t *testing.T) {
	body := jpegWithOrientation(t, 40, 20, 6, binary.LittleEndian)
	img, _, err := PrepareContain(bytes.NewReader(body), image.Pt(800, 480))
	if err != nil {
		t.Fatal(err)
	}
	// Displayed 20×40: 240×480 in the middle, white either side.
	if !isWhite(img.At(200, 240)) || !isWhite(img.At(600, 240)) {
		t.Error("want white beside a portrait photo")
	}
	if isWhite(img.At(400, 240)) {
		t.Error("photo missing from the middle")
	}
}

func TestPrepareContainRejectsHuge(t *testing.T) {
	old := maxPixels
	maxPixels = 100
	defer func() { maxPixels = old }()
	if _, _, err := PrepareContain(bytes.NewReader(jpegWithOrientation(t, 40, 20, 0, nil)), image.Pt(800, 480)); err == nil {
		t.Error("oversized photo accepted")
	}
}

// plainReader hides Seek and ReadAt, like a network body.
type plainReader struct{ r io.Reader }

func (p plainReader) Read(b []byte) (int, error) { return p.r.Read(b) }

func TestPrepareFromPlainReader(t *testing.T) {
	body := jpegWithOrientation(t, 40, 20, 6, binary.LittleEndian)
	img, _, err := Prepare(plainReader{bytes.NewReader(body)}, image.Pt(480, 800))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 480, 800) {
		t.Errorf("size %v", img.Bounds())
	}
}

func TestPrepareHeaderTooFar(t *testing.T) {
	body := jpegWithOrientation(t, 40, 20, 0, nil)
	// Over 256 KB of COM segments between SOI and the frame header. A segment's
	// length field is 16 bits, so each carries at most 65533 bytes.
	var com []byte
	for range 5 {
		com = append(com, 0xFF, 0xFE, 0xFF, 0xFF)
		com = append(com, make([]byte, 65533)...)
	}
	padded := slices.Concat(body[:2], com, body[2:])
	_, _, err := Prepare(bytes.NewReader(padded), image.Pt(800, 480))
	if err == nil || !strings.Contains(err.Error(), "256 KB") {
		t.Errorf("err = %v, want one mentioning 256 KB", err)
	}
}

func TestTruncatedJPEG(t *testing.T) {
	b := jpegWithOrientation(t, 40, 20, 1, binary.BigEndian)
	if _, _, err := Prepare(bytes.NewReader(b[:len(b)/2]), image.Pt(800, 480)); err == nil {
		t.Error("truncated JPEG prepared without error")
	}
}

func TestListSkipsNASJunk(t *testing.T) {
	dir := t.TempDir()
	j := jpegWithOrientation(t, 4, 4, 0, nil)
	for _, n := range []string{"a.jpg", "@eaDir/a.jpg/SYNOPHOTO_THUMB_M.jpg", "#recycle/old.jpg", "#snapshot/x/b.jpg", "sub/@eaDir/c.jpg", "sub/c.jpg"} {
		writeFile(t, dir, n, j)
	}
	got, err := NewFolder(dir).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.jpg", "sub/c.jpg"}; !slices.Equal(photoNames(got), want) {
		t.Errorf("List = %q, want %q", photoNames(got), want)
	}
}

func TestListUnreadableSubfolder(t *testing.T) {
	dir := t.TempDir()
	j := jpegWithOrientation(t, 4, 4, 0, nil)
	writeFile(t, dir, "a.jpg", j)
	writeFile(t, dir, "locked/b.jpg", j)
	locked := filepath.Join(dir, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // or TempDir can't remove it
		if err := os.Chmod(locked, 0o755); err != nil {
			t.Error(err)
		}
	})
	got, err := NewFolder(dir).List(context.Background())
	if err != nil {
		t.Fatalf("one unreadable subfolder failed the listing: %v", err)
	}
	if want := []string{"a.jpg"}; !slices.Equal(photoNames(got), want) {
		t.Errorf("List = %q, want %q", photoNames(got), want)
	}
}

func TestListKeepsLastGoodOnError(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.jpg", jpegWithOrientation(t, 4, 4, 0, nil))
	f := NewFolder(dir)
	if _, err := f.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.listed = time.Time{} // force a re-list
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	got, err := f.List(context.Background())
	if err != nil || !slices.Equal(photoNames(got), []string{"a.jpg"}) {
		t.Errorf("after the folder vanished: %q, %v; want the last good listing", got, err)
	}
}

func sizeByName(t *testing.T, f *Folder) map[string]image.Point {
	t.Helper()
	ps, err := f.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]image.Point{}
	for _, p := range ps {
		m[p.Name] = p.Size
	}
	return m
}

func TestFolderSizes(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "wide.jpg", jpegWithOrientation(t, 40, 20, 0, nil))
	writeFile(t, dir, "tall.jpg", jpegWithOrientation(t, 20, 40, 0, nil))
	writeFile(t, dir, "turned.jpg", jpegWithOrientation(t, 40, 20, 6, binary.BigEndian))
	got := sizeByName(t, NewFolder(dir))
	want := map[string]image.Point{"wide.jpg": image.Pt(40, 20), "tall.jpg": image.Pt(20, 40), "turned.jpg": image.Pt(20, 40)}
	if !maps.Equal(got, want) {
		t.Errorf("sizes %v, want %v", got, want)
	}
}

// countHeaders replaces readHeader with a counting wrapper for the test.
func countHeaders(t *testing.T) *int {
	t.Helper()
	var n int
	orig := readHeader
	readHeader = func(p string) (image.Point, error) {
		n++
		return orig(p)
	}
	t.Cleanup(func() { readHeader = orig })
	return &n
}

func TestFolderReadsHeadersOnce(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.jpg", jpegWithOrientation(t, 40, 20, 0, nil))
	writeFile(t, dir, "b.jpg", jpegWithOrientation(t, 20, 40, 0, nil))
	reads := countHeaders(t)
	f := NewFolder(dir)
	sizeByName(t, f)
	f.listed = time.Time{}
	sizeByName(t, f)
	if *reads != 2 {
		t.Errorf("%d header reads over two listings of 2 files, want 2", *reads)
	}

	cache := openTestCache(t, t.TempDir(), 1<<20)
	*reads = 0
	sizeByName(t, NewFolder(dir).UseCache(cache))
	if *reads != 2 {
		t.Fatalf("%d header reads filling the cache, want 2", *reads)
	}
	*reads = 0
	got := sizeByName(t, NewFolder(dir).UseCache(cache))
	if *reads != 0 {
		t.Errorf("%d header reads with a warm cache, want 0", *reads)
	}
	if got["a.jpg"] != image.Pt(40, 20) {
		t.Errorf("cached size %v, want 40x20", got["a.jpg"])
	}
}

func TestFolderRereadsEditedFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.jpg", jpegWithOrientation(t, 40, 20, 0, nil))
	f := NewFolder(dir)
	if got := sizeByName(t, f)["a.jpg"]; got != image.Pt(40, 20) {
		t.Fatalf("size %v, want 40x20", got)
	}
	writeFile(t, dir, "a.jpg", jpegWithOrientation(t, 30, 60, 0, nil))
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "a.jpg"), later, later); err != nil {
		t.Fatal(err)
	}
	f.listed = time.Time{}
	if got := sizeByName(t, f)["a.jpg"]; got != image.Pt(30, 60) {
		t.Errorf("size %v after edit, want 30x60", got)
	}
}

func TestFolderUnreadableHeader(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "bad.jpg", []byte("not an image"))
	got := sizeByName(t, NewFolder(dir))
	if sz, ok := got["bad.jpg"]; !ok || sz != (image.Point{}) {
		t.Errorf("bad.jpg: size %v, listed %v; want zero size, listed", sz, ok)
	}
}

func TestFolderRetriesFailedHeader(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.jpg", jpegWithOrientation(t, 40, 20, 0, nil))
	orig := readHeader
	fail := true
	readHeader = func(p string) (image.Point, error) {
		if fail {
			return image.Point{}, io.ErrUnexpectedEOF
		}
		return orig(p)
	}
	t.Cleanup(func() { readHeader = orig })
	cache := openTestCache(t, t.TempDir(), 1<<20)
	f := NewFolder(dir).UseCache(cache)
	if got := sizeByName(t, f)["a.jpg"]; got != (image.Point{}) {
		t.Fatalf("size %v after failed read, want zero", got)
	}
	fail = false
	f.listed = time.Time{}
	if got := sizeByName(t, f)["a.jpg"]; got != image.Pt(40, 20) {
		t.Errorf("size %v after retry, want 40x20", got)
	}
}
