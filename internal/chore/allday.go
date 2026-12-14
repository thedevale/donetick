package chore

import (
	"errors"
	"time"

	chModel "donetick.com/core/internal/chore/model"
)

// All-day handling of requests (fork alexdev). See chore/model/allday.go for
// how an all-day chore is stored.

var (
	errAllDayDateNeedsAllDay = errors.New("nextDueDate without a time (YYYY-MM-DD) makes the chore all-day: drop allDay=false, or give a timestamp for a chore due at a time")
	errAllDayHourly          = errors.New("an all-day chore cannot repeat every few hours: choose another unit or give the chore a time")
)

// allDayInput is what a request says about the due date of a chore.
type allDayInput struct {
	requested *bool          // allDay as sent, nil when left out
	day       *time.Time     // nextDueDate given as a calendar date (YYYY-MM-DD)
	due       *time.Time     // the due date the chore will have, nil for none
	dueGiven  bool           // the request gave a new due date (timestamp)
	previous  bool           // AllDay of the chore being updated
	loc       *time.Location // zone that decides the local day
	hourly    bool           // the chore repeats every N hours
}

// resolveAllDay decides whether the chore is all-day and returns its due date,
// moved to 23:59:59 local time when it is. A due date given as a timestamp,
// without allDay, is all-day only when it is exactly 23:59:59 local time: the
// stamp the web app and MCP clients have always used for "no time". Any other
// time stays a timed chore.
func resolveAllDay(in allDayInput) (bool, *time.Time, error) {
	allDay := false
	due := in.due
	switch {
	case in.day != nil:
		if in.requested != nil && !*in.requested {
			return false, nil, errAllDayDateNeedsAllDay
		}
		end := chModel.EndOfDate(*in.day, in.loc).UTC()
		return checkHourly(true, &end, in.hourly)
	case due == nil:
		// Nothing to be all-day about: a chore without a due date is neither.
		return false, nil, nil
	case in.requested != nil:
		allDay = *in.requested
	case in.dueGiven:
		allDay = chModel.IsEndOfLocalDay(*due, in.loc)
	default:
		allDay = in.previous
	}
	if allDay {
		end := chModel.EndOfLocalDay(*due, in.loc).UTC()
		due = &end
	}
	return checkHourly(allDay, due, in.hourly)
}

func checkHourly(allDay bool, due *time.Time, hourly bool) (bool, *time.Time, error) {
	if allDay && hourly {
		return false, nil, errAllDayHourly
	}
	return allDay, due, nil
}

// isHourly reports whether a recurrence repeats every N hours.
func isHourly(frequencyType chModel.FrequencyType, metadata *chModel.FrequencyMetadata) bool {
	return frequencyType == chModel.FrequencyTypeInterval && metadata != nil && metadata.Unit != nil && *metadata.Unit == "hours"
}

// allDayLocation returns the zone of an all-day chore: the time zone of its
// schedule, then the user's, then the server's.
func allDayLocation(metadata *chModel.FrequencyMetadata, userTimezone string) *time.Location {
	chore := chModel.Chore{FrequencyMetadataV2: metadata}
	return chore.AllDayLocation(userTimezone)
}

// withAllDayTimezone returns metadata with its timezone set to loc when it has
// none, so the scheduler later works out the same local days as this request
// did. Metadata that already names a zone is returned unchanged.
func withAllDayTimezone(metadata *chModel.FrequencyMetadata, loc *time.Location) *chModel.FrequencyMetadata {
	if metadata != nil && metadata.Timezone != "" {
		return metadata
	}
	updated := chModel.FrequencyMetadata{}
	if metadata != nil {
		updated = *metadata
	}
	name := loc.String()
	if loc == time.Local {
		// "Local" means nothing to a client; store the real name when the
		// server knows it (TZ=Europe/Rome in the container), otherwise leave
		// the scheduler on its own fallback to the local zone.
		if name = localZoneName(); name == "" {
			return metadata
		}
	}
	updated.Timezone = name
	return &updated
}

// localZoneName returns the IANA name of the server's zone, from TZ.
func localZoneName() string {
	name := time.Local.String()
	if name == "Local" {
		return ""
	}
	return name
}

// normalizeAllDayDue puts a due date chosen by a client for an all-day chore
// (on skip, completion or reschedule) at 23:59:59 local time of its day.
func normalizeAllDayDue(chore *chModel.Chore, due *time.Time, userTimezone string) *time.Time {
	if due == nil || !chore.AllDay {
		return due
	}
	end := chModel.EndOfLocalDay(*due, chore.AllDayLocation(userTimezone)).UTC()
	return &end
}
