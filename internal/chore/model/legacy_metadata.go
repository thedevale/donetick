package model

// fork alexdev: reads the technical lines that integrations write today in
// chore descriptions ("ID Review Server: review-server:todo:…", "ID AnyType:
// anytype:task:…", "my-invoices:project:198", "Scadenza derivata: …") and
// turns them into structured metadata. Only used by the backfill, which
// writes the new columns and never the description.

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

// LegacyMetadata is what a description says about the chore.
type LegacyMetadata struct {
	Source    *ChoreSource `json:"source,omitempty"`
	DueOrigin string       `json:"dueOrigin,omitempty"`
	DueReason string       `json:"dueReason,omitempty"`
	Evidence  []string     `json:"evidence,omitempty"` // the lines the values come from
	Notes     []string     `json:"notes,omitempty"`    // what was seen but not used
}

func (m LegacyMetadata) IsEmpty() bool {
	return m.Source == nil && m.DueOrigin == ""
}

var (
	legacyBlockEnd   = regexp.MustCompile(`(?i)<br\s*/?>|</(p|div|li|h[1-6]|tr)>`)
	legacyTag        = regexp.MustCompile(`<[^>]*>`)
	legacyHref       = regexp.MustCompile(`(?i)<a\s[^>]*href\s*=\s*"([^"]+)"`)
	legacyBareURL    = regexp.MustCompile(`(?i)\b(?:https?|anytype)://[^\s<>"]+`)
	legacyReview     = regexp.MustCompile(`\breview-server:([A-Za-z0-9][^\s<>"]*)`)
	legacyInvoices   = regexp.MustCompile(`\bmy-invoices:([a-z_-]+):(\d+)([^\s<>"·]*)`)
	legacyAnyType    = regexp.MustCompile(`\banytype:(task|object|[a-z_-]+):([a-z0-9]{20,})\b`)
	legacyDue        = regexp.MustCompile(`(?i)^\s*scadenza\s+(derivata|esplicita|ufficiale)\s*:\s*(.+)$`)
	legacyClosesSelf = regexp.MustCompile(`(?i)si chiude da sol|si aggiorna da sol|si chiude quando|si chiude solo se`)
	legacyTickCloses = regexp.MustCompile(`(?i)la spunta (completa|chiude|archivia)`)
	legacyOpenLine   = regexp.MustCompile(`(?i)^apri\s*:`)
)

func legacyLines(description string) []string {
	text := legacyBlockEnd.ReplaceAllString(description, "\n")
	text = legacyTag.ReplaceAllString(text, "")
	text = html.UnescapeString(text)
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func legacyURLs(description string, lines []string) []string {
	seen := map[string]bool{}
	var urls []string
	add := func(url string) {
		url = strings.TrimRight(html.UnescapeString(url), ".,;)")
		if url != "" && !seen[url] && ValidateActionURL(url) == nil {
			seen[url] = true
			urls = append(urls, url)
		}
	}
	for _, match := range legacyHref.FindAllStringSubmatch(description, -1) {
		add(match[1])
	}
	for _, line := range lines {
		for _, url := range legacyBareURL.FindAllString(line, -1) {
			add(url)
		}
	}
	return urls
}

func firstURL(urls []string, match func(string) bool) string {
	for _, url := range urls {
		if match(url) {
			return url
		}
	}
	return ""
}

// openLineURL is the link of the "Apri: …" line, where integrations put the
// page of the item; without one, the first web link.
func openLineURL(lines, urls []string) string {
	for _, line := range lines {
		if !legacyOpenLine.MatchString(line) {
			continue
		}
		if url := firstURL(urls, func(url string) bool { return strings.Contains(line, url) }); url != "" {
			return url
		}
	}
	return firstURL(urls, func(url string) bool { return strings.HasPrefix(url, "http") })
}

func truncateRunes(value string, max int) string {
	if utf8.RuneCountInString(value) <= max {
		return value
	}
	runes := []rune(value)
	return strings.TrimSpace(string(runes[:max-1])) + "…"
}

// ParseLegacyMetadata reads a description. It only recognises the explicit
// id lines: a link alone (for example a list of AnyType tasks) is not a source.
func ParseLegacyMetadata(description string) LegacyMetadata {
	var result LegacyMetadata
	if strings.TrimSpace(description) == "" {
		return result
	}
	lines := legacyLines(description)
	text := strings.Join(lines, "\n")
	urls := legacyURLs(description, lines)

	var candidates []*ChoreSource
	var evidence []string
	for _, line := range lines {
		if match := legacyReview.FindStringSubmatch(line); match != nil {
			externalID := strings.TrimRight(match[1], ".,;)")
			candidates = append(candidates, &ChoreSource{
				System:     "review-server",
				ExternalID: externalID,
				URL:        openLineURL(lines, urls),
			})
			evidence = append(evidence, line)
		}
		if match := legacyInvoices.FindStringSubmatch(line); match != nil {
			number := match[2]
			candidates = append(candidates, &ChoreSource{
				System:     "my-invoices",
				ExternalID: match[1] + ":" + number + strings.TrimRight(match[3], ".,;)"),
				URL: firstURL(urls, func(url string) bool {
					return strings.HasPrefix(url, "http") && strings.Contains(url, "/"+number)
				}),
			})
			evidence = append(evidence, line)
		}
		if match := legacyAnyType.FindStringSubmatch(line); match != nil && !strings.Contains(line, "://") {
			objectID := match[2]
			candidates = append(candidates, &ChoreSource{
				System:     "anytype",
				ExternalID: match[1] + ":" + objectID,
				URL: firstURL(urls, func(url string) bool {
					return strings.HasPrefix(url, "anytype://") && strings.Contains(url, "objectId="+objectID)
				}),
			})
			evidence = append(evidence, line)
		}
	}
	if len(candidates) > 0 {
		result.Source = candidates[0]
		result.Evidence = append(result.Evidence, evidence[0])
		for _, other := range candidates[1:] {
			result.Notes = append(result.Notes, "also mentions "+other.System+":"+other.ExternalID)
		}
		switch {
		case result.Source.System == "review-server" && legacyClosesSelf.MatchString(text):
			result.Source.CompletionMode = "source_verified"
		case result.Source.System == "my-invoices" && legacyTickCloses.MatchString(text):
			result.Source.CompletionMode = "bidirectional"
		}
		if len(result.Source.ExternalID) > MaxSourceExternalID {
			result.Notes = append(result.Notes, "external id too long: source not used")
			result.Source = nil
		}
	}

	for _, line := range lines {
		match := legacyDue.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		result.DueOrigin = "explicit"
		if strings.EqualFold(match[1], "derivata") {
			result.DueOrigin = "derived"
		}
		result.DueReason = truncateRunes(strings.TrimSpace(match[2]), MaxDueReason)
		result.Evidence = append(result.Evidence, line)
		break
	}
	return result
}

// MergeLegacy fills the empty metadata fields from a parsed description and
// never overwrites a value that is already set. It reports whether anything
// changed.
func MergeLegacy(current ChoreMetadata, legacy LegacyMetadata, includeSource bool) (ChoreMetadata, bool) {
	next := current
	changed := false
	if includeSource && legacy.Source != nil && deref(current.SourceSystem) == "" {
		next.SetSource(legacy.Source)
		// Sync columns were empty with the source: keep them so.
		changed = true
	}
	if legacy.DueOrigin != "" && deref(current.DueOrigin) == "" {
		next.DueOrigin = optional(legacy.DueOrigin)
		if deref(current.DueReason) == "" {
			next.DueReason = optional(legacy.DueReason)
		}
		changed = true
	}
	return next, changed
}
