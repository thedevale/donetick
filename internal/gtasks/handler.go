package gtasks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"donetick.com/core/config"
	"donetick.com/core/internal/auth"
	chRepo "donetick.com/core/internal/chore/repo"
	"donetick.com/core/internal/utils"
	"donetick.com/core/logging"
	jwt "github.com/appleboy/gin-jwt/v2"
	"github.com/gin-gonic/gin"
	limiter "github.com/ulule/limiter/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const basePath = "api/v1/integrations/google-tasks"

// Handler serves the Google Tasks settings, consent and dry-run.
type Handler struct {
	cfg        config.GoogleTasksConfig
	publicHost string
	db         *gorm.DB
	chores     *chRepo.ChoreRepository
	sealer     *sealer
	flow       *oauthFlow
	setupError string // why the integration cannot connect, without secrets
	now        func() time.Time
	worker     *worker
}

// NewHandler also creates the integration's tables: the database package
// cannot import this one (chore/repo tests import database, and this package
// imports chore/repo).
//
// The engine and the JWT middleware let a tick on Google complete the chore
// through the app's own completion route (see apiCompleter).
func NewHandler(cfg *config.Config, db *gorm.DB, chores *chRepo.ChoreRepository, engine *gin.Engine, jwtAuth *jwt.GinJWTMiddleware) (*Handler, error) {
	if err := db.AutoMigrate(Models()...); err != nil {
		return nil, err
	}
	h := newHandler(cfg.GoogleTasks, cfg.Server.PublicHost, db, chores, defaultEndpoints, nil)
	h.worker.completer = &apiCompleter{engine: engine, jwt: jwtAuth}
	return h, nil
}

func newHandler(cfg config.GoogleTasksConfig, publicHost string, db *gorm.DB, chores *chRepo.ChoreRepository, endpoints googleEndpoints, client *http.Client) *Handler {
	h := &Handler{cfg: cfg, publicHost: baseURL(publicHost), db: db, chores: chores, now: time.Now}
	var missing []string
	if cfg.ClientID == "" {
		missing = append(missing, "client_id")
	}
	if cfg.ClientSecret == "" {
		missing = append(missing, "client_secret")
	}
	if cfg.EncryptionKey == "" {
		missing = append(missing, "encryption_key")
	}
	if len(missing) > 0 {
		h.setupError = "missing: " + strings.Join(missing, ", ")
	}
	if cfg.EncryptionKey != "" {
		s, err := newSealer(cfg.EncryptionKey)
		if err != nil {
			h.setupError = err.Error()
		} else {
			h.sealer = s
		}
	}
	if h.setupError == "" {
		redirect := cfg.RedirectURL
		if redirect == "" {
			redirect = h.publicHost + "/" + basePath + "/callback"
		}
		h.flow = newOAuthFlow(cfg.ClientID, cfg.ClientSecret, redirect, endpoints, h.sealer, client)
	}
	h.worker = newWorker(h)
	return h
}

func baseURL(host string) string {
	base := strings.TrimRight(strings.TrimSpace(host), "/")
	if base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		base = "https://" + base
	}
	return base
}

func (h *Handler) allowed(userID int) bool {
	if !h.cfg.Enabled {
		return false
	}
	for _, id := range h.cfg.AllowedUserIDs {
		if id == userID {
			return true
		}
	}
	return false
}

// gate hides the integration from everyone it is not meant for: 404, as if
// the routes did not exist.
func (h *Handler) gate(c *gin.Context) {
	user, ok := auth.CurrentUser(c)
	if !ok || !h.allowed(user.ID) {
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "Not found"})
		return
	}
	c.Next()
}

func (h *Handler) loadSettings(ctx context.Context, userID int) (Settings, error) {
	// Find, not Take: no saved settings is normal and must not log "record not found".
	var rows []Settings
	if err := h.db.WithContext(ctx).Where("user_id = ?", userID).Limit(1).Find(&rows).Error; err != nil {
		return Settings{}, err
	}
	if len(rows) == 0 {
		return DefaultSettings(userID), nil
	}
	return rows[0], nil
}

func (h *Handler) loadAccount(ctx context.Context, userID int) (*Account, error) {
	var rows []Account
	if err := h.db.WithContext(ctx).Where("user_id = ?", userID).Limit(1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

type settingsBody struct {
	Enabled          bool  `json:"enabled"`
	ProjectIDs       []int `json:"projectIds"`
	IncludeUndated   bool  `json:"includeUndated"`
	IncludeRecurring bool  `json:"includeRecurring"`
	HorizonDays      *int  `json:"horizonDays"`
	NotesExcerpt     bool  `json:"notesExcerpt"`
}

func settingsJSON(s Settings) settingsBody {
	ids := s.ProjectIDs
	if ids == nil {
		ids = []int{}
	}
	return settingsBody{Enabled: s.Enabled, ProjectIDs: ids, IncludeUndated: s.IncludeUndated,
		IncludeRecurring: s.IncludeRecurring, HorizonDays: s.HorizonDays, NotesExcerpt: s.NotesExcerpt}
}

// GetStatus is what the settings page shows. No token, ever: the account is
// its email and dates.
func (h *Handler) GetStatus(c *gin.Context) {
	user := auth.MustCurrentUser(c)
	ctx := c.Request.Context()
	settings, err := h.loadSettings(ctx, user.ID)
	if err != nil {
		logging.FromContext(c).Error("gtasks: load settings", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the Google Tasks settings"})
		return
	}
	account, err := h.loadAccount(ctx, user.ID)
	if err != nil {
		logging.FromContext(c).Error("gtasks: load account", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the Google Tasks account"})
		return
	}
	res := gin.H{
		"configured":    h.setupError == "",
		"setupError":    h.setupError,
		"connected":     account != nil,
		"pushAvailable": h.flow != nil,
		"listName":      ListName,
		"settings":      settingsJSON(settings),
	}
	if account != nil {
		res["account"] = gin.H{
			"email":       account.Email,
			"status":      account.Status,
			"connectedAt": account.ConnectedAt,
			"lastError":   account.LastError,
			"lastSyncAt":  account.LastSyncAt,
			"syncedCount": account.SyncedCount,
			"lastPushMs":  account.LastPushMs,
		}
	}
	c.JSON(http.StatusOK, gin.H{"res": res})
}

// UpdateSettings saves the filters and turns the push on or off. On needs a
// connected account.
func (h *Handler) UpdateSettings(c *gin.Context) {
	user := auth.MustCurrentUser(c)
	var body settingsBody
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid settings"})
		return
	}
	if body.Enabled {
		account, err := h.loadAccount(c.Request.Context(), user.ID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the Google Tasks account"})
			return
		}
		if h.flow == nil || account == nil || account.Status != StatusConnected {
			c.JSON(http.StatusConflict, gin.H{"error": "Connect Google before turning the push on"})
			return
		}
	}
	if body.HorizonDays != nil && (*body.HorizonDays < 1 || *body.HorizonDays > 3650) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "horizonDays must be between 1 and 3650, or null"})
		return
	}
	if len(body.ProjectIDs) > 200 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Too many projects"})
		return
	}
	settings := Settings{
		UserID: user.ID, Enabled: body.Enabled, ProjectIDs: uniqueInts(body.ProjectIDs),
		IncludeUndated: body.IncludeUndated, IncludeRecurring: body.IncludeRecurring,
		HorizonDays: body.HorizonDays, NotesExcerpt: body.NotesExcerpt, UpdatedAt: h.now().UTC(),
	}
	err := h.db.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "project_ids", "include_undated", "include_recurring", "horizon_days", "notes_excerpt", "updated_at"}),
	}).Create(&settings).Error
	if err != nil {
		logging.FromContext(c).Error("gtasks: save settings", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to save the Google Tasks settings"})
		return
	}
	h.worker.Wake()
	c.JSON(http.StatusOK, gin.H{"res": settingsJSON(settings)})
}

// SyncNow asks for a push round now, instead of within the minute.
func (h *Handler) SyncNow(c *gin.Context) {
	h.worker.Wake()
	c.JSON(http.StatusAccepted, gin.H{"res": gin.H{"queued": true}})
}

func uniqueInts(values []int) []int {
	seen := map[int]bool{}
	out := []int{}
	for _, v := range values {
		if v > 0 && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// Connect returns the Google consent URL; the client opens it (on Android, in
// the system browser).
func (h *Handler) Connect(c *gin.Context) {
	user := auth.MustCurrentUser(c)
	if h.flow == nil {
		c.JSON(http.StatusConflict, gin.H{"error": "Google Tasks is not configured on the server (" + h.setupError + ")"})
		return
	}
	target, err := h.flow.authURL(user.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to start the Google sign-in"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"res": gin.H{"url": target}})
}

// Callback is where Google sends the browser back. It carries no Donetick
// session: the user comes from the signed, single-use state.
func (h *Handler) Callback(c *gin.Context) {
	logger := logging.FromContext(c)
	if h.flow == nil || !h.cfg.Enabled {
		c.Status(http.StatusNotFound)
		return
	}
	if googleError := c.Query("error"); googleError != "" {
		h.redirectToSettings(c, "error", "consent_"+safeCode(googleError))
		return
	}
	userID, verifier, err := h.flow.takeState(c.Query("state"))
	if err != nil || !h.allowed(userID) {
		h.redirectToSettings(c, "error", "state")
		return
	}
	g, err := h.flow.exchange(c.Request.Context(), c.Query("code"), verifier)
	if err != nil {
		logger.Warn("gtasks: consent not completed", "userID", userID, "reason", err.Error())
		h.redirectToSettings(c, "error", "exchange")
		return
	}
	sealed, err := h.sealer.seal(userID, g.RefreshToken)
	if err != nil {
		h.redirectToSettings(c, "error", "store")
		return
	}
	account := Account{UserID: userID, GoogleSub: g.Sub, Email: g.Email, RefreshTokenEnc: sealed,
		Scopes: g.Scopes, Status: StatusConnected, ConnectedAt: h.now().UTC()}
	err = h.db.WithContext(c.Request.Context()).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"google_sub", "email", "refresh_token_enc", "scopes", "status", "connected_at", "last_error"}),
	}).Create(&account).Error
	if err != nil {
		logger.Error("gtasks: save account", "userID", userID, "error", err)
		h.redirectToSettings(c, "error", "store")
		return
	}
	h.worker.forget(userID)
	h.worker.Wake()
	logger.Info("gtasks: account connected", "userID", userID)
	h.redirectToSettings(c, "connected", "")
}

func safeCode(value string) string {
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || r == '_' {
			b.WriteRune(r)
		}
		if b.Len() >= 40 {
			break
		}
	}
	return b.String()
}

func (h *Handler) redirectToSettings(c *gin.Context, result, detail string) {
	query := url.Values{"googleTasks": {result}}
	if detail != "" {
		query.Set("reason", detail)
	}
	c.Redirect(http.StatusFound, h.publicHost+"/settings/google-tasks?"+query.Encode())
}

// Disconnect revokes the grant at Google, forgets the token and turns the
// push off. The list and its tasks stay on Google; Donetick forgets them, so a
// later connection (maybe another account) starts with a new list.
func (h *Handler) Disconnect(c *gin.Context) {
	user := auth.MustCurrentUser(c)
	ctx := c.Request.Context()
	account, err := h.loadAccount(ctx, user.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the Google Tasks account"})
		return
	}
	if account == nil {
		c.JSON(http.StatusOK, gin.H{"res": gin.H{"revoked": false}})
		return
	}
	revoked := false
	revokeError := ""
	if h.sealer != nil && h.flow != nil {
		if token, err := h.sealer.open(user.ID, account.RefreshTokenEnc); err == nil {
			if err := h.flow.revoke(ctx, token); err != nil {
				revokeError = err.Error()
			} else {
				revoked = true
			}
		}
	}
	err = h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, model := range []any{&Account{}, &List{}, &Link{}} {
			if err := tx.Where("user_id = ?", user.ID).Delete(model).Error; err != nil {
				return err
			}
		}
		return tx.Model(&Settings{}).Where("user_id = ?", user.ID).Update("enabled", false).Error
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to forget the Google Tasks account"})
		return
	}
	h.worker.forget(user.ID)
	res := gin.H{"revoked": revoked}
	if revokeError != "" {
		res["revokeError"] = revokeError + ": remove Donetick from https://myaccount.google.com/permissions"
	}
	c.JSON(http.StatusOK, gin.H{"res": res})
}

// Preview is the dry-run: what the push would send, with the chores left out
// and why. It reads Google (the lists) when an account is connected, and
// writes nothing anywhere.
func (h *Handler) Preview(c *gin.Context) {
	user := auth.MustCurrentUser(c)
	ctx := c.Request.Context()
	settings, err := h.loadSettings(ctx, user.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the Google Tasks settings"})
		return
	}
	chores, err := h.chores.GetChores(ctx, user.CircleID, user.ID, false, nil, false)
	if err != nil {
		logging.FromContext(c).Error("gtasks: preview chores", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the chores"})
		return
	}
	projectNames, err := projectNames(ctx, h.db, user.CircleID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the projects"})
		return
	}
	groupNames, err := groupNames(ctx, h.db, user.CircleID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to read the chore groups"})
		return
	}
	preview := buildPreview(previewInput{
		Chores: chores, ProjectNames: projectNames, GroupNames: groupNames, UserID: user.ID, UserTimezone: user.Timezone,
		Settings: settings, Now: h.now(), BaseURL: h.publicHost,
	})
	preview.List = PreviewList{Title: ListName, Action: "unknown"}
	if account, err := h.loadAccount(ctx, user.ID); err == nil && account != nil && h.flow != nil {
		preview.List.Action = "create"
		if token, err := h.sealer.open(user.ID, account.RefreshTokenEnc); err != nil {
			preview.ListError = err.Error()
		} else if lists, err := h.flow.listTaskLists(ctx, token); err != nil {
			preview.ListError = err.Error()
		} else {
			for _, list := range lists {
				if strings.EqualFold(strings.TrimSpace(list.Title), ListName) {
					preview.List.SameNameExists = true
				}
			}
		}
	}
	c.JSON(http.StatusOK, preview)
}

// Routes registers the integration. None of these routes is in the API token
// scope map (auth/scopes.go): API tokens and MCP cannot reach them.
func Routes(router *gin.Engine, h *Handler, multiAuthMiddleware *auth.MultiAuthMiddleware, limiter *limiter.Limiter) {
	routes := router.Group(basePath)
	routes.Use(multiAuthMiddleware.MiddlewareFunc(), utils.RateLimitMiddleware(limiter), h.gate)
	{
		routes.GET("", h.GetStatus)
		routes.PUT("/settings", h.UpdateSettings)
		routes.POST("/connect", h.Connect)
		routes.DELETE("", h.Disconnect)
		routes.GET("/preview", h.Preview)
		routes.POST("/sync", h.SyncNow)
	}
	public := router.Group(basePath)
	public.Use(utils.RateLimitMiddleware(limiter))
	public.GET("/callback", h.Callback)
}
