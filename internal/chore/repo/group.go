package chore

// fork alexdev: chore groups. A group gathers chores for display only:
// creating, renaming, moving or deleting a group never archives, deletes or
// completes a chore, and deleting a group only takes its chores out of it.

import (
	"context"
	"errors"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"gorm.io/gorm"
)

var ErrGroupNotFound = errors.New("group not found")

// ChoreGroupWithCounts is a group with the counts of the chores in it that
// the user can see. Completed counts the chores that are finished (inactive
// with at least one completion); open counts the active ones.
type ChoreGroupWithCounts struct {
	chModel.ChoreGroup
	Open      int `json:"open"`
	Completed int `json:"completed"`
}

// ListChoreGroups returns the groups of the circle by position, then name.
func (r *ChoreRepository) ListChoreGroups(ctx context.Context, circleID, userID int) ([]ChoreGroupWithCounts, error) {
	var groups []chModel.ChoreGroup
	if err := r.db.WithContext(ctx).Where("circle_id = ?", circleID).
		Order("position ASC, name ASC, id ASC").Find(&groups).Error; err != nil {
		return nil, err
	}
	type countRow struct {
		GroupID   int
		Open      int
		Completed int
	}
	var rows []countRow
	err := privacyJoins(r.db.WithContext(ctx).Table("chores"), userID).
		Select(`chores.group_id AS group_id,
			SUM(CASE WHEN chores.is_active THEN 1 ELSE 0 END) AS open,
			SUM(CASE WHEN NOT chores.is_active AND EXISTS (
				SELECT 1 FROM chore_histories h WHERE h.chore_id = chores.id AND h.status = ?
			) THEN 1 ELSE 0 END) AS completed`, chModel.ChoreHistoryStatusCompleted).
		Where("chores.circle_id = ? AND chores.group_id IS NOT NULL", circleID).
		Where(privacyPredicate(userID)).
		Group("chores.group_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[int]countRow, len(rows))
	for _, row := range rows {
		counts[row.GroupID] = row
	}
	result := make([]ChoreGroupWithCounts, 0, len(groups))
	for _, group := range groups {
		count := counts[group.ID]
		result = append(result, ChoreGroupWithCounts{ChoreGroup: group, Open: count.Open, Completed: count.Completed})
	}
	return result, nil
}

// GetChoreGroup returns a group of the circle, or ErrGroupNotFound.
func (r *ChoreRepository) GetChoreGroup(ctx context.Context, circleID, groupID int) (*chModel.ChoreGroup, error) {
	var group chModel.ChoreGroup
	err := r.db.WithContext(ctx).Where("id = ? AND circle_id = ?", groupID, circleID).First(&group).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrGroupNotFound
	}
	return &group, err
}

// FindChoreGroupByKey returns the group with this key, or nil.
func (r *ChoreRepository) FindChoreGroupByKey(ctx context.Context, circleID int, key string) (*chModel.ChoreGroup, error) {
	var group chModel.ChoreGroup
	err := r.db.WithContext(ctx).Where("circle_id = ? AND group_key = ?", circleID, key).First(&group).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &group, err
}

// CreateChoreGroup stores a new group at the end of the list.
func (r *ChoreRepository) CreateChoreGroup(ctx context.Context, group *chModel.ChoreGroup) error {
	if group.Position == 0 {
		var last struct{ Max *int }
		if err := r.db.WithContext(ctx).Model(&chModel.ChoreGroup{}).Select("MAX(position) AS max").
			Where("circle_id = ?", group.CircleID).Scan(&last).Error; err != nil {
			return err
		}
		if last.Max != nil {
			group.Position = *last.Max + 1
		}
	}
	return r.db.WithContext(ctx).Create(group).Error
}

// EnsureChoreGroup returns the id of the group with this key, creating it
// when missing. Two syncs creating the same key at once end with one group.
func (r *ChoreRepository) EnsureChoreGroup(ctx context.Context, circleID, createdBy int, key, name string, projectID *int) (int, error) {
	if group, err := r.FindChoreGroupByKey(ctx, circleID, key); err != nil || group != nil {
		if group != nil {
			return group.ID, nil
		}
		return 0, err
	}
	if name == "" {
		name = key
	}
	group := chModel.ChoreGroup{CircleID: circleID, ProjectID: projectID, Name: name, GroupKey: &key, CreatedBy: createdBy}
	if err := r.CreateChoreGroup(ctx, &group); err != nil {
		if existing, findErr := r.FindChoreGroupByKey(ctx, circleID, key); findErr == nil && existing != nil {
			return existing.ID, nil
		}
		return 0, err
	}
	return group.ID, nil
}

// UpdateChoreGroup writes the given columns of a group.
func (r *ChoreRepository) UpdateChoreGroup(ctx context.Context, circleID, groupID int, updates map[string]interface{}) error {
	updates["updated_at"] = time.Now().UTC()
	result := r.db.WithContext(ctx).Model(&chModel.ChoreGroup{}).
		Where("id = ? AND circle_id = ?", groupID, circleID).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrGroupNotFound
	}
	return nil
}

// DeleteChoreGroup removes a group and takes its chores out of it; the
// chores stay as they are otherwise. It returns the ids of those chores.
func (r *ChoreRepository) DeleteChoreGroup(ctx context.Context, circleID, groupID int) ([]int, error) {
	var choreIDs []int
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&chModel.Chore{}).Where("circle_id = ? AND group_id = ?", circleID, groupID).
			Order("id").Pluck("id", &choreIDs).Error; err != nil {
			return err
		}
		if err := r.setChoresGroup(ctx, tx, circleID, choreIDs, nil); err != nil {
			return err
		}
		result := tx.Where("id = ? AND circle_id = ?", groupID, circleID).Delete(&chModel.ChoreGroup{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrGroupNotFound
		}
		return nil
	})
	return choreIDs, err
}

// SetChoresGroup puts the chores in a group (nil takes them out). Only the
// group column and the sync version change.
func (r *ChoreRepository) SetChoresGroup(ctx context.Context, circleID int, choreIDs []int, groupID *int) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return r.setChoresGroup(ctx, tx, circleID, choreIDs, groupID)
	})
}

func (r *ChoreRepository) setChoresGroup(ctx context.Context, tx *gorm.DB, circleID int, choreIDs []int, groupID *int) error {
	if len(choreIDs) == 0 {
		return nil
	}
	first, err := r.nextSyncVersionRangeWithDB(ctx, tx, circleID, len(choreIDs))
	if err != nil {
		return err
	}
	for i, id := range choreIDs {
		result := tx.Model(&chModel.Chore{}).
			Where("id = ? AND circle_id = ?", id, circleID).
			Updates(map[string]interface{}{"group_id": groupID, "sync_version": first + int64(i)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
	}
	return nil
}
