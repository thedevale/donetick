package model

import (
	"time"
)

// All-day chores (fork alexdev).
//
// An all-day chore is due on a calendar day, not at a moment. It is stored the
// way the apps already store a due date without a time: at 23:59:59 local time
// of that day, in the chore's time zone. Overdue checks, sorting, filters and
// reminders therefore keep working unchanged, and AllDay only tells clients and
// the calendar feed to show the day rather than the time.
//
// The local day is always worked out in a time zone, never by reading the date
// off the UTC timestamp: 23:59:59 in Rome is 22:59:59Z in winter and 21:59:59Z
// in summer, and other zones can even fall on the next UTC day.

const (
	endOfDayHour   = 23
	endOfDayMinute = 59
	endOfDaySecond = 59
)

// DateOnlyLayout is the layout of a due date given without a time.
const DateOnlyLayout = "2006-01-02"

// EndOfLocalDay returns 23:59:59 of the day t falls on in loc.
func EndOfLocalDay(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), endOfDayHour, endOfDayMinute, endOfDaySecond, 0, loc)
}

// EndOfDate returns 23:59:59 of the calendar date day in loc. Only the year,
// month and day of day are used.
func EndOfDate(day time.Time, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), endOfDayHour, endOfDayMinute, endOfDaySecond, 0, loc)
}

// IsEndOfLocalDay reports whether t is 23:59:59 local time in loc, the stamp
// clients have always used for "a day, no time". Sub-second parts are ignored.
func IsEndOfLocalDay(t time.Time, loc *time.Location) bool {
	local := t.In(loc)
	return local.Hour() == endOfDayHour && local.Minute() == endOfDayMinute && local.Second() == endOfDaySecond
}

// ResolveLocation returns the first of names that is a loadable IANA time zone,
// and the server's local zone (the TZ of the container) when none is.
func ResolveLocation(names ...string) *time.Location {
	for _, name := range names {
		if name == "" {
			continue
		}
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return time.Local
}

// Timezone returns the IANA time zone the chore's schedule is stored with, or
// an empty string.
func (c *Chore) Timezone() string {
	if c == nil || c.FrequencyMetadataV2 == nil {
		return ""
	}
	return c.FrequencyMetadataV2.Timezone
}

// AllDayLocation is the zone that decides which calendar day an all-day chore
// belongs to: the chore's own time zone, then fallbacks (usually the user's
// time zone), then the server's local zone.
func (c *Chore) AllDayLocation(fallbacks ...string) *time.Location {
	return ResolveLocation(append([]string{c.Timezone()}, fallbacks...)...)
}
