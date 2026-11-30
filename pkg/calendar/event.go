// Package calendar reads calendar events from ICS feeds.
package calendar

import "time"

// Event is one calendar event, or one instance of a recurring event.
type Event struct {
	Title  string
	Start  time.Time // in the display location
	End    time.Time // exclusive; all-day events end at midnight of the day after
	AllDay bool
}
