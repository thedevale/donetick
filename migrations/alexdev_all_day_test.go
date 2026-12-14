package migrations_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"
	_ "time/tzdata"

	chModel "donetick.com/core/internal/chore/model"
	"donetick.com/core/internal/database"
	uModel "donetick.com/core/internal/user/model"
	"donetick.com/core/migrations"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// fork alexdev: the migration marks as all-day only the chores due at exactly
// 23:59:59 local time, and changes nothing else.
func TestMarkLegacyAllDay(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "legacy.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migration(db); err != nil {
		t.Fatal(err)
	}
	saved := time.Local
	time.Local = time.UTC // the server zone is the last resort only
	t.Cleanup(func() { time.Local = saved })

	if err := db.Create(&uModel.User{ID: 1, Username: "alex", Timezone: "Europe/Rome"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&uModel.User{ID: 2, Username: "kenji", Timezone: "Asia/Tokyo"}).Error; err != nil {
		t.Fatal(err)
	}
	rome := &chModel.FrequencyMetadata{Timezone: "Europe/Rome", Time: "2026-12-16T23:59:59+01:00"}
	at := func(s string) *time.Time { v, _ := time.Parse(time.RFC3339, s); return &v }
	chores := []struct {
		name   string
		chore  chModel.Chore
		allDay bool
	}{
		{"winter end of day in Rome", chModel.Chore{NextDueDate: at("2026-12-16T22:59:59Z"), FrequencyMetadataV2: rome, CreatedBy: 1}, true},
		{"summer end of day in Rome", chModel.Chore{NextDueDate: at("2026-06-16T21:59:59Z"), FrequencyMetadataV2: rome, CreatedBy: 1}, true},
		{"no time zone stored: the creator's", chModel.Chore{NextDueDate: at("2026-12-16T22:59:59Z"), CreatedBy: 1}, true},
		{"creator in Tokyo", chModel.Chore{NextDueDate: at("2026-12-16T14:59:59Z"), CreatedBy: 2}, true},
		{"23:59:59 UTC is not the end of a Rome day", chModel.Chore{NextDueDate: at("2026-12-16T23:59:59Z"), FrequencyMetadataV2: rome, CreatedBy: 1}, false},
		{"09:00", chModel.Chore{NextDueDate: at("2026-12-16T08:00:00Z"), FrequencyMetadataV2: rome, CreatedBy: 1}, false},
		{"23:59:00", chModel.Chore{NextDueDate: at("2026-12-16T22:59:00Z"), FrequencyMetadataV2: rome, CreatedBy: 1}, false},
		{"no due date", chModel.Chore{CreatedBy: 1}, false},
	}
	for i := range chores {
		chores[i].chore.Name = chores[i].name
		chores[i].chore.CircleID = 1
		if err := db.Create(&chores[i].chore).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := (migrations.MarkLegacyAllDay20261214{}).Up(context.Background(), db); err != nil {
		t.Fatalf("Up: %v", err)
	}
	for _, c := range chores {
		var got chModel.Chore
		if err := db.First(&got, c.chore.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.AllDay != c.allDay {
			t.Errorf("%s: allDay = %v, want %v", c.name, got.AllDay, c.allDay)
		}
		if (got.NextDueDate == nil) != (c.chore.NextDueDate == nil) ||
			(got.NextDueDate != nil && !got.NextDueDate.Equal(*c.chore.NextDueDate)) {
			t.Errorf("%s: due date changed from %v to %v", c.name, c.chore.NextDueDate, got.NextDueDate)
		}
		if c.chore.FrequencyMetadataV2 != nil && (got.FrequencyMetadataV2 == nil || got.FrequencyMetadataV2.Time != c.chore.FrequencyMetadataV2.Time) {
			t.Errorf("%s: recurrence details changed", c.name)
		}
	}

	// Running it again changes nothing.
	if err := (migrations.MarkLegacyAllDay20261214{}).Up(context.Background(), db); err != nil {
		t.Fatalf("second Up: %v", err)
	}
}
