package gtasks

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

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
}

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
		due := dueDay(chore, in.UserTimezone)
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
		out.Tasks = append(out.Tasks, task)
	}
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
// server's, as for all-day chores).
func dueDay(chore *chModel.Chore, userTimezone string) *string {
	if chore.PlannedDate != nil && *chore.PlannedDate != "" {
		day := *chore.PlannedDate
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

// taskNotes is generated: what Google cannot show (the time, the official due
// date when the planned day differs, the event, the source, the actions) and
// the link back to Donetick. Never the whole description.
func taskNotes(chore *chModel.Chore, in previewInput) string {
	loc := chore.AllDayLocation(in.UserTimezone)
	var lines []string
	if chore.NextDueDate != nil {
		due := chore.NextDueDate.In(loc)
		planned := chore.PlannedDate != nil && *chore.PlannedDate != ""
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
		if label := strings.TrimSpace(action.Label); label != "" {
			actions = append(actions, label)
		}
	}
	if len(actions) > 0 {
		lines = append(lines, "Azioni: "+strings.Join(actions, ", "))
	}
	if in.Settings.NotesExcerpt && chore.Description != nil {
		if excerpt := plainExcerpt(*chore.Description, 200); excerpt != "" {
			lines = append(lines, excerpt)
		}
	}
	lines = append(lines, fmt.Sprintf("%s/chores/%d", in.BaseURL, chore.ID))
	return truncate(strings.Join(lines, "\n"), 8000)
}

var tagPattern = regexp.MustCompile(`<[^>]*>`)

func plainExcerpt(html string, limit int) string {
	text := tagPattern.ReplaceAllString(strings.NewReplacer("</p>", " ", "<br>", " ", "<br/>", " ").Replace(html), "")
	text = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#x27;", "'", "&#39;", "'", "&nbsp;", " ").Replace(text)
	text = strings.TrimSpace(spacesPattern.ReplaceAllString(urlPattern.ReplaceAllString(text, ""), " "))
	return truncate(text, limit)
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit-1]) + "…"
}
