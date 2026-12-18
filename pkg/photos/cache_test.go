package photos

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

func testKey(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func openTestCache(t *testing.T, dir string, maxBytes int64) *Cache {
	t.Helper()
	c, err := OpenCache(dir, maxBytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// stepClock makes the cache's recency order deterministic: each reading is a
// second after the last, starting now (files' real mtimes stay comparable).
func stepClock(c *Cache) {
	t := time.Now()
	c.now = func() time.Time {
		t = t.Add(time.Second)
		return t
	}
}

func TestCachePutGet(t *testing.T) {
	dir := t.TempDir()
	c := openTestCache(t, dir, 1<<20)
	k := testKey("a")
	c.Put(k, []byte("jpeg bytes"), "image/jpeg")
	body, ct, ok := c.Get(k)
	if !ok || string(body) != "jpeg bytes" || ct != "image/jpeg" {
		t.Fatalf("Get = %q, %q, %v", body, ct, ok)
	}
	b, err := os.ReadFile(filepath.Join(dir, k[:2], k))
	if err != nil {
		t.Fatalf("entry not at <dir>/<key[:2]>/<key>: %v", err)
	}
	if string(b) != "image/jpeg\njpeg bytes" {
		t.Errorf("file = %q", b)
	}
	if _, _, ok := c.Get(testKey("other")); ok {
		t.Error("unknown key hit")
	}
}

func TestCacheReopen(t *testing.T) {
	dir := t.TempDir()
	k := testKey("a")
	openTestCache(t, dir, 1<<20).Put(k, []byte("body"), "image/jpeg")
	c := openTestCache(t, dir, 1<<20)
	if body, ct, ok := c.Get(k); !ok || string(body) != "body" || ct != "image/jpeg" {
		t.Fatalf("after reopen Get = %q, %q, %v", body, ct, ok)
	}
	if c.total != int64(len("image/jpeg\nbody")) {
		t.Errorf("total = %d", c.total)
	}
}

func TestCacheReopenRemovesTempFiles(t *testing.T) {
	dir := t.TempDir()
	k := testKey("a")
	openTestCache(t, dir, 1<<20).Put(k, []byte("body"), "image/jpeg")
	stray := filepath.Join(dir, k[:2], ".tmp-crashed")
	if err := os.WriteFile(stray, []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := openTestCache(t, dir, 1<<20)
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Errorf("temp file left behind: %v", err)
	}
	if len(c.index) != 1 {
		t.Errorf("index = %v", c.index)
	}
}

func TestCacheEvictsLeastRecentlyUsed(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 100)
	size := int64(len("image/jpeg\n") + len(body))
	dir := t.TempDir()
	c := openTestCache(t, dir, 3*size)
	stepClock(c)
	a, b, cc, d := testKey("a"), testKey("b"), testKey("c"), testKey("d")
	c.Put(a, body, "image/jpeg")
	c.Put(b, body, "image/jpeg")
	c.Put(cc, body, "image/jpeg")
	if _, _, ok := c.Get(a); !ok { // a is now the most recently used of the three
		t.Fatal("a missing before eviction")
	}
	c.Put(d, body, "image/jpeg")
	// 4 entries is over the cap; under 90% of it leaves 2: d and a.
	for k, want := range map[string]bool{a: true, b: false, cc: false, d: true} {
		if _, _, ok := c.Get(k); ok != want {
			t.Errorf("%s present = %v, want %v", k[:6], ok, want)
		}
		if _, err := os.Stat(filepath.Join(dir, k[:2], k)); (err == nil) != want {
			t.Errorf("%s file present = %v, want %v", k[:6], err == nil, want)
		}
	}
	if c.total != 2*size {
		t.Errorf("total = %d, want %d", c.total, 2*size)
	}
}

func TestCacheReopenKeepsRecency(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 100)
	size := int64(len("image/jpeg\n") + len(body))
	dir := t.TempDir()
	c := openTestCache(t, dir, 3*size)
	stepClock(c)
	a, b, cc, d := testKey("a"), testKey("b"), testKey("c"), testKey("d")
	c.Put(a, body, "image/jpeg")
	c.Put(b, body, "image/jpeg")
	c.Put(cc, body, "image/jpeg")
	c.Get(a) // touches a's mtime

	c = openTestCache(t, dir, 3*size)
	c.Put(d, body, "image/jpeg")
	if _, _, ok := c.Get(a); !ok {
		t.Error("a, the most recently used before the restart, was evicted")
	}
	if _, _, ok := c.Get(b); ok {
		t.Error("b, the least recently used, survived")
	}
}

func TestCacheCorruptFile(t *testing.T) {
	dir := t.TempDir()
	c := openTestCache(t, dir, 1<<20)
	k := testKey("a")
	c.Put(k, []byte("body"), "image/jpeg")
	p := filepath.Join(dir, k[:2], k)
	if err := os.WriteFile(p, []byte("no newline here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := c.Get(k); ok {
		t.Error("corrupt file hit")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("corrupt file not removed: %v", err)
	}
	if len(c.index) != 0 || c.total != 0 {
		t.Errorf("index %v, total %d after removing the corrupt file", c.index, c.total)
	}
}

func TestCacheFileDeletedBehindIndex(t *testing.T) {
	dir := t.TempDir()
	c := openTestCache(t, dir, 1<<20)
	k := testKey("a")
	c.Put(k, []byte("body"), "image/jpeg")
	if err := os.Remove(filepath.Join(dir, k[:2], k)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := c.Get(k); ok {
		t.Error("deleted file hit")
	}
	if len(c.index) != 0 || c.total != 0 {
		t.Errorf("index %v, total %d after a vanished file", c.index, c.total)
	}
	c.Put(k, []byte("again"), "image/jpeg")
	if body, _, ok := c.Get(k); !ok || string(body) != "again" {
		t.Errorf("re-put Get = %q, %v", body, ok)
	}
	if c.total != int64(len("image/jpeg\nagain")) {
		t.Errorf("total = %d", c.total)
	}
}

func TestCachePutReplaces(t *testing.T) {
	c := openTestCache(t, t.TempDir(), 1<<20)
	k := testKey("a")
	c.Put(k, []byte("one"), "image/jpeg")
	c.Put(k, []byte("three"), "image/bmp")
	if body, ct, ok := c.Get(k); !ok || string(body) != "three" || ct != "image/bmp" {
		t.Errorf("Get = %q, %q, %v", body, ct, ok)
	}
	if c.total != int64(len("image/bmp\nthree")) {
		t.Errorf("total = %d", c.total)
	}
}

func TestCacheRejectsBadKeys(t *testing.T) {
	dir := t.TempDir()
	c := openTestCache(t, dir, 1<<20)
	for _, k := range []string{"", "a", "../escape", "AB/CD", "zz" + testKey("a")} {
		c.Put(k, []byte("body"), "image/jpeg")
		if _, _, ok := c.Get(k); ok {
			t.Errorf("key %q stored", k)
		}
	}
	if len(c.index) != 0 {
		t.Errorf("index = %v", c.index)
	}
}

func TestOpenCacheUnusableDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := OpenCache(filepath.Join(file, "cache"), 1<<20); err == nil || c != nil {
		t.Errorf("OpenCache under a file = %v, %v; want an error", c, err)
	}
}

func TestNilCache(t *testing.T) {
	var c *Cache
	c.Put(testKey("a"), []byte("body"), "image/jpeg")
	if _, _, ok := c.Get(testKey("a")); ok {
		t.Error("nil cache hit")
	}
}

func TestCacheOpenSkipsUnreadableSubfolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read anything")
	}
	dir := t.TempDir()
	k := testKey("a")
	openTestCache(t, dir, 1<<20).Put(k, []byte("body"), "image/jpeg")
	bad := filepath.Join(dir, "zz")
	if err := os.Mkdir(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o755) })
	c, err := OpenCache(dir, 1<<20)
	if err != nil {
		t.Fatalf("OpenCache with an unreadable subfolder: %v", err)
	}
	if _, _, ok := c.Get(k); !ok {
		t.Error("entry beside the unreadable folder lost")
	}
}

func TestCacheShapeRoundTrip(t *testing.T) {
	c := openTestCache(t, t.TempDir(), 1<<20)
	c.PutShape("file:/a:1:2", image.Pt(3, 4))
	if got, ok := c.Shape("file:/a:1:2"); !ok || got != image.Pt(3, 4) {
		t.Errorf("Shape = %v, %v; want 3x4, true", got, ok)
	}
	if _, ok := c.Shape("file:/b:1:2"); ok {
		t.Error("unknown fingerprint hit")
	}
	var nilCache *Cache
	nilCache.PutShape("file:/a:1:2", image.Pt(3, 4))
	if _, ok := nilCache.Shape("file:/a:1:2"); ok {
		t.Error("nil cache hit")
	}
}

func TestCacheMetrics(t *testing.T) {
	body := bytes.Repeat([]byte("x"), 100)
	size := int64(len("image/jpeg\n") + len(body))
	c := openTestCache(t, t.TempDir(), 3*size)
	if v := testutil.ToFloat64(metrics.CacheMaxBytes); v != float64(3*size) {
		t.Errorf("max bytes = %v, want %d", v, 3*size)
	}
	evicted := testutil.ToFloat64(metrics.CacheEvictions)
	for _, k := range []string{"a", "b", "c", "d"} {
		c.Put(testKey(k), body, "image/jpeg")
	}
	// The fourth Put goes over the cap and leaves 2 (see the eviction test).
	if v := testutil.ToFloat64(metrics.CacheBytes); v != float64(2*size) {
		t.Errorf("bytes = %v, want %d", v, 2*size)
	}
	if v := testutil.ToFloat64(metrics.CacheEntries); v != 2 {
		t.Errorf("entries = %v, want 2", v)
	}
	if d := testutil.ToFloat64(metrics.CacheEvictions) - evicted; d != 2 {
		t.Errorf("evictions rose by %v, want 2", d)
	}
}
