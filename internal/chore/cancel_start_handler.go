package chore

import (
	"net/http"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
)

// CancelStart godoc
//
//	@Summary		Cancel a chore start
//	@Description	Puts a started or paused chore back to not started, dropping its open time session (fork alexdev)
//	@Tags			chores
//	@Produce		json
//	@Security		JWTKeyAuth
//	@Security		APIKeyAuth
//	@Param			id	path		int						true	"Chore ID"
//	@Success		200	{object}	map[string]interface{}	"res: {status, duration, timerUpdatedAt, syncVersion}"
//	@Failure		400	{object}	map[string]string		"error: Invalid ID | Chore is not in progress"
//	@Failure		401	{object}	map[string]string		"error: Authentication failed"
//	@Failure		403	{object}	map[string]string		"error: You are not allowed to change this chore"
//	@Failure		500	{object}	map[string]string		"error: Failed to retrieve chore | Error cancelling the start"
//	@Router			/chores/{id}/start [delete]
func (h *Handler) CancelStart(c *gin.Context) {
	chore, actualUser, effectiveUser := h.choreToAct(c)
	if chore == nil {
		return
	}
	version := chore.SyncVersion
	switch chore.Status {
	case chModel.ChoreStatusNoStatus: // already cancelled, for example by a second tap
	case chModel.ChoreStatusInProgress, chModel.ChoreStatusPaused:
		var err error
		if version, err = h.choreRepo.CancelStart(c, chore); err != nil {
			logging.FromContext(c).Error("Failed to cancel the start", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Error cancelling the start"})
			return
		}
		chore.SyncVersion = version
		chore.Status = chModel.ChoreStatusNoStatus
		if h.realTimeService != nil {
			h.realTimeService.GetEventBroadcaster().BroadcastChoreUpdated(chore, &effectiveUser.User, map[string]interface{}{
				"updatedBy": actualUser.ID, "updatedAt": time.Now().UTC(), "status": chModel.ChoreStatusNoStatus, "plannedDate": chore.PlannedDate,
			}, nil)
		}
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "Chore is not in progress"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{
		"status": chModel.ChoreStatusNoStatus, "duration": 0, "timerUpdatedAt": nil, "syncVersion": version, "plannedDate": chore.PlannedDate,
	}})
}
