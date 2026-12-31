package chore

import (
	"context"

	chModel "donetick.com/core/internal/chore/model"
	"gorm.io/gorm"
)

// CancelStart takes back a start (fork alexdev): the running or paused time
// session goes, with the "started" history row it opened, and the chore is not
// in progress any more. The day planned before the start comes back, unless it
// was changed since. Finished sessions, completions, the due date and the
// recurrence are never touched. The session is looked up by its own state: the
// "latest by due date" lookup can return a finished one on recurring chores.
func (r *ChoreRepository) CancelStart(c context.Context, chore *chModel.Chore) (int64, error) {
	var version int64
	err := r.db.WithContext(c).Transaction(func(tx *gorm.DB) error {
		var sessions []chModel.TimeSession
		if err := tx.Where("chore_id = ? AND status < ?", chore.ID, chModel.TimeSessionStatusCompleted).Find(&sessions).Error; err != nil {
			return err
		}
		updates := map[string]interface{}{"status": chModel.ChoreStatusNoStatus}
		planned, err := startPlan(tx, chore.ID)
		if err != nil {
			return err
		}
		if planned != nil && planned.PlannedBefore != nil {
			if day := *planned.PlannedBefore; day != "" {
				updates["planned_date"], chore.PlannedDate = day, &day
			} else {
				updates["planned_date"], chore.PlannedDate = nil, nil
			}
		}
		for _, session := range sessions {
			if err := tx.Where("id = ? AND chore_id = ? AND status = ?", session.ChoreHistoryID, chore.ID, chModel.ChoreHistoryStatusStarted).
				Delete(&chModel.ChoreHistory{}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&chModel.TimeSession{}, session.ID).Error; err != nil {
				return err
			}
		}
		if version, err = r.nextSyncVersionWithDB(c, tx, chore.CircleID); err != nil {
			return err
		}
		updates["sync_version"] = version
		return tx.Model(&chModel.Chore{}).Where("id = ? AND circle_id = ?", chore.ID, chore.CircleID).
			Updates(updates).Error
	})
	return version, err
}
