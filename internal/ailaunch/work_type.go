package ailaunch

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"donetick.com/core/config"
	"donetick.com/core/internal/auth"
	chRepo "donetick.com/core/internal/chore/repo"
	cRepo "donetick.com/core/internal/circle/repo"
	lModel "donetick.com/core/internal/label/model"
	lRepo "donetick.com/core/internal/label/repo"
	"donetick.com/core/internal/realtime"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
)

// The three kinds of work. The chosen one is an ordinary label on the chore, so
// it needs no column and the integrations, which only touch their own labels,
// leave it alone. A kind suggested by the rules is never saved.
var workTypes = []struct{ key, label, color string }{
	{"chat", "Da chattare", "#0288d1"},
	{"code", "Da programmare", "#7b1fa2"},
	{"manual", "A mano", "#757575"},
}

type WorkType struct {
	Key     string `json:"key"`
	Label   string `json:"label"`
	LabelID int    `json:"labelId,omitempty"` // missing until it is used
}

type WorkTypeRule struct {
	Type       string   `json:"type"`
	Sources    []string `json:"sources,omitempty"`
	ProjectIDs []int    `json:"projectIds,omitempty"`
	Words      []string `json:"words,omitempty"`
}

type WorkTypeStore struct {
	chores   *chRepo.ChoreRepository
	circles  *cRepo.CircleRepository
	labels   *lRepo.LabelRepository
	realtime *realtime.RealTimeService
}

func NewWorkTypeStore(chores *chRepo.ChoreRepository, circles *cRepo.CircleRepository, labels *lRepo.LabelRepository, rts *realtime.RealTimeService) *WorkTypeStore {
	return &WorkTypeStore{chores: chores, circles: circles, labels: labels, realtime: rts}
}

func labelName(cfg config.AILaunchConfig, key, fallback string) string {
	if name := strings.TrimSpace(cfg.WorkTypeLabels[key]); name != "" {
		return name
	}
	return fallback
}

// types pairs each kind of work with the label the user has for it, if any.
func (h *Handler) types(labels []*lModel.Label) []WorkType {
	res := make([]WorkType, 0, len(workTypes))
	for _, workType := range workTypes {
		item := WorkType{Key: workType.key, Label: labelName(h.cfg, workType.key, workType.label)}
		for _, label := range labels {
			if strings.EqualFold(strings.TrimSpace(label.Name), item.Label) {
				item.LabelID = label.ID
				break
			}
		}
		res = append(res, item)
	}
	return res
}

func (h *Handler) rules(allowed map[int]bool) []WorkTypeRule {
	res := []WorkTypeRule{}
	for _, rule := range h.cfg.WorkTypeRules {
		item := WorkTypeRule{Type: rule.Type, Sources: rule.Sources, Words: rule.Words}
		for _, id := range rule.ProjectIDs {
			if allowed[id] {
				item.ProjectIDs = append(item.ProjectIDs, id)
			}
		}
		// A rule about somebody else's projects must not become a rule about all.
		if len(rule.ProjectIDs) > 0 && len(item.ProjectIDs) == 0 {
			continue
		}
		res = append(res, item)
	}
	return res
}

// SetWorkType godoc
//
//	@Summary		Choose how a chore is worked on
//	@Description	Puts one of the three "kind of work" labels on a chore and takes the others off; an empty type removes the choice (fork alexdev)
//	@Tags			ai-launch
//	@Accept			json
//	@Produce		json
//	@Security		JWTKeyAuth
//	@Security		APIKeyAuth
//	@Param			id		path		int						true	"Chore ID"
//	@Param			body	body		map[string]string		true	"type: chat | code | manual | empty"
//	@Success		200		{object}	map[string]interface{}	"res: {labelsV2, syncVersion}"
//	@Failure		400		{object}	map[string]string		"error: Invalid ID | Unknown type"
//	@Failure		401		{object}	map[string]string		"error: Authentication failed"
//	@Failure		403		{object}	map[string]string		"error: You are not allowed to change this chore"
//	@Failure		404		{object}	map[string]string		"error: Chore not found"
//	@Failure		500		{object}	map[string]string		"error: Failed to change the type"
//	@Router			/ai-launch/chores/{id}/type [put]
func (h *Handler) SetWorkType(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid ID"})
		return
	}
	var req struct {
		Type string `json:"type"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Unknown type"})
		return
	}
	var name, color string
	for _, workType := range workTypes {
		if workType.key == req.Type {
			name, color = labelName(h.cfg, workType.key, workType.label), workType.color
		}
	}
	if req.Type != "" && name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Unknown type"})
		return
	}
	fail := func(step string, err error) {
		logging.FromContext(c).Errorw("ailaunch: failed to change the type", "step", step, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to change the type"})
	}

	chore, err := h.store.chores.GetChore(c, id, user.ID, user.CircleID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Chore not found"})
		return
	}
	members, err := h.store.circles.GetCircleUsers(c, user.CircleID)
	if err != nil {
		fail("members", err)
		return
	}
	if chore.CanEdit(user.ID, members, nil) != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "You are not allowed to change this chore"})
		return
	}

	chosen := 0
	if name != "" {
		label, err := h.store.labels.FindOrCreateLabel(c, user.ID, user.CircleID, name, color)
		if err != nil {
			fail("label", err)
			return
		}
		chosen = label.ID
	}
	labels, err := h.store.labels.GetUserLabels(c, user.ID, user.CircleID)
	if err != nil {
		fail("labels", err)
		return
	}
	var ours []int
	for _, workType := range h.types(labels) {
		if workType.LabelID > 0 {
			ours = append(ours, workType.LabelID)
		}
	}
	if err := h.store.labels.ReplaceLabels(c, chore.ID, user.ID, ours, chosen); err != nil {
		fail("save", err)
		return
	}
	if chore, err = h.store.chores.GetChore(c, id, user.ID, user.CircleID); err != nil {
		fail("read", err)
		return
	}
	if h.store.realtime != nil {
		h.store.realtime.GetEventBroadcaster().BroadcastChoreUpdated(chore, &user.User, map[string]interface{}{
			"updatedBy": user.ID, "updatedAt": time.Now().UTC(),
		}, nil)
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"labelsV2": chore.LabelsV2, "syncVersion": chore.SyncVersion}})
}
