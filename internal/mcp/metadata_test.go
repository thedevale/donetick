package mcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

// fork alexdev: structured chore metadata through MCP and the REST API it
// wraps, against the real handlers and database.

func TestChoreMetadata(t *testing.T) {
	engine, db := newServer(t)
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
	source := map[string]any{
		"system": "review-server", "externalId": "todo:6546cf28", "url": "https://review.example/",
		"completionMode": "source_verified", "sync": map[string]any{"status": "ok", "at": "2026-12-15T09:00:00Z"},
	}

	id := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{
		"name": "Montare il video", "dueDate": "2026-12-20", "source": source,
		"dueOrigin": "derived", "dueReason": "il giorno prima dell'uscita",
		"eventAt": "2026-12-21T20:30:00+01:00", "plannedDate": "2026-12-18",
	})

	t.Run("create stores the metadata in its columns", func(t *testing.T) {
		stored := storedChore(t, db, id)
		require.Equal(t, "review-server", *stored.SourceSystem)
		require.Equal(t, "todo:6546cf28", *stored.SourceExternalID)
		require.Equal(t, "source_verified", *stored.CompletionMode)
		require.Equal(t, "2026-12-18", *stored.PlannedDate)
		require.Equal(t, "2026-12-21T19:30:00Z", stored.EventAt.Format("2006-01-02T15:04:05Z07:00"))
		require.True(t, stored.AllDay, "the due date is untouched by the metadata")
	})

	t.Run("get_chore, list_chores and the details endpoint return it", func(t *testing.T) {
		got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": id})
		require.Equal(t, "todo:6546cf28", got["source"].(map[string]any)["externalId"])
		require.Equal(t, "derived", got["dueOrigin"])
		require.Equal(t, "2026-12-18", got["plannedDate"])
		listed := mustCall[[]map[string]any](t, engine, alexToken, "list_chores", map[string]any{})
		found := false
		for _, chore := range listed {
			if int(chore["id"].(float64)) == id {
				found = true
				require.Equal(t, "review-server", chore["source"].(map[string]any)["system"])
			}
		}
		require.True(t, found)

		recorder := restCall(t, engine, http.MethodGet, fmt.Sprintf("/api/v1/chores/%d/details", id), nil)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		var details struct {
			Res map[string]any `json:"res"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &details))
		require.Equal(t, "todo:6546cf28", details.Res["source"].(map[string]any)["externalId"])
		require.Equal(t, "il giorno prima dell'uscita", details.Res["dueReason"])
	})

	t.Run("find by source, through REST and MCP", func(t *testing.T) {
		got := mustCall[map[string]any](t, engine, alexToken, "find_chore_by_source",
			map[string]any{"system": "review-server", "externalId": "todo:6546cf28"})
		require.Equal(t, float64(id), got["id"])
		text := mustFail(t, engine, alexToken, "find_chore_by_source", map[string]any{"system": "review-server", "externalId": "todo:missing"})
		require.Contains(t, text, "No chore with this source")
		recorder := restCall(t, engine, http.MethodGet, "/api/v1/chores/by-source?"+url.Values{
			"system": {"REVIEW-SERVER"}, "externalId": {"todo:6546cf28"}}.Encode(), nil)
		require.Equal(t, http.StatusOK, recorder.Code, "system is matched lower-cased")
	})

	t.Run("the source id is unique in the circle", func(t *testing.T) {
		text := mustFail(t, engine, alexToken, "create_chore", map[string]any{"name": "Doppione", "source": source})
		require.Contains(t, text, "Another chore already has source review-server:todo:6546cf28")
		other := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Altro"})
		text = mustFail(t, engine, alexToken, "update_chore", map[string]any{"id": other,
			"source": map[string]any{"system": "review-server", "externalId": "todo:6546cf28"}})
		require.Contains(t, text, "Another chore already has source")
		// The same id in another system is a different source.
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": other,
			"source": map[string]any{"system": "anytype", "externalId": "todo:6546cf28"}})
		// Another circle has its own ids.
		mustSucceed(t, engine, patToken, "create_chore", map[string]any{"name": "Altro cerchio", "source": source})
	})

	t.Run("update_chore without metadata keeps it, with one field changes only that", func(t *testing.T) {
		before := storedChore(t, db, id).ChoreMetadata
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "name": "Montare il video 2"})
		require.Equal(t, before, storedChore(t, db, id).ChoreMetadata)

		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id, "plannedDate": "2026-12-19"})
		after := storedChore(t, db, id).ChoreMetadata
		require.Equal(t, "2026-12-19", *after.PlannedDate)
		require.Equal(t, before.SourceSyncedAt, after.SourceSyncedAt, "the sync time is not restamped")
	})

	t.Run("a REST PUT from a client that does not know the metadata keeps it", func(t *testing.T) {
		before := storedChore(t, db, id).ChoreMetadata
		chore := restChore(t, id)
		for _, field := range []string{"source", "dueOrigin", "dueReason", "eventAt", "eventAllDay", "plannedDate"} {
			delete(chore, field)
		}
		chore["name"] = "Montare il video 3"
		recorder := restCall(t, engine, http.MethodPut, "/api/v1/chores/", chore)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Equal(t, before, storedChore(t, db, id).ChoreMetadata)

		// The app sends the chore back as it read it: nothing changes either.
		chore = restChore(t, id)
		recorder = restCall(t, engine, http.MethodPut, "/api/v1/chores/", chore)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Equal(t, before, storedChore(t, db, id).ChoreMetadata)

		chore = restChore(t, id)
		chore["source"], chore["plannedDate"] = nil, nil
		recorder = restCall(t, engine, http.MethodPut, "/api/v1/chores/", chore)
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Equal(t, before, storedChore(t, db, id).ChoreMetadata, "null keeps")
	})

	t.Run("empty values clear", func(t *testing.T) {
		mustSucceed(t, engine, alexToken, "update_chore", map[string]any{"id": id,
			"source": map[string]any{"system": ""}, "eventAt": "", "dueOrigin": ""})
		stored := storedChore(t, db, id)
		require.Nil(t, stored.SourceSystem)
		require.Nil(t, stored.SourceExternalID)
		require.Nil(t, stored.EventAt)
		require.Nil(t, stored.DueOrigin)
		require.Equal(t, "2026-12-19", *stored.PlannedDate)
		require.Nil(t, restChore(t, id)["source"])
	})

	t.Run("invalid values are refused", func(t *testing.T) {
		for _, arguments := range []map[string]any{
			{"source": map[string]any{"system": "x", "url": "javascript:alert(1)"}},
			{"source": map[string]any{"externalId": "todo:1"}},
			{"plannedDate": "18/12/2026"},
			{"eventAt": "domani"},
		} {
			arguments["name"] = "Invalid"
			mustFail(t, engine, alexToken, "create_chore", arguments)
		}
	})

	t.Run("chores without metadata", func(t *testing.T) {
		plain := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Semplice"})
		got := mustCall[map[string]any](t, engine, alexToken, "get_chore", map[string]any{"id": plain})
		require.Nil(t, got["source"])
		require.Nil(t, got["plannedDate"])
		require.Equal(t, false, got["eventAllDay"])
		require.Equal(t, chModel.ChoreMetadata{}, storedChore(t, db, plain).ChoreMetadata)
	})
}

func TestMetadataBackfill(t *testing.T) {
	engine, db := newServer(t)
	description := `<p>TODO del video</p><p>Scadenza derivata: 18/12 = il giorno prima dell&#x27;uscita.</p>` +
		`<p>Apri: <a href="https://review.example/">https://review.example/</a></p>` +
		`<p><small>ID Review Server: review-server:todo:abc123</small></p>`
	todo := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Dal Review", "description": description})
	duplicate := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Doppione", "description": description})
	mustSucceed(t, engine, alexToken, "archive_chore", map[string]any{"id": duplicate})
	plain := mustCall[int](t, engine, alexToken, "create_chore", map[string]any{"name": "Normale", "description": "<p>niente</p>"})

	preview := mustCall[map[string]any](t, engine, alexToken, "preview_metadata_backfill", map[string]any{})
	require.Equal(t, true, preview["dryRun"])
	require.Equal(t, float64(2), preview["changes"], "the source to the active chore, the due origin to both")
	for _, id := range []int{todo, duplicate, plain} {
		require.Equal(t, chModel.ChoreMetadata{}, storedChore(t, db, id).ChoreMetadata, "the dry-run writes nothing")
	}
	items := preview["items"].([]any)
	require.Len(t, items, 2)

	mustFail(t, engine, samToken, "preview_metadata_backfill", map[string]any{})

	descriptionBefore := *storedChore(t, db, todo).Description
	applied := mustCall[map[string]any](t, engine, alexToken, "apply_metadata_backfill", map[string]any{})
	require.Equal(t, float64(2), applied["applied"])
	stored := storedChore(t, db, todo)
	require.Equal(t, "todo:abc123", *stored.SourceExternalID)
	require.Equal(t, "https://review.example/", *stored.SourceURL)
	require.Equal(t, "derived", *stored.DueOrigin)
	require.Equal(t, "18/12 = il giorno prima dell'uscita.", *stored.DueReason)
	require.Equal(t, descriptionBefore, *stored.Description, "the description is untouched")
	archived := storedChore(t, db, duplicate)
	require.Nil(t, archived.SourceSystem, "the archived copy does not get the same source")
	require.Equal(t, "derived", *archived.DueOrigin)
	require.Equal(t, chModel.ChoreMetadata{}, storedChore(t, db, plain).ChoreMetadata)

	again := mustCall[map[string]any](t, engine, alexToken, "preview_metadata_backfill", map[string]any{})
	require.Equal(t, float64(0), again["changes"], "a second run has nothing left to do")
}
