package chore

import (
	"net/http"
	"strconv"
	"time"

	auth "donetick.com/core/internal/auth"
	chModel "donetick.com/core/internal/chore/model"
	uModel "donetick.com/core/internal/user/model"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
)

// WaitingReq asks to put a chore aside, or to take it back now.
type WaitingReq struct {
	Until string     `json:"until"` // YYYY-MM-DD, after today; empty for no date
	For   string     `json:"for"`   // who or what is awaited, optional
	Now   bool       `json:"now"`   // take it back now, instead of until
	Since *time.Time `json:"since"` // when it began, to put back a wait just ended
}

// choreToAct reads the chore of the route for a user allowed to work on it,
// or answers the request itself and returns nil (fork alexdev).
func (h *Handler) choreToAct(c *gin.Context) (chore *chModel.Chore, actual, effective *uModel.UserDetails) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return nil, nil, nil
	}
	logger := logging.FromContext(c)
	actual, impersonated, hasImpersonation := auth.CurrentUserWithImpersonation(c)
	if actual == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return nil, nil, nil
	}
	effective = actual
	if hasImpersonation {
		effective = impersonated
	}
	chore, err = h.choreRepo.GetChore(c, id, effective.ID, actual.CircleID)
	if err != nil {
		logger.Error("Failed to retrieve chore", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve chore"})
		return nil, nil, nil
	}
	if !h.impersonationGuard(c, chore, actual, effective, hasImpersonation) {
		return nil, nil, nil
	}
	circleUsers, err := h.circleRepo.GetCircleUsers(c, actual.CircleID)
	if err != nil {
		logger.Error("Failed to retrieve circle users", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve circle users"})
		return nil, nil, nil
	}
	if !chore.CanComplete(effective.ID, circleUsers) {
		c.JSON(http.StatusForbidden, gin.H{"error": "You are not allowed to change this chore"})
		return nil, nil, nil
	}
	return chore, actual, effective
}

// SetWaiting godoc
//
//	@Summary		Put a chore aside
//	@Description	Marks a chore as waiting for somebody or something until a day, when it comes back by itself, or with no date until it is taken back; or takes it back now (fork alexdev). The due date does not change.
//	@Tags			chores
//	@Accept			json
//	@Produce		json
//	@Security		JWTKeyAuth
//	@Security		APIKeyAuth
//	@Param			id		path		int						true	"Chore ID"
//	@Param			body	body		WaitingReq				true	"until (empty for no date) and for, or now"
//	@Success		200		{object}	map[string]interface{}	"res: {waiting, status, syncVersion}"
//	@Failure		400		{object}	map[string]string		"error: Invalid request | Chore is archived or not waiting"
//	@Failure		403		{object}	map[string]string		"error: You are not allowed to change this chore"
//	@Router			/chores/{id}/waiting [put]
func (h *Handler) SetWaiting(c *gin.Context) {
	var req WaitingReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	chore, actual, effective := h.choreToAct(c)
	if chore == nil {
		return
	}
	if !chore.IsActive || chore.Status == chModel.ChoreStatusPendingApproval {
		c.JSON(http.StatusBadRequest, gin.H{"error": "An archived chore, or one waiting for approval, cannot be put aside"})
		return
	}
	now := time.Now().UTC()
	today := now.In(chore.AllDayLocation(effective.Timezone)).Format(chModel.DateOnlyLayout)
	waiting := &chModel.Waiting{Since: now, Due: chore.NextDueDate}
	if chore.PlannedDate != nil {
		waiting.Planned = *chore.PlannedDate
	}
	old := chore.Waiting()
	if req.Now {
		if old == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Chore is not waiting"})
			return
		}
		waiting.Until, waiting.For = today, old.For
	} else {
		var err error
		if waiting.Until, waiting.For, err = chModel.CheckWaiting(req.Until, req.For, today); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// Changing the day or who is awaited is not a new wait.
		if old.Active(chore.NextDueDate, now, chore.AllDayLocation(effective.Timezone)) {
			waiting.Since = old.Since
		} else if req.Since != nil && req.Since.Before(now) {
			waiting.Since = req.Since.UTC()
		}
	}
	h.writeWaiting(c, chore, waiting, false, actual, effective)
}

// CancelWaiting godoc
//
//	@Summary		Cancel a wait
//	@Description	Puts a chore back as it was before it was put aside, in progress if it was; on a chore that already came back it only takes the mark off (fork alexdev)
//	@Tags			chores
//	@Produce		json
//	@Security		JWTKeyAuth
//	@Security		APIKeyAuth
//	@Param			id	path		int						true	"Chore ID"
//	@Success		200	{object}	map[string]interface{}	"res: {waiting, status, syncVersion}"
//	@Failure		403	{object}	map[string]string		"error: You are not allowed to change this chore"
//	@Router			/chores/{id}/waiting [delete]
func (h *Handler) CancelWaiting(c *gin.Context) {
	chore, actual, effective := h.choreToAct(c)
	if chore == nil {
		return
	}
	if chore.Waiting() == nil { // already cancelled, for example by a second tap
		c.JSON(http.StatusOK, waitingAnswer(chore))
		return
	}
	h.writeWaiting(c, chore, nil, chore.IsWaiting(time.Now(), effective.Timezone), actual, effective)
}

func waitingAnswer(chore *chModel.Chore) gin.H {
	return gin.H{"res": gin.H{"waiting": chore.Waiting(), "status": chore.Status, "syncVersion": chore.SyncVersion}}
}

func (h *Handler) writeWaiting(c *gin.Context, chore *chModel.Chore, waiting *chModel.Waiting, resume bool, actual, effective *uModel.UserDetails) {
	if err := h.choreRepo.SetWaiting(c, chore, waiting, resume, effective.ID); err != nil {
		logging.FromContext(c).Error("Failed to change the wait", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error updating the chore"})
		return
	}
	if h.realTimeService != nil {
		h.realTimeService.GetEventBroadcaster().BroadcastChoreUpdated(chore, &effective.User, map[string]interface{}{
			"updatedBy": actual.ID, "updatedAt": time.Now().UTC(), "status": chore.Status, "waiting": chore.Waiting(),
		}, nil)
	}
	c.JSON(http.StatusOK, waitingAnswer(chore))
}

// filterWaiting keeps the chores the "waiting" query asks for: "exclude"
// leaves out those put aside now, "only" returns just them.
func filterWaiting(chores []*chModel.Chore, mode, timezone string, now time.Time) []*chModel.Chore {
	if mode != "exclude" && mode != "only" {
		return chores
	}
	kept := make([]*chModel.Chore, 0, len(chores))
	for _, chore := range chores {
		if chore.IsWaiting(now, timezone) == (mode == "only") {
			kept = append(kept, chore)
		}
	}
	return kept
}
