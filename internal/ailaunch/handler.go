// Package ailaunch gives the web app the settings of the Claude and ChatGPT
// buttons (fork alexdev). It needs a login: repository names and local folders
// do not belong in the public /resource answer.
package ailaunch

import (
	"net/http"

	"donetick.com/core/config"
	"donetick.com/core/internal/auth"
	"donetick.com/core/internal/utils"
	"donetick.com/core/logging"
	"github.com/gin-gonic/gin"
	"github.com/ulule/limiter/v3"
	"gorm.io/gorm"
)

type Project struct {
	ProjectID       int      `json:"projectId"`
	Code            bool     `json:"code"`
	Repository      string   `json:"repository,omitempty"`
	Repositories    []string `json:"repositories,omitempty"`
	Folder          string   `json:"folder,omitempty"`
	ClaudeProjectID string   `json:"claudeProjectId,omitempty"`
}

type Settings struct {
	ClaudeProjectLinks bool           `json:"claudeProjectLinks"`
	PreferBrowser      bool           `json:"preferBrowser"`
	Projects           []Project      `json:"projects"`
	WorkTypes          []WorkType     `json:"workTypes"`
	WorkTypeRules      []WorkTypeRule `json:"workTypeRules"`
	DefaultFilterID    int            `json:"defaultFilterId,omitempty"`
}

type Handler struct {
	cfg   config.AILaunchConfig
	db    *gorm.DB
	store *WorkTypeStore
}

func NewHandler(cfg *config.Config, db *gorm.DB, store *WorkTypeStore) *Handler {
	return &Handler{cfg: cfg.AILaunch, db: db, store: store}
}

// GetSettings returns the general switches and the projects of the user's circle.
func (h *Handler) GetSettings(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication failed"})
		return
	}
	ids := make([]int, 0, len(h.cfg.Projects))
	for _, project := range h.cfg.Projects {
		ids = append(ids, project.ProjectID)
	}
	for _, rule := range h.cfg.WorkTypeRules {
		ids = append(ids, rule.ProjectIDs...)
	}
	var visible []int
	if len(ids) > 0 {
		if err := h.db.WithContext(c).Table("projects").Where("circle_id = ? AND id IN ?", user.CircleID, ids).Pluck("id", &visible).Error; err != nil {
			logging.FromContext(c).Errorw("ailaunch: failed to read the projects", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the projects"})
			return
		}
	}
	allowed := make(map[int]bool, len(visible))
	for _, id := range visible {
		allowed[id] = true
	}
	labels, err := h.store.labels.GetUserLabels(c, user.ID, user.CircleID)
	if err != nil {
		logging.FromContext(c).Errorw("ailaunch: failed to read the labels", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the labels"})
		return
	}
	res := Settings{WorkTypes: h.types(labels), WorkTypeRules: h.rules(allowed), ClaudeProjectLinks: h.cfg.ClaudeProjectLinks, PreferBrowser: h.cfg.PreferBrowser, Projects: []Project{}}
	for _, project := range h.cfg.Projects {
		if allowed[project.ProjectID] {
			res.Projects = append(res.Projects, Project(project))
		}
	}
	if h.cfg.DefaultFilterID > 0 {
		var count int64
		if err := h.db.WithContext(c).Table("filters").Where("id = ? AND circle_id = ? AND (created_by = ? OR is_shared = ?)",
			h.cfg.DefaultFilterID, user.CircleID, user.ID, true).Count(&count).Error; err != nil {
			logging.FromContext(c).Errorw("ailaunch: failed to read the default filter", "error", err)
		} else if count > 0 {
			res.DefaultFilterID = h.cfg.DefaultFilterID
		}
	}
	c.JSON(http.StatusOK, gin.H{"res": res})
}

func Routes(router *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware, limiter *limiter.Limiter) {
	routes := router.Group("api/v1/ai-launch")
	routes.Use(multiAuthMiddleware.MiddlewareFunc(), utils.RateLimitMiddleware(limiter))
	routes.GET("", h.GetSettings)
	routes.PUT("/chores/:id/type", h.SetWorkType)
}
