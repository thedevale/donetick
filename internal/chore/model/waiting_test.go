package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/stretchr/testify/require"
)

// The same cases are in tests/waiting.test.mjs of the app: both must agree.
func TestWaitingAcrossDaysAndDueDates(t *testing.T) {
	rome, err := time.LoadLocation("Europe/Rome")
	require.NoError(t, err)
	at := func(value string) time.Time {
		parsed, err := time.ParseInLocation("2006-01-02 15:04:05", value, rome)
		require.NoError(t, err)
		return parsed.UTC()
	}
	for _, tc := range []struct {
		name            string
		since, until    string
		dueThen, dueNow string
		now             string
		active          bool
		returns         string
	}{
		{"a second before midnight", "2026-12-31 18:00:00", "2027-01-04", "", "", "2027-01-03 23:59:59", true, "2027-01-04"},
		{"midnight in Rome", "2026-12-31 18:00:00", "2027-01-04", "", "", "2027-01-04 00:00:00", false, "2027-01-04"},
		{"clocks go forward", "2027-03-27 12:00:00", "2027-03-29", "", "", "2027-03-28 23:59:59", true, "2027-03-29"},
		{"clocks have gone forward", "2027-03-27 12:00:00", "2027-03-29", "", "", "2027-03-29 00:00:00", false, "2027-03-29"},
		{"due before the return, day before", "2026-12-31 18:00:00", "2027-01-10", "2027-01-05 23:59:59", "2027-01-05 23:59:59", "2027-01-04 23:59:59", true, "2027-01-05"},
		{"due before the return, that day", "2026-12-31 18:00:00", "2027-01-10", "2027-01-05 23:59:59", "2027-01-05 23:59:59", "2027-01-05 00:00:00", false, "2027-01-05"},
		{"due after the return", "2026-12-31 18:00:00", "2027-01-04", "2027-01-05 23:59:59", "2027-01-05 23:59:59", "2027-01-03 12:00:00", true, "2027-01-04"},
		{"due today, still today", "2026-12-31 18:00:00", "2027-01-04", "2026-12-31 23:59:59", "2026-12-31 23:59:59", "2026-12-31 23:00:00", true, "2027-01-01"},
		{"due today, once passed", "2026-12-31 18:00:00", "2027-01-04", "2026-12-31 23:59:59", "2026-12-31 23:59:59", "2027-01-01 00:00:00", false, "2027-01-01"},
		{"already overdue", "2026-12-31 18:00:00", "2027-01-04", "2026-12-20 23:59:59", "2026-12-20 23:59:59", "2027-01-02 12:00:00", true, "2027-01-04"},
		{"due date moved to the past meanwhile", "2026-12-31 18:00:00", "2027-01-10", "2027-01-08 23:59:59", "2026-12-30 23:59:59", "2027-01-02 12:00:00", false, "2026-12-31"},
		{"due date moved later meanwhile", "2026-12-31 18:00:00", "2027-01-10", "2027-01-02 23:59:59", "2027-01-20 23:59:59", "2027-01-05 12:00:00", true, "2027-01-10"},
		{"no day, a year later", "2026-12-31 18:00:00", "", "", "", "2027-12-31 18:00:00", true, ""},
		{"no day, before its due date", "2026-12-31 18:00:00", "", "2027-01-05 23:59:59", "2027-01-05 23:59:59", "2027-01-04 23:59:59", true, "2027-01-05"},
		{"no day, on its due date", "2026-12-31 18:00:00", "", "2027-01-05 23:59:59", "2027-01-05 23:59:59", "2027-01-05 00:00:00", false, "2027-01-05"},
		{"no day, already overdue", "2026-12-31 18:00:00", "", "2026-12-20 23:59:59", "2026-12-20 23:59:59", "2027-02-02 12:00:00", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &Waiting{Until: tc.until, Since: at(tc.since)}
			var due *time.Time
			if tc.dueThen != "" {
				then, now := at(tc.dueThen), at(tc.dueNow)
				w.Due, due = &then, &now
			}
			require.Equal(t, tc.active, w.Active(due, at(tc.now), rome))
			require.Equal(t, tc.returns, w.ReturnDay(due, rome))
		})
	}
	require.False(t, (*Waiting)(nil).Active(nil, time.Now(), rome))
}

func TestCheckWaiting(t *testing.T) {
	until, awaited, err := CheckWaiting(" 2027-01-04 ", " the client ", "2026-12-31")
	require.NoError(t, err)
	require.Equal(t, []string{"2027-01-04", "the client"}, []string{until, awaited})
	until, _, err = CheckWaiting(" ", "", "2026-12-31")
	require.NoError(t, err, "no date")
	require.Empty(t, until)
	for _, bad := range [][2]string{{"2026-12-31", ""}, {"2026-12-30", ""}, {"2027-02-30", ""}, {"2027-01-04", strings.Repeat("x", 201)}, {"2027-01-04", "a\x00b"}} {
		_, _, err := CheckWaiting(bad[0], bad[1], "2026-12-31")
		require.Error(t, err, bad)
	}
}

// The wait lives in the settings' column but never shows up as a setting.
func TestWaitingIsStoredWithTheSettings(t *testing.T) {
	settings := &NotificationMetadata{Templates: []*NotificationTemplate{{Value: -1, Unit: "d"}}}
	held := settings.WithWaiting(&Waiting{Until: "2027-01-04", For: "the client"})
	require.Nil(t, settings.Waiting, "the original is left alone")
	value, err := held.Value()
	require.NoError(t, err)
	require.Contains(t, string(value.([]byte)), `"waiting":{"until":"2027-01-04"`)
	var back NotificationMetadata
	require.NoError(t, back.Scan(value))
	require.Equal(t, held, &back)

	data, err := json.Marshal(Chore{NotificationMetadataV2: held})
	require.NoError(t, err)
	var shown map[string]any
	require.NoError(t, json.Unmarshal(data, &shown))
	require.Equal(t, "the client", shown["waiting"].(map[string]any)["for"])
	require.NotContains(t, shown["notificationMetadata"], "waiting")

	require.Equal(t, settings, held.WithWaiting(nil))
	require.Nil(t, (*NotificationMetadata)(nil).WithWaiting(&Waiting{Bare: true}).WithWaiting(nil))
	added := &NotificationMetadata{DueDate: true, Waiting: &Waiting{Bare: true}}
	require.NotNil(t, added.WithWaiting(nil), "reminders set during the wait stay")
}
