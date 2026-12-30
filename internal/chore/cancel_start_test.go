package chore

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

// fork alexdev: "In progress" is only a mark. Starting completes nothing and
// leaves dates and recurrence alone; cancelling puts everything back and keeps
// the finished sessions, even the one of a later due date.
func TestStartAndCancelOnlyChangeTheStatus(t *testing.T) {
	router, h, db := newEditChoreTestHandler(t)
	router.PUT("/chores/:id/start", h.StartChore)
	router.PUT("/chores/:id/pause", h.PauseChore)
	router.DELETE("/chores/:id/start", h.CancelStart)
	call := func(method, path string) int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Code
	}

	due := time.Date(2027, 1, 4, 22, 59, 59, 0, time.UTC)
	later := due.AddDate(0, 0, 30)
	assignee := 1
	planned := "2027-01-02"
	require.NoError(t, db.Create(&chModel.Chore{ID: 7, Name: "Weekly", CircleID: 1, CreatedBy: 1, AssignedTo: &assignee, IsActive: true,
		FrequencyType: chModel.FrequencyTypeWeekly, Frequency: 1, NextDueDate: &due, ChoreMetadata: chModel.ChoreMetadata{PlannedDate: &planned}, Priority: 2}).Error)
	require.NoError(t, db.Create(&chModel.ChoreAssignees{ChoreID: 7, UserID: 1}).Error)
	done := &chModel.ChoreHistory{ChoreID: 7, CompletedBy: 1, DueDate: &later, Status: chModel.ChoreHistoryStatusCompleted}
	require.NoError(t, db.Create(done).Error)
	finished := &chModel.TimeSession{ChoreID: 7, ChoreHistoryID: done.ID, Status: chModel.TimeSessionStatusCompleted, Duration: 90}
	require.NoError(t, db.Create(finished).Error)

	read := func() chModel.Chore {
		var chore chModel.Chore
		require.NoError(t, db.First(&chore, 7).Error)
		return chore
	}
	before := read()
	unchanged := func(status chModel.Status) {
		t.Helper()
		now := read()
		require.Equal(t, status, now.Status)
		now.Status, now.SyncVersion, now.UpdatedAt = before.Status, before.SyncVersion, before.UpdatedAt
		require.Equal(t, before, now, "only the status may change")
		var completions int64
		require.NoError(t, db.Model(&chModel.ChoreHistory{}).Where("chore_id = 7 AND status = ?", chModel.ChoreHistoryStatusCompleted).Count(&completions).Error)
		require.EqualValues(t, 1, completions, "nothing is completed")
	}
	rows := func() (histories, sessions int64) {
		require.NoError(t, db.Model(&chModel.ChoreHistory{}).Where("chore_id = 7").Count(&histories).Error)
		require.NoError(t, db.Model(&chModel.TimeSession{}).Where("chore_id = 7").Count(&sessions).Error)
		return
	}

	for _, pause := range []bool{false, true} {
		require.Equal(t, http.StatusOK, call(http.MethodPut, "/chores/7/start"))
		unchanged(chModel.ChoreStatusInProgress)
		if pause {
			require.Equal(t, http.StatusOK, call(http.MethodPut, "/chores/7/pause"))
			unchanged(chModel.ChoreStatusPaused)
		}
		require.Equal(t, http.StatusOK, call(http.MethodDelete, "/chores/7/start"))
		unchanged(chModel.ChoreStatusNoStatus)
		histories, sessions := rows()
		require.EqualValues(t, 1, histories)
		require.EqualValues(t, 1, sessions, "the finished session stays")
		require.NoError(t, db.First(&chModel.TimeSession{}, finished.ID).Error)
	}
	require.Equal(t, http.StatusOK, call(http.MethodDelete, "/chores/7/start"), "a second tap is harmless")

	require.NoError(t, db.Model(&chModel.Chore{}).Where("id = 7").Update("status", chModel.ChoreStatusPendingApproval).Error)
	require.Equal(t, http.StatusBadRequest, call(http.MethodDelete, "/chores/7/start"))
}
