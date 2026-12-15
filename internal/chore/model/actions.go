package model

// fork alexdev: structured actions shown on a task, so the place where the
// work happens is one tap away (open a link or an AnyType object, prepare a
// ChatGPT prompt). They are informational: they never run on completion, do
// not touch the source system and are unrelated to CompletionActions.

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

type ChoreActionType string

const (
	ChoreActionLink    ChoreActionType = "link"
	ChoreActionChatGPT ChoreActionType = "chatgpt"
)

const (
	MaxChoreActions      = 10
	MaxChoreActionLabel  = 60
	MaxChoreActionURL    = 2048
	MaxChoreActionPrompt = 4000
)

// ChoreActionSchemes is the explicit list of protocols an action link may use.
// The frontend applies the same list to every link it opens.
var ChoreActionSchemes = []string{"http", "https", "mailto", "tel", "anytype"}

type ChoreAction struct {
	Type    ChoreActionType `json:"type"`
	Label   string          `json:"label"`
	URL     string          `json:"url,omitempty"`
	Prompt  string          `json:"prompt,omitempty"`
	Primary bool            `json:"primary,omitempty"`
	Order   int             `json:"order"`
}

// NormalizeChoreActions validates actions and returns them trimmed and sorted
// by order (the array order breaks ties). A nil slice stays nil.
func NormalizeChoreActions(actions []ChoreAction) ([]ChoreAction, error) {
	if actions == nil {
		return nil, nil
	}
	if len(actions) > MaxChoreActions {
		return nil, fmt.Errorf("a task can have at most %d actions", MaxChoreActions)
	}

	normalized := make([]ChoreAction, 0, len(actions))
	primary := 0
	for i, action := range actions {
		position := i + 1
		action.Type = ChoreActionType(strings.ToLower(strings.TrimSpace(string(action.Type))))
		action.Label = strings.TrimSpace(action.Label)
		action.URL = strings.TrimSpace(action.URL)
		action.Prompt = strings.TrimSpace(action.Prompt)

		if action.Label == "" {
			return nil, fmt.Errorf("action %d: label is required", position)
		}
		if utf8.RuneCountInString(action.Label) > MaxChoreActionLabel {
			return nil, fmt.Errorf("action %d: label is longer than %d characters", position, MaxChoreActionLabel)
		}
		if hasControl(action.Label, false) {
			return nil, fmt.Errorf("action %d: label contains control characters", position)
		}
		if action.Order < 0 {
			return nil, fmt.Errorf("action %d: order must not be negative", position)
		}

		switch action.Type {
		case ChoreActionLink:
			if action.Prompt != "" {
				return nil, fmt.Errorf("action %d: a link action has no prompt", position)
			}
			if err := ValidateActionURL(action.URL); err != nil {
				return nil, fmt.Errorf("action %d: %w", position, err)
			}
		case ChoreActionChatGPT:
			if action.URL != "" {
				return nil, fmt.Errorf("action %d: a chatgpt action has no url", position)
			}
			if action.Prompt == "" {
				return nil, fmt.Errorf("action %d: prompt is required", position)
			}
			if utf8.RuneCountInString(action.Prompt) > MaxChoreActionPrompt {
				return nil, fmt.Errorf("action %d: prompt is longer than %d characters", position, MaxChoreActionPrompt)
			}
			if hasControl(action.Prompt, true) {
				return nil, fmt.Errorf("action %d: prompt contains control characters", position)
			}
		default:
			return nil, fmt.Errorf("action %d: type must be link or chatgpt", position)
		}

		if action.Primary {
			primary++
		}
		normalized = append(normalized, action)
	}
	if primary > 1 {
		return nil, fmt.Errorf("only one action can be primary")
	}

	sort.SliceStable(normalized, func(a, b int) bool {
		return normalized[a].Order < normalized[b].Order
	})
	return normalized, nil
}

// ValidateActionURL accepts absolute links whose protocol is in
// ChoreActionSchemes.
func ValidateActionURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("url is required")
	}
	if len(raw) > MaxChoreActionURL {
		return fmt.Errorf("url is longer than %d characters", MaxChoreActionURL)
	}
	if strings.ContainsFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return fmt.Errorf("url must not contain spaces or control characters")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		return fmt.Errorf("url is not a valid absolute link")
	}
	scheme := strings.ToLower(parsed.Scheme)
	allowed := false
	for _, candidate := range ChoreActionSchemes {
		if scheme == candidate {
			allowed = true
			break
		}
	}
	if !allowed {
		return fmt.Errorf("url protocol %q is not allowed (use %s)", scheme, strings.Join(ChoreActionSchemes, ", "))
	}
	switch scheme {
	case "http", "https", "anytype":
		if parsed.Host == "" {
			return fmt.Errorf("url has no host")
		}
	default: // mailto:, tel:
		if parsed.Opaque == "" && parsed.Path == "" {
			return fmt.Errorf("url has no address")
		}
	}
	return nil
}

func hasControl(value string, allowNewlines bool) bool {
	return strings.ContainsFunc(value, func(r rune) bool {
		if allowNewlines && (r == '\n' || r == '\r' || r == '\t') {
			return false
		}
		return unicode.IsControl(r)
	})
}
