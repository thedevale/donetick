package model

// fork alexdev: "Waiting". A chore that depends on somebody else is put aside
// until a day, when it comes back by itself, or with no day until somebody
// takes it back. Nothing is scheduled: whether it is
// still waiting is worked out from the dates each time, so it is right across
// midnight and after a restart. The due date is never changed.
//
// It is stored inside the notification_meta_v2 JSON of the chore, under
// "waiting", so it needs no column of its own and an older version just
// ignores it. In the API it is a field of the chore, never of
// notificationMetadata. The app works out the same in src/utils/Waiting.js.

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxWaitingFor = 200

type Waiting struct {
	Until string    `json:"until"`         // YYYY-MM-DD: the day the chore comes back, "" for no day
	For   string    `json:"for,omitempty"` // who or what is awaited
	Since time.Time `json:"since"`         // when the wait began; changing it keeps this
	// What the chore looked like when it was put aside.
	Due     *time.Time `json:"due,omitempty"`
	Planned string     `json:"planned,omitempty"`
	Paused  bool       `json:"paused,omitempty"` // it was in progress: cancelling resumes it
	Bare    bool       `json:"bare,omitempty"`   // it had no notification settings: cancelling leaves none
}

// CheckWaiting validates and cleans what a request asks for. today is the
// user's local day.
func CheckWaiting(until, awaited, today string) (string, string, error) {
	until, awaited = strings.TrimSpace(until), strings.TrimSpace(awaited)
	if until != "" {
		if _, err := time.Parse(DateOnlyLayout, until); err != nil {
			return "", "", errors.New("until must be a date in the form YYYY-MM-DD, or empty for no date")
		}
		if until <= today {
			return "", "", errors.New("until must be a day after today")
		}
	}
	if utf8.RuneCountInString(awaited) > MaxWaitingFor {
		return "", "", errors.New("for can be at most 200 characters")
	}
	if hasControl(awaited, false) {
		return "", "", errors.New("for cannot contain control characters")
	}
	return until, awaited, nil
}

// dueReturn is the moment the due date brings the chore back, or nil. A due
// date on a later day than the one the wait began does it as that day starts,
// one on the same day (or moved to the past since) once it has passed. A chore
// put aside when it was already overdue stays aside.
func (w *Waiting) dueReturn(due *time.Time, loc *time.Location) *time.Time {
	if due == nil {
		return nil
	}
	if w.Due != nil && w.Due.Equal(*due) && !due.After(w.Since) {
		return nil
	}
	local := due.In(loc)
	if local.Format(DateOnlyLayout) > w.Since.In(loc).Format(DateOnlyLayout) {
		start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		return &start
	}
	passed := local.Add(time.Second)
	return &passed
}

// ReturnDay is the day the chore comes back: the one chosen, or an earlier one
// its due date asks for. It is "" when nothing but the user brings it back.
func (w *Waiting) ReturnDay(due *time.Time, loc *time.Location) string {
	if at := w.dueReturn(due, loc); at != nil {
		if day := at.In(loc).Format(DateOnlyLayout); w.Until == "" || day < w.Until {
			return day
		}
	}
	return w.Until
}

// Active reports whether the chore is still put aside.
func (w *Waiting) Active(due *time.Time, now time.Time, loc *time.Location) bool {
	if w == nil || (w.Until != "" && now.In(loc).Format(DateOnlyLayout) >= w.Until) {
		return false
	}
	at := w.dueReturn(due, loc)
	return at == nil || now.Before(*at)
}

// Replanned reports whether, since it was put aside, the chore was planned for
// a day still to come: that day counts, not the return.
func (w *Waiting) Replanned(planned *string, today string) bool {
	return planned != nil && *planned > today && *planned != w.Planned
}

// Waiting returns what the chore is waiting for, or nil. It stays after the
// return, as the mark of a chore that came back, until the chore is started,
// completed or the mark is taken off.
func (c *Chore) Waiting() *Waiting {
	if c == nil {
		return nil
	}
	return c.NotificationMetadataV2.waiting()
}

// IsWaiting reports whether the chore is put aside now.
func (c *Chore) IsWaiting(now time.Time, timezone string) bool {
	return c.Waiting().Active(c.NextDueDate, now, c.AllDayLocation(timezone))
}

func (n *NotificationMetadata) waiting() *Waiting {
	if n == nil {
		return nil
	}
	return n.Waiting
}

// WithWaiting returns a copy of the settings carrying w, or without a wait
// when w is nil: nil settings that only held a wait go back to nil.
func (n *NotificationMetadata) WithWaiting(w *Waiting) *NotificationMetadata {
	old := n.waiting()
	if w == nil && (n == nil || (old != nil && old.Bare && n.isEmpty())) {
		return nil
	}
	next := NotificationMetadata{}
	if n != nil {
		next = *n
	}
	next.Waiting = w
	return &next
}

func (n *NotificationMetadata) isEmpty() bool {
	return !n.DueDate && !n.Completion && !n.Nagging && !n.PreDue && !n.CircleGroup &&
		n.CircleGroupID == nil && len(n.Templates) == 0 && len(n.Outcomes) == 0
}

// storedNotificationMetadata is the JSON of the column: the settings and, next
// to them, the wait and the outcomes the API never shows or accepts there.
type storedNotificationMetadata struct {
	*notificationSettings
	Waiting  *Waiting  `json:"waiting,omitempty"`
	Outcomes []Outcome `json:"outcomes,omitempty"`
}

type notificationSettings NotificationMetadata

func (n NotificationMetadata) store() ([]byte, error) {
	return json.Marshal(storedNotificationMetadata{(*notificationSettings)(&n), n.Waiting, n.Outcomes})
}

func (n *NotificationMetadata) load(data []byte) error {
	stored := storedNotificationMetadata{notificationSettings: (*notificationSettings)(n)}
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	n.Waiting, n.Outcomes = stored.Waiting, stored.Outcomes
	return nil
}
