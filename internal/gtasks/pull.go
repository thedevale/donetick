package gtasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	chModel "donetick.com/core/internal/chore/model"
	uModel "donetick.com/core/internal/user/model"
	jwt "github.com/appleboy/gin-jwt/v2"
	"github.com/gin-gonic/gin"
)

// pullOverlap re-reads a little of what was already read: clocks differ, and
// handling a task twice is harmless.
const pullOverlap = 5 * time.Minute

// completer completes a chore in Donetick the way the app does.
type completer interface {
	complete(ctx context.Context, user pushUser, choreID int, at time.Time) (status int, message string, err error)
}

// apiCompleter replays POST /api/v1/chores/:id/do inside the process, as the
// user, with a JWT that never leaves it: completion windows, approvals,
// recurrences, rotation, points and notifications are the app's own.
type apiCompleter struct {
	engine *gin.Engine
	jwt    *jwt.GinJWTMiddleware
}

func (a *apiCompleter) complete(ctx context.Context, user pushUser, choreID int, at time.Time) (int, string, error) {
	if a == nil || a.engine == nil || a.jwt == nil {
		return 0, "", errors.New("completing from Google is not available")
	}
	token, _, err := a.jwt.TokenGenerator(&uModel.UserDetails{User: uModel.User{ID: user.ID, Username: user.Username}})
	if err != nil {
		return 0, "", err
	}
	body, _ := json.Marshal(map[string]any{"completedTime": at.UTC()})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("/api/v1/chores/%d/do", choreID), bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "127.0.0.1:0"
	recorder := httptest.NewRecorder()
	a.engine.ServeHTTP(recorder, request)
	var answer struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &answer)
	return recorder.Code, answer.Error, nil
}

// pullResult counts what the read from Google did.
type pullResult struct {
	Completed int `json:"completed"` // chores completed in Donetick from a tick on Google
	Reopened  int `json:"reopened"`  // ticks undone on Google: the chore closes only from its source
	Refused   int `json:"refused"`   // ticks Donetick did not accept (completion window...)
}

func (r pullResult) changedDonetick() bool { return r.Completed > 0 }

// pull reads the tasks changed on Google since the last read and completes
// in Donetick the chores whose task was ticked there. Nothing else written
// on Google comes back: Donetick stays the source of every other field.
func (p *pusher) pull(ctx context.Context, user pushUser, api tasksAPI, done completer) (pullResult, []string, error) {
	var result pullResult
	var problems []string
	var list List
	var lists []List
	if err := p.db.WithContext(ctx).Where("user_id = ?", user.ID).Limit(1).Find(&lists).Error; err != nil || len(lists) == 0 {
		return result, nil, err
	}
	list = lists[0]
	var links []Link
	if err := p.db.WithContext(ctx).Where("user_id = ? AND state = ?", user.ID, LinkOpen).Find(&links).Error; err != nil {
		return result, nil, err
	}
	if len(links) == 0 {
		return result, nil, p.markPulled(ctx, user.ID, p.now())
	}
	byTask := map[string]*Link{}
	for i := range links {
		byTask[links[i].GoogleTaskID] = &links[i]
	}

	started := p.now()
	since := started.Add(-24 * time.Hour)
	if list.PulledAt != nil {
		since = list.PulledAt.Add(-pullOverlap)
	}
	tasks, err := api.changedTasks(ctx, list.GoogleListID, since)
	if isNotFound(err) {
		return result, nil, nil // the list is gone: the push makes a new one
	}
	if err != nil {
		return result, nil, err
	}

	var chores map[int]*chModel.Chore
	for _, task := range tasks {
		link := byTask[task.ID]
		if link == nil || task.Status != "completed" || task.Updated == link.PushedUpdated {
			continue
		}
		if link.ChoreID < 0 {
			// A summary: ticking it does not complete the group's chores.
			updated, err := api.patchTask(ctx, list.GoogleListID, link.GoogleTaskID, map[string]string{"status": "needsAction"})
			if err != nil && !isNotFound(err) {
				return result, problems, err
			}
			link.PushedUpdated = updated.Updated
			if err := p.db.WithContext(ctx).Save(link).Error; err != nil {
				return result, problems, err
			}
			result.Reopened++
			problems = append(problems, "a group summary is not completed from Google: tick its chores one by one in Donetick")
			continue
		}
		if chores == nil {
			chores = map[int]*chModel.Chore{}
			all, err := p.chores.GetChores(ctx, user.CircleID, user.ID, false, nil, false)
			if err != nil {
				return result, problems, err
			}
			for _, chore := range all {
				chores[chore.ID] = chore
			}
		}
		chore := chores[link.ChoreID]
		if chore == nil || occurrenceKey(chore, user.Timezone) != link.OccurrenceKey {
			// Gone, or already moved on: the push sorts the task out.
			continue
		}
		if chore.CompletionMode != nil && *chore.CompletionMode == "source_verified" {
			updated, err := api.patchTask(ctx, list.GoogleListID, link.GoogleTaskID, map[string]string{"status": "needsAction"})
			if err != nil && !isNotFound(err) {
				return result, problems, err
			}
			link.PushedUpdated = updated.Updated
			if err := p.db.WithContext(ctx).Save(link).Error; err != nil {
				return result, problems, err
			}
			result.Reopened++
			problems = append(problems, fmt.Sprintf("%q closes only from %s", chore.Name, sourceName(chore)))
			continue
		}
		at := p.now()
		if task.Completed != "" {
			if parsed, err := time.Parse(time.RFC3339, task.Completed); err == nil && parsed.Before(at) {
				at = parsed
			}
		}
		status, message, err := done.complete(ctx, user, chore.ID, at)
		if err != nil {
			return result, problems, err
		}
		// Whatever the answer, this tick has been handled: it is not read again.
		link.PushedUpdated = task.Updated
		switch {
		case status >= 200 && status < 300:
			if !chore.RequireApproval {
				link.State = LinkCompleted
			}
			result.Completed++
		default:
			// Refused (completion window, not assigned...): untick it on
			// Google too, so the two agree, and say why.
			result.Refused++
			if message == "" {
				message = fmt.Sprintf("HTTP %d", status)
			}
			problems = append(problems, fmt.Sprintf("%q not completed: %s", chore.Name, message))
			updated, err := api.patchTask(ctx, list.GoogleListID, link.GoogleTaskID, map[string]string{"status": "needsAction"})
			if err != nil && !isNotFound(err) {
				return result, problems, err
			}
			if err == nil {
				link.PushedUpdated = updated.Updated
			}
		}
		if err := p.db.WithContext(ctx).Save(link).Error; err != nil {
			return result, problems, err
		}
	}
	return result, problems, p.markPulled(ctx, user.ID, started)
}

func (p *pusher) markPulled(ctx context.Context, userID int, at time.Time) error {
	at = at.UTC()
	return p.db.WithContext(ctx).Model(&List{}).Where("user_id = ?", userID).Update("pulled_at", &at).Error
}

func sourceName(chore *chModel.Chore) string {
	if source := chore.Source(); source != nil {
		return sourceLabel(source.System)
	}
	return "its source"
}
