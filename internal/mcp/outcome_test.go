package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// fork alexdev: Claude or ChatGPT reports what it did and leaves the chore open.
func TestOutcomeThroughTheTools(t *testing.T) {
	engine, db := newServer(t)
	id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Preventivo", "dueDate": "2099-01-20", "description": "Da fare"})
	before := storedChore(t, db, id)
	mustSucceed(t, engine, alexToken, "write_chore_outcome", map[string]any{"id": id, "text": "Bozza pronta & da rileggere", "link": "https://example.org/bozza", "by": "claude"})
	mustSucceed(t, engine, alexToken, "write_chore_outcome", map[string]any{"id": id, "text": "Corretta", "by": "chatgpt"})
	got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
	outcomes := got["outcomes"].([]any)
	require.Len(t, outcomes, 2)
	require.Equal(t, "Bozza pronta & da rileggere", outcomes[0].(map[string]any)["text"])
	require.Equal(t, "chatgpt", outcomes[1].(map[string]any)["by"])

	mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "priority": 1})
	after := storedChore(t, db, id)
	require.Len(t, after.Outcomes(), 2, "changing the chore keeps them")
	require.True(t, after.IsActive)
	require.Equal(t, before.Status, after.Status)
	require.Equal(t, before.Description, after.Description)
	require.True(t, before.NextDueDate.Equal(*after.NextDueDate))

	for _, bad := range []map[string]any{
		{"text": "x", "by": "claude"}, {"id": id, "by": "claude"}, {"id": id, "text": "x"}, {"id": id, "text": "x", "by": "me"},
		{"id": id, "text": "x", "by": "claude", "link": "http://example.org"}, {"id": id, "text": "x", "by": "claude", "status": 2},
	} {
		mustFail(t, engine, alexToken, "write_chore_outcome", bad)
	}
}
