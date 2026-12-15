package chore

// fork alexdev: lookups and writes for the structured chore metadata.

import (
	"context"
	"errors"

	chModel "donetick.com/core/internal/chore/model"
	"gorm.io/gorm"
)

// FindChoreIDBySource returns the id of the chore of the circle with this
// source system and external id, or 0 when there is none.
func (r *ChoreRepository) FindChoreIDBySource(ctx context.Context, circleID int, system, externalID string) (int, error) {
	var chore chModel.Chore
	err := r.db.WithContext(ctx).Select("id").
		Where("circle_id = ? AND source_system = ? AND source_external_id = ?", circleID, system, externalID).
		First(&chore).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return chore.ID, err
}

// MetadataBackfillRow is what the description backfill reads of a chore.
type MetadataBackfillRow struct {
	ID          int
	Name        string
	Description *string
	IsActive    bool
	chModel.ChoreMetadata
}

// ListChoresForMetadataBackfill returns every chore of the circle, archived
// ones included, with its description and current metadata.
func (r *ChoreRepository) ListChoresForMetadataBackfill(ctx context.Context, circleID int) ([]MetadataBackfillRow, error) {
	var rows []MetadataBackfillRow
	err := r.db.WithContext(ctx).Model(&chModel.Chore{}).
		Where("circle_id = ?", circleID).
		Order("id").
		Find(&rows).Error
	return rows, err
}

// SetChoreMetadata writes only the metadata columns of a chore and bumps its
// sync version, so clients pick the change up.
func (r *ChoreRepository) SetChoreMetadata(ctx context.Context, circleID, choreID int, metadata chModel.ChoreMetadata) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		version, err := r.nextSyncVersionWithDB(ctx, tx, circleID)
		if err != nil {
			return err
		}
		updates := metadata.Columns()
		updates["sync_version"] = version
		result := tx.Model(&chModel.Chore{}).
			Where("id = ? AND circle_id = ?", choreID, circleID).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}
