package esp32

import "testing"

func TestAnswersLost(t *testing.T) {
	cases := []struct {
		name string
		sent []string // ETags of earlier 200s, oldest first
		etag string   // the next fetch's If-None-Match
		lost int
		ok   bool
	}{
		{"nothing sent yet", nil, `"a"`, 0, false},
		{"showed the last answer", []string{`"a"`, `"b"`}, `"b"`, 0, true},
		{"last answer lost", []string{`"a"`, `"b"`}, `"a"`, 1, true},
		{"two answers lost", []string{`"a"`, `"b"`, `"c"`}, `"a"`, 2, true},
		{"an ETag never sent", []string{`"a"`}, `"z"`, 0, false},
		{"no ETag", []string{`"a"`}, "", 0, false},
		{"a repeated answer counts once", []string{`"a"`, `"b"`, `"b"`}, `"a"`, 1, true},
		{"the newest match wins", []string{`"a"`, `"b"`, `"a"`}, `"a"`, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newAnswers()
			for _, e := range c.sent {
				a.sent("den", e)
			}
			lost, ok := a.lost("den", c.etag)
			if lost != c.lost || ok != c.ok {
				t.Errorf("lost = %d, %v; want %d, %v", lost, ok, c.lost, c.ok)
			}
		})
	}
}

func TestAnswersForgetsOldest(t *testing.T) {
	a := newAnswers()
	a.sent("den", `"first"`)
	for i := range answersKept {
		a.sent("den", string(rune('a'+i)))
	}
	if _, ok := a.lost("den", `"first"`); ok {
		t.Errorf("an ETag %d answers back is still known", answersKept)
	}
}

func TestAnswersPerFrame(t *testing.T) {
	a := newAnswers()
	a.sent("den", `"a"`)
	a.sent("hall", `"b"`)
	if lost, ok := a.lost("den", `"a"`); lost != 0 || !ok {
		t.Errorf("den = %d, %v; want 0, true", lost, ok)
	}
	if _, ok := a.lost("hall", `"a"`); ok {
		t.Error("hall knows den's ETag")
	}
}
