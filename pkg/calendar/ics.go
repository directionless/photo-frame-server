package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	ical "github.com/emersion/go-ical"

	"github.com/directionless/photo-frame-server/pkg/metrics"
)

// TTL is how long a fetched feed is used before fetching it again.
const TTL = 5 * time.Minute

const maxFeedBytes = 16 << 20

// fetchTimeout bounds one feed download, whatever the HTTP client allows: a
// frame's request waits on the first fetch of a feed.
var fetchTimeout = 8 * time.Second

// Source merges one or more ICS feeds. It is safe for concurrent use.
type Source struct {
	loc    *time.Location
	client *http.Client
	feeds  []*feed
	now    func() time.Time // for tests
}

type feed struct {
	index int
	url   string // secret: never logged

	mu         sync.Mutex // held during a first fetch, so concurrent callers share it
	events     []*ical.Event
	fetched    time.Time // last successful fetch
	tried      time.Time // last attempt
	ok         bool      // fetched successfully at least once
	refreshing bool      // a background refresh is running
}

// NewSource returns a Source for the given feed URLs. Events are returned in
// loc.
func NewSource(urls []string, loc *time.Location, client *http.Client) *Source {
	s := &Source{loc: loc, client: client, now: time.Now}
	for i, u := range urls {
		s.feeds = append(s.feeds, &feed{index: i, url: u})
	}
	return s
}

// Events returns events overlapping [from, to), sorted by start, merged across
// feeds. Feeds are fetched in parallel. A feed with a copy older than the TTL
// is served from that copy while it refreshes in the background; a failed
// fetch keeps the last good copy. ok is false if some feed has never been
// fetched successfully. Fetches are not tied to ctx: a frame that hangs up
// must not mark a feed failed.
func (s *Source) Events(_ context.Context, from, to time.Time) ([]Event, bool) {
	loaded := make([][]*ical.Event, len(s.feeds))
	good := make([]bool, len(s.feeds))
	var wg sync.WaitGroup
	for i, f := range s.feeds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			loaded[i], good[i] = s.load(f)
		}()
	}
	wg.Wait()
	ok := true
	var out []Event
	for i := range s.feeds {
		ok = ok && good[i]
		out = append(out, expand(loaded[i], s.loc, from, to)...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Start.Equal(out[j].Start) {
			return out[i].Start.Before(out[j].Start)
		}
		return out[i].Title < out[j].Title
	})
	return out, ok
}

func (s *Source) load(f *feed) ([]*ical.Event, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := s.now()
	if now.Sub(f.tried) < TTL {
		return f.events, f.ok
	}
	if f.ok { // serve the stale copy, refresh behind it
		if !f.refreshing {
			f.refreshing = true
			go s.refresh(f)
		}
		return f.events, true
	}
	s.update(f, now) // nothing to serve yet: wait for the first fetch
	return f.events, f.ok
}

// refresh fetches f in the background without holding its lock, so callers
// keep getting the stale copy meanwhile.
func (s *Source) refresh(f *feed) {
	now := s.now()
	evs, err := s.download(f.url)
	f.mu.Lock()
	defer f.mu.Unlock()
	s.apply(f, now, evs, err)
	f.refreshing = false
}

// update fetches f while the caller holds f.mu.
func (s *Source) update(f *feed, now time.Time) {
	evs, err := s.download(f.url)
	s.apply(f, now, evs, err)
}

func (s *Source) download(url string) ([]*ical.Event, error) {
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	return s.fetch(ctx, url)
}

// apply records a fetch result; the caller holds f.mu.
func (s *Source) apply(f *feed, now time.Time, evs []*ical.Event, err error) {
	f.tried = now
	if err != nil {
		slog.Warn("calendar feed fetch failed", "feed", f.index, "err", err, "have_stale", f.ok)
		return
	}
	f.events, f.fetched, f.ok = evs, now, true
	metrics.Activity(metrics.CalendarFetch)
}

func (s *Source) fetch(ctx context.Context, url string) ([]*ical.Event, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("bad feed URL")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, redact(err, url)
	}
	defer resp.Body.Close()
	// A web page instead of a feed usually means the URL is a calendar's page
	// for people, or a calendar that isn't shared: say so.
	page := strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html")
	switch {
	case resp.StatusCode != http.StatusOK && page:
		return nil, fmt.Errorf("HTTP %d, %s", resp.StatusCode, errWebPage)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	case page:
		return nil, errWebPage
	}
	cal, err := ical.NewDecoder(io.LimitReader(resp.Body, maxFeedBytes)).Decode()
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var evs []*ical.Event
	for _, e := range cal.Events() {
		splitMultiValued(&e) // once, here: cached events are read concurrently
		evs = append(evs, &e)
	}
	return evs, nil
}

var errWebPage = errors.New("got a web page, not an iCal feed: check the URL is the calendar's iCal address")

// redact removes the secret feed URL from an error message.
func redact(err error, url string) error {
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), url, "<feed>"))
}

type instanceKey struct {
	uid   string
	start int64
}

// expand turns parsed events into instances overlapping [from, to), applying
// recurrence rules, EXDATEs, RECURRENCE-ID overrides and cancellations.
func expand(evs []*ical.Event, loc *time.Location, from, to time.Time) []Event {
	overridden := map[instanceKey]bool{}
	for _, e := range evs {
		if p := e.Props.Get(ical.PropRecurrenceID); p != nil {
			if t, err := p.DateTime(loc); err == nil {
				overridden[instanceKey{uid(e), t.Unix()}] = true
			}
		}
	}
	var out []Event
	for _, e := range evs {
		if cancelled(e) {
			continue
		}
		base, err := toEvent(e, loc)
		if err != nil {
			slog.Debug("skipping calendar event", "err", err)
			continue
		}
		set, err := e.RecurrenceSet(loc)
		if err != nil {
			slog.Warn("calendar event recurrence unreadable; showing its first instance only", "err", err)
		}
		if err != nil || set == nil || e.Props.Get(ical.PropRecurrenceID) != nil {
			if overlaps(base, from, to) {
				out = append(out, base)
			}
			continue
		}
		dur := base.End.Sub(base.Start)
		days := 0
		if base.AllDay {
			days = dayCount(base.Start, base.End)
		}
		// Instances that start before from can still overlap it.
		for _, st := range set.Between(from.Add(-dur-24*time.Hour), to, true) {
			if overridden[instanceKey{uid(e), st.Unix()}] {
				continue
			}
			inst := base
			inst.Start = st.In(loc)
			if base.AllDay {
				y, m, d := inst.Start.Date()
				inst.Start = time.Date(y, m, d, 0, 0, 0, 0, loc)
				inst.End = time.Date(y, m, d+days, 0, 0, 0, 0, loc)
			} else {
				inst.End = inst.Start.Add(dur)
			}
			if overlaps(inst, from, to) {
				out = append(out, inst)
			}
		}
	}
	return out
}

func toEvent(e *ical.Event, loc *time.Location) (Event, error) {
	start, err := e.DateTimeStart(loc)
	if err != nil {
		return Event{}, err
	}
	title, _ := e.Props.Text(ical.PropSummary)
	ev := Event{Title: title, Start: start.In(loc)}
	sp := e.Props.Get(ical.PropDateTimeStart)
	ev.AllDay = sp != nil && (sp.ValueType() == ical.ValueDate || len(sp.Value) == len("20060102"))
	if ev.AllDay {
		y, m, d := start.Date()
		ev.Start = time.Date(y, m, d, 0, 0, 0, 0, loc)
		ev.End = time.Date(y, m, d+1, 0, 0, 0, 0, loc)
		if ep := e.Props.Get(ical.PropDateTimeEnd); ep != nil {
			if end, err := ep.DateTime(loc); err == nil && end.After(ev.Start) {
				ey, em, ed := end.Date()
				ev.End = time.Date(ey, em, ed, 0, 0, 0, 0, loc)
			}
		}
		return ev, nil
	}
	end, err := e.DateTimeEnd(loc)
	if err != nil || end.Before(start) {
		end = start
	}
	ev.End = end.In(loc)
	return ev, nil
}

func overlaps(e Event, from, to time.Time) bool {
	if !e.Start.Before(to) {
		return false
	}
	return e.End.After(from) || (e.End.Equal(e.Start) && !e.Start.Before(from))
}

func dayCount(start, end time.Time) int {
	n := 0
	for d := start; d.Before(end); d = d.AddDate(0, 0, 1) {
		n++
	}
	if n == 0 {
		n = 1
	}
	return n
}

func uid(e *ical.Event) string {
	u, _ := e.Props.Text(ical.PropUID)
	return u
}

func cancelled(e *ical.Event) bool {
	st, err := e.Status()
	return err == nil && st == ical.EventCancelled
}

// splitMultiValued turns EXDATE and RDATE properties holding comma-separated
// values (valid iCalendar, common from Apple and Outlook) into one property
// per value, which is the form go-ical's RecurrenceSet reads.
func splitMultiValued(e *ical.Event) {
	for _, name := range []string{ical.PropExceptionDates, ical.PropRecurrenceDates} {
		var out []ical.Prop
		split := false
		for _, p := range e.Props[name] {
			if !strings.Contains(p.Value, ",") {
				out = append(out, p)
				continue
			}
			split = true
			for _, v := range strings.Split(p.Value, ",") {
				q := p
				q.Value = strings.TrimSpace(v)
				out = append(out, q)
			}
		}
		if split {
			e.Props[name] = out
		}
	}
}
