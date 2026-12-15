package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fork alexdev: validation of structured chore actions.

func TestNormalizeChoreActions(t *testing.T) {
	t.Run("nil stays nil, empty stays empty", func(t *testing.T) {
		got, err := NormalizeChoreActions(nil)
		require.NoError(t, err)
		require.Nil(t, got)
		got, err = NormalizeChoreActions([]ChoreAction{})
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Empty(t, got)
	})

	t.Run("valid actions are trimmed and sorted by order, ties keep the list order", func(t *testing.T) {
		got, err := NormalizeChoreActions([]ChoreAction{
			{Type: "link", Label: " Apri Review Server ", URL: " https://review.example/ ", Order: 2},
			{Type: "ChatGPT", Label: "Programma con ChatGPT", Prompt: "Programma la live\ndi domani", Primary: true, Order: 0},
			{Type: "link", Label: "Apri in AnyType", URL: "anytype://object?objectId=bafy&spaceId=space.1", Order: 2},
			{Type: "link", Label: "Scrivi", URL: "mailto:ale@example.com", Order: 1},
			{Type: "link", Label: "Chiama", URL: "tel:+390612345678", Order: 3},
		})
		require.NoError(t, err)
		labels := []string{}
		for _, action := range got {
			labels = append(labels, action.Label)
		}
		require.Equal(t, []string{"Programma con ChatGPT", "Scrivi", "Apri Review Server", "Apri in AnyType", "Chiama"}, labels)
		require.Equal(t, ChoreActionChatGPT, got[0].Type)
		require.Equal(t, "https://review.example/", got[2].URL)
		require.Equal(t, "Programma la live\ndi domani", got[0].Prompt, "newlines are kept in prompts")
	})

	link := func(url string) []ChoreAction {
		return []ChoreAction{{Type: ChoreActionLink, Label: "Apri", URL: url}}
	}
	rejected := map[string][]ChoreAction{
		"javascript url":          link("javascript:alert(1)"),
		"upper-case javascript":   link("JavaScript:alert(1)"),
		"data url":                link("data:text/html,<b>x</b>"),
		"file url":                link("file:///etc/passwd"),
		"intent url":              link("intent://scan#Intent;end"),
		"relative url":            link("/chores/1"),
		"url with spaces":         link("https://example.com/a b"),
		"url with newline":        link("https://exa\nmple.com"),
		"http without host":       link("https:///path"),
		"anytype without host":    link("anytype:object"),
		"empty mailto":            link("mailto:"),
		"missing url":             link(""),
		"too long url":            link("https://example.com/" + strings.Repeat("a", MaxChoreActionURL)),
		"unknown type":            {{Type: "shell", Label: "x", URL: "https://example.com"}},
		"missing label":           {{Type: ChoreActionLink, Label: "  ", URL: "https://example.com"}},
		"too long label":          {{Type: ChoreActionLink, Label: strings.Repeat("é", MaxChoreActionLabel+1), URL: "https://example.com"}},
		"control char in label":   {{Type: ChoreActionLink, Label: "a\u0007b", URL: "https://example.com"}},
		"link with prompt":        {{Type: ChoreActionLink, Label: "x", URL: "https://example.com", Prompt: "p"}},
		"chatgpt without prompt":  {{Type: ChoreActionChatGPT, Label: "x"}},
		"chatgpt with url":        {{Type: ChoreActionChatGPT, Label: "x", Prompt: "p", URL: "https://chatgpt.com"}},
		"too long prompt":         {{Type: ChoreActionChatGPT, Label: "x", Prompt: strings.Repeat("p", MaxChoreActionPrompt+1)}},
		"negative order":          {{Type: ChoreActionLink, Label: "x", URL: "https://example.com", Order: -1}},
		"two primary actions":     {{Type: ChoreActionLink, Label: "a", URL: "https://a.example", Primary: true}, {Type: ChoreActionLink, Label: "b", URL: "https://b.example", Primary: true}},
		"more than the max count": make([]ChoreAction, MaxChoreActions+1),
	}
	for name, actions := range rejected {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := NormalizeChoreActions(actions)
			require.Error(t, err)
		})
	}

	t.Run("a prompt at the limit and ten actions are fine", func(t *testing.T) {
		actions := make([]ChoreAction, MaxChoreActions)
		for i := range actions {
			actions[i] = ChoreAction{Type: ChoreActionChatGPT, Label: "Prompt", Prompt: strings.Repeat("è", MaxChoreActionPrompt)}
		}
		_, err := NormalizeChoreActions(actions)
		require.NoError(t, err)
	})
}
