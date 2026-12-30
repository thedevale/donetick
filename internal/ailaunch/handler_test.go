package ailaunch

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"donetick.com/core/config"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSettingsShowOnlyTheProjectsOfTheCircle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "ai.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, db.Exec("CREATE TABLE projects (id INTEGER PRIMARY KEY, circle_id INTEGER)").Error)
	require.NoError(t, db.Exec("INSERT INTO projects VALUES (2, 1), (3, 9)").Error)
	h := NewHandler(&config.Config{AILaunch: config.AILaunchConfig{Projects: []config.AILaunchProject{
		{ProjectID: 2, Code: true, Repository: "acme/site"}, {ProjectID: 3, Code: true, Repository: "other/secret"},
	}}}, db)

	get := func(user *uModel.UserDetails) *httptest.ResponseRecorder {
		router := gin.New()
		router.Use(func(c *gin.Context) {
			if user != nil {
				c.Set("id", user)
			}
		})
		router.GET("/", h.GetSettings)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
		return w
	}

	require.Equal(t, http.StatusUnauthorized, get(nil).Code)
	w := get(&uModel.UserDetails{User: uModel.User{ID: 1, CircleID: 1}})
	require.Equal(t, http.StatusOK, w.Code)
	var body struct{ Res Settings }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.False(t, body.Res.ClaudeProjectLinks, "the undocumented links stay off unless asked")
	require.Equal(t, []Project{{ProjectID: 2, Code: true, Repository: "acme/site"}}, body.Res.Projects)
	require.NotContains(t, w.Body.String(), "secret")
}
