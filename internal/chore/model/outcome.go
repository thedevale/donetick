package model

// fork alexdev: "Outcome". What Claude or ChatGPT leaves on a chore when the
// work is done: a couple of lines, and a link if there is one, to read before
// closing it. Writing one changes nothing else: status, dates and description
// stay as they are, and closing the chore is up to the user.
//
// Outcomes are kept next to the wait, inside the notification_meta_v2 JSON of
// the chore (see waiting.go), under "outcomes": no column of their own. In the
// API they are a read-only field of the chore. The text comes from outside: it
// is plain text, to be shown as it is and never as HTML.

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxOutcomeText = 300 // about two lines
	MaxOutcomes    = 50
)

var OutcomeAuthors = []string{"claude", "chatgpt"}

type Outcome struct {
	Text string    `json:"text"`
	Link string    `json:"link,omitempty"` // https only
	By   string    `json:"by"`             // claude | chatgpt
	At   time.Time `json:"at"`
	// Closed is set once the chore was completed or skipped after it: the sync
	// version of that action, so undoing the action finds it. It stays as
	// history and no longer counts as an outcome to read.
	Closed int64 `json:"closed,omitempty"`
}

// CheckOutcome validates and cleans an outcome sent by a request. Line breaks
// and hidden characters become spaces.
func CheckOutcome(o Outcome) (Outcome, error) {
	o.Text = strings.Join(strings.FieldsFunc(o.Text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || isBidi(r)
	}), " ")
	o.Link, o.By = strings.TrimSpace(o.Link), strings.ToLower(strings.TrimSpace(o.By))
	if o.Text == "" {
		return o, errors.New("text is required: what was done, in one or two lines")
	}
	if length := utf8.RuneCountInString(o.Text); length > MaxOutcomeText {
		return o, fmt.Errorf("text is %d characters, at most %d: shorten it, details go behind the link", length, MaxOutcomeText)
	}
	if !oneOf(o.By, OutcomeAuthors) {
		return o, fmt.Errorf("by must be one of %s", strings.Join(OutcomeAuthors, ", "))
	}
	if o.Link != "" {
		if err := ValidateActionURL(o.Link); err != nil {
			return o, fmt.Errorf("link: %w", err)
		}
		link, err := url.Parse(o.Link)
		if err != nil || !strings.EqualFold(link.Scheme, "https") {
			return o, errors.New("link must start with https://")
		}
		if link.User != nil {
			return o, errors.New("link must not contain a user name or password")
		}
	}
	return o, nil
}

// isBidi reports the marks that make text read in another order than it is written.
func isBidi(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// Outcomes returns what was left on the chore, oldest first.
func (c *Chore) Outcomes() []Outcome {
	if c == nil {
		return nil
	}
	return c.NotificationMetadataV2.outcomes()
}

func (n *NotificationMetadata) outcomes() []Outcome {
	if n == nil {
		return nil
	}
	return n.Outcomes
}

// WithOutcomes returns a copy of the settings carrying these outcomes.
func (n *NotificationMetadata) WithOutcomes(outcomes []Outcome) *NotificationMetadata {
	if n == nil && len(outcomes) == 0 {
		return nil
	}
	next := NotificationMetadata{}
	if n != nil {
		next = *n
	}
	next.Outcomes = outcomes
	return &next
}

// AppendOutcome adds one after the others. Past the limit the oldest one of an
// occurrence already closed goes; those still to be read are never dropped.
func AppendOutcome(outcomes []Outcome, added Outcome) ([]Outcome, error) {
	next := append(append([]Outcome{}, outcomes...), added)
	if len(next) <= MaxOutcomes {
		return next, nil
	}
	for i := range next {
		if next[i].Closed != 0 {
			return append(next[:i], next[i+1:]...), nil
		}
	}
	return nil, fmt.Errorf("this chore already has %d outcomes", MaxOutcomes)
}

// MarkOutcomes sets the closing action on the outcomes closed by `from`: from 0
// closes the open ones, to 0 opens again those a given action closed. It
// returns nil when there is nothing to change.
func MarkOutcomes(outcomes []Outcome, from, to int64) []Outcome {
	var next []Outcome
	for i, outcome := range outcomes {
		if outcome.Closed != from {
			continue
		}
		if next == nil {
			next = append([]Outcome{}, outcomes...)
		}
		next[i].Closed = to
	}
	return next
}
