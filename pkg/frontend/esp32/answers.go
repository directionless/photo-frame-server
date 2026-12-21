package esp32

import (
	"slices"
	"sync"
)

// answersKept is how many of a frame's recent answers are remembered.
const answersKept = 8

// answers remembers the ETags of the last few answers sent to each frame, to
// tell when an answer never reached the panel. A frame keeps the ETag of the
// picture it shows (esp32-photoframe stores it only once the picture is on
// the panel), so a fetch that comes back with an older one means the answers
// since were lost: the frame crashed before showing them, the download
// dropped, or the display failed.
//
// It is only in memory. After a restart nothing is known, and the first
// fetch from each frame goes unchecked.
type answers struct {
	mu    sync.Mutex
	etags map[string][]string // frame → ETags of its 200s, oldest first
}

func newAnswers() *answers {
	return &answers{etags: map[string][]string{}}
}

// sent records the ETag of a 200 to frame. A repeat of the last one isn't
// a new answer.
func (a *answers) sent(frame, etag string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.etags[frame]
	if len(s) > 0 && s[len(s)-1] == etag {
		return
	}
	s = append(s, etag)
	if len(s) > answersKept {
		s = slices.Delete(s, 0, len(s)-answersKept)
	}
	a.etags[frame] = s
}

// lost is how many answers since the one frame shows (etag, its
// If-None-Match) it never showed. ok is false when etag isn't one of the
// remembered answers: none yet, after a restart, or a frame that sent none.
func (a *answers) lost(frame, etag string) (n int, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.etags[frame]
	if etag == "" {
		return 0, false
	}
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == etag {
			return len(s) - 1 - i, true
		}
	}
	return 0, false
}
