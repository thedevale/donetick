package model

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckOutcome(t *testing.T) {
	good, err := CheckOutcome(Outcome{Text: "  Fixed.\r\n\tTests pass\u202e, <b>ready</b> ", Link: " https://example.org/pull/1 ", By: " Claude "})
	require.NoError(t, err)
	require.Equal(t, Outcome{Text: "Fixed. Tests pass , <b>ready</b>", Link: "https://example.org/pull/1", By: "claude"}, good)
	_, err = CheckOutcome(Outcome{Text: strings.Repeat("è", MaxOutcomeText), By: "chatgpt"})
	require.NoError(t, err)

	for name, bad := range map[string]Outcome{
		"empty":         {Text: " \n ", By: "claude"},
		"long":          {Text: strings.Repeat("a", MaxOutcomeText+1), By: "claude"},
		"nobody":        {Text: "Done"},
		"somebody else": {Text: "Done", By: "me"},
	} {
		_, err := CheckOutcome(bad)
		require.Error(t, err, name)
	}
	for _, link := range []string{"http://example.org", "javascript:alert(1)", "data:text/html,x", "https://", "https:example.org", "mailto:a@example.org",
		"//example.org", "example.org", "https://me:pw@example.org/", "https://example.org/a b", "claude://new"} {
		_, err := CheckOutcome(Outcome{Text: "Done", By: "claude", Link: link})
		require.Error(t, err, link)
	}
}

// They are stored with the settings of the notifications and shown apart.
func TestOutcomesAreStoredApart(t *testing.T) {
	outcomes := []Outcome{{Text: "One", By: "claude"}, {Text: "Two", By: "chatgpt", Closed: 4}}
	chore := Chore{ID: 1, NotificationMetadataV2: (&NotificationMetadata{DueDate: true}).WithOutcomes(outcomes).WithWaiting(&Waiting{Until: "2027-01-08"})}
	column, err := chore.NotificationMetadataV2.Value()
	require.NoError(t, err)
	var back NotificationMetadata
	require.NoError(t, back.Scan(column))
	require.Equal(t, outcomes, back.Outcomes)
	require.Equal(t, "2027-01-08", back.Waiting.Until)
	require.True(t, back.DueDate)

	shown, err := json.Marshal(chore)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(shown, &fields))
	require.Contains(t, string(fields["outcomes"]), `"One"`)
	require.NotContains(t, string(fields["notificationMetadata"]), "outcomes")
	var again Chore
	require.NoError(t, json.Unmarshal(shown, &again))
	require.Equal(t, outcomes, again.Outcomes())

	var asked NotificationMetadata
	require.NoError(t, json.Unmarshal([]byte(`{"dueDate":true,"outcomes":[{"text":"x"}]}`), &asked))
	require.Empty(t, asked.Outcomes, "a request cannot set them with the notifications")

	// Ending a wait that found no settings leaves them, for the outcomes.
	bare := (&NotificationMetadata{}).WithWaiting(&Waiting{Bare: true}).WithOutcomes(outcomes)
	require.Equal(t, outcomes, bare.WithWaiting(nil).Outcomes)
	require.Nil(t, (*NotificationMetadata)(nil).WithOutcomes(nil))
}

func TestOutcomeLimit(t *testing.T) {
	var all []Outcome
	var err error
	for i := 0; i < MaxOutcomes; i++ {
		all, err = AppendOutcome(all, Outcome{Text: "n"})
		require.NoError(t, err)
	}
	_, err = AppendOutcome(all, Outcome{Text: "one more"})
	require.Error(t, err, "nothing still to be read is dropped")
	all[3] = Outcome{Text: "old", Closed: 9}
	next, err := AppendOutcome(all, Outcome{Text: "one more"})
	require.NoError(t, err)
	require.Len(t, next, MaxOutcomes)
	require.Equal(t, "one more", next[MaxOutcomes-1].Text)
	for _, outcome := range next {
		require.NotEqual(t, "old", outcome.Text)
	}
	require.Equal(t, "old", all[3].Text, "the original is not changed")
}
