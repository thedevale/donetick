package chore

import (
	"net/http"
	"strconv"
	"time"

	auth "donetick.com/core/internal/auth"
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
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}
	logger := logging.FromContext(c)
	actualUser, impersonatedUser, hasImpersonation := auth.CurrentUserWithImpersonation(c)
	if actualUser == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	effectiveUser := actualUser
	if hasImpersonation {
		effectiveUser = impersonatedUser
	}
	chore, err := h.choreRepo.GetChore(c, id, effectiveUser.ID, actualUser.CircleID)
	if err != nil {
		logger.Error("Failed to retrieve chore", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve chore"})
		return
	}
	if !h.impersonationGuard(c, chore, actualUser, effectiveUser, hasImpersonation) {
		return
	}
	circleUsers, err := h.circleRepo.GetCircleUsers(c, actualUser.CircleID)
	if err != nil {
		logger.Error("Failed to retrieve circle users", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve circle users"})
		return
	}
	if !chore.CanComplete(effectiveUser.ID, circleUsers) {
		c.JSON(http.StatusForbidden, gin.H{"error": "You are not allowed to change this chore"})
		return
	}
	version := chore.SyncVersion
	switch chore.Status {
	case chModel.ChoreStatusNoStatus: // already cancelled, for example by a second tap
	case chModel.ChoreStatusInProgress, chModel.ChoreStatusPaused:
		if version, err = h.choreRepo.CancelStart(c, chore); err != nil {
			logger.Error("Failed to cancel the start", "error", err)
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
