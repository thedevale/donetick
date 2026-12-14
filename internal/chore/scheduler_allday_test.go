package chore

import (
	"context"
	"testing"
	"time"
	_ "time/tzdata"

	chModel "donetick.com/core/internal/chore/model"
)

// fork alexdev: an all-day chore must stay on 23:59:59 local time of the day
// its recurrence lands on, through every kind of recurrence and through the
// Europe/Rome daylight saving changes (29 March and 25 October 2026).

func romeLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatalf("load Europe/Rome: %v", err)
	}
	return loc
}

func TestScheduleNextDueDateAllDay(t *testing.T) {
	rome := romeLocation(t)
	end := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 23, 59, 59, 0, rome)
	}
	str := func(s string) *string { return &s }
	intp := func(i int) *int { return &i }
	allMonths := []*string{}
	for m := time.January; m <= time.December; m++ {
		allMonths = append(allMonths, str(m.String()))
	}
	metadata := func(time string) *chModel.FrequencyMetadata {
		return &chModel.FrequencyMetadata{Timezone: "Europe/Rome", Time: time}
	}

	tests := []struct {
		name      string
		chore     chModel.Chore
		completed time.Time
		want      time.Time
	}{
		{
			name:  "daily into the day DST starts",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDaily, FrequencyMetadataV2: metadata("")},
			want:  end(2026, 3, 29), completed: end(2026, 3, 28),
		},
		{
			name:  "daily into the day DST ends",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDaily, FrequencyMetadataV2: metadata("")},
			want:  end(2026, 10, 25), completed: end(2026, 10, 24),
		},
		{
			name:  "weekly across the end of DST",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeWeekly, FrequencyMetadataV2: metadata("2026-10-20T23:59:59+02:00")},
			want:  end(2026, 10, 27), completed: end(2026, 10, 20),
		},
		{
			name:  "monthly across the start of DST",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeMonthly, FrequencyMetadataV2: metadata("")},
			want:  end(2026, 4, 15), completed: end(2026, 3, 15),
		},
		{
			name:  "yearly, legacy time in summer offset",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeYearly, FrequencyMetadataV2: metadata("2027-05-01T23:59:59+02:00")},
			want:  end(2027, 5, 1), completed: end(2026, 5, 1),
		},
		{
			name: "every 2 weeks across the end of DST",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeInterval, Frequency: 2,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Unit: str("weeks"), Timezone: "Europe/Rome", Time: "2026-10-16T23:59:59+02:00"}},
			want: end(2026, 10, 30), completed: end(2026, 10, 16),
		},
		{
			name: "every 3 days across the start of DST",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeInterval, Frequency: 3,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Unit: str("days"), Timezone: "Europe/Rome", Time: "2026-03-27T23:59:59+01:00"}},
			want: end(2026, 3, 30), completed: end(2026, 3, 27),
		},
		{
			name: "first Monday of the month",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDayOfTheWeek,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Days: []*string{str("monday")}, WeekPattern: weekPattern(chModel.WeekPatternWeekOfMonth),
					Occurrences: []*int{intp(1)}, Timezone: "Europe/Rome", Time: "2027-01-04T23:59:59+01:00"}},
			want: end(2027, 2, 1), completed: end(2027, 1, 4),
		},
		{
			name: "last Sunday of the month, from the day DST starts",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDayOfTheWeek,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Days: []*string{str("sunday")}, WeekPattern: weekPattern(chModel.WeekPatternWeekOfMonth),
					Occurrences: []*int{intp(-1)}, Timezone: "Europe/Rome", Time: "2026-03-29T23:59:59+02:00"}},
			want: end(2026, 4, 26), completed: end(2026, 3, 29),
		},
		{
			name: "last Sunday of the month, from the day DST ends",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDayOfTheWeek,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Days: []*string{str("sunday")}, WeekPattern: weekPattern(chModel.WeekPatternWeekOfMonth),
					Occurrences: []*int{intp(-1)}, Timezone: "Europe/Rome", Time: "2026-10-25T23:59:59+01:00"}},
			want: end(2026, 11, 29), completed: end(2026, 10, 25),
		},
		{
			name: "every Friday, ignoring a stale time of day in the details",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDayOfTheWeek,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Days: []*string{str("friday")}, Timezone: "Europe/Rome", Time: "2026-12-18T13:30:00+01:00"}},
			want: end(2026, 12, 25), completed: end(2026, 12, 18),
		},
		{
			name: "day 24 of every month, over the new year",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDayOfTheMonth, Frequency: 24,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Months: allMonths, Timezone: "Europe/Rome", Time: "2026-12-24T23:59:59+01:00"}},
			want: end(2027, 1, 24), completed: end(2026, 12, 24),
		},
		{
			name: "day 31 falls back to the last day of February",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDayOfTheMonth, Frequency: 31,
				FrequencyMetadataV2: &chModel.FrequencyMetadata{Months: allMonths, Timezone: "Europe/Rome", Time: "2027-01-31T23:59:59+01:00"}},
			want: end(2027, 2, 28), completed: end(2027, 1, 31),
		},
		{
			name:  "rolling daily counts from the completion day",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDaily, IsRolling: true, FrequencyMetadataV2: metadata("")},
			want:  end(2026, 10, 27), completed: time.Date(2026, 10, 26, 10, 0, 0, 0, rome),
		},
		{
			name:  "rolling daily completed just after midnight UTC is still the Rome day",
			chore: chModel.Chore{FrequencyType: chModel.FrequencyTypeDaily, IsRolling: true, FrequencyMetadataV2: metadata("")},
			// 23:30Z on 15 Dec is 00:30 on 16 Dec in Rome.
			want: end(2026, 12, 17), completed: time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			chore := test.chore
			chore.AllDay = true
			due := test.completed
			if !chore.IsRolling {
				chore.NextDueDate = &due
			} else {
				previous := end(2026, 1, 1)
				chore.NextDueDate = &previous
			}
			got, err := scheduleNextDueDate(context.Background(), &chore, test.completed)
			if err != nil {
				t.Fatalf("scheduleNextDueDate: %v", err)
			}
			if got == nil {
				t.Fatal("scheduleNextDueDate returned no date")
			}
			if !got.Equal(test.want) {
				t.Fatalf("next due = %v (%v in Rome), want %v", got.UTC(), got.In(rome), test.want)
			}
			if !chModel.IsEndOfLocalDay(*got, rome) {
				t.Fatalf("next due %v is not 23:59:59 in Rome", got.In(rome))
			}
			if !chore.AllDay {
				t.Fatal("scheduling must not change the chore")
			}
		})
	}
}

func weekPattern(p chModel.Weekpattern) *chModel.Weekpattern { return &p }

// A chore without a stored time zone (for example a once chore made through
// the API, later turned into a weekly one) follows the server's zone, not UTC:
// in UTC the summer stamp 21:59:59Z would stay at 21:59:59Z in winter, an hour
// before the end of the day.
func TestScheduleNextDueDateAllDayWithoutTimezoneUsesServerZone(t *testing.T) {
	rome := romeLocation(t)
	saved := time.Local
	time.Local = rome
	t.Cleanup(func() { time.Local = saved })

	due := time.Date(2026, 10, 20, 21, 59, 59, 0, time.UTC) // 23:59:59 CEST
	chore := chModel.Chore{FrequencyType: chModel.FrequencyTypeWeekly, AllDay: true, NextDueDate: &due}
	got, err := scheduleNextDueDate(context.Background(), &chore, due)
	if err != nil || got == nil {
		t.Fatalf("scheduleNextDueDate: %v %v", got, err)
	}
	want := time.Date(2026, 10, 27, 22, 59, 59, 0, time.UTC) // 23:59:59 CET
	if !got.Equal(want) {
		t.Fatalf("next due = %v, want %v", got.UTC(), want)
	}
}

// Timed chores keep the behaviour of upstream: same local time across DST.
func TestScheduleNextDueDateTimedChoreUnchanged(t *testing.T) {
	rome := romeLocation(t)
	due := time.Date(2026, 10, 20, 9, 0, 0, 0, rome)
	chore := chModel.Chore{FrequencyType: chModel.FrequencyTypeWeekly, NextDueDate: &due,
		FrequencyMetadataV2: &chModel.FrequencyMetadata{Timezone: "Europe/Rome", Time: "2026-10-20T09:00:00+02:00"}}
	got, err := scheduleNextDueDate(context.Background(), &chore, due)
	if err != nil || got == nil {
		t.Fatalf("scheduleNextDueDate: %v %v", got, err)
	}
	if want := time.Date(2026, 10, 27, 9, 0, 0, 0, rome); !got.Equal(want) {
		t.Fatalf("next due = %v, want %v", got.In(rome), want)
	}

	// 13:30 every two weeks, like "update Wallet every other Friday at 13:30".
	str := func(s string) *string { return &s }
	due = time.Date(2026, 12, 18, 13, 30, 0, 0, rome)
	chore = chModel.Chore{FrequencyType: chModel.FrequencyTypeInterval, Frequency: 2, NextDueDate: &due,
		FrequencyMetadataV2: &chModel.FrequencyMetadata{Unit: str("weeks"), Timezone: "Europe/Rome", Time: "2026-12-18T13:30:00+01:00"}}
	got, err = scheduleNextDueDate(context.Background(), &chore, due)
	if err != nil || got == nil {
		t.Fatalf("scheduleNextDueDate: %v %v", got, err)
	}
	if want := time.Date(2027, 1, 1, 13, 30, 0, 0, rome); !got.Equal(want) {
		t.Fatalf("next due = %v, want %v", got.In(rome), want)
	}
}

func TestResolveAllDay(t *testing.T) {
	rome := romeLocation(t)
	yes, no := true, false
	day := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	at := func(h, m, s int) *time.Time { v := time.Date(2026, 12, 16, h, m, s, 0, rome).UTC(); return &v }
	endOf16 := time.Date(2026, 12, 16, 22, 59, 59, 0, time.UTC)

	tests := []struct {
		name       string
		in         allDayInput
		wantAllDay bool
		wantDue    *time.Time
		wantErr    error
	}{
		{"a day without a time", allDayInput{day: &day, loc: rome}, true, &endOf16, nil},
		{"a day with allDay false is refused", allDayInput{day: &day, requested: &no, loc: rome}, false, nil, errAllDayDateNeedsAllDay},
		{"legacy 23:59:59 local", allDayInput{due: at(23, 59, 59), dueGiven: true, loc: rome}, true, &endOf16, nil},
		{"23:59:00 is a time", allDayInput{due: at(23, 59, 0), dueGiven: true, loc: rome}, false, at(23, 59, 0), nil},
		{"09:00 is a time", allDayInput{due: at(9, 0, 0), dueGiven: true, loc: rome}, false, at(9, 0, 0), nil},
		{"allDay true moves a time to the end of the day", allDayInput{due: at(9, 0, 0), dueGiven: true, requested: &yes, loc: rome}, true, &endOf16, nil},
		{"allDay false keeps 23:59:59 as a time", allDayInput{due: at(23, 59, 59), dueGiven: true, requested: &no, loc: rome}, false, at(23, 59, 59), nil},
		{"no due date is never all-day", allDayInput{requested: &yes, loc: rome}, false, nil, nil},
		{"untouched due date keeps the stored flag", allDayInput{due: at(23, 59, 59), previous: true, loc: rome}, true, &endOf16, nil},
		{"untouched due date keeps a timed chore timed", allDayInput{due: at(23, 59, 59), previous: false, loc: rome}, false, at(23, 59, 59), nil},
		{"hourly interval cannot be all-day", allDayInput{day: &day, loc: rome, hourly: true}, false, nil, errAllDayHourly},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			allDay, due, err := resolveAllDay(test.in)
			if err != test.wantErr {
				t.Fatalf("err = %v, want %v", err, test.wantErr)
			}
			if allDay != test.wantAllDay {
				t.Fatalf("allDay = %v, want %v", allDay, test.wantAllDay)
			}
			if (due == nil) != (test.wantDue == nil) || (due != nil && !due.Equal(*test.wantDue)) {
				t.Fatalf("due = %v, want %v", due, test.wantDue)
			}
		})
	}
}
