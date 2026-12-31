package chore

import (
	"context"

	chModel "donetick.com/core/internal/chore/model"
	"gorm.io/gorm"
)

// PlanForStart plans a chore just started for the day given, YYYY-MM-DD (fork
// alexdev): what is in progress is to be finished today. The due date is not
// touched. The session remembers the day planned before, for CancelStart.
func (r *ChoreRepository) PlanForStart(c context.Context, chore *chModel.Chore, sessionID int, day string) (int64, error) {
	var version int64
	err := r.db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		var session chModel.TimeSession
		if err := tx.First(&session, sessionID).Error; err != nil {
			return err
		}
		before := ""
		if chore.PlannedDate != nil {
			before = *chore.PlannedDate
		}
		// Started again after a pause: the first day is the one to go back to,
		// unless somebody planned another one in the meantime.
		if session.PlannedBefore == nil || session.PlannedDay == nil || *session.PlannedDay != before {
			session.PlannedBefore = &before
		}
		if err := tx.Model(&chModel.TimeSession{}).Where("id = ?", session.ID).
			UpdateColumns(map[string]interface{}{"planned_before": session.PlannedBefore, "planned_day": day}).Error; err != nil {
			return err
		}
		var err error
		if version, err = r.nextSyncVersionWithDB(c, tx, chore.CircleID); err != nil {
			return err
		}
		updates := map[string]interface{}{"planned_date": day, "sync_version": version}
		if err := dropWaiting(tx, chore.ID, updates); err != nil {
			return err
		}
		return tx.Model(&chModel.Chore{}).Where("id = ? AND circle_id = ?", chore.ID, chore.CircleID).Updates(updates).Error
	})
	if err == nil {
		chore.PlannedDate = &day
		chore.NotificationMetadataV2 = chore.NotificationMetadataV2.WithWaiting(nil)
	}
	return version, err
}

// startPlan returns the open session that planned the chore for its current
// day, or nil when it was not a start that did it.
func startPlan(tx *gorm.DB, choreID int) (*chModel.TimeSession, error) {
	var chores []chModel.Chore
	if err := tx.Select("id", "planned_date").Where("id = ?", choreID).Find(&chores).Error; err != nil {
		return nil, err
	}
	if len(chores) == 0 || chores[0].PlannedDate == nil {
		return nil, nil
	}
	var sessions []chModel.TimeSession
	if err := tx.Where("chore_id = ? AND status < ? AND planned_day = ?", choreID, chModel.TimeSessionStatusCompleted, *chores[0].PlannedDate).
		Order("id DESC").Limit(1).Find(&sessions).Error; err != nil || len(sessions) == 0 {
		return nil, err
	}
	return &sessions[0], nil
}

// dropStartPlan keeps the day of a finished start, and a wait, from staying on
// the next occurrence of a recurring chore. To be called while the session is open.
func dropStartPlan(tx *gorm.DB, choreID int, updates map[string]interface{}) error {
	if err := closeOutcomes(tx, choreID, updates); err != nil {
		return err
	}
	if active, ok := updates["is_active"].(bool); ok && !active {
		return nil
	}
	session, err := startPlan(tx, choreID)
	if err == nil && session != nil {
		updates["planned_date"] = nil
	}
	if err != nil {
		return err
	}
	return dropWaiting(tx, choreID, updates)
}
