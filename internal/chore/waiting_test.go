package chore

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type waitingRig struct {
	t      *testing.T
	router *gin.Engine
	h      *Handler
	db     *gorm.DB
}

func newWaitingRig(t *testing.T) *waitingRig {
	router, h, db := newEditChoreTestHandler(t)
	router.PUT("/chores/:id/start", h.StartChore)
	router.DELETE("/chores/:id/start", h.CancelStart)
	router.PUT("/chores/:id/waiting", h.SetWaiting)
	router.DELETE("/chores/:id/waiting", h.CancelWaiting)
	router.GET("/list", h.GetChores)
	router.GET("/chores/:id/details", h.GetChoreDetail)
	return &waitingRig{t, router, h, db}
}

func (r *waitingRig) call(want int, method, path, body string) string {
	r.t.Helper()
	w := httptest.NewRecorder()
	r.router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	require.Equal(r.t, want, w.Code, w.Body.String())
	return w.Body.String()
}

func (r *waitingRig) add(chore chModel.Chore) {
	r.t.Helper()
	assignee := 1
	if chore.AssignStrategy == "" {
		chore.AssignStrategy = chModel.AssignmentStrategyKeepLastAssigned
	}
	chore.Name, chore.CircleID, chore.CreatedBy, chore.AssignedTo, chore.IsActive = "Task", 1, 1, &assignee, true
	if chore.FrequencyType == "" {
		chore.FrequencyType = chModel.FrequencyTypeOnce
	}
	require.NoError(r.t, r.db.Create(&chore).Error)
	require.NoError(r.t, r.db.Create(&chModel.ChoreAssignees{ChoreID: chore.ID, UserID: 1}).Error)
}

func (r *waitingRig) read(id int) chModel.Chore {
	r.t.Helper()
	var chore chModel.Chore
	require.NoError(r.t, r.db.First(&chore, id).Error)
	return chore
}

func (r *waitingRig) wait(id int) *chModel.Waiting {
	r.t.Helper()
	chore := r.read(id)
	return chore.Waiting()
}

func inDays(days int) string {
	return time.Now().AddDate(0, 0, days).Format(chModel.DateOnlyLayout)
}

// Putting a chore aside and cancelling leaves it exactly as it was.
func TestWaitingAndBack(t *testing.T) {
	r := newWaitingRig(t)
	due, planned := time.Now().UTC().AddDate(0, 0, 9).Truncate(time.Second), inDays(2)
	r.add(chModel.Chore{ID: 1, NextDueDate: &due, Priority: 1, ChoreMetadata: chModel.ChoreMetadata{PlannedDate: &planned}})
	r.add(chModel.Chore{ID: 2, Notification: true, NotificationMetadataV2: &chModel.NotificationMetadata{Templates: []*chModel.NotificationTemplate{{Value: 0, Unit: "m"}}}})
	for _, id := range []int{1, 2} {
		before := r.read(id)
		path := fmt.Sprintf("/chores/%d/waiting", id)
		answer := r.call(200, http.MethodPut, path, `{"until":"`+inDays(3)+`","for":"the client"}`)
		require.Contains(t, answer, `"for":"the client"`)
		held := r.read(id)
		require.True(t, held.IsWaiting(time.Now(), ""))
		require.Equal(t, before.NextDueDate, held.NextDueDate)
		require.Equal(t, before.PlannedDate, held.PlannedDate)
		require.Equal(t, before.Status, held.Status)
		require.Greater(t, held.SyncVersion, before.SyncVersion, "other devices hear of it")
		require.Contains(t, r.call(200, http.MethodGet, fmt.Sprintf("/chores/%d/details", id), ""), `"until":"`+inDays(3))

		r.call(200, http.MethodPut, path, `{"until":"`+inDays(5)+`"}`) // another day
		require.Equal(t, inDays(5), r.wait(id).Until)
		r.call(200, http.MethodDelete, path, "")
		r.call(200, http.MethodDelete, path, "") // a second tap is harmless
		after := r.read(id)
		after.SyncVersion, after.UpdatedAt = before.SyncVersion, before.UpdatedAt
		require.Equal(t, before, after)
	}
	for _, body := range []string{`{"until":"` + inDays(0) + `"}`, `{"until":"tomorrow"}`, `{"now":true}`} {
		r.call(400, http.MethodPut, "/chores/1/waiting", body)
	}
	require.NoError(t, r.db.Model(&chModel.Chore{}).Where("id = 1").Update("is_active", false).Error)
	r.call(400, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(3)+`"}`)
}

// With no date it waits until it is taken back, or until it is due; how long
// it has been waiting survives a change and an undo.
func TestWaitingWithNoDate(t *testing.T) {
	r := newWaitingRig(t)
	r.add(chModel.Chore{ID: 1})
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"for":"the client"}`)
	later := time.Now().AddDate(1, 0, 0)
	held := r.read(1)
	require.True(t, held.IsWaiting(later, ""))
	require.Contains(t, r.call(200, http.MethodGet, "/list?waiting=only", ""), `"until":""`)

	began := time.Now().UTC().AddDate(0, 0, -5).Truncate(time.Second)
	aged := *held.Waiting()
	aged.Since = began
	require.NoError(t, r.db.Model(&held).Update("notification_meta_v2", held.NotificationMetadataV2.WithWaiting(&aged)).Error)
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(3)+`"}`)
	require.True(t, began.Equal(r.wait(1).Since), "a change is not a new wait")
	r.call(200, http.MethodPut, "/chores/1/waiting", `{}`)
	require.True(t, began.Equal(r.wait(1).Since))

	r.call(200, http.MethodPut, "/chores/1/waiting", `{"now":true}`)
	back := r.read(1)
	require.False(t, back.IsWaiting(time.Now(), ""))
	undo := `{"since":"` + began.Format(time.RFC3339) + `"}`
	r.call(200, http.MethodPut, "/chores/1/waiting", undo)
	require.True(t, began.Equal(r.wait(1).Since), "undone, it goes on from where it was")
	r.call(200, http.MethodDelete, "/chores/1/waiting", "")
	require.Nil(t, r.wait(1))
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"since":"2999-01-01T00:00:00Z"}`)
	require.False(t, r.wait(1).Since.After(time.Now()), "never in the future")

	due := time.Now().UTC().AddDate(0, 0, 4)
	require.NoError(t, r.db.Model(&chModel.Chore{}).Where("id = 1").Update("next_due_date", due).Error)
	dated := r.read(1)
	require.True(t, dated.IsWaiting(time.Now().AddDate(0, 0, 3), ""))
	require.False(t, dated.IsWaiting(time.Now().AddDate(0, 0, 4), ""), "a due date is never hidden")
}

func TestWaitingPausesWhatIsInProgress(t *testing.T) {
	r := newWaitingRig(t)
	r.add(chModel.Chore{ID: 1})
	session := func() chModel.TimeSession {
		var sessions []chModel.TimeSession
		require.NoError(t, r.db.Where("chore_id = 1").Find(&sessions).Error)
		require.Len(t, sessions, 1)
		return sessions[0]
	}
	r.call(200, http.MethodPut, "/chores/1/start", "")
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(3)+`"}`)
	require.Equal(t, chModel.ChoreStatusPaused, r.read(1).Status)
	require.Equal(t, chModel.TimeSessionStatusPaused, session().Status, "no time is counted while waiting")
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(4)+`"}`)
	r.call(200, http.MethodDelete, "/chores/1/waiting", "")
	require.Equal(t, chModel.ChoreStatusInProgress, r.read(1).Status, "cancelling puts it back in progress")
	require.Equal(t, chModel.TimeSessionStatusActive, session().Status)

	// Back now: it is to be done, and starting it takes the mark off.
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(3)+`","for":"a part"}`)
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"now":true}`)
	back := r.read(1)
	require.False(t, back.IsWaiting(time.Now(), ""))
	require.Equal(t, "a part", back.Waiting().For)
	require.Contains(t, r.call(200, http.MethodPut, "/chores/1/start", ""), `"waiting":null`)
	require.Nil(t, r.wait(1))
	require.Equal(t, inDays(0), *r.read(1).PlannedDate)
	r.call(200, http.MethodDelete, "/chores/1/start", "")
	require.Nil(t, r.read(1).PlannedDate, "the day planned before the first start")

	// Once back, taking the mark off does not start the clock.
	r.call(200, http.MethodPut, "/chores/1/start", "")
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(3)+`"}`)
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"now":true}`)
	r.call(200, http.MethodDelete, "/chores/1/waiting", "")
	require.Equal(t, chModel.ChoreStatusPaused, r.read(1).Status)
}

// A source writing its chore again, by either API, changes what it sends and
// neither ends the wait nor closes or reopens the chore.
func TestSourcesDoNotEndTheWait(t *testing.T) {
	r := newWaitingRig(t)
	api := &API{choreRepo: r.h.choreRepo, circleRepo: r.h.circleRepo}
	r.router.PUT("/eapi/:id", api.UpdateChore)
	for id, system := range []string{"review-server", "anytype", "my-invoices", "manager"} {
		id, system := id+1, system
		external := "item:1"
		r.add(chModel.Chore{ID: id, ChoreMetadata: chModel.ChoreMetadata{SourceSystem: &system, SourceExternalID: &external}})
		r.call(200, http.MethodPut, fmt.Sprintf("/chores/%d/waiting", id), `{"until":"`+inDays(6)+`","for":"them"}`)
		wait := r.wait(id)
		check := func(name string) {
			t.Helper()
			chore := r.read(id)
			require.Equal(t, name, chore.Name)
			require.Equal(t, wait, chore.Waiting())
			require.True(t, chore.IsActive)
			require.Equal(t, chModel.ChoreStatusNoStatus, chore.Status)
			require.True(t, chore.IsWaiting(time.Now(), ""))
		}
		for i, settings := range []string{`null`, `{"templates":[{"value":0,"unit":"d"}]}`, `{}`} {
			name := fmt.Sprintf("From the source %d", i)
			r.call(200, http.MethodPut, "/chores", fmt.Sprintf(`{"id":%d,"name":%q,"frequencyType":"once","assignStrategy":"random",
				"assignees":[{"userId":1}],"assignedTo":1,"notificationMetadata":%s,"plannedDate":%q,"waiting":null}`, id, name, settings, inDays(1)))
			check(name)
			require.Equal(t, inDays(1), *r.read(id).PlannedDate)
		}
		r.call(200, http.MethodPut, fmt.Sprintf("/eapi/%d", id), `{"name":"By the other API","dueDate":"`+inDays(20)+`","source":{"sync":{"status":"ok"}}}`)
		check("By the other API")
	}

	// A due date moved before the return brings the chore back that day.
	r.call(200, http.MethodPut, "/eapi/1", `{"dueDate":"`+inDays(2)+`"}`)
	chore := r.read(1)
	require.True(t, chore.IsWaiting(time.Now().AddDate(0, 0, 1), ""))
	require.False(t, chore.IsWaiting(time.Now().AddDate(0, 0, 2), ""))
}

func TestWaitingEndsWithTheOccurrence(t *testing.T) {
	r := newWaitingRig(t)
	due, assignee := time.Now().UTC().AddDate(0, 0, 1), 1
	next := due.AddDate(0, 0, 7)
	for id := 1; id <= 2; id++ {
		r.add(chModel.Chore{ID: id, FrequencyType: chModel.FrequencyTypeWeekly, Frequency: 1, NextDueDate: &due})
		r.call(200, http.MethodPut, fmt.Sprintf("/chores/%d/waiting", id), `{"until":"`+inDays(12)+`"}`)
	}
	done, skipped := r.read(1), r.read(2)
	require.NoError(t, r.h.choreRepo.CompleteChore(t.Context(), &done, nil, 1, &next, &due, &assignee, false))
	require.NoError(t, r.h.choreRepo.SkipChore(t.Context(), &skipped, 1, &next, &assignee, nil))
	for id := 1; id <= 2; id++ {
		chore := r.read(id)
		require.Nil(t, chore.Waiting(), "the next occurrence waits for nothing")
		require.True(t, chore.IsActive)
		require.True(t, next.Equal(*chore.NextDueDate))
	}
}

func TestListLeavesOutWhatWaits(t *testing.T) {
	r := newWaitingRig(t)
	r.add(chModel.Chore{ID: 1})
	r.add(chModel.Chore{ID: 2})
	r.add(chModel.Chore{ID: 3})
	r.call(200, http.MethodPut, "/chores/2/waiting", `{"until":"`+inDays(3)+`"}`)
	r.call(200, http.MethodPut, "/chores/3/waiting", `{"until":"`+inDays(3)+`"}`)
	r.call(200, http.MethodPut, "/chores/3/waiting", `{"now":true}`)
	ids := func(query string) (ids []int) {
		var answer struct {
			Res []struct {
				ID int `json:"id"`
			} `json:"res"`
		}
		require.NoError(t, json.Unmarshal([]byte(r.call(200, http.MethodGet, "/list"+query, "")), &answer))
		for _, chore := range answer.Res {
			ids = append(ids, chore.ID)
		}
		return
	}
	require.ElementsMatch(t, []int{1, 2, 3}, ids(""))
	require.ElementsMatch(t, []int{1, 3}, ids("?waiting=exclude"))
	require.ElementsMatch(t, []int{2}, ids("?waiting=only"))
}

// Undoing a completion gives a one-time chore back as it was, due date
// included, and with its wait.
func TestUndoKeepsTheDueDate(t *testing.T) {
	r := newWaitingRig(t)
	r.router.POST("/chores/:id/do", r.h.CompleteChore)
	r.router.POST("/chores/:id/undo", r.h.UndoChore)
	due := time.Now().UTC().AddDate(0, 0, 9).Truncate(time.Second)
	r.add(chModel.Chore{ID: 1, NextDueDate: &due})
	r.add(chModel.Chore{ID: 2, NextDueDate: &due, FrequencyType: chModel.FrequencyTypeTrigger})
	r.add(chModel.Chore{ID: 3})
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"until":"`+inDays(3)+`"}`)
	for id, want := range map[int]*time.Time{1: &due, 2: &due, 3: nil} {
		path := fmt.Sprintf("/chores/%d/", id)
		r.call(200, http.MethodPost, path+"do", `{}`)
		require.False(t, r.read(id).IsActive, id)
		r.call(200, http.MethodPost, path+"undo", `{}`)
		back := r.read(id)
		require.True(t, back.IsActive, id)
		if want == nil {
			require.Nil(t, back.NextDueDate, id)
		} else {
			require.NotNil(t, back.NextDueDate, id)
			require.True(t, want.Equal(*back.NextDueDate), id)
		}
	}
	require.NotNil(t, r.wait(1))
}
