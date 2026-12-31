package chore

import (
	"context"

	chModel "donetick.com/core/internal/chore/model"
	"gorm.io/gorm"
)

// AddOutcome leaves an outcome on a chore (fork alexdev, see model/outcome.go).
// Nothing else of the chore changes. The chore is updated with what was written.
func (r *ChoreRepository) AddOutcome(c context.Context, chore *chModel.Chore, outcome chModel.Outcome) error {
	return r.db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		// First, so two outcomes written together wait for each other here.
		version, err := r.nextSyncVersionWithDB(c, tx, chore.CircleID)
		if err != nil {
			return err
		}
		current, err := withStoredSettings(tx, chore.ID, nil)
		if err != nil {
			return err
		}
		outcomes, err := chModel.AppendOutcome(current.Outcomes(), outcome)
		if err != nil {
			return err
		}
		settings := current.NotificationMetadataV2.WithOutcomes(outcomes)
		if err := tx.Model(&chModel.Chore{}).Where("id = ? AND circle_id = ?", chore.ID, chore.CircleID).Updates(map[string]interface{}{
			"notification_meta_v2": settings, "sync_version": version,
		}).Error; err != nil {
			return err
		}
		chore.NotificationMetadataV2, chore.SyncVersion = settings, version
		return nil
	})
}

// closeOutcomes marks the outcomes of an occurrence completed or skipped: they
// stay on the chore, but the next occurrence has none to read yet.
func closeOutcomes(tx *gorm.DB, choreID int, updates map[string]interface{}) error {
	version, _ := updates["sync_version"].(int64)
	_, err := markOutcomes(tx, choreID, 0, version, updates)
	return err
}

// reopenOutcomes undoes closeOutcomes for the action with that sync version.
func reopenOutcomes(tx *gorm.DB, choreID int, version int64, updates map[string]interface{}) (bool, error) {
	if version == 0 {
		return false, nil
	}
	return markOutcomes(tx, choreID, version, 0, updates)
}

func markOutcomes(tx *gorm.DB, choreID int, from, to int64, updates map[string]interface{}) (bool, error) {
	chore, err := withStoredSettings(tx, choreID, updates)
	if err != nil {
		return false, err
	}
	outcomes := chModel.MarkOutcomes(chore.Outcomes(), from, to)
	if outcomes == nil {
		return false, nil
	}
	updates["notification_meta_v2"] = chore.NotificationMetadataV2.WithOutcomes(outcomes)
	return true, nil
}
