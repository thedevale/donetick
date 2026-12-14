package migrations

import (
	"context"
	"encoding/json"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"donetick.com/core/logging"
	"gorm.io/gorm"
)

// MarkLegacyAllDay20261214 (fork alexdev) marks as all-day the chores that
// were saved before the all_day column existed with a due date at exactly
// 23:59:59 local time: the stamp the web app and MCP clients used for "a day,
// no time". Local time is the chore's own time zone, then its creator's, then
// the server's. Only the new all_day column is written: due dates, recurrence
// details and every other time of day are left as they are.
type MarkLegacyAllDay20261214 struct{}

func (m MarkLegacyAllDay20261214) ID() string {
	return "20261214_alexdev_mark_legacy_all_day"
}

func (m MarkLegacyAllDay20261214) Description() string {
	return `Mark chores due at 23:59:59 local time as all-day (fork alexdev).`
}

func (m MarkLegacyAllDay20261214) Down(ctx context.Context, db *gorm.DB) error {
	// No-op: Up only sets a column the upstream code ignores.
	return nil
}

func (m MarkLegacyAllDay20261214) Up(ctx context.Context, db *gorm.DB) error {
	log := logging.FromContext(ctx)

	type chore struct {
		ID          int        `gorm:"column:id"`
		NextDueDate *time.Time `gorm:"column:next_due_date"`
		Metadata    []byte     `gorm:"column:frequency_meta_v2"`
		CreatedBy   int        `gorm:"column:created_by"`
	}
	type user struct {
		ID       int    `gorm:"column:id"`
		Timezone string `gorm:"column:timezone"`
	}

	if !db.Migrator().HasColumn("chores", "all_day") {
		log.Info("Column all_day does not exist, skipping migration")
		return nil
	}

	var users []user
	if err := db.Table("users").Select("id, timezone").Find(&users).Error; err != nil {
		return err
	}
	userTimezones := make(map[int]string, len(users))
	for _, u := range users {
		userTimezones[u.ID] = u.Timezone
	}

	var chores []chore
	if err := db.Table("chores").
		Select("id, next_due_date, frequency_meta_v2, created_by").
		Where("next_due_date IS NOT NULL AND (all_day IS NULL OR all_day = ?)", false).
		Find(&chores).Error; err != nil {
		return err
	}

	var ids []int
	for _, ch := range chores {
		var metadata struct {
			Timezone string `json:"timezone"`
		}
		if len(ch.Metadata) > 0 {
			_ = json.Unmarshal(ch.Metadata, &metadata)
		}
		loc := chModel.ResolveLocation(metadata.Timezone, userTimezones[ch.CreatedBy])
		if chModel.IsEndOfLocalDay(*ch.NextDueDate, loc) {
			ids = append(ids, ch.ID)
		}
	}

	if len(ids) > 0 {
		if err := db.Table("chores").Where("id IN ?", ids).Update("all_day", true).Error; err != nil {
			return err
		}
	}
	log.Infof("Marked %d of %d chores with a due date as all-day", len(ids), len(chores))
	return nil
}

func init() {
	Register(MarkLegacyAllDay20261214{})
}
