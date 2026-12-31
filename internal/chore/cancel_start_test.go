package chore

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

// fork alexdev: "In progress" plans the chore for today and marks it. Starting
// completes nothing and leaves the due date and recurrence alone; cancelling puts everything back and keeps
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
	today := func() string { return time.Now().Format(chModel.DateOnlyLayout) }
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
		if status != chModel.ChoreStatusNoStatus {
			require.Equal(t, today(), *now.PlannedDate, "what is started is for today")
			now.PlannedDate = before.PlannedDate
		}
		now.Status, now.SyncVersion, now.UpdatedAt = before.Status, before.SyncVersion, before.UpdatedAt
		require.Equal(t, before, now, "only the status and the planned day may change")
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

// fork alexdev: the planned day goes to today and comes back, whether there was
// one or not, and a day chosen by hand after the start is kept.
func TestStartPlansForToday(t *testing.T) {
	router, h, db := newEditChoreTestHandler(t)
	router.PUT("/chores/:id/start", h.StartChore)
	router.PUT("/chores/:id/pause", h.PauseChore)
	router.DELETE("/chores/:id/start", h.CancelStart)
	call := func(method, path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		return w.Body.String()
	}
	assignee := 1
	day := func(value string) *string { return &value }
	today := time.Now().Format(chModel.DateOnlyLayout)
	add := func(id int, planned *string) {
		require.NoError(t, db.Create(&chModel.Chore{ID: id, Name: "Task", CircleID: 1, CreatedBy: 1, AssignedTo: &assignee, IsActive: true,
			FrequencyType: chModel.FrequencyTypeOnce, ChoreMetadata: chModel.ChoreMetadata{PlannedDate: planned}}).Error)
		require.NoError(t, db.Create(&chModel.ChoreAssignees{ChoreID: id, UserID: 1}).Error)
	}
	planned := func(id int) *string {
		var chore chModel.Chore
		require.NoError(t, db.First(&chore, id).Error)
		require.Nil(t, chore.NextDueDate, "a start never adds a due date")
		return chore.PlannedDate
	}
	set := func(id int, value *string) {
		require.NoError(t, db.Model(&chModel.Chore{}).Where("id = ?", id).Update("planned_date", value).Error)
	}

	add(1, nil)
	require.Contains(t, call(http.MethodPut, "/chores/1/start"), `"plannedDate":"`+today+`"`)
	require.Equal(t, day(today), planned(1))
	require.Contains(t, call(http.MethodDelete, "/chores/1/start"), `"plannedDate":null`)
	require.Nil(t, planned(1))

	add(2, day("2027-03-01"))
	call(http.MethodPut, "/chores/2/start")
	call(http.MethodPut, "/chores/2/pause")
	call(http.MethodPut, "/chores/2/start")
	require.Equal(t, day(today), planned(2))
	call(http.MethodDelete, "/chores/2/start")
	require.Equal(t, day("2027-03-01"), planned(2), "a pause does not lose the first day")

	add(3, day("2027-03-01"))
	call(http.MethodPut, "/chores/3/start")
	set(3, day("2027-04-01"))
	call(http.MethodDelete, "/chores/3/start")
	require.Equal(t, day("2027-04-01"), planned(3), "a day chosen afterwards stays")

	// Started before this version: no day to go back to, nothing changes.
	add(4, day("2027-03-01"))
	call(http.MethodPut, "/chores/4/start")
	require.NoError(t, db.Model(&chModel.TimeSession{}).Where("chore_id = 4").Updates(map[string]any{"planned_day": nil, "planned_before": nil}).Error)
	call(http.MethodDelete, "/chores/4/start")
	require.Equal(t, day(today), planned(4))
}

// fork alexdev: today's plan belongs to the occurrence just done.
func TestStartPlanDoesNotReachTheNextOccurrence(t *testing.T) {
	router, h, db := newEditChoreTestHandler(t)
	router.PUT("/chores/:id/start", h.StartChore)
	assignee, due := 1, time.Date(2027, 1, 4, 22, 59, 59, 0, time.UTC)
	next := due.AddDate(0, 0, 7)
	finish := map[int]func(*chModel.Chore) error{
		1: func(chore *chModel.Chore) error {
			return h.choreRepo.CompleteChore(t.Context(), chore, nil, 1, &next, &due, &assignee, false)
		},
		2: func(chore *chModel.Chore) error {
			return h.choreRepo.SkipChore(t.Context(), chore, 1, &next, &assignee, nil)
		},
	}
	for id, done := range finish {
		require.NoError(t, db.Create(&chModel.Chore{ID: id, Name: "Weekly", CircleID: 1, CreatedBy: 1, AssignedTo: &assignee, IsActive: true,
			FrequencyType: chModel.FrequencyTypeWeekly, Frequency: 1, NextDueDate: &due}).Error)
		require.NoError(t, db.Create(&chModel.ChoreAssignees{ChoreID: id, UserID: 1}).Error)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/chores/"+strconv.Itoa(id)+"/start", nil))
		require.Equal(t, http.StatusOK, w.Code)
		var chore chModel.Chore
		require.NoError(t, db.First(&chore, id).Error)
		require.NotNil(t, chore.PlannedDate)
		if id == 2 { // upstream only skips a started chore whose history is dated
			require.NoError(t, db.Model(&chModel.ChoreHistory{}).Where("chore_id = 2").Update("performed_at", due).Error)
		}
		require.NoError(t, done(&chore))
		require.NoError(t, db.First(&chore, id).Error)
		var after chModel.Chore
		require.NoError(t, db.First(&after, id).Error)
		require.Nil(t, after.PlannedDate)
		require.True(t, after.IsActive)
		require.WithinDuration(t, next, *after.NextDueDate, time.Second)
	}
}
