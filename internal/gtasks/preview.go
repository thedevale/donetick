package gtasks

import (
	"fmt"
	"html"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	chModel "donetick.com/core/internal/chore/model"
)

// Exclusion reasons, as the API returns them.
const (
	ReasonNotAssigned = "not_assigned"
	ReasonPrivate     = "private"
	ReasonProject     = "project"
	ReasonUndated     = "undated"
	ReasonRecurring   = "recurring"
	ReasonHorizon     = "horizon"
)

// PreviewTask is a Google task the push would write.
type PreviewTask struct {
	ChoreID   int     `json:"choreId"`
	Title     string  `json:"title"`
	Notes     string  `json:"notes"`
	Due       *string `json:"due"` // YYYY-MM-DD, nil for no date
	Project   string  `json:"project,omitempty"`
	Recurring bool    `json:"recurring"`
	// Members is set on a summary task: two or more chores of the same group
	// on the same day, sent as one Google task. ChoreID is then -groupID.
	Members []int `json:"members,omitempty"`
}

// Summary reports whether the task stands for several chores of a group.
func (t PreviewTask) Summary() bool { return len(t.Members) > 0 }

// summaryChoreID is the ChoreID a summary task of the group is linked with:
// negative, so it never meets a real chore.
func summaryChoreID(groupID int) int { return -groupID }

// PreviewExcluded is a chore the push would leave out, and why.
type PreviewExcluded struct {
	ChoreID int    `json:"choreId"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
}

// PreviewList is the Google list the push would write to.
type PreviewList struct {
	Title  string `json:"title"`
	Action string `json:"action"` // create | unknown (account not connected)
	// SameNameExists: a list called "Donetick" is already there. It is not
	// reused: Donetick creates and keeps its own.
	SameNameExists bool `json:"sameNameExists"`
}

// Preview is the dry-run: nothing is written to Google.
type Preview struct {
	DryRun    bool              `json:"dryRun"`
	Scanned   int               `json:"scanned"`
	List      PreviewList       `json:"list"`
	Tasks     []PreviewTask     `json:"tasks"`
	Excluded  []PreviewExcluded `json:"excluded"`
	ListError string            `json:"listError,omitempty"`
}

// previewInput is everything the projection depends on.
type previewInput struct {
	Chores       []*chModel.Chore
	ProjectNames map[int]string
	GroupNames   map[int]string // chore groups by id: chores of one group on one day become one task
	UserID       int
	UserTimezone string
	Settings     Settings
	Now          time.Time
	BaseURL      string // public URL of Donetick, no trailing slash
}

var sourceLabels = map[string]string{
	"review-server": "Review Server",
	"my-invoices":   "My-Invoices",
	"anytype":       "AnyType",
}

func sourceLabel(system string) string {
	if label, ok := sourceLabels[system]; ok {
		return label
	}
	return system
}

// buildPreview projects the chores a user can see onto Google tasks.
func buildPreview(in previewInput) Preview {
	out := Preview{DryRun: true, Scanned: len(in.Chores), Tasks: []PreviewTask{}, Excluded: []PreviewExcluded{}}
	byID := map[int]*chModel.Chore{}
	projects := map[int]bool{}
	for _, id := range in.Settings.ProjectIDs {
		projects[id] = true
	}
	for _, chore := range in.Chores {
		if chore == nil || !chore.IsActive {
			continue
		}
		reason := ""
		recurring := chore.FrequencyType != chModel.FrequencyTypeOnce && chore.FrequencyType != ""
		due := dueDay(chore, in.UserTimezone, in.Now)
		switch {
		case !assignedTo(chore, in.UserID):
			reason = ReasonNotAssigned
		case chore.IsPrivate:
			reason = ReasonPrivate
		case len(projects) > 0 && (chore.ProjectID == nil || !projects[*chore.ProjectID]):
			reason = ReasonProject
		case due == nil && !in.Settings.IncludeUndated:
			reason = ReasonUndated
		case recurring && !in.Settings.IncludeRecurring:
			reason = ReasonRecurring
		case due != nil && beyondHorizon(*due, in.Settings.HorizonDays, in.Now, chore.AllDayLocation(in.UserTimezone)):
			reason = ReasonHorizon
		}
		if reason != "" {
			out.Excluded = append(out.Excluded, PreviewExcluded{ChoreID: chore.ID, Name: chore.Name, Reason: reason})
			continue
		}
		task := PreviewTask{
			ChoreID:   chore.ID,
			Title:     taskTitle(chore.Name),
			Notes:     taskNotes(chore, in),
			Due:       due,
			Recurring: recurring,
		}
		if chore.ProjectID != nil {
			task.Project = in.ProjectNames[*chore.ProjectID]
		}
		byID[chore.ID] = chore
		out.Tasks = append(out.Tasks, task)
	}
	out.Tasks = summarize(out.Tasks, byID, in)
	sort.SliceStable(out.Tasks, func(i, j int) bool {
		a, b := out.Tasks[i].Due, out.Tasks[j].Due
		switch {
		case a == nil && b == nil:
			return out.Tasks[i].ChoreID < out.Tasks[j].ChoreID
		case a == nil:
			return false
		case b == nil:
			return true
		case *a != *b:
			return *a < *b
		}
		return out.Tasks[i].ChoreID < out.Tasks[j].ChoreID
	})
	return out
}

// summarize puts the dated chores of one group that fall on the same day into
// one task, when there are two or more: the calendar shows one line instead of
// many. Each chore keeps its own dates and completion in Donetick; the summary
// lists them with their links.
func summarize(tasks []PreviewTask, chores map[int]*chModel.Chore, in previewInput) []PreviewTask {
	type bucket struct {
		group int
		day   string
	}
	members := map[bucket][]PreviewTask{}
	for _, task := range tasks {
		chore := chores[task.ChoreID]
		if task.Due == nil || chore == nil || chore.GroupID == nil || in.GroupNames[*chore.GroupID] == "" {
			continue
		}
		b := bucket{*chore.GroupID, *task.Due}
		members[b] = append(members[b], task)
	}
	out := make([]PreviewTask, 0, len(tasks))
	done := map[bucket]bool{}
	for _, task := range tasks {
		chore := chores[task.ChoreID]
		if task.Due == nil || chore == nil || chore.GroupID == nil {
			out = append(out, task)
			continue
		}
		b := bucket{*chore.GroupID, *task.Due}
		group := members[b]
		if len(group) < 2 {
			out = append(out, task)
			continue
		}
		if done[b] {
			continue
		}
		done[b] = true
		out = append(out, summaryTask(b.group, b.day, group, chores, in))
	}
	return out
}

func summaryTask(groupID int, day string, members []PreviewTask, chores map[int]*chModel.Chore, in previewInput) PreviewTask {
	sort.SliceStable(members, func(i, j int) bool {
		a, b := chores[members[i].ChoreID], chores[members[j].ChoreID]
		if a.NextDueDate != nil && b.NextDueDate != nil && !a.NextDueDate.Equal(*b.NextDueDate) {
			return a.NextDueDate.Before(*b.NextDueDate)
		}
		return a.ID < b.ID
	})
	ids := make([]int, 0, len(members))
	heads := make([]string, 0, len(members))
	recurring := false
	project := ""
	for _, member := range members {
		chore := chores[member.ChoreID]
		ids = append(ids, chore.ID)
		recurring = recurring || member.Recurring
		if project == "" {
			project = member.Project
		}
		line := "• " + member.Title
		if chore.NextDueDate != nil {
			due := chore.NextDueDate.In(chore.AllDayLocation(in.UserTimezone))
			if chore.AllDay {
				line += " · scade " + due.Format("02/01")
			} else {
				line += " · scade " + due.Format("02/01 15:04")
			}
		}
		heads = append(heads, line)
	}
	dueDay := day
	return PreviewTask{
		ChoreID:   summaryChoreID(groupID),
		Title:     truncate(fmt.Sprintf("%s (%d)", in.GroupNames[groupID], len(members)), 1024),
		Notes:     summaryNotes(heads, members, chores, in),
		Due:       &dueDay,
		Project:   project,
		Recurring: recurring,
		Members:   ids,
	}
}

// summaryNotes lists the chores of a summary: for each one its links, its
// description and the way back to Donetick. The descriptions share the room
// left by the rest, so a long one never hides the chores after it.
func summaryNotes(heads []string, members []PreviewTask, chores map[int]*chModel.Chore, in previewInput) string {
	const footer = "Riepilogo: le attività si spuntano una per una in Donetick; la spunta qui viene tolta."
	render := func(withLinks bool, room int) string {
		blocks := make([]string, 0, len(members)+1)
		for i, member := range members {
			chore := chores[member.ChoreID]
			lines := []string{heads[i]}
			if withLinks {
				lines = append(lines, originalLinks(chore)...)
			}
			if text := descriptionText(chore, in); text != "" && room > 0 {
				lines = append(lines, strings.Split(truncate(text, room), "\n")...)
			}
			lines = append(lines, fmt.Sprintf("%s/chores/%d", in.BaseURL, chore.ID))
			blocks = append(blocks, strings.Join(lines, "\n  "))
		}
		return strings.Join(append(blocks, footer), "\n\n")
	}
	base := render(true, 0)
	if utf8.RuneCountInString(base) > maxNotes {
		return truncate(render(false, 0), maxNotes)
	}
	full := render(true, maxNotes)
	for room := (maxNotes - utf8.RuneCountInString(base)) / len(members); utf8.RuneCountInString(full) > maxNotes; room = room * 3 / 4 {
		// The indent of each line counts too: shrink until it fits.
		full = render(true, room)
	}
	return full
}

func assignedTo(chore *chModel.Chore, userID int) bool {
	if chore.AssignedTo != nil && *chore.AssignedTo == userID {
		return true
	}
	for _, assignee := range chore.Assignees {
		if assignee.UserID == userID {
			return true
		}
	}
	return false
}

// dueDay is the day Google gets: the planned day when there is one, otherwise
// the local day of the due date (the chore's zone, then the user's, then the
// server's, as for all-day chores). What was started and not finished moves on
// to today. A chore put aside is there on the day it comes back, then today;
// with no day to come back it has no date.
func dueDay(chore *chModel.Chore, userTimezone string, now time.Time) *string {
	if waiting := chore.Waiting(); waiting != nil {
		loc := chore.AllDayLocation(userTimezone)
		today := now.In(loc).Format(chModel.DateOnlyLayout)
		if waiting.Active(chore.NextDueDate, now, loc) {
			if day := waiting.ReturnDay(chore.NextDueDate, loc); day != "" {
				return &day
			}
			return nil
		}
		if !waiting.Replanned(chore.PlannedDate, today) {
			return &today
		}
	}
	if chore.PlannedDate != nil && *chore.PlannedDate != "" {
		day := *chore.PlannedDate
		if chore.Status == chModel.ChoreStatusInProgress || chore.Status == chModel.ChoreStatusPaused {
			day = max(day, now.In(chore.AllDayLocation(userTimezone)).Format(chModel.DateOnlyLayout))
		}
		return &day
	}
	if chore.NextDueDate == nil {
		return nil
	}
	day := chore.NextDueDate.In(chore.AllDayLocation(userTimezone)).Format(chModel.DateOnlyLayout)
	return &day
}

func beyondHorizon(day string, horizon *int, now time.Time, loc *time.Location) bool {
	if horizon == nil {
		return false
	}
	date, err := time.ParseInLocation(chModel.DateOnlyLayout, day, loc)
	if err != nil {
		return false
	}
	today := now.In(loc)
	limit := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, *horizon)
	return date.After(limit)
}

var (
	urlPattern    = regexp.MustCompile(`(?i)\b(?:https?|anytype|obsidian|notion)://\S+`)
	spacesPattern = regexp.MustCompile(`\s+`)
)

// taskTitle is the chore name without links.
func taskTitle(name string) string {
	title := spacesPattern.ReplaceAllString(urlPattern.ReplaceAllString(name, ""), " ")
	title = strings.Trim(strings.TrimSpace(title), "-–·:|")
	title = strings.TrimSpace(title)
	if title == "" {
		title = strings.TrimSpace(name)
	}
	return truncate(title, 1024)
}

// maxNotes stays under the 8192 characters Google Tasks accepts.
const maxNotes = 8000

// taskNotes puts the chore's own links first and its description below them.
// Then comes what Google cannot show (the time, the official due date when the
// planned day differs, the event, the source, the actions that are not links)
// and the link back to Donetick. A long description is cut, never the rest.
func taskNotes(chore *chModel.Chore, in previewInput) string {
	loc := chore.AllDayLocation(in.UserTimezone)
	var lines []string
	waiting := chore.Waiting()
	if waiting.Active(chore.NextDueDate, in.Now, loc) {
		line := "⏳ In attesa"
		if waiting.For != "" {
			line += " di " + waiting.For
		}
		if day, err := time.Parse(chModel.DateOnlyLayout, waiting.ReturnDay(chore.NextDueDate, loc)); err == nil {
			line += ": torna il " + day.Format("02/01")
		} else {
			line += ", senza data, dal " + waiting.Since.In(loc).Format("02/01")
		}
		lines = append(lines, line)
	}
	if chore.NextDueDate != nil {
		due := chore.NextDueDate.In(loc)
		planned := waiting != nil || (chore.PlannedDate != nil && *chore.PlannedDate != "")
		switch {
		case planned && !chore.AllDay:
			lines = append(lines, fmt.Sprintf("⏰ Scadenza: %s alle %s", due.Format("02/01"), due.Format("15:04")))
		case planned:
			lines = append(lines, fmt.Sprintf("⏰ Scadenza: %s", due.Format("02/01")))
		case !chore.AllDay:
			lines = append(lines, fmt.Sprintf("⏰ Entro le %s", due.Format("15:04")))
		}
	}
	if chore.EventAt != nil {
		event := chore.EventAt.In(loc)
		if chore.EventAllDay {
			lines = append(lines, "📅 Evento: "+event.Format("02/01"))
		} else {
			lines = append(lines, "📅 Evento: "+event.Format("02/01 15:04"))
		}
	}
	if source := chore.Source(); source != nil {
		lines = append(lines, "Fonte: "+sourceLabel(source.System))
		if source.CompletionMode == "source_verified" {
			lines = append(lines, "✋ Si chiude da "+sourceLabel(source.System)+": la spunta qui viene tolta.")
		}
	}
	var actions []string
	for _, action := range chore.Actions {
		if label := strings.TrimSpace(action.Label); label != "" && action.URL == "" {
			actions = append(actions, label)
		}
	}
	if len(actions) > 0 {
		lines = append(lines, "Azioni: "+strings.Join(actions, ", "))
	}
	lines = append(lines, fmt.Sprintf("%s/chores/%d", in.BaseURL, chore.ID))
	footer := strings.Join(lines, "\n")

	var parts []string
	if links := originalLinks(chore); len(links) > 0 {
		parts = append(parts, truncate(strings.Join(links, "\n"), maxNotes/2))
	}
	if text := descriptionText(chore, in); text != "" {
		room := maxNotes - utf8.RuneCountInString(strings.Join(append(parts, "", footer), "\n\n"))
		if room > 0 {
			parts = append(parts, truncate(text, room))
		}
	}
	return truncate(strings.Join(append(parts, footer), "\n\n"), maxNotes)
}

// originalLinks are the links the chore carries outside its description: its
// link actions, the page of its source and the links taken out of the title.
// Each address appears once. Links written in the description stay there.
func originalLinks(chore *chModel.Chore) []string {
	var links []string
	seen := map[string]bool{}
	add := func(label, url string) {
		label, url = strings.TrimSpace(label), strings.TrimSpace(url)
		if url == "" || seen[url] {
			return
		}
		seen[url] = true
		if label != "" {
			url = label + ": " + url
		}
		links = append(links, url)
	}
	for _, action := range chore.Actions {
		add(action.Label, action.URL)
	}
	if source := chore.Source(); source != nil && chore.SourceURL != nil {
		add(sourceLabel(source.System), *chore.SourceURL)
	}
	for _, url := range urlPattern.FindAllString(chore.Name, -1) {
		add("", strings.TrimRight(url, ".,;:)"))
	}
	return links
}

// descriptionText is the whole description as plain text, when the user wants
// it on Google.
func descriptionText(chore *chModel.Chore, in previewInput) string {
	if !in.Settings.NotesExcerpt || chore.Description == nil {
		return ""
	}
	return plainText(*chore.Description)
}

var (
	anchorPattern = regexp.MustCompile(`(?is)<a\b[^>]*?\bhref\s*=\s*["']([^"']*)["'][^>]*>(.*?)</a\s*>`)
	itemPattern   = regexp.MustCompile(`(?i)<li\b[^>]*>(?:\s*<p\b[^>]*>)?`)
	breakPattern  = regexp.MustCompile(`(?i)</p>\s*</li\s*>|<br\s*/?>|</(?:p|div|li|h[1-6]|blockquote|pre|tr)\s*>`)
	// Only real formatting tags: a "<mese>" typed in a plain description is text.
	tagPattern    = regexp.MustCompile(`(?i)</?(?:p|br|div|span|a|b|strong|i|em|u|s|del|ins|mark|code|pre|blockquote|ul|ol|li|h[1-6]|hr|img|table|thead|tbody|tr|td|th|label|input|sub|sup|font)(?:\s[^>]*)?/?>`)
	blanksPattern = regexp.MustCompile(`\n{3,}`)
)

// plainText turns an editor (HTML) or plain description into text, keeping its
// lines and its links.
func plainText(description string) string {
	text := strings.ReplaceAll(description, "\r\n", "\n")
	text = anchorPattern.ReplaceAllStringFunc(text, func(anchor string) string {
		match := anchorPattern.FindStringSubmatch(anchor)
		url, label := match[1], strings.TrimSpace(tagPattern.ReplaceAllString(match[2], ""))
		if label == "" || label == url {
			return url
		}
		return label + " (" + url + ")"
	})
	text = itemPattern.ReplaceAllString(text, "• ")
	text = breakPattern.ReplaceAllString(text, "\n")
	text = html.UnescapeString(tagPattern.ReplaceAllString(text, ""))
	text = strings.ReplaceAll(text, "\u00a0", " ")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return strings.TrimSpace(blanksPattern.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}
