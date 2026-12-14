package model

import (
	"testing"
	"time"
	_ "time/tzdata"
)

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return loc
}

func TestEndOfLocalDayUsesTheZoneNotUTC(t *testing.T) {
	rome := mustLocation(t, "Europe/Rome")
	tests := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		// 23:30Z on 15 Dec is already 16 Dec in Rome.
		{"late UTC evening is the next Rome day", time.Date(2026, 12, 15, 23, 30, 0, 0, time.UTC), time.Date(2026, 12, 16, 22, 59, 59, 0, time.UTC)},
		{"winter: 23:59:59 Rome is 22:59:59Z", time.Date(2026, 12, 16, 9, 0, 0, 0, rome), time.Date(2026, 12, 16, 22, 59, 59, 0, time.UTC)},
		{"summer: 23:59:59 Rome is 21:59:59Z", time.Date(2026, 6, 16, 9, 0, 0, 0, rome), time.Date(2026, 6, 16, 21, 59, 59, 0, time.UTC)},
		{"day DST starts (23 hours)", time.Date(2026, 3, 29, 1, 0, 0, 0, rome), time.Date(2026, 3, 29, 21, 59, 59, 0, time.UTC)},
		{"day DST ends (25 hours)", time.Date(2026, 10, 25, 1, 0, 0, 0, rome), time.Date(2026, 10, 25, 22, 59, 59, 0, time.UTC)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := EndOfLocalDay(test.in, rome)
			if !got.Equal(test.want) {
				t.Fatalf("EndOfLocalDay(%v) = %v, want %v", test.in, got.UTC(), test.want)
			}
		})
	}
}

func TestEndOfDate(t *testing.T) {
	rome := mustLocation(t, "Europe/Rome")
	day, _ := time.Parse(DateOnlyLayout, "2026-12-16")
	if got, want := EndOfDate(day, rome), time.Date(2026, 12, 16, 22, 59, 59, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("EndOfDate = %v, want %v", got.UTC(), want)
	}
	tokyo := mustLocation(t, "Asia/Tokyo")
	if got, want := EndOfDate(day, tokyo), time.Date(2026, 12, 16, 14, 59, 59, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("EndOfDate Tokyo = %v, want %v", got.UTC(), want)
	}
}

func TestIsEndOfLocalDayOnlyMatches235959(t *testing.T) {
	rome := mustLocation(t, "Europe/Rome")
	tests := []struct {
		in   time.Time
		want bool
	}{
		{time.Date(2026, 12, 16, 22, 59, 59, 0, time.UTC), true},           // winter
		{time.Date(2026, 6, 16, 21, 59, 59, 0, time.UTC), true},            // summer
		{time.Date(2026, 6, 16, 22, 59, 59, 0, time.UTC), false},           // 00:59:59 Rome in summer
		{time.Date(2026, 12, 16, 22, 59, 59, 999_000_000, time.UTC), true}, // milliseconds from JS clients
		{time.Date(2026, 12, 16, 22, 59, 0, 0, time.UTC), false},           // 23:59:00
		{time.Date(2026, 12, 16, 23, 0, 0, 0, time.UTC), false},            // midnight
		{time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC), false},             // 09:00
		{time.Date(2026, 12, 16, 23, 59, 59, 0, time.UTC), false},          // 23:59:59 UTC is not 23:59:59 in Rome
	}
	for _, test := range tests {
		if got := IsEndOfLocalDay(test.in, rome); got != test.want {
			t.Errorf("IsEndOfLocalDay(%v) = %v, want %v", test.in, got, test.want)
		}
	}
}

func TestResolveLocationFallbacks(t *testing.T) {
	if got := ResolveLocation("", "Not/AZone", "Europe/Rome"); got.String() != "Europe/Rome" {
		t.Fatalf("ResolveLocation skipped to %v, want Europe/Rome", got)
	}
	if got := ResolveLocation("", ""); got != time.Local {
		t.Fatalf("ResolveLocation with nothing = %v, want time.Local", got)
	}
	chore := Chore{FrequencyMetadataV2: &FrequencyMetadata{Timezone: "Asia/Tokyo"}}
	if got := chore.AllDayLocation("Europe/Rome"); got.String() != "Asia/Tokyo" {
		t.Fatalf("chore time zone must win over the user's, got %v", got)
	}
	if got := (&Chore{}).AllDayLocation("Europe/Rome"); got.String() != "Europe/Rome" {
		t.Fatalf("user time zone is the fallback, got %v", got)
	}
}
