package model

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func ptr[T any](value T) *T { return &value }

var metadataNow = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

func TestMetadataPatchKeepsSetsAndClears(t *testing.T) {
	stored, err := ChoreMetadataPatch{
		Source: &ChoreSourcePatch{
			System:         ptr(" Review-Server "),
			ExternalID:     ptr("todo:6546cf28"),
			URL:            ptr("https://review.example/"),
			CompletionMode: ptr("source_verified"),
			Sync:           &ChoreSourceSyncPatch{Status: ptr("ok")},
		},
		DueOrigin:   ptr("derived"),
		DueReason:   ptr("il giorno prima dell'uscita"),
		EventAt:     ptr("2026-12-16T20:30:00+01:00"),
		PlannedDate: ptr("2026-12-15"),
	}.Apply(ChoreMetadata{}, metadataNow)
	require.NoError(t, err)
	require.Equal(t, "review-server", *stored.SourceSystem, "system is trimmed and lower-cased")
	require.Equal(t, metadataNow, *stored.SourceSyncedAt, "a status without a time is stamped now")
	require.Equal(t, time.Date(2026, 12, 16, 19, 30, 0, 0, time.UTC), *stored.EventAt, "event time kept in UTC")

	t.Run("an empty patch keeps everything", func(t *testing.T) {
		next, err := ChoreMetadataPatch{}.Apply(stored, metadataNow.Add(time.Hour))
		require.NoError(t, err)
		require.Equal(t, stored, next)
	})

	t.Run("one field changes, the others stay", func(t *testing.T) {
		next, err := ChoreMetadataPatch{Source: &ChoreSourcePatch{Sync: &ChoreSourceSyncPatch{
			Status: ptr("error"), Error: ptr("timeout"),
		}}}.Apply(stored, metadataNow.Add(time.Hour))
		require.NoError(t, err)
		require.Equal(t, "error", *next.SourceSyncStatus)
		require.Equal(t, "timeout", *next.SourceSyncError)
		require.Equal(t, metadataNow.Add(time.Hour), *next.SourceSyncedAt)
		require.Equal(t, "todo:6546cf28", *next.SourceExternalID)
		require.Equal(t, "derived", *next.DueOrigin)
	})

	t.Run("empty strings clear single fields", func(t *testing.T) {
		next, err := ChoreMetadataPatch{
			DueOrigin: ptr(""), DueReason: ptr(""), EventAt: ptr(""), PlannedDate: ptr(""),
			Source: &ChoreSourcePatch{URL: ptr(""), Sync: &ChoreSourceSyncPatch{Status: ptr("")}},
		}.Apply(stored, metadataNow)
		require.NoError(t, err)
		require.Nil(t, next.DueOrigin)
		require.Nil(t, next.DueReason)
		require.Nil(t, next.EventAt)
		require.Nil(t, next.PlannedDate)
		require.Nil(t, next.SourceURL)
		require.Nil(t, next.SourceSyncStatus)
		require.Nil(t, next.SourceSyncedAt, "no status, no sync time")
		require.Equal(t, "review-server", *next.SourceSystem)
	})

	t.Run("system empty removes the whole source", func(t *testing.T) {
		next, err := ChoreMetadataPatch{Source: &ChoreSourcePatch{System: ptr("")}}.Apply(stored, metadataNow)
		require.NoError(t, err)
		require.Nil(t, next.Source())
		require.Nil(t, next.SourceExternalID)
		require.Nil(t, next.SourceSyncedAt)
		require.Equal(t, "derived", *next.DueOrigin, "other metadata stays")
	})

	t.Run("the caller's patch is not modified", func(t *testing.T) {
		patch := ChoreMetadataPatch{Source: &ChoreSourcePatch{System: ptr(" AnyType ")}}
		_, err := patch.Apply(ChoreMetadata{}, metadataNow)
		require.NoError(t, err)
		require.Equal(t, " AnyType ", *patch.Source.System)
	})
}

func TestMetadataPatchRefusesInvalidValues(t *testing.T) {
	cases := map[string]ChoreMetadataPatch{
		"source fields without a system":   {Source: &ChoreSourcePatch{ExternalID: ptr("todo:1")}},
		"system with spaces":               {Source: &ChoreSourcePatch{System: ptr("review server")}},
		"system too long":                  {Source: &ChoreSourcePatch{System: ptr("a234567890123456789012345678901234567890x")}},
		"javascript url":                   {Source: &ChoreSourcePatch{System: ptr("x"), URL: ptr("javascript:alert(1)")}},
		"unknown completion mode":          {Source: &ChoreSourcePatch{System: ptr("x"), CompletionMode: ptr("auto")}},
		"unknown sync status":              {Source: &ChoreSourcePatch{System: ptr("x"), Sync: &ChoreSourceSyncPatch{Status: ptr("done")}}},
		"sync time not RFC 3339":           {Source: &ChoreSourcePatch{System: ptr("x"), Sync: &ChoreSourceSyncPatch{At: ptr("16/12/2026")}}},
		"newline in the external id":       {Source: &ChoreSourcePatch{System: ptr("x"), ExternalID: ptr("a\nb")}},
		"unknown due origin":               {DueOrigin: ptr("guess")},
		"event time without a zone":        {EventAt: ptr("2026-12-16T20:30:00")},
		"planned date with a time":         {PlannedDate: ptr("2026-12-16T10:00:00Z")},
		"planned date that does not exist": {PlannedDate: ptr("2026-02-30")},
		"system cleared with other fields": {Source: &ChoreSourcePatch{System: ptr(""), ExternalID: ptr("todo:1")}},
	}
	for name, patch := range cases {
		t.Run(name, func(t *testing.T) {
			current := ChoreMetadata{DueOrigin: ptr("manual")}
			next, err := patch.Apply(current, metadataNow)
			require.Error(t, err)
			require.Equal(t, current, next, "a refused patch changes nothing")
		})
	}
}

func TestChoreJSONHasNestedSource(t *testing.T) {
	plain, err := json.Marshal(Chore{ID: 1, Name: "Plain"})
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(plain, &decoded))
	require.Contains(t, decoded, "source")
	require.Nil(t, decoded["source"], "no source: null")
	require.NotContains(t, decoded, "sourceSystem", "the columns stay hidden")
	require.Equal(t, "Plain", decoded["name"], "the other fields are still there")

	at := metadataNow
	chore := Chore{ID: 2, Name: "Live", ChoreMetadata: ChoreMetadata{
		SourceSystem: ptr("review-server"), SourceExternalID: ptr("todo:1"),
		SourceSyncStatus: ptr("ok"), SourceSyncedAt: &at, DueOrigin: ptr("derived"), PlannedDate: ptr("2026-12-15"),
	}}
	encoded, err := json.Marshal(chore)
	require.NoError(t, err)
	require.JSONEq(t, `{"system":"review-server","externalId":"todo:1","sync":{"status":"ok","at":"2026-12-15T10:00:00Z"}}`,
		string(mustField(t, encoded, "source")))
	require.Equal(t, `"derived"`, string(mustField(t, encoded, "dueOrigin")))

	var back Chore
	require.NoError(t, json.Unmarshal(encoded, &back))
	require.Equal(t, chore.ChoreMetadata, back.ChoreMetadata, "JSON round trip")
	require.Equal(t, "Live", back.Name)

	detail, err := json.Marshal(ChoreDetail{ID: 2, ChoreMetadata: chore.ChoreMetadata})
	require.NoError(t, err)
	require.JSONEq(t, string(mustField(t, encoded, "source")), string(mustField(t, detail, "source")))
}

func mustField(t *testing.T, encoded []byte, name string) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(encoded, &fields))
	value, ok := fields[name]
	require.True(t, ok, "missing %s", name)
	return value
}
