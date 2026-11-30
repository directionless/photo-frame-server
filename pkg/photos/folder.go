// Package photos lists a folder of photos, picks the next one in a shuffled
// order, and prepares it for a frame.
package photos

import (
	"hash/fnv"
	"io/fs"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

// relist is how long a folder listing is reused.
const relist = time.Minute

var photoExt = map[string]bool{".jpg": true, ".jpeg": true, ".png": true}

// Folder is a directory of photos, subdirectories included. It is safe for
// concurrent use.
type Folder struct {
	root string

	mu     sync.Mutex
	files  []string
	listed time.Time
}

// NewFolder returns a Folder rooted at root.
func NewFolder(root string) *Folder { return &Folder{root: root} }

// Root is the folder's path.
func (f *Folder) Root() string { return f.root }

// Path returns the full path of a file from List.
func (f *Folder) Path(rel string) string { return filepath.Join(f.root, filepath.FromSlash(rel)) }

// List returns the photos' paths relative to the root, with forward slashes,
// sorted. Hidden files and folders (including macOS "._" files) are skipped.
func (f *Folder) List() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files != nil && time.Since(f.listed) < relist {
		return f.files, nil
	}
	var files []string
	err := filepath.WalkDir(f.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if p != f.root && strings.HasPrefix(name, ".") {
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
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(files)
	if files == nil {
		files = []string{}
	}
	f.files, f.listed = files, time.Now()
	metrics.Activity(metrics.PhotoList)
	return files, nil
}

// Pick returns files in the order to try for position pos: the chosen photo
// first, then the rest of its shuffle, so the caller can fall back when a file
// won't decode. Each run of len(files) positions is one shuffle (seeded by
// seed and the run number), so every photo shows once before any repeats.
func Pick(files []string, seed, pos uint32) []string {
	n := len(files)
	if n == 0 {
		return nil
	}
	gen := uint64(pos) / uint64(n)
	perm := rand.New(rand.NewPCG(mix(uint64(seed)), mix(gen^0x9e3779b97f4a7c15))).Perm(n)
	start := int(uint64(pos) % uint64(n))
	out := make([]string, n)
	for i := range out {
		out[i] = files[perm[(start+i)%n]]
	}
	return out
}

// ListHash identifies a set of files regardless of order.
func ListHash(files []string) uint32 {
	sorted := slices.Clone(files)
	slices.Sort(sorted)
	h := fnv.New32a()
	h.Write([]byte(strings.Join(sorted, "\n")))
	return h.Sum32()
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
