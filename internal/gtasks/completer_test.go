package gtasks

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"donetick.com/core/config"
	"donetick.com/core/internal/auth"
	cModel "donetick.com/core/internal/circle/model"
	uModel "donetick.com/core/internal/user/model"
	uRepo "donetick.com/core/internal/user/repo"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// The completer goes through the app's real authentication: a JWT for the
// user, read by the same middleware as the app's routes.
func TestAPICompleterAuthenticatesAsTheUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := testDB(t)
	require.NoError(t, db.AutoMigrate(&uModel.User{}, &uModel.APIToken{}, &uModel.UserNotificationTarget{}, &cModel.Circle{}))
	require.NoError(t, db.Create(&uModel.User{ID: 1, Username: "ale", CircleID: 7}).Error)
	cfg := &config.Config{}
	cfg.Jwt.Secret = "test-secret-test-secret-test-secret"
	cfg.Jwt.SessionTime = time.Hour
	cfg.Jwt.MaxRefresh = time.Hour
	users := uRepo.NewUserRepository(db, cfg)
	jwtAuth, err := auth.NewAuthMiddleware(cfg, users, nil)
	require.NoError(t, err)

	engine := gin.New()
	var seen struct {
		user   int
		circle int
		chore  string
		at     time.Time
	}
	engine.POST("/api/v1/chores/:id/do", auth.NewMultiAuthMiddleware(jwtAuth, users).MiddlewareFunc(), func(c *gin.Context) {
		user := auth.MustCurrentUser(c)
		var body struct {
			CompletedTime time.Time `json:"completedTime"`
		}
		require.NoError(t, json.NewDecoder(c.Request.Body).Decode(&body))
		seen.user, seen.circle, seen.chore, seen.at = user.ID, user.CircleID, c.Param("id"), body.CompletedTime
		c.JSON(http.StatusBadRequest, gin.H{"error": "Chore is out of completion window"})
	})

	at := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	status, message, err := (&apiCompleter{engine: engine, jwt: jwtAuth}).complete(context.Background(),
		pushUser{ID: 1, Username: "ale", CircleID: 7}, 42, at)
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "Chore is out of completion window", message)
	require.Equal(t, 1, seen.user)
	require.Equal(t, 7, seen.circle)
	require.Equal(t, "42", seen.chore)
	require.True(t, at.Equal(seen.at))

	status, _, err = (&apiCompleter{engine: engine, jwt: jwtAuth}).complete(context.Background(),
		pushUser{ID: 9, Username: "nobody"}, 42, at)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, status, "an unknown user is not let in")
}
