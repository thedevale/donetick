package gtasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	chRepo "donetick.com/core/internal/chore/repo"
	uModel "donetick.com/core/internal/user/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// memAPI is Google Tasks in memory.
type memAPI struct {
	mu      sync.Mutex
	lists   map[string]bool
	tasks   map[string]map[string]*googleTask // list -> id -> task
	seq     int
	calls   []string
	failOn  string // method that fails once with failErr
	failErr error
}

func newMemAPI() *memAPI {
	return &memAPI{lists: map[string]bool{}, tasks: map[string]map[string]*googleTask{}}
}

func (m *memAPI) fail(method string) error {
	m.calls = append(m.calls, method)
	if m.failOn == method {
		m.failOn = ""
		return m.failErr
	}
	return nil
}

func (m *memAPI) createList(_ context.Context, title string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("createList"); err != nil {
		return "", err
	}
	m.seq++
	id := fmt.Sprintf("list-%d", m.seq)
	m.lists[id] = true
	m.tasks[id] = map[string]*googleTask{}
	return id, nil
}

func (m *memAPI) listExists(_ context.Context, listID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("listExists"); err != nil {
		return false, err
	}
	return m.lists[listID], nil
}

func (m *memAPI) insertTask(_ context.Context, listID string, task googleTask) (googleTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("insertTask"); err != nil {
		return googleTask{}, err
	}
	if !m.lists[listID] {
		return googleTask{}, &googleError{Status: http.StatusNotFound}
	}
	m.seq++
	task.ID, task.Updated = fmt.Sprintf("task-%d", m.seq), fmt.Sprintf("u%d", m.seq)
	copied := task
	m.tasks[listID][task.ID] = &copied
	return task, nil
}

func (m *memAPI) patchTask(_ context.Context, listID, taskID string, patch any) (googleTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("patchTask"); err != nil {
		return googleTask{}, err
	}
	task := m.tasks[listID][taskID]
	if task == nil {
		return googleTask{}, &googleError{Status: http.StatusNotFound}
	}
	switch p := patch.(type) {
	case googleTask:
		p.ID = taskID
		*task = p
	case map[string]string:
		task.Status = p["status"]
		if task.Status != "completed" {
			task.Completed = ""
		}
	default:
		panic(fmt.Sprintf("unexpected patch %T", patch))
	}
	m.seq++
	task.Updated = fmt.Sprintf("u%d", m.seq)
	return *task, nil
}

func (m *memAPI) changedTasks(_ context.Context, listID string, _ time.Time) ([]googleTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("changedTasks"); err != nil {
		return nil, err
	}
	if !m.lists[listID] {
		return nil, &googleError{Status: http.StatusNotFound}
	}
	var out []googleTask
	for _, task := range m.tasks[listID] {
		out = append(out, *task)
	}
	return out, nil
}

// tick is the user ticking a task on Google.
func (m *memAPI) tick(title string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, tasks := range m.tasks {
		for _, task := range tasks {
			if task.Title == title {
				m.seq++
				task.Status, task.Updated, task.Completed = "completed", fmt.Sprintf("u%d", m.seq), "2026-12-15T08:00:00.000Z"
			}
		}
	}
}

func (m *memAPI) deleteTask(_ context.Context, listID, taskID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.fail("deleteTask"); err != nil {
		return err
	}
	delete(m.tasks[listID], taskID)
	return nil
}

// only returns the tasks of the one list, by title.
func (m *memAPI) byTitle() map[string]googleTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]googleTask{}
	for _, tasks := range m.tasks {
		for _, task := range tasks {
			out[task.Title] = *task
		}
	}
	return out
}

func (m *memAPI) writes() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, call := range m.calls {
		if call != "listExists" {
			out = append(out, call)
		}
	}
	return out
}

func (m *memAPI) reset() {
	m.mu.Lock()
	m.calls = nil
	m.mu.Unlock()
}

type fakeChores struct{ chores []*chModel.Chore }

func (f *fakeChores) GetChores(context.Context, int, int, bool, *chRepo.SyncOptions, bool) ([]*chModel.Chore, error) {
	var out []*chModel.Chore
	for _, c := range f.chores {
		if c.IsActive {
			copied := *c
			out = append(out, &copied)
		}
	}
	return out, nil
}

type pushFixture struct {
	db     *gorm.DB
	api    *memAPI
	chores *fakeChores
	p      *pusher
	now    time.Time
	rome   *time.Location
	user   pushUser
}

func newPushFixture(t *testing.T) *pushFixture {
	t.Helper()
	db := testDB(t)
	require.NoError(t, db.AutoMigrate(&chModel.ChoreHistory{}))
	rome, _ := time.LoadLocation("Europe/Rome")
	f := &pushFixture{db: db, api: newMemAPI(), chores: &fakeChores{}, rome: rome,
		now: time.Date(2026, 12, 15, 10, 0, 0, 0, rome), user: pushUser{ID: 1, CircleID: 1, Timezone: "Europe/Rome"}}
	f.p = &pusher{db: db, chores: f.chores, baseURL: "https://dt.example", now: func() time.Time { return f.now }}
	return f
}

func (f *pushFixture) day(day string) *time.Time {
	d, _ := time.ParseInLocation("2006-01-02", day, f.rome)
	return timePtr(chModel.EndOfDate(d, f.rome).UTC())
}

func (f *pushFixture) add(id int, name, due string, mutate func(*chModel.Chore)) *chModel.Chore {
	c := &chModel.Chore{ID: id, Name: name, IsActive: true, FrequencyType: chModel.FrequencyTypeOnce,
		AssignedTo: intPtr(1), AllDay: true, FrequencyMetadataV2: &chModel.FrequencyMetadata{Timezone: "Europe/Rome"},
		UpdatedAt: f.now.Add(-time.Second)}
	if due != "" {
		c.NextDueDate = f.day(due)
	}
	if mutate != nil {
		mutate(c)
	}
	f.chores.chores = append(f.chores.chores, c)
	return c
}

func (f *pushFixture) complete(t *testing.T, c *chModel.Chore) {
	t.Helper()
	require.NoError(t, f.db.Create(&chModel.ChoreHistory{ChoreID: c.ID, CompletedBy: 1, Status: chModel.ChoreHistoryStatusCompleted,
		PerformedAt: timePtr(f.now), DueDate: c.NextDueDate}).Error)
}

func (f *pushFixture) round(t *testing.T) roundResult {
	t.Helper()
	f.api.reset()
	result, err := f.p.reconcile(context.Background(), f.user, DefaultSettings(1), f.api)
	require.NoError(t, err)
	return result
}

func TestReconcile(t *testing.T) {
	t.Run("first round creates the list and the tasks, the next one writes nothing", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Montare il video", "2026-12-16", nil)
		f.add(2, "Di qualcun altro", "2026-12-16", func(c *chModel.Chore) { c.AssignedTo = intPtr(2) })
		f.add(3, "Privata", "2026-12-16", func(c *chModel.Chore) { c.IsPrivate = true })
		f.add(4, "Senza data", "", nil)

		result := f.round(t)
		require.Equal(t, 2, result.Created)
		require.Equal(t, 2, result.Open)
		tasks := f.api.byTitle()
		require.Len(t, tasks, 2)
		require.Equal(t, "2026-12-16T00:00:00.000Z", *tasks["Montare il video"].Due)
		require.Nil(t, tasks["Senza data"].Due)
		require.Contains(t, tasks["Montare il video"].Notes, "https://dt.example/chores/1")
		require.NotContains(t, tasks, "Privata")

		result = f.round(t)
		require.False(t, result.wrote())
		require.Empty(t, f.api.calls, "nothing changed: no call to Google at all")
	})

	t.Run("starting a chore, or cancelling the start, writes nothing to Google", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Montare", "2026-12-20", func(c *chModel.Chore) { c.FrequencyType = chModel.FrequencyTypeWeekly })
		f.round(t)
		c.Status = chModel.ChoreStatusInProgress
		started := &chModel.ChoreHistory{ChoreID: 1, CompletedBy: 1, Status: chModel.ChoreHistoryStatusStarted, DueDate: c.NextDueDate}
		require.NoError(t, f.db.Create(started).Error)
		require.False(t, f.round(t).wrote())
		require.Empty(t, f.api.calls)
		c.Status = chModel.ChoreStatusNoStatus
		require.NoError(t, f.db.Delete(started).Error)
		require.False(t, f.round(t).wrote())
		require.Empty(t, f.api.calls)
	})

	t.Run("an edit patches the same task; the planned day moves it without touching the deadline", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Montare", "2026-12-20", nil)
		f.round(t)
		id := f.api.byTitle()["Montare"].ID

		c.Name = "Montare il video 13"
		require.Equal(t, 1, f.round(t).Updated)
		require.Equal(t, id, f.api.byTitle()["Montare il video 13"].ID)

		c.PlannedDate = strPtr("2026-12-17")
		require.Equal(t, 1, f.round(t).Updated)
		task := f.api.byTitle()["Montare il video 13"]
		require.Equal(t, id, task.ID)
		require.Equal(t, "2026-12-17T00:00:00.000Z", *task.Due)
		require.Contains(t, task.Notes, "Scadenza: 20/12")
	})

	t.Run("a recurring chore completed: the done occurrence is ticked, the next one is a new task", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Backup", "2026-12-16", func(c *chModel.Chore) { c.FrequencyType = chModel.FrequencyTypeWeekly })
		f.round(t)
		first := f.api.byTitle()["Backup"].ID

		f.complete(t, c)
		c.NextDueDate = f.day("2026-12-23")
		result := f.round(t)
		require.Equal(t, 1, result.Completed)
		require.Equal(t, 1, result.Created)
		require.Equal(t, []string{"patchTask", "insertTask"}, f.api.writes())
		require.Len(t, f.api.tasks["list-1"], 2)
		for id, task := range f.api.tasks["list-1"] {
			if id == first {
				require.Equal(t, "completed", task.Status)
			} else {
				require.Equal(t, "needsAction", task.Status)
				require.Equal(t, "2026-12-23T00:00:00.000Z", *task.Due)
			}
		}
	})

	t.Run("a one-time chore completed stays on Google as completed", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Pagare F24", "2026-12-16", nil)
		f.round(t)
		f.complete(t, c)
		c.IsActive = false
		result := f.round(t)
		require.Equal(t, 1, result.Completed)
		require.Zero(t, result.Removed)
		require.Equal(t, "completed", f.api.byTitle()["Pagare F24"].Status)
		require.Zero(t, result.Open)
	})

	t.Run("archived, filtered out or deleted without completion: removed from Google", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Annullata", "2026-12-16", nil)
		f.round(t)
		c.IsActive = false
		require.Equal(t, 1, f.round(t).Removed)
		require.Empty(t, f.api.byTitle())
		var links int64
		f.db.Model(&Link{}).Count(&links)
		require.Zero(t, links)
	})

	t.Run("rescheduled without completion: the same task moves to the new day", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Spostata", "2026-12-16", nil)
		f.round(t)
		id := f.api.byTitle()["Spostata"].ID
		c.NextDueDate = f.day("2026-12-19")
		result := f.round(t)
		require.Equal(t, 1, result.Updated)
		require.Zero(t, result.Created+result.Removed)
		require.Equal(t, id, f.api.byTitle()["Spostata"].ID)
		require.Equal(t, "2026-12-19T00:00:00.000Z", *f.api.byTitle()["Spostata"].Due)
	})

	t.Run("a task deleted on Google is not brought back; the next occurrence is", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Settimanale", "2026-12-16", func(c *chModel.Chore) { c.FrequencyType = chModel.FrequencyTypeWeekly })
		f.round(t)
		delete(f.api.tasks["list-1"], f.api.byTitle()["Settimanale"].ID)

		c.Name = "Settimanale!"
		result := f.round(t)
		require.Zero(t, result.Created)
		require.Empty(t, f.api.byTitle())
		require.False(t, f.round(t).wrote(), "and it does not try again")

		f.complete(t, c)
		c.NextDueDate = f.day("2026-12-23")
		require.Equal(t, 1, f.round(t).Created)
		require.Len(t, f.api.byTitle(), 1)
	})

	t.Run("the list deleted on Google: a new list with every task", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Uno", "2026-12-16", nil)
		f.add(2, "Due", "2026-12-17", nil)
		f.round(t)
		delete(f.api.lists, "list-1")
		delete(f.api.tasks, "list-1")
		c.Name = "Uno!"
		result := f.round(t)
		require.Equal(t, 2, result.Created)
		var list List
		require.NoError(t, f.db.Take(&list).Error)
		require.NotEqual(t, "list-1", list.GoogleListID)
		require.Len(t, f.api.byTitle(), 2)
	})

	t.Run("too many removals at once: none is done", func(t *testing.T) {
		f := newPushFixture(t)
		for i := 1; i <= maxDeletesPerRound+1; i++ {
			f.add(i, fmt.Sprintf("T%d", i), "2026-12-16", func(c *chModel.Chore) { c.ProjectID = intPtr(9) })
		}
		f.round(t)
		settings := DefaultSettings(1)
		settings.ProjectIDs = []int{3} // a filter that now matches nothing
		f.api.reset()
		result, err := f.p.reconcile(context.Background(), f.user, settings, f.api)
		require.ErrorIs(t, err, errTooManyRemovals)
		require.Equal(t, maxDeletesPerRound+1, result.Held)
		require.Empty(t, f.api.writes())
		require.Len(t, f.api.byTitle(), maxDeletesPerRound+1)
	})

	t.Run("Google fails mid-round: what was written stays, no duplicates after", func(t *testing.T) {
		f := newPushFixture(t)
		for i := 1; i <= 3; i++ {
			f.add(i, fmt.Sprintf("T%d", i), "2026-12-16", nil)
		}
		f.api.failOn, f.api.failErr = "insertTask", &googleError{Status: 503, Retryable: true}
		f.api.seq = 0
		// the first insert fails: nothing is created and the round stops
		_, err := f.p.reconcile(context.Background(), f.user, DefaultSettings(1), f.api)
		require.Error(t, err)
		result := f.round(t)
		require.Equal(t, 3, result.Created)
		require.Len(t, f.api.byTitle(), 3)
		require.False(t, f.round(t).wrote())
	})

	t.Run("an undo of a completion reopens the task", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Ops", "2026-12-16", func(c *chModel.Chore) { c.FrequencyType = chModel.FrequencyTypeWeekly })
		f.round(t)
		f.complete(t, c)
		c.NextDueDate = f.day("2026-12-23")
		f.round(t)

		require.NoError(t, f.db.Where("chore_id = ?", 1).Delete(&chModel.ChoreHistory{}).Error)
		c.NextDueDate = f.day("2026-12-16")
		result := f.round(t)
		require.Equal(t, 1, result.Reopened)
		require.Equal(t, 1, result.Removed)
		require.Len(t, f.api.byTitle(), 1)
		require.Equal(t, "needsAction", f.api.byTitle()["Ops"].Status)
	})
}

func TestTasksClient(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+string(body))
		mu.Unlock()
		switch {
		case r.URL.Path == "/token":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 3600})
		case strings.Contains(r.URL.Path, "/busy"):
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
		case strings.Contains(r.URL.Path, "/quota"):
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"error":{"errors":[{"reason":"rateLimitExceeded"}]}}`))
		case strings.Contains(r.URL.Path, "/denied"):
			w.WriteHeader(http.StatusUnauthorized)
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPatch:
			w.Write([]byte(`{"id":"t1","status":"completed","updated":"x"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	flow := newOAuthFlow("id", "secret", "https://dt.example/cb",
		googleEndpoints{TokenURL: server.URL + "/token", TasksAPI: server.URL + "/tasks"}, nil, server.Client())
	client := flow.tasksClient(context.Background(), "1//refresh")
	ctx := context.Background()

	_, err := client.insertTask(ctx, "busy", googleTask{})
	var g *googleError
	require.True(t, errors.As(err, &g))
	require.True(t, g.Retryable)
	require.Equal(t, 7*time.Second, g.RetryAfter)

	_, err = client.patchTask(ctx, "l", "quota", map[string]string{"status": "completed"})
	require.True(t, errors.As(err, &g))
	require.True(t, g.Retryable, "403 rateLimitExceeded is a pause, not a refusal")

	_, err = client.patchTask(ctx, "l", "denied", map[string]string{})
	require.True(t, errors.As(err, &g))
	require.True(t, g.Auth)

	require.NoError(t, client.deleteTask(ctx, "l", "gone"), "deleting a task already gone is fine")
	exists, err := client.listExists(ctx, "gone")
	require.NoError(t, err)
	require.False(t, exists)

	updated, err := client.patchTask(ctx, "l", "t1", map[string]string{"status": "completed"})
	require.NoError(t, err)
	require.Equal(t, "completed", updated.Status)
	mu.Lock()
	defer mu.Unlock()
	require.Contains(t, seen, `PATCH /tasks/lists/l/tasks/t1 {"status":"completed"}`, "completing sends only the status")
	for _, line := range seen {
		require.NotContains(t, line, "1//refresh", "the refresh token goes only to the token endpoint")
	}
}

func TestWorker(t *testing.T) {
	setup := func(t *testing.T) (*harness, *memAPI) {
		x := newHarness(t, fullConfig(t))
		require.NoError(t, x.db.AutoMigrate(&chModel.ChoreHistory{}, &uModel.User{}))
		require.NoError(t, x.db.Create(&uModel.User{ID: 1, Username: "ale", CircleID: 1, Timezone: "Europe/Rome"}).Error)
		require.NoError(t, x.db.Create(&chModel.Chore{ID: 1, Name: "Montare", CircleID: 1, CreatedBy: 1, IsActive: true,
			FrequencyType: chModel.FrequencyTypeOnce, AssignedTo: intPtr(1), NextDueDate: timePtr(time.Now().Add(48 * time.Hour))}).Error)
		sealed, err := x.h.sealer.seal(1, "1//refresh-secret")
		require.NoError(t, err)
		require.NoError(t, x.db.Create(&Account{UserID: 1, Email: "ale@example.com", RefreshTokenEnc: sealed,
			Status: StatusConnected, ConnectedAt: time.Now()}).Error)
		api := newMemAPI()
		x.h.worker.newAPI = func(token string) tasksAPI {
			require.Equal(t, "1//refresh-secret", token)
			return api
		}
		return x, api
	}
	ctx := context.Background()

	t.Run("off until turned on, then pushes and records the round", func(t *testing.T) {
		x, api := setup(t)
		require.NoError(t, x.h.worker.runUser(ctx, 1, true))
		require.Empty(t, api.calls, "the push is off")

		res := x.do(t, http.MethodPut, "/settings", 1, `{"enabled":true,"includeUndated":true,"includeRecurring":true}`)
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		require.NoError(t, x.h.worker.runUser(ctx, 1, false))
		require.Len(t, api.byTitle(), 1)

		var account Account
		require.NoError(t, x.db.Take(&account, "user_id = 1").Error)
		require.NotNil(t, account.LastSyncAt)
		require.Equal(t, 1, account.SyncedCount)
		require.Nil(t, account.LastError)

		api.reset()
		require.NoError(t, x.h.worker.runUser(ctx, 1, false))
		require.Equal(t, []string{"changedTasks"}, api.calls, "nothing changed in Donetick: only the read of the ticks")

		status := x.do(t, http.MethodGet, "", 1, "").Body.String()
		require.Contains(t, status, `"syncedCount":1`)
		require.Contains(t, status, `"pushAvailable":true`)
	})

	t.Run("a refused token stops the push until Google is connected again", func(t *testing.T) {
		x, api := setup(t)
		require.Equal(t, http.StatusOK, x.do(t, http.MethodPut, "/settings", 1, `{"enabled":true,"includeUndated":true}`).Code)
		api.failOn, api.failErr = "createList", &googleError{Status: 401, Auth: true}
		require.Error(t, x.h.worker.runUser(ctx, 1, true))
		var account Account
		require.NoError(t, x.db.Take(&account, "user_id = 1").Error)
		require.Equal(t, StatusReconnect, account.Status)
		require.NotNil(t, account.LastError)

		api.reset()
		require.NoError(t, x.h.worker.runUser(ctx, 1, true))
		require.Empty(t, api.calls)
		require.Contains(t, x.do(t, http.MethodGet, "", 1, "").Body.String(), StatusReconnect)
	})

	t.Run("Google busy: the worker waits before trying again", func(t *testing.T) {
		x, api := setup(t)
		require.Equal(t, http.StatusOK, x.do(t, http.MethodPut, "/settings", 1, `{"enabled":true,"includeUndated":true}`).Code)
		api.failOn, api.failErr = "createList", &googleError{Status: 429, Retryable: true, RetryAfter: 10 * time.Minute}
		require.Error(t, x.h.worker.runUser(ctx, 1, false))
		api.reset()
		require.NoError(t, x.h.worker.runUser(ctx, 1, false))
		require.Empty(t, api.calls, "still waiting")
		require.NoError(t, x.h.worker.runUser(ctx, 1, true), "sync now does not wait")
		require.Len(t, api.byTitle(), 1)
	})

	t.Run("disconnecting turns the push off and forgets list and links", func(t *testing.T) {
		x, api := setup(t)
		require.Equal(t, http.StatusOK, x.do(t, http.MethodPut, "/settings", 1, `{"enabled":true,"includeUndated":true}`).Code)
		require.NoError(t, x.h.worker.runUser(ctx, 1, true))
		require.Equal(t, http.StatusOK, x.do(t, http.MethodDelete, "", 1, "").Code)
		for _, model := range []any{&Account{}, &List{}, &Link{}} {
			var count int64
			x.db.Model(model).Count(&count)
			require.Zero(t, count, "%T", model)
		}
		settings, _ := x.h.loadSettings(ctx, 1)
		require.False(t, settings.Enabled)
		require.Len(t, api.byTitle(), 1, "the tasks stay on Google")
	})
}

// fakeCompleter does what the completion route does to the fake chores.
type fakeCompleter struct {
	f      *pushFixture
	t      *testing.T
	calls  []int
	status int
	refuse string
}

func (c *fakeCompleter) complete(_ context.Context, user pushUser, choreID int, at time.Time) (int, string, error) {
	c.calls = append(c.calls, choreID)
	require.Equal(c.t, 1, user.ID)
	require.Equal(c.t, "2026-12-15T08:00:00Z", at.UTC().Format(time.RFC3339), "the time it was ticked on Google")
	if c.refuse != "" {
		return http.StatusBadRequest, c.refuse, nil
	}
	for _, chore := range c.f.chores.chores {
		if chore.ID != choreID || chore.RequireApproval {
			continue
		}
		c.f.complete(c.t, chore)
		if chore.FrequencyType == chModel.FrequencyTypeOnce {
			chore.IsActive = false
		} else {
			next := chore.NextDueDate.AddDate(0, 0, 7)
			chore.NextDueDate = &next
		}
	}
	return http.StatusOK, "", nil
}

func (f *pushFixture) pull(t *testing.T, done completer) (pullResult, []string) {
	t.Helper()
	f.api.reset()
	result, problems, err := f.p.pull(context.Background(), f.user, f.api, done)
	require.NoError(t, err)
	return result, problems
}

func TestPull(t *testing.T) {
	t.Run("nothing ticked: one read, nothing done", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Uno", "2026-12-16", nil)
		f.round(t)
		done := &fakeCompleter{f: f, t: t}
		result, problems := f.pull(t, done)
		require.Zero(t, result)
		require.Empty(t, problems)
		require.Equal(t, []string{"changedTasks"}, f.api.calls)
		require.Empty(t, done.calls)
		var list List
		require.NoError(t, f.db.Take(&list).Error)
		require.NotNil(t, list.PulledAt)
	})

	t.Run("a one-time chore ticked on Google is completed in Donetick and stays ticked", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Pagare F24", "2026-12-16", nil)
		f.round(t)
		f.api.tick("Pagare F24")
		done := &fakeCompleter{f: f, t: t}
		result, _ := f.pull(t, done)
		require.Equal(t, 1, result.Completed)
		require.Equal(t, []int{1}, done.calls)

		push := f.round(t)
		require.False(t, push.wrote(), "the task is already as it should be")
		require.Equal(t, "completed", f.api.byTitle()["Pagare F24"].Status)

		result, _ = f.pull(t, done)
		require.Zero(t, result.Completed, "a tick is used once")
		require.Len(t, done.calls, 1)
	})

	t.Run("a recurring chore ticked on Google: completed once, next occurrence is a new task", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Backup", "2026-12-16", func(c *chModel.Chore) { c.FrequencyType = chModel.FrequencyTypeWeekly })
		f.round(t)
		f.api.tick("Backup")
		done := &fakeCompleter{f: f, t: t}
		f.pull(t, done)
		push := f.round(t)
		require.Equal(t, 1, push.Created)
		require.Zero(t, push.Updated+push.Reopened)
		require.Len(t, f.api.tasks["list-1"], 2)
		open := 0
		for _, task := range f.api.tasks["list-1"] {
			if task.Status == "needsAction" {
				open++
				require.Equal(t, "2026-12-23T00:00:00.000Z", *task.Due)
			}
		}
		require.Equal(t, 1, open)
	})

	t.Run("a chore that closes only from its source: the tick is undone on Google", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Montare", "2026-12-16", func(c *chModel.Chore) {
			c.SourceSystem, c.SourceExternalID = strPtr("review-server"), strPtr("todo:1")
			c.CompletionMode = strPtr("source_verified")
		})
		f.round(t)
		require.Contains(t, f.api.byTitle()["Montare"].Notes, "Si chiude da")
		f.api.tick("Montare")
		done := &fakeCompleter{f: f, t: t}
		result, problems := f.pull(t, done)
		require.Equal(t, 1, result.Reopened)
		require.Empty(t, done.calls)
		require.Len(t, problems, 1)
		require.Equal(t, "needsAction", f.api.byTitle()["Montare"].Status)
		result, _ = f.pull(t, done)
		require.Zero(t, result.Reopened, "our own untick is not read as a change")
	})

	t.Run("a tick Donetick refuses is undone on Google, with the reason", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Presto", "2026-12-16", nil)
		f.round(t)
		f.api.tick("Presto")
		done := &fakeCompleter{f: f, t: t, refuse: "Chore is out of completion window"}
		result, problems := f.pull(t, done)
		require.Equal(t, 1, result.Refused)
		require.Contains(t, problems[0], "completion window")
		require.Equal(t, "needsAction", f.api.byTitle()["Presto"].Status)
		result, _ = f.pull(t, done)
		require.Zero(t, result.Refused)
		require.Len(t, done.calls, 1)
	})

	t.Run("a chore that needs approval waits for it: the task stays ticked, nothing is redone", func(t *testing.T) {
		f := newPushFixture(t)
		f.add(1, "Da approvare", "2026-12-16", func(c *chModel.Chore) { c.RequireApproval = true })
		f.round(t)
		f.api.tick("Da approvare")
		done := &fakeCompleter{f: f, t: t}
		result, _ := f.pull(t, done)
		require.Equal(t, 1, result.Completed)
		require.False(t, f.round(t).wrote())
		require.Equal(t, "completed", f.api.byTitle()["Da approvare"].Status)
		f.pull(t, done)
		require.Len(t, done.calls, 1)
	})

	t.Run("ticks on Donetick's own writes and on other lists are ignored", func(t *testing.T) {
		f := newPushFixture(t)
		c := f.add(1, "Fatta qui", "2026-12-16", nil)
		f.round(t)
		f.complete(t, c)
		c.IsActive = false
		f.round(t) // Donetick ticks it on Google itself
		done := &fakeCompleter{f: f, t: t}
		result, _ := f.pull(t, done)
		require.Zero(t, result)
		require.Empty(t, done.calls)
	})
}

func TestWorkerReadsGoogleEvenWithoutChanges(t *testing.T) {
	x := newHarness(t, fullConfig(t))
	require.NoError(t, x.db.AutoMigrate(&chModel.ChoreHistory{}, &uModel.User{}))
	require.NoError(t, x.db.Create(&uModel.User{ID: 1, Username: "ale", CircleID: 1, Timezone: "Europe/Rome"}).Error)
	require.NoError(t, x.db.Create(&chModel.Chore{ID: 1, Name: "Montare", CircleID: 1, CreatedBy: 1, IsActive: true,
		FrequencyType: chModel.FrequencyTypeOnce, AssignedTo: intPtr(1), NextDueDate: timePtr(time.Now().Add(48 * time.Hour))}).Error)
	sealed, err := x.h.sealer.seal(1, "1//refresh-secret")
	require.NoError(t, err)
	require.NoError(t, x.db.Create(&Account{UserID: 1, Email: "ale@example.com", RefreshTokenEnc: sealed,
		Status: StatusConnected, ConnectedAt: time.Now()}).Error)
	api := newMemAPI()
	x.h.worker.newAPI = func(string) tasksAPI { return api }
	var completed []int
	x.h.worker.completer = completerFunc(func(_ context.Context, user pushUser, choreID int, _ time.Time) (int, string, error) {
		require.Equal(t, "ale", user.Username)
		completed = append(completed, choreID)
		require.NoError(t, x.db.Model(&chModel.Chore{}).Where("id = ?", choreID).Update("is_active", false).Error)
		require.NoError(t, x.db.Create(&chModel.ChoreHistory{ChoreID: choreID, CompletedBy: 1, Status: chModel.ChoreHistoryStatusCompleted}).Error)
		return http.StatusOK, "", nil
	})
	ctx := context.Background()
	require.Equal(t, http.StatusOK, x.do(t, http.MethodPut, "/settings", 1, `{"enabled":true,"includeUndated":true}`).Code)
	require.NoError(t, x.h.worker.runUser(ctx, 1, true))
	require.Len(t, api.byTitle(), 1)

	api.tick("Montare")
	api.reset()
	require.NoError(t, x.h.worker.runUser(ctx, 1, false))
	require.Equal(t, []int{1}, completed, "read from Google although nothing changed in Donetick")
	require.Equal(t, "completed", api.byTitle()["Montare"].Status)
	var account Account
	require.NoError(t, x.db.Take(&account, "user_id = 1").Error)
	require.Zero(t, account.SyncedCount)
}

type completerFunc func(context.Context, pushUser, int, time.Time) (int, string, error)

func (f completerFunc) complete(ctx context.Context, user pushUser, choreID int, at time.Time) (int, string, error) {
	return f(ctx, user, choreID, at)
}

func TestGroupSummary(t *testing.T) {
	inGroup := func(id int) func(*chModel.Chore) {
		return func(c *chModel.Chore) { c.GroupID = intPtr(id) }
	}
	setup := func(t *testing.T) (*pushFixture, []*chModel.Chore) {
		f := newPushFixture(t)
		require.NoError(t, f.db.Create(&chModel.ChoreGroup{ID: 7, CircleID: 1, Name: "Pubblicazioni Altrove"}).Error)
		planned := func(day string, mutate func(*chModel.Chore)) func(*chModel.Chore) {
			return func(c *chModel.Chore) { c.PlannedDate = strPtr(day); mutate(c) }
		}
		chores := []*chModel.Chore{
			f.add(1, "Post 13", "2026-12-29", planned("2026-12-18", inGroup(7))),
			f.add(2, "Post 10", "2027-01-05", planned("2026-12-18", inGroup(7))),
			f.add(3, "Post 14", "2027-01-12", planned("2026-12-18", inGroup(7))),
			f.add(4, "Post 09", "2027-02-09", planned("2027-02-02", inGroup(7))),
			f.add(5, "Post 32", "2027-02-16", planned("2027-02-02", inGroup(7))),
			f.add(6, "Post 50", "2027-03-30", planned("2027-03-02", inGroup(7))), // alone on its day
			f.add(7, "Wallet", "2026-12-18", func(c *chModel.Chore) {
				c.AllDay = false
				due := time.Date(2026, 12, 18, 13, 30, 0, 0, f.rome).UTC()
				c.NextDueDate = &due
			}),
		}
		return f, chores
	}

	t.Run("two or more chores of a group on one day become one task; a lone one stays itself", func(t *testing.T) {
		f, _ := setup(t)
		result := f.round(t)
		require.Equal(t, 4, result.Created)
		tasks := f.api.byTitle()
		require.Len(t, tasks, 4)
		dec := tasks["Pubblicazioni Altrove (3)"]
		require.Equal(t, "2026-12-18T00:00:00.000Z", *dec.Due)
		require.Contains(t, dec.Notes, "• Post 13 · scade 29/12")
		require.Contains(t, dec.Notes, "https://dt.example/chores/3")
		require.Less(t, strings.Index(dec.Notes, "Post 13"), strings.Index(dec.Notes, "Post 14"), "by due date")
		require.Equal(t, "2027-02-02T00:00:00.000Z", *tasks["Pubblicazioni Altrove (2)"].Due)
		require.Contains(t, tasks, "Post 50")
		require.Contains(t, tasks, "Wallet", "not in a group: untouched")
		require.False(t, f.round(t).wrote(), "stable: nothing rewritten")
	})

	t.Run("one done: the summary is rewritten; down to one, the summary goes and the chore is a task again", func(t *testing.T) {
		f, chores := setup(t)
		f.round(t)
		f.complete(t, chores[3])
		chores[3].IsActive = false
		result := f.round(t)
		require.Equal(t, 1, result.Removed, "the February summary")
		require.Equal(t, 1, result.Created, "Post 32 on its own")
		tasks := f.api.byTitle()
		require.NotContains(t, tasks, "Pubblicazioni Altrove (2)")
		require.Equal(t, "2027-02-02T00:00:00.000Z", *tasks["Post 32"].Due)

		f.complete(t, chores[0])
		chores[0].IsActive = false
		result = f.round(t)
		require.Equal(t, 1, result.Updated)
		require.Contains(t, f.api.byTitle(), "Pubblicazioni Altrove (2)")
		require.NotContains(t, f.api.byTitle()["Pubblicazioni Altrove (2)"].Notes, "Post 13")
	})

	t.Run("a chore joins its group's day: its own task goes, the summary takes it", func(t *testing.T) {
		f, chores := setup(t)
		f.round(t)
		chores[5].PlannedDate = strPtr("2026-12-18")
		result := f.round(t)
		require.Equal(t, 1, result.Removed)
		require.Equal(t, 1, result.Updated)
		tasks := f.api.byTitle()
		require.NotContains(t, tasks, "Post 50")
		require.Contains(t, tasks["Pubblicazioni Altrove (4)"].Notes, "Post 50")
	})

	t.Run("ticking the summary on Google completes nothing and is undone", func(t *testing.T) {
		f, _ := setup(t)
		f.round(t)
		f.api.tick("Pubblicazioni Altrove (3)")
		done := &fakeCompleter{f: f, t: t}
		result, problems := f.pull(t, done)
		require.Empty(t, done.calls)
		require.Equal(t, 1, result.Reopened)
		require.Len(t, problems, 1)
		require.Equal(t, "needsAction", f.api.byTitle()["Pubblicazioni Altrove (3)"].Status)
		require.False(t, f.round(t).wrote())
		result, _ = f.pull(t, done)
		require.Zero(t, result.Reopened)
	})

	t.Run("the preview shows the summary with its members", func(t *testing.T) {
		f, chores := setup(t)
		preview := buildPreview(previewInput{Chores: chores, GroupNames: map[int]string{7: "Pubblicazioni Altrove"},
			UserID: 1, UserTimezone: "Europe/Rome", Settings: DefaultSettings(1), Now: f.now, BaseURL: "https://dt.example"})
		require.Len(t, preview.Tasks, 4)
		var summary PreviewTask
		for _, task := range preview.Tasks {
			if task.Title == "Pubblicazioni Altrove (3)" {
				summary = task
			}
		}
		require.Equal(t, []int{1, 2, 3}, summary.Members)
		require.Equal(t, -7, summary.ChoreID)
	})
}
