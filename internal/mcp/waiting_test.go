package mcp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fork alexdev: "put it on hold until Friday" and "what do I have to do today".
func TestWaitingThroughTheTools(t *testing.T) {
	engine, db := newServer(t)
	id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Preventivo", "dueDate": "2099-01-20"})
	due := storedChore(t, db, id).NextDueDate
	until := time.Now().AddDate(0, 0, 4).Format("2006-01-02")
	listed := func(waiting string) bool {
		t.Helper()
		arguments := map[string]any{}
		if waiting != "" {
			arguments["waiting"] = waiting
		}
		for _, chore := range mustCall[[]map[string]any](t, engine, alexToken, "list_chores", arguments) {
			if int(chore["id"].(float64)) == id {
				return true
			}
		}
		return false
	}

	mustSucceed(t, engine, alexToken, "set_chore_waiting", map[string]any{"id": id, "until": until, "for": "il cliente"})
	got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
	require.Equal(t, until, got["waiting"].(map[string]any)["until"])
	require.Equal(t, "il cliente", got["waiting"].(map[string]any)["for"])
	require.True(t, listed("") && listed("only"))
	require.False(t, listed("exclude"))

	mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "priority": 1})
	require.False(t, listed("exclude"), "changing the chore keeps it on hold")
	require.True(t, due.Equal(*storedChore(t, db, id).NextDueDate))

	mustSucceed(t, engine, alexToken, "resume_chore", map[string]any{"id": id})
	require.True(t, listed("exclude"))
	require.False(t, listed("only"))

	mustSucceed(t, engine, alexToken, "set_chore_waiting", map[string]any{"id": id})
	got = mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
	require.Equal(t, "", got["waiting"].(map[string]any)["until"], "until I tell you")
	require.True(t, listed("only"))
	require.False(t, listed("exclude"))

	for _, bad := range []map[string]any{{"until": until}, {"id": id, "until": "friday"}, {"id": id, "until": "2020-01-01"}} {
		mustFail(t, engine, alexToken, "set_chore_waiting", bad)
	}
	mustFail(t, engine, alexToken, "list_chores", map[string]any{"waiting": "maybe"})
}
