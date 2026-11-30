// Package chyron words and draws the date and place shown on a photo.
package chyron

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/image/font"

	"github.com/directionless/photo-frame-server/pkg/chyron/places"
	"github.com/directionless/photo-frame-server/pkg/photos"
	"github.com/directionless/photo-frame-server/pkg/render"
)

const separator = " · "

// Label is the text for one photo, before it is fitted to a width.
type Label struct {
	Date   string   // "December 2025", or ""
	Places []string // place wordings to try in order, longest first; empty if none
}

// NewLabel works out the wording for a photo. taken's wall-clock month and
// year are used as they are, with no conversion. A zero taken means no date,
// a nil gps means no place. home is the frame's ISO country code, or "".
func NewLabel(taken time.Time, gps *photos.GPS, home string) Label {
	var l Label
	if !taken.IsZero() {
		l.Date = taken.Format("January 2006")
	}
	if gps != nil {
		l.Places = placeForms(places.Lookup(gps.Lat, gps.Lon), home)
	}
	return l
}

// Empty reports whether there is nothing to show.
func (l Label) Empty() bool {
	return l.Date == "" && len(l.Places) == 0
}

// Fit returns the text to draw so it is at most maxW wide in face, or "" when
// the label is Empty. The date is never cut; the place is shortened by trying
// each wording and finally ellipsizing the last one.
func (l Label) Fit(face font.Face, maxW int) string {
	if l.Empty() {
		return ""
	}
	prefix := ""
	if l.Date != "" {
		prefix = l.Date
		if len(l.Places) > 0 {
			prefix += separator
		}
	}
	if len(l.Places) == 0 {
		return l.Date
	}
	for _, p := range l.Places {
		if s := prefix + p; font.MeasureString(face, s).Ceil() <= maxW {
			return s
		}
	}
	room := maxW - font.MeasureString(face, prefix).Ceil()
	if p := render.FitText(face, l.Places[len(l.Places)-1], room); p != "" && p != "…" {
		return prefix + p
	}
	return l.Date
}

// placeForms lists the wordings for a match, longest first, without duplicates.
func placeForms(m places.Match, home string) []string {
	atHome := home != "" && strings.EqualFold(m.CountryCode, home)
	var forms []string
	switch m.Kind {
	case places.Antarctica:
		forms = []string{"Antarctica"}
	case places.None:
		return nil
	case places.City:
		if m.City == "" {
			return nil
		}
		useRegion := atHome && m.Region != "" && m.Region != m.City
		name, code := m.Country, m.CountryCode
		if useRegion {
			name, code = m.Region, letterCode(m.RegionCode)
		}
		if strings.EqualFold(m.City, name) {
			// A city-state: "Singapore, Singapore" says it twice.
			forms = []string{m.City}
		} else {
			forms = []string{join(m.City, name), join(m.City, code), name}
		}
	case places.Area:
		name, code := m.Country, m.CountryCode
		if atHome && m.Region != "" {
			name, code = m.Region, letterCode(m.RegionCode)
		}
		forms = []string{name, code}
	}
	out := forms[:0]
	for _, f := range forms {
		if f != "" && !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// join returns "city, rest", or "" when rest is empty so the form is skipped.
func join(city, rest string) string {
	if rest == "" {
		return ""
	}
	return city + ", " + rest
}

// letterCode returns code when it is made of letters, else "": numeric
// GeoNames region codes aren't abbreviations anyone would recognise.
func letterCode(code string) string {
	if code == "" || strings.IndexFunc(code, func(r rune) bool { return !unicode.IsLetter(r) }) >= 0 {
		return ""
	}
	return code
}
