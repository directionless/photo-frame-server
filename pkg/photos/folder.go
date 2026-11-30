// Package photos lists photos from a frame's sources, picks the next one in a
// shuffled order, and prepares it for a frame.
package photos

import (
	"context"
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

	mu     sync.Mutex
	photos []Photo
	listed time.Time
}

// NewFolder returns a Folder rooted at root.
func NewFolder(root string) *Folder { return &Folder{root: root} }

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
		photos = append(photos, Photo{
			Source: f,
			Name:   filepath.ToSlash(rel),
			Fingerprint: "file:" + filepath.Join(abs, rel) + ":" + strconv.FormatInt(info.Size(), 10) +
				":" + strconv.FormatInt(info.ModTime().UnixNano(), 10),
		})
		return nil
	})
	if err != nil {
		if len(f.photos) > 0 {
			slog.Warn("photo folder unreadable; using the last listing", "folder", f.root, "err", err)
			return f.photos, nil
		}
		return nil, err
	}
	slices.SortFunc(photos, func(a, b Photo) int { return strings.Compare(a.Name, b.Name) })
	f.photos, f.listed = photos, time.Now()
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
