package gtasks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	chRepo "donetick.com/core/internal/chore/repo"
	"gorm.io/gorm"
)

// maxDeletesPerRound protects the Google list from a mistake (a filter that
// suddenly matches nothing): past it, removals wait for a look at the settings.
const maxDeletesPerRound = 25

type choreLister interface {
	GetChores(ctx context.Context, circleID int, userID int, includeArchived bool, syncOptions *chRepo.SyncOptions, includeSubtasks bool) ([]*chModel.Chore, error)
}

// pushUser is who a round runs for.
type pushUser struct {
	ID       int
	Username string
	CircleID int
	Timezone string
}

// roundResult counts what a round did on Google.
type roundResult struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Completed int `json:"completed"`
	Reopened  int `json:"reopened"`
	Removed   int `json:"removed"`
	Held      int `json:"held"` // removals not done: too many at once
	Open      int `json:"open"` // tasks open on Google after the round
	LastPush  *time.Duration
}

func (r roundResult) wrote() bool {
	return r.Created+r.Updated+r.Completed+r.Reopened+r.Removed > 0
}

var (
	errTooManyRemovals = errors.New("too many removals at once")
	errListRecreated   = errors.New("the Google list was recreated")
)

// pusher projects the chores of a user onto their Google list.
type pusher struct {
	db      *gorm.DB
	chores  choreLister
	baseURL string
	now     func() time.Time
}

// summaryOccurrence is the occurrence key of the summary task of a day.
func summaryOccurrence(day string) string { return "group:" + day }

// taskOccurrence is the link key of a task: the chore occurrence, or the day
// for a summary.
func taskOccurrence(task PreviewTask, chore *chModel.Chore, userTimezone string) string {
	if task.Summary() {
		return summaryOccurrence(*task.Due)
	}
	return occurrenceKey(chore, userTimezone)
}

func occurrenceKey(chore *chModel.Chore, userTimezone string) string {
	if chore.NextDueDate == nil {
		return fmt.Sprintf("%d:nodate", chore.ID)
	}
	return fmt.Sprintf("%d:%s", chore.ID, chore.NextDueDate.In(chore.AllDayLocation(userTimezone)).Format(chModel.DateOnlyLayout))
}

func taskBody(task PreviewTask, status string) googleTask {
	body := googleTask{Title: task.Title, Notes: task.Notes, Status: status}
	if task.Due != nil {
		due := *task.Due + "T00:00:00.000Z"
		body.Due = &due
	}
	return body
}

func bodyHash(body googleTask) string {
	data, _ := json.Marshal([]any{body.Title, body.Notes, body.Due, body.Status})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// historyMarks returns, per chore, the id of its last history row.
func (p *pusher) historyMarks(ctx context.Context, choreIDs []int) (map[int]int, error) {
	marks := map[int]int{}
	if len(choreIDs) == 0 {
		return marks, nil
	}
	var rows []struct {
		ChoreID int
		Mark    int
	}
	err := p.db.WithContext(ctx).Table("chore_histories").Select("chore_id, MAX(id) AS mark").
		Where("chore_id IN ?", choreIDs).Group("chore_id").Scan(&rows).Error
	for _, row := range rows {
		marks[row.ChoreID] = row.Mark
	}
	return marks, err
}

// completedSince reports whether the chore was completed after the history
// row mark: the occurrence the link was written for is done.
func (p *pusher) completedSince(ctx context.Context, choreID, mark int) (bool, error) {
	var count int64
	err := p.db.WithContext(ctx).Table("chore_histories").
		Where("chore_id = ? AND id > ? AND status = ?", choreID, mark, chModel.ChoreHistoryStatusCompleted).
		Count(&count).Error
	return count > 0, err
}

// ensureList returns the Donetick list, creating it the first time. If it was
// deleted on Google it makes a new one, forgets the old links and returns
// errListRecreated: the round starts again against the empty list.
func (p *pusher) ensureList(ctx context.Context, userID int, api tasksAPI) (string, error) {
	recreated := false
	var list List
	err := p.db.WithContext(ctx).Where("user_id = ?", userID).Take(&list).Error
	if err == nil {
		exists, err := api.listExists(ctx, list.GoogleListID)
		if err != nil {
			return "", err
		}
		if exists {
			return list.GoogleListID, nil
		}
		if err := p.db.WithContext(ctx).Where("user_id = ?", userID).Delete(&Link{}).Error; err != nil {
			return "", err
		}
		if err := p.db.WithContext(ctx).Where("user_id = ?", userID).Delete(&List{}).Error; err != nil {
			return "", err
		}
		recreated = true
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	id, err := api.createList(ctx, ListName)
	if err != nil {
		return "", err
	}
	list = List{UserID: userID, GoogleListID: id, CreatedAt: p.now().UTC()}
	if err := p.db.WithContext(ctx).Create(&list).Error; err != nil {
		return "", err
	}
	if recreated {
		return id, errListRecreated
	}
	return id, nil
}

// reconcile makes the Google list match the chores: one round, idempotent.
// A retryable or auth error stops the round; what was written stays recorded.
func (p *pusher) reconcile(ctx context.Context, user pushUser, settings Settings, api tasksAPI) (roundResult, error) {
	result, err := p.reconcileOnce(ctx, user, settings, api)
	if errors.Is(err, errListRecreated) {
		return p.reconcileOnce(ctx, user, settings, api)
	}
	return result, err
}

func (p *pusher) reconcileOnce(ctx context.Context, user pushUser, settings Settings, api tasksAPI) (roundResult, error) {
	var result roundResult
	chores, err := p.chores.GetChores(ctx, user.CircleID, user.ID, false, nil, false)
	if err != nil {
		return result, err
	}
	projectNames, err := projectNames(ctx, p.db, user.CircleID)
	if err != nil {
		return result, err
	}
	groupNames, err := groupNames(ctx, p.db, user.CircleID)
	if err != nil {
		return result, err
	}
	preview := buildPreview(previewInput{Chores: chores, ProjectNames: projectNames, GroupNames: groupNames, UserID: user.ID,
		UserTimezone: user.Timezone, Settings: settings, Now: p.now(), BaseURL: p.baseURL})
	byID := map[int]*chModel.Chore{}
	for _, chore := range chores {
		byID[chore.ID] = chore
	}

	var links []Link
	if err := p.db.WithContext(ctx).Where("user_id = ?", user.ID).Find(&links).Error; err != nil {
		return result, err
	}
	type key struct {
		chore int
		occ   string
	}
	byKey := map[key]*Link{}
	openByChore := map[int][]*Link{}
	for i := range links {
		link := &links[i]
		byKey[key{link.ChoreID, link.OccurrenceKey}] = link
		if link.State == LinkOpen {
			openByChore[link.ChoreID] = append(openByChore[link.ChoreID], link)
		}
	}

	ids := make([]int, 0, len(preview.Tasks))
	sent := map[key]bool{}
	for _, task := range preview.Tasks {
		if task.Summary() {
			sent[key{task.ChoreID, summaryOccurrence(*task.Due)}] = true
			continue
		}
		ids = append(ids, task.ChoreID)
	}
	for choreID := range openByChore {
		ids = append(ids, choreID)
	}
	marks, err := p.historyMarks(ctx, ids)
	if err != nil {
		return result, err
	}

	listID := ""
	list := func() (string, error) {
		if listID != "" {
			return listID, nil
		}
		id, err := p.ensureList(ctx, user.ID, api)
		listID = id
		return id, err
	}
	save := func(link *Link) error {
		link.UpdatedAt = p.now().UTC()
		return p.db.WithContext(ctx).Save(link).Error
	}
	pushed := func(chore *chModel.Chore) {
		if chore != nil && !chore.UpdatedAt.IsZero() {
			elapsed := p.now().Sub(chore.UpdatedAt)
			if elapsed >= 0 && elapsed < time.Hour {
				result.LastPush = &elapsed
			}
		}
	}
	// write patches a linked task; a task deleted on Google is left alone
	// from then on for that occurrence.
	write := func(link *Link, body googleTask) (bool, error) {
		id, err := list()
		if err != nil {
			return false, err
		}
		body.ID = ""
		updated, err := api.patchTask(ctx, id, link.GoogleTaskID, body)
		if isNotFound(err) {
			link.State = LinkRemoteDeleted
			return false, save(link)
		}
		if err != nil {
			return false, err
		}
		link.PushedHash, link.PushedUpdated = bodyHash(body), updated.Updated
		return true, nil
	}
	// complete marks a task done on Google, sending only the status: the
	// chore may be gone, and the task keeps its title and notes.
	complete := func(link *Link) error {
		id, err := list()
		if err != nil {
			return err
		}
		updated, err := api.patchTask(ctx, id, link.GoogleTaskID, map[string]string{"status": "completed"})
		switch {
		case isNotFound(err):
			link.State = LinkRemoteDeleted
		case err != nil:
			return err
		default:
			link.State, link.PushedHash, link.PushedUpdated = LinkCompleted, "", updated.Updated
			result.Completed++
		}
		return save(link)
	}

	handled := map[int]bool{}
	for _, task := range preview.Tasks {
		chore := byID[task.ChoreID]
		k := key{task.ChoreID, taskOccurrence(task, chore, user.Timezone)}
		handled[task.ChoreID] = true
		body := taskBody(task, "needsAction")
		hash := bodyHash(body)

		// Earlier occurrences still open: done ones are completed on
		// Google, a rescheduled one moves to the new occurrence.
		var moved *Link
		others := openByChore[task.ChoreID]
		if task.Summary() {
			others = nil // a group can have a summary on several days: stale ones go below
		}
		for _, other := range others {
			if other.OccurrenceKey == k.occ {
				continue
			}
			done, err := p.completedSince(ctx, other.ChoreID, other.HistoryMark)
			if err != nil {
				return result, err
			}
			switch {
			case done:
				if err := complete(other); err != nil {
					return result, err
				}
			case moved == nil && byKey[k] == nil:
				moved = other
			default:
				if err := p.remove(ctx, api, list, other, &result); err != nil {
					return result, err
				}
			}
		}

		link := byKey[k]
		if link == nil && moved != nil {
			delete(byKey, key{moved.ChoreID, moved.OccurrenceKey})
			moved.OccurrenceKey = k.occ
			moved.HistoryMark = marks[task.ChoreID]
			link = moved
			link.PushedHash = "" // rewrite: the day changed
		}
		switch {
		case link == nil:
			id, err := list()
			if err != nil {
				return result, err
			}
			created, err := api.insertTask(ctx, id, body)
			if err != nil {
				return result, err
			}
			link = &Link{UserID: user.ID, ChoreID: task.ChoreID, OccurrenceKey: k.occ, GoogleListID: id,
				GoogleTaskID: created.ID, PushedHash: hash, PushedUpdated: created.Updated, State: LinkOpen,
				HistoryMark: marks[task.ChoreID], CreatedAt: p.now().UTC()}
			if err := save(link); err != nil {
				return result, err
			}
			byKey[k] = link
			result.Created++
			pushed(chore)
		case link.State == LinkRemoteDeleted:
			// Deleted on Google: Donetick does not bring it back.
		case link.State == LinkCompleted || link.PushedHash != hash:
			reopened := link.State == LinkCompleted
			ok, err := write(link, body)
			if err != nil {
				return result, err
			}
			if !ok {
				continue
			}
			link.State = LinkOpen
			if err := save(link); err != nil {
				return result, err
			}
			if reopened {
				result.Reopened++
			} else {
				result.Updated++
			}
			pushed(chore)
		}
	}

	// Chores that are no longer sent: completed ones stay on Google as
	// completed, the rest (archived, deleted, filtered out) are removed.
	var removals []*Link
	for choreID, open := range openByChore {
		if choreID < 0 {
			// Summaries no longer sent (a day left with one chore or none):
			// removed, the chores themselves are tracked on their own.
			for _, link := range open {
				if !sent[key{link.ChoreID, link.OccurrenceKey}] {
					removals = append(removals, link)
				}
			}
			continue
		}
		if handled[choreID] {
			continue
		}
		for _, link := range open {
			done, err := p.completedSince(ctx, link.ChoreID, link.HistoryMark)
			if err != nil {
				return result, err
			}
			if !done {
				removals = append(removals, link)
				continue
			}
			if err := complete(link); err != nil {
				return result, err
			}
		}
	}
	if len(removals) > maxDeletesPerRound {
		result.Held = len(removals)
	} else {
		for _, link := range removals {
			if err := p.remove(ctx, api, list, link, &result); err != nil {
				return result, err
			}
		}
	}

	var open int64
	if err := p.db.WithContext(ctx).Model(&Link{}).Where("user_id = ? AND state = ?", user.ID, LinkOpen).Count(&open).Error; err != nil {
		return result, err
	}
	result.Open = int(open)
	if result.Held > 0 {
		return result, fmt.Errorf("%w (%d): check the filters, nothing was removed", errTooManyRemovals, result.Held)
	}
	return result, nil
}

func (p *pusher) remove(ctx context.Context, api tasksAPI, list func() (string, error), link *Link, result *roundResult) error {
	id, err := list()
	if err != nil {
		return err
	}
	if err := api.deleteTask(ctx, id, link.GoogleTaskID); err != nil {
		return err
	}
	if err := p.db.WithContext(ctx).Delete(link).Error; err != nil {
		return err
	}
	result.Removed++
	return nil
}

func groupNames(ctx context.Context, db *gorm.DB, circleID int) (map[int]string, error) {
	var rows []struct {
		ID   int
		Name string
	}
	if err := db.WithContext(ctx).Table("chore_groups").Select("id, name").Where("circle_id = ?", circleID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	names := make(map[int]string, len(rows))
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	return names, nil
}

func projectNames(ctx context.Context, db *gorm.DB, circleID int) (map[int]string, error) {
	var rows []struct {
		ID   int
		Name string
	}
	if err := db.WithContext(ctx).Table("projects").Select("id, name").Where("circle_id = ?", circleID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	names := make(map[int]string, len(rows))
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	return names, nil
}
