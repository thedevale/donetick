package chore

// fork alexdev: REST for chore groups. A group only gathers chores for
// display; every chore keeps its own lifecycle, so nothing here completes,
// archives or deletes a chore.

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	auth "donetick.com/core/internal/auth"
	chModel "donetick.com/core/internal/chore/model"
	chRepo "donetick.com/core/internal/chore/repo"
	uModel "donetick.com/core/internal/user/model"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
)

const maxGroupAssign = 200

type choreGroupReq struct {
	Name      *string `json:"name"`
	ProjectID *int    `json:"projectId"` // 0 clears
	GroupKey  *string `json:"groupKey"`  // "" clears
	Position  *int    `json:"position"`
}

type choreGroupAssignReq struct {
	ChoreIDs []int `json:"choreIds" binding:"required,min=1"`
	GroupID  *int  `json:"groupId" binding:"required"` // 0 takes the chores out of their group
}

func (h *Handler) checkGroupProject(c *gin.Context, circleID int, projectID *int) error {
	if projectID == nil || *projectID == 0 {
		return nil
	}
	if _, err := h.pjRepo.GetProjectByID(c, *projectID, circleID); err != nil {
		return errors.New("projectId is not a project of this circle")
	}
	return nil
}

// ListChoreGroups answers GET /api/v1/chore-groups.
func (h *Handler) ListChoreGroups(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	groups, err := h.choreRepo.ListChoreGroups(c, user.CircleID, user.ID)
	if err != nil {
		logging.FromContext(c).Errorw("failed to list chore groups", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to list the groups"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": groups})
}

// CreateChoreGroup answers POST /api/v1/chore-groups.
func (h *Handler) CreateChoreGroup(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	var req choreGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	if req.Name == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "the group name is required"})
		return
	}
	group := chModel.ChoreGroup{CircleID: user.CircleID, CreatedBy: user.ID}
	if status, body := h.fillGroup(c, &group, req); status != 0 {
		c.JSON(status, body)
		return
	}
	if group.GroupKey != nil {
		existing, err := h.choreRepo.FindChoreGroupByKey(c, user.CircleID, *group.GroupKey)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check the group key"})
			return
		}
		if existing != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "Another group already has this groupKey", "groupId": existing.ID})
			return
		}
	}
	if err := h.choreRepo.CreateChoreGroup(c, &group); err != nil {
		logging.FromContext(c).Errorw("failed to create chore group", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create the group"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"res": group})
}

// fillGroup applies a request to a group and checks it.
func (h *Handler) fillGroup(c *gin.Context, group *chModel.ChoreGroup, req choreGroupReq) (int, gin.H) {
	if req.Name != nil {
		name, err := chModel.CleanGroupName(*req.Name)
		if err != nil {
			return http.StatusBadRequest, gin.H{"error": err.Error()}
		}
		group.Name = name
	}
	if req.ProjectID != nil {
		if err := h.checkGroupProject(c, group.CircleID, req.ProjectID); err != nil {
			return http.StatusBadRequest, gin.H{"error": err.Error()}
		}
		if *req.ProjectID == 0 {
			group.ProjectID = nil
		} else {
			id := *req.ProjectID
			group.ProjectID = &id
		}
	}
	if req.GroupKey != nil {
		key, err := chModel.CleanGroupKey(*req.GroupKey)
		if err != nil {
			return http.StatusBadRequest, gin.H{"error": err.Error()}
		}
		if key == "" {
			group.GroupKey = nil
		} else {
			group.GroupKey = &key
		}
	}
	if req.Position != nil {
		if *req.Position < 0 {
			return http.StatusBadRequest, gin.H{"error": "position cannot be negative"}
		}
		group.Position = *req.Position
	}
	return 0, nil
}

func groupIDParam(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid group id"})
		return 0, false
	}
	return id, true
}

// UpdateChoreGroup answers PUT /api/v1/chore-groups/:id; absent fields keep
// their value.
func (h *Handler) UpdateChoreGroup(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	id, ok := groupIDParam(c)
	if !ok {
		return
	}
	var req choreGroupReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request"})
		return
	}
	group, err := h.choreRepo.GetChoreGroup(c, user.CircleID, id)
	if err != nil {
		if errors.Is(err, chRepo.ErrGroupNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Group not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the group"})
		return
	}
	previousKey := group.GroupKey
	if status, body := h.fillGroup(c, group, req); status != 0 {
		c.JSON(status, body)
		return
	}
	if group.GroupKey != nil && (previousKey == nil || *previousKey != *group.GroupKey) {
		existing, err := h.choreRepo.FindChoreGroupByKey(c, user.CircleID, *group.GroupKey)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to check the group key"})
			return
		}
		if existing != nil && existing.ID != group.ID {
			c.JSON(http.StatusConflict, gin.H{"error": "Another group already has this groupKey", "groupId": existing.ID})
			return
		}
	}
	updates := map[string]interface{}{
		"name":       group.Name,
		"project_id": group.ProjectID,
		"group_key":  group.GroupKey,
		"position":   group.Position,
	}
	if err := h.choreRepo.UpdateChoreGroup(c, user.CircleID, id, updates); err != nil {
		logging.FromContext(c).Errorw("failed to update chore group", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to update the group"})
		return
	}
	group.UpdatedAt = time.Now().UTC()
	c.JSON(http.StatusOK, gin.H{"res": group})
}

// DeleteChoreGroup answers DELETE /api/v1/chore-groups/:id. The chores of the
// group stay, outside any group.
func (h *Handler) DeleteChoreGroup(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	id, ok := groupIDParam(c)
	if !ok {
		return
	}
	choreIDs, err := h.choreRepo.DeleteChoreGroup(c, user.CircleID, id)
	if err != nil {
		if errors.Is(err, chRepo.ErrGroupNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "Group not found"})
			return
		}
		logging.FromContext(c).Errorw("failed to delete chore group", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to delete the group"})
		return
	}
	h.broadcastGroupChange(c, user, choreIDs)
	c.JSON(http.StatusOK, gin.H{"message": "Group deleted; its chores are kept outside any group", "ungrouped": choreIDs})
}

// AssignChoreGroup answers POST /api/v1/chore-groups/assign: it puts the
// chores in the group (groupId 0 takes them out). Each chore has to be one
// the user can edit; nothing else of the chore changes.
func (h *Handler) AssignChoreGroup(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	var req choreGroupAssignReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "choreIds and groupId are required"})
		return
	}
	if len(req.ChoreIDs) > maxGroupAssign {
		c.JSON(http.StatusBadRequest, gin.H{"error": "at most 200 chores at a time"})
		return
	}
	var groupID *int
	if *req.GroupID < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "groupId must be a group id, or 0"})
		return
	}
	if *req.GroupID > 0 {
		if _, err := h.choreRepo.GetChoreGroup(c, user.CircleID, *req.GroupID); err != nil {
			if errors.Is(err, chRepo.ErrGroupNotFound) {
				c.JSON(http.StatusNotFound, gin.H{"error": "Group not found"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the group"})
			return
		}
		groupID = req.GroupID
	}
	circleUsers, err := h.circleRepo.GetCircleUsers(c, user.CircleID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve circle users"})
		return
	}
	seen := make(map[int]bool, len(req.ChoreIDs))
	ids := make([]int, 0, len(req.ChoreIDs))
	var refused []string
	for _, choreID := range req.ChoreIDs {
		if seen[choreID] {
			continue
		}
		seen[choreID] = true
		chore, err := h.choreRepo.GetChore(c, choreID, user.ID, user.CircleID)
		if err != nil || chore == nil {
			refused = append(refused, strconv.Itoa(choreID)+": not found")
			continue
		}
		if err := chore.CanEdit(user.ID, circleUsers, nil); err != nil {
			refused = append(refused, strconv.Itoa(choreID)+": not allowed")
			continue
		}
		ids = append(ids, choreID)
	}
	if len(refused) > 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": "Nothing moved: " + strings.Join(refused, "; ")})
		return
	}
	if err := h.choreRepo.SetChoresGroup(c, user.CircleID, ids, groupID); err != nil {
		logging.FromContext(c).Errorw("failed to assign chore group", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to move the chores"})
		return
	}
	h.broadcastGroupChange(c, user, ids)
	c.JSON(http.StatusOK, gin.H{"moved": ids, "groupId": groupID})
}

func (h *Handler) broadcastGroupChange(c *gin.Context, user *uModel.UserDetails, choreIDs []int) {
	if h.realTimeService == nil {
		return
	}
	broadcaster := h.realTimeService.GetEventBroadcaster()
	for _, id := range choreIDs {
		chore, err := h.choreRepo.GetChore(c, id, user.ID, user.CircleID)
		if err != nil || chore == nil {
			continue
		}
		broadcaster.BroadcastChoreUpdated(chore, &user.User, map[string]interface{}{
			"updatedBy": user.ID, "updatedAt": time.Now().UTC(), "groupId": chore.GroupID,
		}, nil)
	}
}
