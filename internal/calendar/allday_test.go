package calendar

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	chModel "donetick.com/core/internal/chore/model"
)

// fork alexdev: all-day chores are whole-day events, every event is
// transparent, and UIDs do not change.
func TestBuildICalFeed_AllDay(t *testing.T) {
	winter := time.Date(2026, 12, 16, 22, 59, 59, 0, time.UTC) // 23:59:59 in Rome
	summer := time.Date(2026, 6, 30, 21, 59, 59, 0, time.UTC)  // 23:59:59 in Rome
	timed := time.Date(2026, 12, 18, 12, 30, 0, 0, time.UTC)   // 13:30 in Rome
	newYear := time.Date(2026, 12, 31, 22, 59, 59, 0, time.UTC)
	chores := []*chModel.Chore{
		{ID: 1, Name: "Winter", NextDueDate: &winter, AllDay: true, FrequencyMetadataV2: &chModel.FrequencyMetadata{Timezone: "Europe/Rome"}},
		{ID: 2, Name: "Summer", NextDueDate: &summer, AllDay: true}, // no stored zone: the user's
		{ID: 3, Name: "Timed", NextDueDate: &timed},
		{ID: 4, Name: "No due date", AllDay: true},
		{ID: 5, Name: "New year", NextDueDate: &newYear, AllDay: true},
	}
	feed := buildICalFeed(chores, "Alex", "Europe/Rome")

	events := strings.Split(feed, "BEGIN:VEVENT\r\n")[1:]
	if len(events) != 4 {
		t.Fatalf("got %d events, want 4 (the chore without a due date has none)", len(events))
	}
	want := map[string][]string{
		"UID:chore-1@donetick": {"DTSTART;VALUE=DATE:20261216\r\n", "DTEND;VALUE=DATE:20261217\r\n"},
		"UID:chore-2@donetick": {"DTSTART;VALUE=DATE:20260630\r\n", "DTEND;VALUE=DATE:20260701\r\n"},
		"UID:chore-3@donetick": {"DTSTART:20261218T123000Z\r\n", "DTEND:20261218T133000Z\r\n"},
		"UID:chore-5@donetick": {"DTSTART;VALUE=DATE:20261231\r\n", "DTEND;VALUE=DATE:20270101\r\n"},
	}
	for _, event := range events {
		uid := event[:strings.Index(event, "\r\n")]
		lines, ok := want[uid]
		if !ok {
			t.Fatalf("unexpected event %q", uid)
		}
		for _, line := range lines {
			if !strings.Contains(event, line) {
				t.Errorf("%s: missing %q in\n%s", uid, line, event)
			}
		}
		if !strings.Contains(event, "TRANSP:TRANSPARENT\r\n") {
			t.Errorf("%s: not transparent", uid)
		}
		if strings.Count(event, "DTSTART") != 1 || strings.Count(event, "DTEND") != 1 {
			t.Errorf("%s: DTSTART/DTEND repeated", uid)
		}
		if strings.Contains(uid, "chore-1") && strings.Contains(event, "T225959Z") {
			t.Errorf("all-day event still carries a time: %s", event)
		}
	}
	if strings.Count(feed, "BEGIN:VEVENT") != strings.Count(feed, "END:VEVENT") {
		t.Fatal("unbalanced VEVENT")
	}
}
