package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

// fork alexdev: structured chore actions through MCP and the REST API it
// wraps, against the real handlers and database.

func TestChoreActions(t *testing.T) {
	engine, db := newServer(t)
	anytype := "anytype://object?objectId=bafyreihst&spaceId=bafyrei.1qls"
	actions := []map[string]any{
		{"type": "link", "label": "Apri Review Server", "url": "https://review.example/", "order": 1},
		{"type": "chatgpt", "label": "Programma con ChatGPT", "prompt": "Programma la live di domani alle 20:30", "primary": true, "order": 0},
	}
	labels := func(stored []chModel.ChoreAction) []string {
		names := []string{}
		for _, action := range stored {
			names = append(names, action.Label)
		}
		return names
	}
	restChore := func(t *testing.T, id int) map[string]any {
		t.Helper()
		recorder := restCall(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/chores/%d", id), nil)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var body struct {
			Res map[string]any `json:"res"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
		return body.Res
	}

	id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Programmare la live", "actions": actions})

	t.Run("create stores the actions sorted by order", func(t *testing.T) {
		stored := storedChore(t, db, id).Actions
		require.Equal(t, []string{"Programma con ChatGPT", "Apri Review Server"}, labels(stored))
		require.True(t, stored[0].Primary)
		require.Equal(t, chModel.ChoreActionChatGPT, stored[0].Type)
	})

	t.Run("get_chore, list_chores and the details endpoint return them", func(t *testing.T) {
		got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
		require.Len(t, got["actions"], 2)
		listed := mustCall[[]map[string]any](t, engine, alexToken, "list_chores", map[string]any{})
		found := false
		for _, chore := range listed {
			if int(chore["id"].(float64)) == id {
				found = true
				require.Len(t, chore["actions"], 2)
			}
		}
		require.True(t, found)

		recorder := restCall(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/chores/%d/details", id), nil)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var details struct {
			Res chModel.ChoreDetail `json:"res"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &details))
		require.Equal(t, []string{"Programma con ChatGPT", "Apri Review Server"}, labels(details.Res.Actions))
	})

	t.Run("update_chore without actions keeps them", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "name": "Programmare la live di domani"})
		stored := storedChore(t, db, id)
		require.Equal(t, "Programmare la live di domani", stored.Name)
		require.Len(t, stored.Actions, 2)
	})

	t.Run("a REST PUT from a client that does not know actions keeps them", func(t *testing.T) {
		chore := restChore(t, id)
		delete(chore, "actions")
		chore["description"] = "Aggiornata da un client vecchio"
		recorder := restCall(t, engine, http.MethodPut, "/api/v1/chores/", chore)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Len(t, storedChore(t, db, id).Actions, 2)

		chore = restChore(t, id)
		chore["actions"] = nil
		recorder = restCall(t, engine, http.MethodPut, "/api/v1/chores/", chore)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Len(t, storedChore(t, db, id).Actions, 2, "null is the same as left out")
	})

	t.Run("update_chore replaces them, [] removes them", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "actions": []map[string]any{
			{"type": "link", "label": "Apri in AnyType", "url": anytype},
		}})
		stored := storedChore(t, db, id).Actions
		require.Equal(t, []string{"Apri in AnyType"}, labels(stored))
		require.Equal(t, anytype, stored[0].URL)

		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "actions": []any{}})
		require.Empty(t, storedChore(t, db, id).Actions)
	})

	t.Run("invalid actions are refused and nothing changes", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "actions": actions})
		for name, bad := range map[string]any{
			"forbidden protocol": []map[string]any{{"type": "link", "label": "x", "url": "javascript:alert(1)"}},
			"unknown type":       []map[string]any{{"type": "script", "label": "x", "url": "https://example.com"}},
			"two primary":        []map[string]any{{"type": "link", "label": "a", "url": "https://a.example", "primary": true}, {"type": "link", "label": "b", "url": "https://b.example", "primary": true}},
			"unknown field":      []map[string]any{{"type": "link", "label": "a", "url": "https://a.example", "run": true}},
			"null":               nil,
		} {
			t.Run(name, func(t *testing.T) {
				mustFail(t, engine, alexToken, "update_chore", map[string]any{"id": id, "actions": bad})
				require.Len(t, storedChore(t, db, id).Actions, 2)
			})
		}
		mustFail(t, engine, alexToken, "create_chore", map[string]any{"name": "x", "actions": []map[string]any{{"type": "link", "label": "x", "url": "file:///etc/passwd"}}})
	})

	t.Run("chores without actions keep working", func(t *testing.T) {
		plain := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Senza azioni"})
		require.Empty(t, storedChore(t, db, plain).Actions)
		got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": plain})
		require.Empty(t, got["actions"])
	})
}
