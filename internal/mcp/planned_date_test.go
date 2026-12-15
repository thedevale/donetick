package mcp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fork alexdev: plannedDate through create_chore and update_chore is set,
// changed and removed on its own, and never moves the due date (nor the due
// date it).
func TestPlannedDateIndependentOfDueDate(t *testing.T) {
	engine, db := newServer(t)
	due := func(t *testing.T, id int) *time.Time {
		t.Helper()
		return storedChore(t, db, id).NextDueDate
	}
	planned := func(t *testing.T, id int) *string {
		t.Helper()
		return storedChore(t, db, id).PlannedDate
	}

	id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
		"name": "Montare il video", "dueDate": "2026-12-20", "plannedDate": "2026-12-18",
	})
	deadline := due(t, id)
	require.NotNil(t, deadline)
	require.Equal(t, "2026-12-18", *planned(t, id))

	t.Run("changing the planned day keeps the due date", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": "2026-12-19"})
		require.Equal(t, "2026-12-19", *planned(t, id))
		require.True(t, deadline.Equal(*due(t, id)))
		require.True(t, storedChore(t, db, id).AllDay)
	})

	t.Run("a planned day after the deadline is allowed and moves nothing", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": "2026-12-30"})
		require.Equal(t, "2026-12-30", *planned(t, id))
		require.True(t, deadline.Equal(*due(t, id)))
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": "2026-12-19"})
	})

	t.Run("changing the due date keeps the planned day", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "dueDate": "2026-12-22"})
		require.Equal(t, "2026-12-19", *planned(t, id))
		require.False(t, deadline.Equal(*due(t, id)))
		deadline = due(t, id)
	})

	t.Run("other changes keep both", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "name": "Montare il video 2", "priority": 2})
		require.Equal(t, "2026-12-19", *planned(t, id))
		require.True(t, deadline.Equal(*due(t, id)))
	})

	t.Run("an empty string removes the planned day, not the due date", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": ""})
		require.Nil(t, planned(t, id))
		require.True(t, deadline.Equal(*due(t, id)))
		got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
		require.Nil(t, got["plannedDate"])
		require.NotNil(t, got["nextDueDate"])
	})

	t.Run("removing the due date keeps the planned day", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": "2026-12-21"})
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "dueDate": nil})
		require.Nil(t, due(t, id))
		require.Equal(t, "2026-12-21", *planned(t, id))
	})

	t.Run("a planned day without a due date", func(t *testing.T) {
		other := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Senza scadenza", "plannedDate": "2027-01-05"})
		require.Nil(t, due(t, other))
		require.Equal(t, "2027-01-05", *planned(t, other))
	})

	t.Run("days that do not exist are refused, and nothing changes", func(t *testing.T) {
		for _, value := range []string{"2026-02-30", "2026-12-1", "18/12/2026", "2026-12-18T10:00:00Z"} {
			mustFail(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": value})
			require.Equal(t, "2026-12-21", *planned(t, id), value)
		}
	})

	t.Run("the schema says it", func(t *testing.T) {
		for _, tool := range []string{"create_chore", "update_chore"} {
			description := toolSchemaProperty(t, engine, tool, "plannedDate")["description"].(string)
			require.Contains(t, description, "YYYY-MM-DD")
			require.Contains(t, description, "never")
		}
	})
}

func toolSchemaProperty(t *testing.T, _ any, toolName, property string) map[string]any {
	t.Helper()
	found, ok := findTool(toolName)
	require.True(t, ok, toolName)
	properties := found.InputSchema["properties"].(schema)
	return properties[property].(schema)
}
