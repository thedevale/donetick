package chore

// fork alexdev: structured chore metadata — uniqueness of the source id, the
// by-source lookup and the backfill from descriptions (dry-run first).

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	auth "donetick.com/core/internal/auth"
	chModel "donetick.com/core/internal/chore/model"
	chRepo "donetick.com/core/internal/chore/repo"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
)

// applyMetadataPatch merges a request into the stored metadata and checks
// that the source id is not used by another chore of the circle. It returns
// an HTTP status and body when the request has to be refused.
func (h *Handler) applyMetadataPatch(c *gin.Context, circleID, choreID int, current chModel.ChoreMetadata, patch chModel.ChoreMetadataPatch) (chModel.ChoreMetadata, int, gin.H) {
	return applyChoreMetadataPatch(c, h.choreRepo, circleID, choreID, current, patch)
}

type sourceFinder interface {
	FindChoreIDBySource(ctx context.Context, circleID int, system, externalID string) (int, error)
}

func applyChoreMetadataPatch(c *gin.Context, repo sourceFinder, circleID, choreID int, current chModel.ChoreMetadata, patch chModel.ChoreMetadataPatch) (chModel.ChoreMetadata, int, gin.H) {
	if patch.IsEmpty() {
		return current, 0, nil
	}
	next, err := patch.Apply(current, time.Now())
	if err != nil {
		return current, http.StatusBadRequest, gin.H{"error": err.Error()}
	}
	system, externalID := derefString(next.SourceSystem), derefString(next.SourceExternalID)
	if system == "" || externalID == "" {
		return next, 0, nil
	}
	if system == derefString(current.SourceSystem) && externalID == derefString(current.SourceExternalID) && choreID != 0 {
		return next, 0, nil
	}
	ownerID, err := repo.FindChoreIDBySource(c, circleID, system, externalID)
	if err != nil {
		return current, http.StatusInternalServerError, gin.H{"error": "Failed to check the source id"}
	}
	if ownerID != 0 && ownerID != choreID {
		return current, http.StatusConflict, gin.H{
			"error":   fmt.Sprintf("Another chore already has source %s:%s", system, externalID),
			"choreId": ownerID,
		}
	}
	return next, 0, nil
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// GetChoreBySource answers GET /api/v1/chores/by-source?system=…&externalId=…
// with the chore, under the same visibility rules as GET /chores/:id.
func (h *Handler) GetChoreBySource(c *gin.Context) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	system := strings.ToLower(strings.TrimSpace(c.Query("system")))
	externalID := strings.TrimSpace(c.Query("externalId"))
	if system == "" || externalID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "system and externalId are required"})
		return
	}
	id, err := h.choreRepo.FindChoreIDBySource(c, currentUser.CircleID, system, externalID)
	if err != nil {
		logging.FromContext(c).Errorw("Failed to look up chore by source", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to look up the chore"})
		return
	}
	if id == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "No chore with this source"})
		return
	}
	c.Params = append(c.Params, gin.Param{Key: "id", Value: strconv.Itoa(id)})
	h.GetChore(c)
}

type metadataBackfillItem struct {
	ChoreID   int                  `json:"choreId"`
	Name      string               `json:"name"`
	Active    bool                 `json:"active"`
	Source    *chModel.ChoreSource `json:"source,omitempty"`
	DueOrigin string               `json:"dueOrigin,omitempty"`
	DueReason string               `json:"dueReason,omitempty"`
	Evidence  []string             `json:"evidence,omitempty"`
	Notes     []string             `json:"notes,omitempty"`
}

type metadataBackfillPlan struct {
	Items   []metadataBackfillItem        `json:"items"`
	Updates map[int]chModel.ChoreMetadata `json:"-"`
	Scanned int                           `json:"scanned"`
}

func sourceKey(system, externalID string) string {
	return system + "\x00" + externalID
}

// planMetadataBackfill decides, without writing, what every chore would get.
// Existing values are never overwritten; a source id that two chores would
// share goes to the only active one, or to none.
func planMetadataBackfill(rows []chRepo.MetadataBackfillRow) metadataBackfillPlan {
	plan := metadataBackfillPlan{Updates: map[int]chModel.ChoreMetadata{}, Scanned: len(rows)}
	owners := map[string]int{}
	for _, row := range rows {
		if system, id := derefString(row.SourceSystem), derefString(row.SourceExternalID); system != "" && id != "" {
			owners[sourceKey(system, id)] = row.ID
		}
	}

	parsed := make([]chModel.LegacyMetadata, len(rows))
	claims := map[string][]int{}
	for i, row := range rows {
		parsed[i] = chModel.ParseLegacyMetadata(derefString(row.Description))
		if source := parsed[i].Source; source != nil && derefString(row.SourceSystem) == "" && source.ExternalID != "" {
			key := sourceKey(source.System, source.ExternalID)
			claims[key] = append(claims[key], i)
		}
	}
	winner := map[int]bool{}
	for key, indexes := range claims {
		if owner, taken := owners[key]; taken {
			for _, i := range indexes {
				parsed[i].Notes = append(parsed[i].Notes, fmt.Sprintf("source already on chore %d: not set", owner))
			}
			continue
		}
		if len(indexes) == 1 {
			winner[indexes[0]] = true
			continue
		}
		active := -1
		for _, i := range indexes {
			if rows[i].IsActive {
				if active != -1 {
					active = -2
					break
				}
				active = i
			}
		}
		for _, i := range indexes {
			if i == active {
				winner[i] = true
				continue
			}
			ids := make([]string, 0, len(indexes))
			for _, j := range indexes {
				if j != i {
					ids = append(ids, strconv.Itoa(rows[j].ID))
				}
			}
			parsed[i].Notes = append(parsed[i].Notes, "same source as chore "+strings.Join(ids, ", ")+": not set")
		}
	}

	for i, row := range rows {
		legacy := parsed[i]
		if legacy.IsEmpty() && len(legacy.Notes) == 0 {
			continue
		}
		useSource := legacy.Source != nil && (legacy.Source.ExternalID == "" || winner[i])
		next, changed := chModel.MergeLegacy(row.ChoreMetadata, legacy, useSource)
		if changed && next.Validate() != nil {
			legacy.Notes = append(legacy.Notes, "invalid values: not set")
			changed = false
		}
		item := metadataBackfillItem{
			ChoreID: row.ID, Name: row.Name, Active: row.IsActive,
			Evidence: legacy.Evidence, Notes: legacy.Notes,
		}
		if changed {
			plan.Updates[row.ID] = next
			if useSource && derefString(row.SourceSystem) == "" {
				item.Source = next.Source()
			}
			if derefString(row.DueOrigin) == "" {
				item.DueOrigin, item.DueReason = derefString(next.DueOrigin), derefString(next.DueReason)
			}
		}
		if changed || len(item.Notes) > 0 {
			plan.Items = append(plan.Items, item)
		}
	}
	return plan
}

func (h *Handler) metadataBackfillPlan(c *gin.Context) (*metadataBackfillPlan, bool) {
	currentUser, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return nil, false
	}
	circleUsers, err := h.circleRepo.GetCircleUsers(c, currentUser.CircleID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to retrieve circle users"})
		return nil, false
	}
	if !currentUser.IsAdminOrManager(circleUsers) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Only circle admins can run the metadata backfill"})
		return nil, false
	}
	rows, err := h.choreRepo.ListChoresForMetadataBackfill(c, currentUser.CircleID)
	if err != nil {
		logging.FromContext(c).Errorw("Failed to read chores for the metadata backfill", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the chores"})
		return nil, false
	}
	plan := planMetadataBackfill(rows)
	return &plan, true
}

// PreviewMetadataBackfill (GET) shows what the backfill would write. Nothing
// is changed.
func (h *Handler) PreviewMetadataBackfill(c *gin.Context) {
	plan, ok := h.metadataBackfillPlan(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"dryRun": true, "scanned": plan.Scanned, "changes": len(plan.Updates), "items": plan.Items})
}

// ApplyMetadataBackfill (POST) writes the planned values: only the metadata
// columns, never the description.
func (h *Handler) ApplyMetadataBackfill(c *gin.Context) {
	plan, ok := h.metadataBackfillPlan(c)
	if !ok {
		return
	}
	currentUser, _ := auth.CurrentUser(c)
	applied := 0
	var failed []int
	for choreID, metadata := range plan.Updates {
		if err := h.choreRepo.SetChoreMetadata(c, currentUser.CircleID, choreID, metadata); err != nil {
			logging.FromContext(c).Errorw("Failed to write chore metadata", "error", err, "choreID", choreID)
			failed = append(failed, choreID)
			continue
		}
		applied++
	}
	c.JSON(http.StatusOK, gin.H{"dryRun": false, "scanned": plan.Scanned, "applied": applied, "failed": failed, "items": plan.Items})
}
