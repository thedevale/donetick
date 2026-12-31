package ailaunch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"donetick.com/core/config"
	chModel "donetick.com/core/internal/chore/model"
	chRepo "donetick.com/core/internal/chore/repo"
	cModel "donetick.com/core/internal/circle/model"
	cRepo "donetick.com/core/internal/circle/repo"
	"donetick.com/core/internal/database"
	lModel "donetick.com/core/internal/label/model"
	lRepo "donetick.com/core/internal/label/repo"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newTestHandler(t *testing.T, launch config.AILaunchConfig) (*Handler, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "ai.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, database.Migration(db))
	for _, user := range []int{1, 2} {
		role := cModel.UserRoleAdmin
		if user == 2 {
			role = cModel.UserRoleMember
		}
		require.NoError(t, db.Create(&cModel.UserCircle{UserID: user, CircleID: 1, Role: role, IsActive: true}).Error)
	}
	cfg := &config.Config{AILaunch: launch}
	cfg.Database.Type = "sqlite"
	store := NewWorkTypeStore(chRepo.NewChoreRepository(db, cfg), cRepo.NewCircleRepository(db), lRepo.NewLabelRepository(db, cfg), nil)
	return NewHandler(cfg, db, store), db
}

func call(h *Handler, userID int, method, path, body string) *httptest.ResponseRecorder {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		if userID > 0 {
			c.Set("id", &uModel.UserDetails{User: uModel.User{ID: userID, CircleID: 1}})
		}
	})
	router.GET("/", h.GetSettings)
	router.PUT("/chores/:id/type", h.SetWorkType)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestSettingsShowOnlyTheProjectsOfTheCircle(t *testing.T) {
	h, db := newTestHandler(t, config.AILaunchConfig{
		Projects: []config.AILaunchProject{
			{ProjectID: 2, Code: true, Repositories: []string{"acme/site", "acme/app"}}, {ProjectID: 3, Code: true, Repository: "other/secret"},
		},
		WorkTypeLabels: map[string]string{"chat": "Talk"},
		WorkTypeRules: []config.WorkTypeRule{
			{Type: "code", ProjectIDs: []int{2, 3}}, {Type: "manual", ProjectIDs: []int{3}, Words: []string{"hidden"}}, {Type: "chat", Words: []string{"plan"}},
		},
	})
	require.NoError(t, db.Exec("INSERT INTO projects (id, name, circle_id, created_by) VALUES (2, 'a', 1, 1), (3, 'b', 9, 9)").Error)

	require.Equal(t, http.StatusUnauthorized, call(h, 0, http.MethodGet, "/", "").Code)
	w := call(h, 1, http.MethodGet, "/", "")
	require.Equal(t, http.StatusOK, w.Code)
	var body struct{ Res Settings }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.False(t, body.Res.ClaudeProjectLinks, "the undocumented links stay off unless asked")
	require.Equal(t, []Project{{ProjectID: 2, Code: true, Repositories: []string{"acme/site", "acme/app"}}}, body.Res.Projects)
	require.Equal(t, []WorkTypeRule{{Type: "code", ProjectIDs: []int{2}}, {Type: "chat", Words: []string{"plan"}}}, body.Res.WorkTypeRules)
	require.Equal(t, []WorkType{{Key: "chat", Label: "Talk"}, {Key: "code", Label: "Da programmare"}, {Key: "manual", Label: "A mano"}}, body.Res.WorkTypes)
	require.NotContains(t, w.Body.String(), "secret")
	require.NotContains(t, w.Body.String(), "hidden")
	var labels int64
	require.NoError(t, db.Model(&lModel.Label{}).Count(&labels).Error)
	require.Zero(t, labels, "reading creates no label")
}

// A chore has one kind at a time, the labels of the integrations stay, and
// nothing else of the chore changes.
func TestSetWorkTypeOnlyTouchesItsOwnLabels(t *testing.T) {
	h, db := newTestHandler(t, config.AILaunchConfig{})
	circle := 1
	source := lModel.Label{Name: "Source", CreatedBy: 1, CircleID: &circle}
	mine := lModel.Label{Name: "da programmare ", CreatedBy: 1, CircleID: &circle}
	require.NoError(t, db.Create(&source).Error)
	require.NoError(t, db.Create(&mine).Error)
	due := time.Date(2027, 1, 4, 22, 59, 59, 0, time.UTC)
	edited := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	assignee := 1
	require.NoError(t, db.Create(&chModel.Chore{ID: 7, Name: "Task", CircleID: 1, CreatedBy: 1, AssignedTo: &assignee, IsActive: true, NextDueDate: &due, Priority: 2}).Error)
	require.NoError(t, db.Model(&chModel.Chore{}).Where("id = 7").UpdateColumn("updated_at", edited).Error)
	require.NoError(t, db.Create(&chModel.ChoreAssignees{ChoreID: 7, UserID: 1}).Error)
	require.NoError(t, h.store.labels.AssignLabelsToChore(context.Background(), 7, 1, 1, []int{source.ID}, nil))

	read := func() chModel.Chore {
		var chore chModel.Chore
		require.NoError(t, db.First(&chore, 7).Error)
		return chore
	}
	before := read()
	names := func(w *httptest.ResponseRecorder) []string {
		t.Helper()
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var body struct {
			Res struct {
				LabelsV2    []lModel.Label
				SyncVersion int64
			}
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		res := []string{}
		for _, label := range body.Res.LabelsV2 {
			res = append(res, label.Name)
		}
		now := read()
		require.Equal(t, now.SyncVersion, body.Res.SyncVersion)
		require.Greater(t, now.SyncVersion, before.SyncVersion, "the apps must see the change")
		now.SyncVersion = before.SyncVersion
		require.Equal(t, before, now, "only the labels change, not even the edit date")
		return res
	}

	set := func(kind string) *httptest.ResponseRecorder {
		return call(h, 1, http.MethodPut, "/chores/7/type", `{"type":"`+kind+`"}`)
	}
	require.ElementsMatch(t, []string{"Source", "da programmare "}, names(set("code")), "an existing label is reused")
	require.ElementsMatch(t, []string{"Source", "da programmare "}, names(set("code")))
	require.ElementsMatch(t, []string{"Source", "Da chattare"}, names(set("chat")))
	require.ElementsMatch(t, []string{"Source", "A mano"}, names(set("manual")))
	require.ElementsMatch(t, []string{"Source"}, names(set("")))

	require.Equal(t, http.StatusBadRequest, set("other").Code)
	require.Equal(t, http.StatusUnauthorized, call(h, 0, http.MethodPut, "/chores/7/type", `{"type":"chat"}`).Code)
	require.Equal(t, http.StatusForbidden, call(h, 2, http.MethodPut, "/chores/7/type", `{"type":"chat"}`).Code)
	require.Equal(t, http.StatusNotFound, call(h, 1, http.MethodPut, "/chores/99/type", `{"type":"chat"}`).Code)
}

// The list opens with the configured filter only for who can see it.
func TestDefaultFilterIsGivenToWhoSeesIt(t *testing.T) {
	for _, shared := range []bool{false, true} {
		h, db := newTestHandler(t, config.AILaunchConfig{DefaultFilterID: 5})
		require.NoError(t, db.Table("filters").Create(map[string]any{"id": 5, "name": "All", "circle_id": 1, "created_by": 1, "is_shared": shared, "conditions": "[]"}).Error)
		for user, want := range map[int]bool{1: true, 2: shared} {
			require.Equal(t, want, strings.Contains(call(h, user, http.MethodGet, "/", "").Body.String(), `"defaultFilterId":5`))
		}
	}
	h, _ := newTestHandler(t, config.AILaunchConfig{DefaultFilterID: 5})
	require.NotContains(t, call(h, 1, http.MethodGet, "/", "").Body.String(), "defaultFilterId", "a deleted filter is ignored")
}
