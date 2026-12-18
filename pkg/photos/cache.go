package photos

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

// tempPrefix starts the name of a file being written. One left by a crash is
// removed at start-up.
const tempPrefix = ".tmp-"

// Cache is a size-capped directory of finished images, shared by all frames.
// An entry lives at <dir>/<key[:2]>/<key> and holds its content type, a
// newline, then the body. An in-memory index, built by one walk at start-up,
// tracks each entry's size and last use; the least recently used entries are
// deleted when a write takes the total over the cap. Failures are logged and
// read as misses. A nil *Cache is a cache that holds nothing.
type Cache struct {
	dir string
	max int64

	mu    sync.Mutex
	index map[string]cacheEntry
	total int64

	now func() time.Time // for tests
}

type cacheEntry struct {
	size int64
	used time.Time
}

// OpenCache opens the cache at dir, creating it if missing, and indexes what
// it holds. maxBytes caps its total size. It fails if dir can't be created,
// read or written.
func OpenCache(dir string, maxBytes int64) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	probe, err := os.CreateTemp(dir, tempPrefix+"*")
	if err != nil {
		return nil, err
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name()) // a leftover is removed by the next start-up
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	c := &Cache{dir: dir, max: maxBytes, index: map[string]cacheEntry{}, now: time.Now}
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == "." {
				return err
			}
			slog.Warn("photo cache: skipping unreadable entry", "path", path, "err", err)
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, tempPrefix) {
			_ = root.Remove(path)
			return nil
		}
		if !validKey(name) || path != name[:2]+"/"+name {
			return nil // not ours
		}
		info, err := d.Info()
		if err != nil {
			return nil // removed while walking
		}
		c.index[name] = cacheEntry{size: info.Size(), used: info.ModTime()}
		c.total += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	metrics.CacheMaxBytes.Set(float64(maxBytes))
	c.report()
	return c, nil
}

// report sets the cache's size metrics. The caller holds c.mu, or is the
// only one with c.
func (c *Cache) report() {
	metrics.CacheBytes.Set(float64(c.total))
	metrics.CacheEntries.Set(float64(len(c.index)))
}

// validKey reports whether key is lowercase hex long enough to have its own
// subfolder, so it can never name a path outside the cache.
func validKey(key string) bool {
	if len(key) < 3 {
		return false
	}
	for _, r := range key {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func (c *Cache) path(key string) string {
	return filepath.Join(c.dir, key[:2], key)
}

// Get returns the entry stored under key. A missing, vanished or corrupt
// entry is a miss; a corrupt one is removed.
func (c *Cache) Get(key string) (body []byte, contentType string, ok bool) {
	if c == nil || !validKey(key) {
		return nil, "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.index[key]
	if !ok {
		return nil, "", false
	}
	p := c.path(key)
	b, err := os.ReadFile(p)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("photo cache read failed", "err", err)
		}
		c.forget(key)
		return nil, "", false
	}
	ct, body, found := bytes.Cut(b, []byte("\n"))
	if !found {
		slog.Warn("photo cache entry corrupt; removing it", "key", key)
		_ = os.Remove(p)
		c.forget(key)
		return nil, "", false
	}
	e.used = c.now()
	c.index[key] = e
	_ = os.Chtimes(p, e.used, e.used) // so the order survives a restart; best effort
	return body, string(ct), true
}

// Put stores body under key, replacing any earlier entry, then evicts the
// least recently used entries if the cache is over its cap.
func (c *Cache) Put(key string, body []byte, contentType string) {
	if c == nil || !validKey(key) {
		return
	}
	if strings.Contains(contentType, "\n") {
		slog.Warn("photo cache: content type has a newline", "type", contentType)
		return
	}
	if err := c.write(key, body, contentType); err != nil {
		slog.Warn("photo cache write failed", "err", err)
	}
}

// shapeKey is the cache key of a photo's size: the hex SHA-256 of
// "shape|" and its fingerprint.
func shapeKey(fingerprint string) string {
	h := sha256.Sum256([]byte("shape|" + fingerprint))
	return hex.EncodeToString(h[:])
}

// Shape returns the displayed size remembered for a photo fingerprint.
func (c *Cache) Shape(fingerprint string) (image.Point, bool) {
	body, _, ok := c.Get(shapeKey(fingerprint))
	if !ok {
		return image.Point{}, false
	}
	w, h, ok := strings.Cut(string(body), "x")
	wi, werr := strconv.Atoi(w)
	hi, herr := strconv.Atoi(h)
	if !ok || werr != nil || herr != nil || wi <= 0 || hi <= 0 {
		return image.Point{}, false
	}
	return image.Pt(wi, hi), true
}

// PutShape remembers a photo's displayed size under its fingerprint.
func (c *Cache) PutShape(fingerprint string, size image.Point) {
	c.Put(shapeKey(fingerprint), []byte(strconv.Itoa(size.X)+"x"+strconv.Itoa(size.Y)), "text/plain")
}

func (c *Cache) write(key string, body []byte, contentType string) error {
	sub := filepath.Join(c.dir, key[:2])
	if err := os.MkdirAll(sub, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(sub, tempPrefix+"*")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(tmp, "%s\n%s", contentType, body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	size := int64(len(contentType) + 1 + len(body))

	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Rename(tmp.Name(), c.path(key)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	c.forget(key)
	c.index[key] = cacheEntry{size: size, used: c.now()}
	c.total += size
	if c.max > 0 && c.total > c.max {
		c.evict()
	}
	c.report()
	return nil
}

// forget drops key from the index. The caller holds c.mu.
func (c *Cache) forget(key string) {
	if e, ok := c.index[key]; ok {
		c.total -= e.size
		delete(c.index, key)
		c.report()
	}
}

// evict deletes the least recently used entries until the total is under 90%
// of the cap. The caller holds c.mu.
func (c *Cache) evict() {
	keys := make([]string, 0, len(c.index))
	for k := range c.index {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int { return c.index[a].used.Compare(c.index[b].used) })
	for _, k := range keys {
		if c.total*10 < c.max*9 {
			break
		}
		if err := os.Remove(c.path(k)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("photo cache eviction failed", "err", err)
		}
		c.forget(k)
		metrics.CacheEvictions.Inc()
	}
}
