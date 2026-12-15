package model

// fork alexdev: chore groups — expandable groups of independent chores. A
// group only gathers chores for display: each chore keeps its own id,
// history, dates, priority, source, actions, recurrence and completion.

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxGroupName = 120
	MaxGroupKey  = 255
)

// ChoreGroup is a named group of chores of a circle. GroupKey is the stable
// key integrations use to put their chores in the same group on every sync;
// manual groups have none.
type ChoreGroup struct {
	ID        int       `json:"id" gorm:"primaryKey"`
	CircleID  int       `json:"circleId" gorm:"column:circle_id;not null;index;uniqueIndex:idx_chore_groups_key,priority:1"`
	ProjectID *int      `json:"projectId" gorm:"column:project_id;index"`
	Name      string    `json:"name" gorm:"column:name;size:120;not null"`
	GroupKey  *string   `json:"groupKey" gorm:"column:group_key;size:255;uniqueIndex:idx_chore_groups_key,priority:2"`
	Position  int       `json:"position" gorm:"column:position;not null;default:0"`
	CreatedBy int       `json:"createdBy" gorm:"column:created_by"`
	CreatedAt time.Time `json:"createdAt" gorm:"column:created_at"`
	UpdatedAt time.Time `json:"updatedAt" gorm:"column:updated_at"`
}

func (ChoreGroup) TableName() string { return "chore_groups" }

// CleanGroupName trims a group name and checks it.
func CleanGroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("the group name is required")
	}
	if err := checkText("group name", name, MaxGroupName); err != nil {
		return "", err
	}
	return name, nil
}

// CleanGroupKey trims a group key and checks it; "" means no key.
func CleanGroupKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if utf8.RuneCountInString(key) > MaxGroupKey {
		return "", errors.New("groupKey can be at most 255 characters")
	}
	if hasControl(key, false) {
		return "", errors.New("groupKey cannot contain control characters")
	}
	return key, nil
}
