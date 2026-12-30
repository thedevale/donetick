package chore

import (
	"context"
	"strings"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	lModel "donetick.com/core/internal/label/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// FindOrCreateLabel returns the label a user can use with that name, whatever
// its case, creating a private one when there is none (fork alexdev).
func (r *LabelRepository) FindOrCreateLabel(ctx context.Context, userID int, circleID int, name string, color string) (*lModel.Label, error) {
	labels, err := r.GetUserLabels(ctx, userID, circleID)
	if err != nil {
		return nil, err
	}
	for _, label := range labels {
		if strings.EqualFold(strings.TrimSpace(label.Name), name) {
			return label, nil
		}
	}
	label := &lModel.Label{Name: name, Color: color, CreatedBy: userID, CircleID: &circleID}
	return label, r.CreateLabels(ctx, []*lModel.Label{label})
}

// ReplaceLabels takes the labels in remove off a chore and puts add on it, if
// not zero (fork alexdev). Every other label stays. The chore is not marked as
// edited: only its sync version moves, so that the apps see the new labels.
func (r *LabelRepository) ReplaceLabels(ctx context.Context, choreID int, userID int, remove []int, add int) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(remove) > 0 {
			if err := tx.Where("chore_id = ? AND label_id IN ? AND label_id <> ?", choreID, remove, add).Delete(&chModel.ChoreLabels{}).Error; err != nil {
				return err
			}
		}
		if add > 0 {
			var count int64
			if err := tx.Model(&chModel.ChoreLabels{}).Where("chore_id = ? AND label_id = ?", choreID, add).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				if err := tx.Omit(clause.Associations).Create(&chModel.ChoreLabels{ChoreID: choreID, LabelID: add, UserID: userID}).Error; err != nil {
					return err
				}
			}
		}
		var before struct{ UpdatedAt *time.Time }
		if err := tx.Model(&chModel.Chore{}).Select("updated_at").Where("id = ?", choreID).Scan(&before).Error; err != nil {
			return err
		}
		if err := r.bumpChoreSyncVersions(ctx, tx, []int{choreID}); err != nil {
			return err
		}
		return tx.Model(&chModel.Chore{}).Where("id = ?", choreID).UpdateColumn("updated_at", before.UpdatedAt).Error
	})
}
