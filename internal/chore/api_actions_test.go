package chore

import (
	"net/http"
	"testing"

	chModel "donetick.com/core/internal/chore/model"
	"github.com/stretchr/testify/require"
)

// fork alexdev: the lite API (/eapi/v1/chore) used by integrations can write
// structured actions; an update without them keeps the current ones.
func TestExternalAPIUpdateActions(t *testing.T) {
	router, db := newAPIPermissionTest(t)
	stored := func() chModel.Chore {
		var chore chModel.Chore
		require.NoError(t, db.First(&chore, 47).Error)
		return chore
	}

	body := `{"actions":[{"type":"link","label":"Apri ticket","url":"https://my-invoices.example/admin/tickets/1","order":1},` +
		`{"type":"link","label":"Apri in AnyType","url":"anytype://object?objectId=bafy&spaceId=space.1","primary":true,"order":0}]}`
	response := permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1", body)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	actions := stored().Actions
	require.Len(t, actions, 2)
	require.Equal(t, "Apri in AnyType", actions[0].Label, "sorted by order")
	require.True(t, actions[0].Primary)

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1", `{"name":"Renamed"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, "Renamed", stored().Name)
	require.Len(t, stored().Actions, 2, "an update without actions keeps them")

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1",
		`{"actions":[{"type":"link","label":"x","url":"javascript:alert(1)"}]}`)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	require.Len(t, stored().Actions, 2)

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1", `{"actions":[]}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Empty(t, stored().Actions)

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-4",
		`{"actions":[{"type":"link","label":"x","url":"https://example.com"}]}`)
	require.Equal(t, http.StatusForbidden, response.Code, "ordinary members still cannot edit")
}

// fork alexdev: the lite API writes only the metadata fields it is given.
func TestExternalAPIUpdateMetadata(t *testing.T) {
	router, db := newAPIPermissionTest(t)
	stored := func() chModel.Chore {
		var chore chModel.Chore
		require.NoError(t, db.First(&chore, 47).Error)
		return chore
	}

	response := permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1",
		`{"source":{"system":"my-invoices","externalId":"project:198","completionMode":"bidirectional","sync":{"status":"ok"}},`+
			`"dueOrigin":"explicit","plannedDate":"2026-12-16","eventAt":"2026-12-16T20:30:00+01:00"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	chore := stored()
	require.Equal(t, "project:198", *chore.SourceExternalID)
	require.NotNil(t, chore.SourceSyncedAt)
	require.Equal(t, "2026-12-16", *chore.PlannedDate)
	require.Contains(t, response.Body.String(), `"source":{"system":"my-invoices"`)

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1", `{"name":"Renamed"}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Equal(t, chore.ChoreMetadata, stored().ChoreMetadata, "an update without metadata keeps it")

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1",
		`{"source":{"sync":{"status":"error","error":"Perfex timeout"}},"plannedDate":""}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	chore = stored()
	require.Equal(t, "error", *chore.SourceSyncStatus)
	require.Equal(t, "project:198", *chore.SourceExternalID, "other source fields stay")
	require.Nil(t, chore.PlannedDate, `"" clears`)
	require.Equal(t, "explicit", *chore.DueOrigin)

	response = permissionRequest(router, http.MethodPut, "/eapi/v1/chore/47", "test-token-1", `{"dueOrigin":"guess"}`)
	require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	require.Equal(t, chore.ChoreMetadata, stored().ChoreMetadata)
}
