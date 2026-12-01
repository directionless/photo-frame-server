// Package photos lists photos from a frame's sources, picks the next one in a
// shuffled order, and prepares it for a frame.
package photos

import (
	"bytes"
	"context"
	"image"
	_ "image/jpeg" // register the decoders DecodeConfig uses
	_ "image/png"
	"io"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

// relist is how long a folder listing is reused.
const relist = time.Minute

var photoExt = map[string]bool{".jpg": true, ".jpeg": true, ".png": true}

// skipDirs are NAS housekeeping folders: Synology thumbnails, recycle bins
// and snapshots.
var skipDirs = map[string]bool{"@eaDir": true, "#recycle": true, "#snapshot": true, "@Recycle": true, ".snapshot": true}

// Folder is a directory of photos, subdirectories included. It is a Source
// and safe for concurrent use.
type Folder struct {
	root string

	cache *Cache

	mu     sync.Mutex
	photos []Photo
	listed time.Time
	sizes  map[string]image.Point // fingerprint to size, from the last listing
}

// NewFolder returns a Folder rooted at root.
func NewFolder(root string) *Folder { return &Folder{root: root} }

// UseCache has the folder remember photo sizes in c, so a restart doesn't
// re-read every header. A nil c keeps them in memory only. It returns f.
func (f *Folder) UseCache(c *Cache) *Folder {
	f.cache = c
	return f
}

// readHeader reads a photo's displayed size; a variable so tests can count
// reads.
var readHeader = headerSize

// headerSize returns the displayed size of the photo at path, after its EXIF
// orientation, from its first headerPeek bytes.
func headerSize(path string) (image.Point, error) {
	file, err := os.Open(path)
	if err != nil {
		return image.Point{}, err
	}
	defer file.Close()
	head, err := io.ReadAll(io.LimitReader(file, headerPeek))
	if err != nil {
		return image.Point{}, err
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(head))
	if err != nil {
		return image.Point{}, err
	}
	if ReadMeta(head).Orientation >= 5 {
		return image.Pt(cfg.Height, cfg.Width), nil
	}
	return image.Pt(cfg.Width, cfg.Height), nil
}

// String is the folder's path.
func (f *Folder) String() string { return f.root }

// Open opens a photo from List.
func (f *Folder) Open(_ context.Context, p Photo) (io.ReadCloser, error) {
	return os.Open(filepath.Join(f.root, filepath.FromSlash(p.Name)))
}

// List returns the folder's photos, named by their paths relative to the root
// with forward slashes. Hidden files and folders (including macOS "._" files)
// and NAS housekeeping folders are skipped, as are subfolders that can't be
// read. If the root itself can't be read, the last good listing is returned.
// A photo's fingerprint is its absolute path, size and modification time.
func (f *Folder) List(context.Context) ([]Photo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.photos != nil && time.Since(f.listed) < relist {
		return f.photos, nil
	}
	abs, err := filepath.Abs(f.root)
	if err != nil {
		return nil, err
	}
	photos := []Photo{}
	sizes := map[string]image.Point{}
	reads, took := 0, time.Duration(0)
	err = filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == f.root {
				return err
			}
			slog.Warn("skipping unreadable path in photo folder", "folder", f.root, "path", p, "err", err)
			return nil
		}
		name := d.Name()
		if p != f.root && (strings.HasPrefix(name, ".") || (d.IsDir() && skipDirs[name])) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !photoExt[strings.ToLower(filepath.Ext(name))] {
			return nil
		}
		rel, err := filepath.Rel(f.root, p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			slog.Warn("skipping unreadable path in photo folder", "folder", f.root, "path", p, "err", err)
			return nil
		}
		fp := "file:" + filepath.Join(abs, rel) + ":" + strconv.FormatInt(info.Size(), 10) +
			":" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
		size, ok := f.sizes[fp]
		if !ok {
			size, ok = f.cache.Shape(fp)
		}
		if !ok {
			reads++
			t0 := time.Now()
			var herr error
			size, herr = readHeader(p)
			took += time.Since(t0)
			if herr != nil {
				reads--
				// Not remembered, so the next listing tries again.
				slog.Debug("can't read photo size", "folder", f.root, "path", p, "err", herr)
				size = image.Point{}
			} else {
				f.cache.PutShape(fp, size)
				sizes[fp] = size
			}
		} else {
			sizes[fp] = size
		}
		photos = append(photos, Photo{Source: f, Name: filepath.ToSlash(rel), Fingerprint: fp, Size: size})
		return nil
	})
	if err != nil {
		if len(f.photos) > 0 {
			slog.Warn("photo folder unreadable; using the last listing", "folder", f.root, "err", err)
			return f.photos, nil
		}
		return nil, err
	}
	if reads > 0 {
		slog.Info("read photo headers", "folder", f.root, "count", reads, "took", took)
	}
	slices.SortFunc(photos, func(a, b Photo) int { return strings.Compare(a.Name, b.Name) })
	f.photos, f.listed, f.sizes = photos, time.Now(), sizes
	metrics.Activity(metrics.PhotoList)
	return photos, nil
}

// Pick returns photos in the order to try for position pos: the chosen photo
// first, then the rest of its shuffle, so the caller can fall back when one
// won't open or decode. Each run of len(photos) positions is one shuffle
// (seeded by seed and the run number), so every photo shows once before any
// repeats.
func Pick(photos []Photo, seed, pos uint32) []Photo {
	n := len(photos)
	if n == 0 {
		return nil
	}
	gen := uint64(pos) / uint64(n)
	// A repeatable shuffle from the seed, not a secret: math/rand is right.
	perm := rand.New( //nolint:gosec // see above
		rand.NewPCG(mix(uint64(seed)), mix(gen^0x9e3779b97f4a7c15))).Perm(n)
	start := int(uint64(pos) % uint64(n)) //nolint:gosec // less than n, an int
	out := make([]Photo, n)
	for i := range out {
		out[i] = photos[perm[(start+i)%n]]
	}
	return out
}

// mix is splitmix64's finalizer: it spreads small, adjacent seeds apart so
// their shuffles are unrelated.
func mix(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	x ^= x >> 31
	return x
}
