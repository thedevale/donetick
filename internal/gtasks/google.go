package gtasks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/oauth2"
)

// googleError is a refused Google call. Retryable errors (429, 5xx, network)
// stop the round and are tried again later; auth errors stop the account until
// it is connected again.
type googleError struct {
	Status     int
	Reason     string
	Retryable  bool
	Auth       bool
	RetryAfter time.Duration
}

func (e *googleError) Error() string {
	if e.Status == 0 {
		return "Google could not be reached"
	}
	if e.Reason != "" {
		return fmt.Sprintf("Google answered %d (%s)", e.Status, e.Reason)
	}
	return fmt.Sprintf("Google answered %d", e.Status)
}

func isNotFound(err error) bool {
	var g *googleError
	return errors.As(err, &g) && (g.Status == http.StatusNotFound || g.Status == http.StatusGone)
}

// googleTask is the part of a Google task Donetick writes.
type googleTask struct {
	ID        string  `json:"id,omitempty"`
	Title     string  `json:"title"`
	Notes     string  `json:"notes"`
	Due       *string `json:"due"` // RFC 3339, only the date counts; null clears it
	Status    string  `json:"status"`
	Updated   string  `json:"updated,omitempty"`
	Completed string  `json:"completed,omitempty"` // when it was ticked, read only
}

// tasksAPI is the Google Tasks API used by the push.
type tasksAPI interface {
	createList(ctx context.Context, title string) (string, error)
	listExists(ctx context.Context, listID string) (bool, error)
	insertTask(ctx context.Context, listID string, task googleTask) (googleTask, error)
	patchTask(ctx context.Context, listID, taskID string, patch any) (googleTask, error)
	deleteTask(ctx context.Context, listID, taskID string) error
	// changedTasks reads the tasks of the list changed since a time,
	// completed and hidden ones included.
	changedTasks(ctx context.Context, listID string, since time.Time) ([]googleTask, error)
}

// tasksClient calls Google with access tokens renewed from the refresh token.
type tasksClient struct {
	base string
	http *http.Client
}

func (f *oauthFlow) tasksClient(ctx context.Context, refreshToken string) *tasksClient {
	source := oauth2.ReuseTokenSource(nil, f.tokenSource(ctx, refreshToken))
	return &tasksClient{
		base: f.endpoints.TasksAPI,
		http: oauth2.NewClient(context.WithValue(ctx, oauth2.HTTPClient, f.client), source),
	}
}

func (c *tasksClient) call(ctx context.Context, method, path string, body any, out any) error {
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+path, payload)
	if err != nil {
		return err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(request)
	if err != nil {
		var retrieve *oauth2.RetrieveError
		if errors.As(err, &retrieve) {
			// The refresh token was refused: revoked, expired or the client
			// changed. Only a new consent fixes it.
			return &googleError{Status: http.StatusUnauthorized, Reason: oauthErrorSummary(err), Auth: true}
		}
		return &googleError{Retryable: true}
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		if out != nil && len(data) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return errors.New("Google sent an unreadable answer")
			}
		}
		return nil
	}
	var problem struct {
		Error struct {
			Status string `json:"status"`
			Errors []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &problem)
	reason := problem.Error.Status
	if len(problem.Error.Errors) > 0 && problem.Error.Errors[0].Reason != "" {
		reason = problem.Error.Errors[0].Reason
	}
	e := &googleError{Status: response.StatusCode, Reason: safeCode(lowerASCII(reason))}
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		e.Auth = true
	case response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500,
		response.StatusCode == http.StatusForbidden && (reason == "rateLimitExceeded" || reason == "userRateLimitExceeded"):
		e.Retryable = true
	}
	if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
		e.RetryAfter = time.Duration(seconds) * time.Second
	}
	return e
}

func lowerASCII(value string) string {
	out := []byte(value)
	for i, b := range out {
		if b >= 'A' && b <= 'Z' {
			out[i] = b + 32
		}
	}
	return string(out)
}

func (c *tasksClient) createList(ctx context.Context, title string) (string, error) {
	var list taskList
	if err := c.call(ctx, http.MethodPost, "/users/@me/lists", map[string]string{"title": title}, &list); err != nil {
		return "", err
	}
	if list.ID == "" {
		return "", errors.New("Google created the list without an id")
	}
	return list.ID, nil
}

func (c *tasksClient) listExists(ctx context.Context, listID string) (bool, error) {
	err := c.call(ctx, http.MethodGet, "/users/@me/lists/"+url.PathEscape(listID), nil, nil)
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (c *tasksClient) insertTask(ctx context.Context, listID string, task googleTask) (googleTask, error) {
	var created googleTask
	err := c.call(ctx, http.MethodPost, "/lists/"+url.PathEscape(listID)+"/tasks", task, &created)
	return created, err
}

func (c *tasksClient) patchTask(ctx context.Context, listID, taskID string, patch any) (googleTask, error) {
	var updated googleTask
	err := c.call(ctx, http.MethodPatch, "/lists/"+url.PathEscape(listID)+"/tasks/"+url.PathEscape(taskID), patch, &updated)
	return updated, err
}

func (c *tasksClient) deleteTask(ctx context.Context, listID, taskID string) error {
	err := c.call(ctx, http.MethodDelete, "/lists/"+url.PathEscape(listID)+"/tasks/"+url.PathEscape(taskID), nil, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

func (c *tasksClient) changedTasks(ctx context.Context, listID string, since time.Time) ([]googleTask, error) {
	var all []googleTask
	pageToken := ""
	for page := 0; page < 50; page++ {
		query := url.Values{
			"showCompleted": {"true"},
			"showHidden":    {"true"},
			"maxResults":    {"100"},
			"updatedMin":    {since.UTC().Format(time.RFC3339)},
		}
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		var answer struct {
			Items         []googleTask `json:"items"`
			NextPageToken string       `json:"nextPageToken"`
		}
		if err := c.call(ctx, http.MethodGet, "/lists/"+url.PathEscape(listID)+"/tasks?"+query.Encode(), nil, &answer); err != nil {
			return nil, err
		}
		all = append(all, answer.Items...)
		if answer.NextPageToken == "" {
			break
		}
		pageToken = answer.NextPageToken
	}
	return all, nil
}
