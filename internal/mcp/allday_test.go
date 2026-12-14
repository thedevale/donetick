package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	_ "time/tzdata"

	chModel "donetick.com/core/internal/chore/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// fork alexdev: all-day chores through MCP and the REST API it wraps, against
// the real handlers and database.

func restCall(t *testing.T, engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	request := httptest.NewRequest(method, path, bytes.NewReader(raw))
	request.Header.Set("secretkey", alexToken)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func TestAllDayChores(t *testing.T) {
	engine, db := newServer(t)
	require.NoError(t, db.Model(&uModel.User{}).Where("id = ?", alex).Update("timezone", "Europe/Rome").Error)
	rome, err := time.LoadLocation("Europe/Rome")
	require.NoError(t, err)
	end := func(year int, month time.Month, day int) time.Time {
		return time.Date(year, month, day, 23, 59, 59, 0, rome)
	}
	requireDue := func(t *testing.T, chore chModel.Chore, want time.Time) {
		t.Helper()
		require.NotNil(t, chore.NextDueDate)
		require.True(t, chore.NextDueDate.Equal(want), "due %v (%v in Rome), want %v", chore.NextDueDate.UTC(), chore.NextDueDate.In(rome), want)
	}

	t.Run("a day without a time makes an all-day chore in the user's zone", func(t *testing.T) {
		id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Finish the client job", "dueDate": "2026-12-16"})
		chore := storedChore(t, db, id)
		require.True(t, chore.AllDay)
		requireDue(t, chore, end(2026, 12, 16))
		require.Equal(t, "2026-12-16T22:59:59Z", chore.NextDueDate.UTC().Format(time.RFC3339))
		require.NotNil(t, chore.FrequencyMetadataV2)
		require.Equal(t, "Europe/Rome", chore.FrequencyMetadataV2.Timezone, "the zone is stored with the chore")

		got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
		require.Equal(t, true, got["allDay"], "get_chore shows allDay")
		listed := mustCall[[]map[string]any](t, engine, alexToken, "list_chores", map[string]any{})
		found := false
		for _, c := range listed {
			if int(c["id"].(float64)) == id {
				found = true
				require.Equal(t, true, c["allDay"], "list_chores shows allDay")
			}
		}
		require.True(t, found)
	})

	t.Run("legacy 23:59:59 local timestamps are all-day, winter and summer", func(t *testing.T) {
		winter := storedChore(t, db, mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Winter", "dueDate": "2026-12-16T23:59:59+01:00"}))
		require.True(t, winter.AllDay)
		requireDue(t, winter, end(2026, 12, 16))
		summer := storedChore(t, db, mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Summer", "dueDate": "2026-06-16T21:59:59Z"}))
		require.True(t, summer.AllDay)
		requireDue(t, summer, end(2026, 6, 16))
	})

	t.Run("any other time is a timed chore", func(t *testing.T) {
		for _, due := range []string{"2026-12-20T09:00:00+01:00", "2026-12-20T23:59:00+01:00", "2026-12-20T23:59:59Z"} {
			chore := storedChore(t, db, mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Weigh in", "dueDate": due}))
			require.False(t, chore.AllDay, due)
			parsed, _ := time.Parse(time.RFC3339, due)
			requireDue(t, chore, parsed)
		}
	})

	t.Run("no due date, no event and not all-day", func(t *testing.T) {
		chore := storedChore(t, db, mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Someday"}))
		require.Nil(t, chore.NextDueDate)
		require.False(t, chore.AllDay)
	})

	t.Run("switching between all-day and timed, and removing the due date", func(t *testing.T) {
		id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Renew the service", "dueDate": "2026-12-16"})

		// An unrelated change keeps the chore all-day.
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "name": "Renew the hosting"})
		chore := storedChore(t, db, id)
		require.True(t, chore.AllDay)
		requireDue(t, chore, end(2026, 12, 16))

		// A timestamp makes it timed, even though the stored chore was all-day.
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "dueDate": "2026-12-18T13:30:00+01:00"})
		chore = storedChore(t, db, id)
		require.False(t, chore.AllDay)
		requireDue(t, chore, time.Date(2026, 12, 18, 13, 30, 0, 0, rome))

		// allDay on its own turns the current due date into its day.
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "allDay": true})
		chore = storedChore(t, db, id)
		require.True(t, chore.AllDay)
		requireDue(t, chore, end(2026, 12, 18))

		// A day moves it and keeps it all-day.
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "dueDate": "2026-12-19"})
		chore = storedChore(t, db, id)
		require.True(t, chore.AllDay)
		requireDue(t, chore, end(2026, 12, 19))

		// null removes the due date without archiving the chore.
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "dueDate": nil})
		chore = storedChore(t, db, id)
		require.Nil(t, chore.NextDueDate)
		require.False(t, chore.AllDay)
		require.True(t, chore.IsActive)
	})

	t.Run("completing and skipping keep a recurring chore all-day", func(t *testing.T) {
		weekly := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
			"name": "Check the power usage", "dueDate": "2026-10-20", "frequencyType": "weekly",
		})
		completed := mustCall[chModel.Chore](t, engine, alexToken, "complete_chore", map[string]any{"id": weekly, "completedTime": "2026-10-21T08:00:00Z"})
		require.True(t, completed.AllDay)
		requireDue(t, completed, end(2026, 10, 27)) // across the end of DST

		lastSunday := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
			"name": "Monthly review", "dueDate": "2026-03-29", "frequencyType": "days_of_the_week",
			"frequencyMetadata": map[string]any{"days": []string{"sunday"}, "weekPattern": "week_of_month", "occurrences": []int{-1}, "timezone": "Europe/Rome"},
		})
		skipped := mustCall[chModel.Chore](t, engine, alexToken, "skip_chore", map[string]any{"id": lastSunday})
		require.True(t, skipped.AllDay)
		requireDue(t, skipped, end(2026, 4, 26))

		every2Fridays := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
			"name": "Update Wallet", "dueDate": "2026-12-18T13:30:00+01:00", "frequencyType": "interval", "frequency": 2,
			"frequencyMetadata": map[string]any{"unit": "weeks", "timezone": "Europe/Rome"},
		})
		timed := mustCall[chModel.Chore](t, engine, alexToken, "complete_chore", map[string]any{"id": every2Fridays, "completedTime": "2026-12-18T13:40:00+01:00"})
		require.False(t, timed.AllDay)
		requireDue(t, timed, time.Date(2027, 1, 1, 13, 30, 0, 0, rome))
	})

	t.Run("arguments MCP turns down", func(t *testing.T) {
		require.Contains(t, mustFail(t, engine, alexToken, "create_chore", map[string]any{"name": "x", "dueDate": "2026-12-16", "allDay": false}), "is all-day")
		require.Contains(t, mustFail(t, engine, alexToken, "create_chore", map[string]any{"name": "x", "dueDate": "16/12/2026"}), "dueDate must be a day")
		require.Contains(t, mustFail(t, engine, alexToken, "create_chore", map[string]any{"name": "x", "allDay": nil}), "allDay cannot be null")
		require.Contains(t, mustFail(t, engine, alexToken, "create_chore", map[string]any{
			"name": "x", "dueDate": "2026-12-16", "frequencyType": "interval", "frequency": 4, "frequencyMetadata": map[string]any{"unit": "hours"},
		}), "every few hours")
	})

	t.Run("REST: date-only due dates and the reschedule endpoint", func(t *testing.T) {
		response := restCall(t, engine, http.MethodPost, "/api/v1/chores/", map[string]any{
			"name": "Rolling", "frequencyType": "daily", "frequency": 1, "isRolling": true,
			"nextDueDate": "2026-12-16", "assignStrategy": "random",
		})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var created struct {
			Res int `json:"res"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
		chore := storedChore(t, db, created.Res)
		require.True(t, chore.AllDay)
		requireDue(t, chore, end(2026, 12, 16))

		reschedule := func(body map[string]any) chModel.Chore {
			t.Helper()
			body["updatedAt"] = time.Now().UTC()
			response := restCall(t, engine, http.MethodPut, fmt.Sprintf("/api/v1/chores/%d/dueDate", created.Res), body)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			return storedChore(t, db, created.Res)
		}
		chore = reschedule(map[string]any{"dueDate": "2026-12-23T10:00:00+01:00", "allDay": true})
		require.True(t, chore.AllDay)
		requireDue(t, chore, end(2026, 12, 23))
		chore = reschedule(map[string]any{"dueDate": "2026-12-24T23:59:59+01:00"})
		require.True(t, chore.AllDay, "the app's end-of-day stamp stays all-day")
		chore = reschedule(map[string]any{"dueDate": "2026-12-24T09:00:00+01:00"})
		require.False(t, chore.AllDay)
		requireDue(t, chore, time.Date(2026, 12, 24, 9, 0, 0, 0, rome))

		response = restCall(t, engine, http.MethodPost, "/api/v1/chores/", map[string]any{
			"name": "Bad", "frequencyType": "once", "nextDueDate": "2026-12-16", "allDay": false, "assignStrategy": "random",
		})
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		response = restCall(t, engine, http.MethodPost, "/api/v1/chores/", map[string]any{
			"name": "Bad", "frequencyType": "once", "nextDueDate": "2026-02-30", "assignStrategy": "random",
		})
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	})
}
