package chore

import (
	"context"

	chModel "donetick.com/core/internal/chore/model"
	"gorm.io/gorm"
)

// SetWaiting puts a chore aside, changes until when, or ends the wait when
// waiting is nil (fork alexdev, see model/waiting.go). A chore in progress is
// paused; ending the wait with resume starts it again. The due date, the
// planned day and the recurrence are never touched. The chore is updated with
// what was written.
func (r *ChoreRepository) SetWaiting(c context.Context, chore *chModel.Chore, waiting *chModel.Waiting, resume bool, userID int) error {
	return r.db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		var current chModel.Chore
		if err := tx.Where("id = ? AND circle_id = ?", chore.ID, chore.CircleID).First(&current).Error; err != nil {
			return err
		}
		status, before := current.Status, current.Waiting()
		if waiting != nil {
			waiting.Paused = before != nil && before.Paused && status == chModel.ChoreStatusPaused
			waiting.Bare = current.NotificationMetadataV2 == nil || (before != nil && before.Bare)
			if status == chModel.ChoreStatusInProgress {
				status, waiting.Paused = chModel.ChoreStatusPaused, true
			}
		} else if resume && before != nil && before.Paused && status == chModel.ChoreStatusPaused {
			status = chModel.ChoreStatusInProgress
		}
		if status != current.Status {
			var sessions []chModel.TimeSession
			if err := tx.Where("chore_id = ? AND status < ?", chore.ID, chModel.TimeSessionStatusCompleted).Find(&sessions).Error; err != nil {
				return err
			}
			for i := range sessions {
				if status == chModel.ChoreStatusPaused {
					sessions[i].Pause(userID)
				} else {
					sessions[i].Start(userID)
				}
				if err := tx.Save(&sessions[i]).Error; err != nil {
					return err
				}
			}
		}
		version, err := r.nextSyncVersionWithDB(c, tx, chore.CircleID)
		if err != nil {
			return err
		}
		settings := current.NotificationMetadataV2.WithWaiting(waiting)
		if err := tx.Model(&chModel.Chore{}).Where("id = ?", chore.ID).Updates(map[string]interface{}{
			"notification_meta_v2": settings, "status": status, "sync_version": version,
		}).Error; err != nil {
			return err
		}
		chore.NotificationMetadataV2, chore.Status, chore.SyncVersion = settings, status, version
		return nil
	})
}

// dropWaiting ends the wait of a chore together with other updates: it was
// started, or this occurrence is done and the next one has nothing to wait for.
func dropWaiting(tx *gorm.DB, choreID int, updates map[string]interface{}) error {
	chore, err := withStoredSettings(tx, choreID, updates)
	if err != nil {
		return err
	}
	if chore.Waiting() != nil {
		updates["notification_meta_v2"] = chore.NotificationMetadataV2.WithWaiting(nil)
	}
	return nil
}

// withStoredSettings reads what notification_meta_v2 holds, as the updates
// prepared so far would leave it.
func withStoredSettings(tx *gorm.DB, choreID int, updates map[string]interface{}) (*chModel.Chore, error) {
	var chore chModel.Chore
	if err := tx.Select("id", "notification_meta_v2").Where("id = ?", choreID).First(&chore).Error; err != nil {
		return nil, err
	}
	if settings, ok := updates["notification_meta_v2"].(*chModel.NotificationMetadata); ok {
		chore.NotificationMetadataV2 = settings
	}
	return &chore, nil
}
