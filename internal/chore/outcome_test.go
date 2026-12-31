package chore

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

func newOutcomeRig(t *testing.T) *waitingRig {
	r := newWaitingRig(t)
	r.router.POST("/chores/:id/outcomes", r.h.AddOutcome)
	r.router.POST("/chores/:id/do", r.h.CompleteChore)
	r.router.POST("/chores/:id/skip", r.h.SkipChore)
	r.router.POST("/chores/:id/undo", r.h.UndoChore)
	return r
}

func (r *waitingRig) outcomes(id int) (open, closed []string) {
	r.t.Helper()
	chore := r.read(id)
	for _, outcome := range chore.Outcomes() {
		if outcome.Closed == 0 {
			open = append(open, outcome.Text)
		} else {
			closed = append(closed, outcome.Text)
		}
	}
	return open, closed
}

// Writing an outcome changes nothing else, in progress or not, and the next
// one goes after it.
func TestOutcomeChangesNothingElse(t *testing.T) {
	r := newOutcomeRig(t)
	due, planned, description := time.Now().UTC().AddDate(0, 0, 9).Truncate(time.Second), inDays(2), "<p>Call</p>"
	r.add(chModel.Chore{ID: 1, NextDueDate: &due, Priority: 1, Description: &description, ChoreMetadata: chModel.ChoreMetadata{PlannedDate: &planned}})
	r.add(chModel.Chore{ID: 2, Status: chModel.ChoreStatusInProgress, Notification: true, NotificationMetadataV2: &chModel.NotificationMetadata{Templates: []*chModel.NotificationTemplate{{Value: 0, Unit: "m"}}}})
	for id, path := range map[int]string{1: "/chores/1", 2: "/chores/2"} {
		before := r.read(id)
		answer := r.call(200, http.MethodPost, path+"/outcomes", `{"text":"Draft ready","link":"https://example.org/doc","by":"claude"}`)
		require.Contains(t, answer, `"text":"Draft ready"`)
		r.call(200, http.MethodPost, path+"/outcomes", `{"text":"Sent","by":"chatgpt"}`)
		after := r.read(id)
		require.Greater(t, after.SyncVersion, before.SyncVersion, "other devices hear of it")
		got := after.Outcomes()
		require.Len(t, got, 2)
		require.Equal(t, "https://example.org/doc", got[0].Link)
		require.Equal(t, "claude", got[0].By)
		require.WithinDuration(t, time.Now(), got[0].At, time.Minute)
		require.Equal(t, "chatgpt", got[1].By)
		after.SyncVersion, after.UpdatedAt = before.SyncVersion, before.UpdatedAt
		after.NotificationMetadataV2 = after.NotificationMetadataV2.WithOutcomes(nil)
		if before.NotificationMetadataV2 == nil {
			before.NotificationMetadataV2 = &chModel.NotificationMetadata{}
		}
		require.Equal(t, before, after)
		require.Contains(t, r.call(200, http.MethodGet, path+"/details", ""), `"outcomes":[{"text":"Draft ready"`)
	}
	require.Contains(t, r.call(200, http.MethodGet, "/list", ""), `"text":"Sent"`)

	for _, body := range []string{`{"text":"","by":"claude"}`, `{"text":"x"}`, `{"text":"x","by":"claude","link":"http://example.org"}`, `[]`} {
		r.call(400, http.MethodPost, "/chores/1/outcomes", body)
	}
	open, _ := r.outcomes(1)
	require.Len(t, open, 2)
}

// An edit, a source writing its chore again, a start and a wait keep them.
func TestOutcomeSurvives(t *testing.T) {
	r := newOutcomeRig(t)
	r.add(chModel.Chore{ID: 1})
	r.call(200, http.MethodPost, "/chores/1/outcomes", `{"text":"Ready","by":"claude"}`)
	keeps := func(after string) {
		t.Helper()
		open, closed := r.outcomes(1)
		require.Equal(t, []string{"Ready"}, open, after)
		require.Empty(t, closed, after)
	}
	chore := r.read(1)
	for name, source := range map[string]string{"edit": `null`, "source": `{"system":"example","externalId":"1"}`} {
		body, _ := json.Marshal(map[string]any{"id": 1, "name": "Task " + name, "frequencyType": "once", "assignStrategy": "keep_last_assigned",
			"assignedTo": 1, "assignees": []map[string]int{{"userId": 1}}, "notificationMetadata": nil, "source": json.RawMessage(source)})
		r.call(200, http.MethodPut, "/chores", string(body))
		keeps(name)
	}
	require.NotEqual(t, chore.Name, r.read(1).Name)
	r.call(200, http.MethodPut, "/chores/1/waiting", `{"for":"the client"}`)
	keeps("wait")
	r.call(200, http.MethodDelete, "/chores/1/waiting", "")
	keeps("wait cancelled")
	r.call(200, http.MethodPut, "/chores/1/waiting", `{}`)
	r.call(200, http.MethodPut, "/chores/1/start", "")
	require.Nil(t, r.wait(1))
	keeps("start")
}

// The next occurrence has nothing to read yet; undoing brings back only what
// that completion had closed.
func TestOutcomeAcrossOccurrences(t *testing.T) {
	r := newOutcomeRig(t)
	due := time.Now().UTC().Truncate(time.Second)
	r.add(chModel.Chore{ID: 1, FrequencyType: chModel.FrequencyTypeDaily, Frequency: 1, NextDueDate: &due})
	r.add(chModel.Chore{ID: 2})
	expect := func(id int, wantOpen, wantClosed []string) {
		t.Helper()
		open, closed := r.outcomes(id)
		require.Equal(t, wantOpen, open)
		require.Equal(t, wantClosed, closed)
	}
	r.call(200, http.MethodPost, "/chores/1/outcomes", `{"text":"Monday","by":"claude"}`)
	r.call(200, http.MethodPut, "/chores/1/waiting", `{}`)
	r.call(200, http.MethodPost, "/chores/1/do", `{}`)
	require.Nil(t, r.wait(1), "the wait ends with it")
	expect(1, nil, []string{"Monday"})
	r.call(200, http.MethodPost, "/chores/1/outcomes", `{"text":"Tuesday","by":"claude"}`)
	expect(1, []string{"Tuesday"}, []string{"Monday"})
	r.call(200, http.MethodPost, "/chores/1/skip", `{}`)
	expect(1, nil, []string{"Monday", "Tuesday"})
	r.call(200, http.MethodPost, "/chores/1/undo", "")
	expect(1, []string{"Tuesday"}, []string{"Monday"})

	r.call(200, http.MethodPost, "/chores/2/outcomes", `{"text":"Once","by":"chatgpt"}`)
	r.call(200, http.MethodPost, "/chores/2/do", `{}`)
	require.False(t, r.read(2).IsActive)
	expect(2, nil, []string{"Once"})
	r.call(200, http.MethodPost, "/chores/2/undo", "")
	require.True(t, r.read(2).IsActive)
	expect(2, []string{"Once"}, nil)
}
