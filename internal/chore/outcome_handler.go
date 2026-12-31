package chore

import (
	"net/http"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
)

// OutcomeReq is what Claude or ChatGPT leaves on a chore.
type OutcomeReq struct {
	Text string `json:"text"` // plain text, up to 300 characters
	Link string `json:"link"` // https, optional
	By   string `json:"by"`   // claude | chatgpt
}

// AddOutcome godoc
//
//	@Summary		Leave an outcome on a chore
//	@Description	Adds what was done, with an optional https link, after the outcomes already there (fork alexdev). It does not complete the chore or change its status, dates or description.
//	@Tags			chores
//	@Accept			json
//	@Produce		json
//	@Security		JWTKeyAuth
//	@Security		APIKeyAuth
//	@Param			id		path		int						true	"Chore ID"
//	@Param			body	body		OutcomeReq				true	"text, link (optional) and by"
//	@Success		200		{object}	map[string]interface{}	"res: {outcomes, syncVersion}"
//	@Failure		400		{object}	map[string]string		"error: Invalid request"
//	@Failure		403		{object}	map[string]string		"error: You are not allowed to change this chore"
//	@Router			/chores/{id}/outcomes [post]
func (h *Handler) AddOutcome(c *gin.Context) {
	var req OutcomeReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	outcome, err := chModel.CheckOutcome(chModel.Outcome{Text: req.Text, Link: req.Link, By: req.By, At: time.Now().UTC().Truncate(time.Second)})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	chore, actual, effective := h.choreToAct(c)
	if chore == nil {
		return
	}
	if _, err := chModel.AppendOutcome(chore.Outcomes(), outcome); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.choreRepo.AddOutcome(c, chore, outcome); err != nil {
		logging.FromContext(c).Error("Failed to add the outcome", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Error updating the chore"})
		return
	}
	if h.realTimeService != nil {
		h.realTimeService.GetEventBroadcaster().BroadcastChoreUpdated(chore, &effective.User, map[string]interface{}{
			"updatedBy": actual.ID, "updatedAt": time.Now().UTC(), "outcomes": chore.Outcomes(),
		}, nil)
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"outcomes": chore.Outcomes(), "syncVersion": chore.SyncVersion}})
}
