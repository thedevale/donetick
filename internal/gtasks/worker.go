package gtasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"donetick.com/core/logging"
	"go.uber.org/fx"
)

const (
	pollEvery     = time.Minute      // look for changes this often
	fullRoundEach = 15 * time.Minute // and compare everything at least this often
	maxBackoff    = 30 * time.Minute
)

// worker pushes the chores of every user who turned the push on. It polls a
// cheap fingerprint of the chores each minute and reconciles when it moves,
// or every 15 minutes anyway (the horizon and the day move with time).
type worker struct {
	h         *Handler
	wake      chan struct{}
	newAPI    func(refreshToken string) tasksAPI
	completer completer

	mu    sync.Mutex
	users map[int]*workerUser
}

type workerUser struct {
	fingerprint string
	lastRound   time.Time
	retryAt     time.Time
	failures    int
	apiFor      string // sealed token the cached api was built from
	api         tasksAPI
}

func newWorker(h *Handler) *worker {
	w := &worker{h: h, wake: make(chan struct{}, 1), users: map[int]*workerUser{}}
	w.newAPI = func(refreshToken string) tasksAPI {
		return h.flow.tasksClient(context.Background(), refreshToken)
	}
	return w
}

// Wake asks for a round now (settings saved, "sync now").
func (w *worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// forget drops what the worker knows of a user: next round starts afresh.
func (w *worker) forget(userID int) {
	w.mu.Lock()
	delete(w.users, userID)
	w.mu.Unlock()
}

// StartWorker runs the push for the life of the server.
func StartWorker(lc fx.Lifecycle, h *Handler) {
	if !h.cfg.Enabled || h.flow == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	lc.Append(fx.Hook{
		OnStart: func(context.Context) error {
			go func() {
				defer close(done)
				h.worker.run(ctx)
			}()
			return nil
		},
		OnStop: func(stop context.Context) error {
			cancel()
			select {
			case <-done:
			case <-stop.Done():
			}
			return nil
		},
	})
}

func (w *worker) run(ctx context.Context) {
	timer := time.NewTimer(20 * time.Second) // let the server settle first
	defer timer.Stop()
	for {
		forced := false
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-w.wake:
			forced = true
		}
		w.tick(ctx, forced)
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(pollEvery)
	}
}

// tick runs a round for each user whose push is on and due.
func (w *worker) tick(ctx context.Context, forced bool) {
	logger := logging.FromContext(ctx)
	for _, userID := range w.h.cfg.AllowedUserIDs {
		if ctx.Err() != nil {
			return
		}
		if err := w.runUser(ctx, userID, forced); err != nil {
			logger.Warn("gtasks: push round", "userID", userID, "reason", err.Error())
		}
	}
}

func (w *worker) state(userID int) *workerUser {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := w.users[userID]
	if s == nil {
		s = &workerUser{}
		w.users[userID] = s
	}
	return s
}

func (w *worker) runUser(ctx context.Context, userID int, forced bool) error {
	h := w.h
	settings, err := h.loadSettings(ctx, userID)
	if err != nil || !settings.Enabled {
		return err
	}
	account, err := h.loadAccount(ctx, userID)
	if err != nil || account == nil || account.Status != StatusConnected {
		return err
	}
	user, err := loadPushUser(ctx, h, userID)
	if err != nil || user == nil {
		return err
	}
	s := w.state(userID)
	now := h.now()
	if !forced && now.Before(s.retryAt) {
		return nil
	}
	if s.api == nil || s.apiFor != string(account.RefreshTokenEnc) {
		token, err := h.sealer.open(userID, account.RefreshTokenEnc)
		if err != nil {
			return w.record(ctx, userID, s, roundResult{}, nil, fmt.Errorf("the stored Google token cannot be read: connect Google again"), true)
		}
		s.api, s.apiFor = w.newAPI(token), string(account.RefreshTokenEnc)
	}
	p := &pusher{db: h.db, chores: h.chores, baseURL: h.publicHost, now: h.now}
	roundCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	// Read first: a tick on Google completes the chore, and the push below
	// then sees the chore as it is after that.
	pulled, problems, err := p.pull(roundCtx, *user, s.api, w.completer)
	if err != nil {
		return w.fail(ctx, userID, s, now, roundResult{}, problems, err)
	}
	if pulled.Completed+pulled.Reopened+pulled.Refused > 0 {
		logging.FromContext(ctx).Info("gtasks: read from Google", "userID", userID, "completed", pulled.Completed,
			"reopened", pulled.Reopened, "refused", pulled.Refused)
	}

	fingerprint, err := choresFingerprint(ctx, h, user.CircleID, settings)
	if err != nil {
		return err
	}
	if !forced && !pulled.changedDonetick() && fingerprint == s.fingerprint && now.Sub(s.lastRound) < fullRoundEach && s.failures == 0 {
		if len(problems) > 0 {
			return w.record(ctx, userID, s, roundResult{Open: -1}, problems, nil, false)
		}
		return nil
	}
	result, err := p.reconcile(roundCtx, *user, settings, s.api)
	return w.fail(ctx, userID, s, now, result, problems, err)
}

// fail books the end of a round: success, a pause before retrying, or a
// refused token.
func (w *worker) fail(ctx context.Context, userID int, s *workerUser, now time.Time, result roundResult, problems []string, err error) error {
	if err == nil {
		fingerprint, ferr := w.currentFingerprint(ctx, userID)
		if ferr == nil {
			s.fingerprint = fingerprint
		}
	}
	s.lastRound = now
	var g *googleError
	authFailed := errors.As(err, &g) && g.Auth
	if err != nil && !authFailed {
		s.failures++
		wait := time.Minute << min(s.failures-1, 5)
		if errors.As(err, &g) && g.RetryAfter > wait {
			wait = g.RetryAfter
		}
		s.retryAt = now.Add(min(wait, maxBackoff))
	} else {
		s.failures, s.retryAt = 0, time.Time{}
	}
	if result.wrote() {
		logging.FromContext(ctx).Info("gtasks: pushed", "userID", userID, "created", result.Created,
			"updated", result.Updated, "completed", result.Completed, "reopened", result.Reopened, "removed", result.Removed)
	}
	return w.record(ctx, userID, s, result, problems, err, authFailed)
}

func (w *worker) currentFingerprint(ctx context.Context, userID int) (string, error) {
	settings, err := w.h.loadSettings(ctx, userID)
	if err != nil {
		return "", err
	}
	user, err := loadPushUser(ctx, w.h, userID)
	if err != nil || user == nil {
		return "", errors.New("user not found")
	}
	return choresFingerprint(ctx, w.h, user.CircleID, settings)
}

// record keeps what the settings page shows about the last round. Problems
// are ticks on Google Donetick did not take; they are shown, not retried.
// result.Open < 0 means the round did not count the tasks.
func (w *worker) record(ctx context.Context, userID int, s *workerUser, result roundResult, problems []string, roundErr error, authFailed bool) error {
	h := w.h
	updates := map[string]any{}
	message := strings.Join(problems, "; ")
	if roundErr != nil {
		message = strings.TrimPrefix(roundErr.Error()+"; "+message, "; ")
		message = strings.TrimSuffix(message, "; ")
	}
	if len(message) > 480 {
		message = message[:480]
	}
	if message == "" {
		updates["last_error"] = nil
	} else {
		updates["last_error"] = message
	}
	if roundErr == nil && result.Open >= 0 {
		now := h.now().UTC()
		updates["last_sync_at"] = &now
	}
	if result.Open >= 0 && (roundErr == nil || result.Open > 0) {
		updates["synced_count"] = result.Open
	}
	if result.LastPush != nil {
		updates["last_push_ms"] = result.LastPush.Milliseconds()
	}
	if authFailed {
		updates["status"] = StatusReconnect
		s.api, s.apiFor = nil, ""
	}
	if err := h.db.WithContext(ctx).Model(&Account{}).Where("user_id = ?", userID).Updates(updates).Error; err != nil {
		return err
	}
	return roundErr
}

func loadPushUser(ctx context.Context, h *Handler, userID int) (*pushUser, error) {
	var rows []struct {
		ID       int
		Username string
		CircleID int
		Timezone string
	}
	err := h.db.WithContext(ctx).Table("users").Select("id, username, circle_id, timezone").
		Where("id = ? AND (disabled IS NULL OR disabled = ?)", userID, false).Limit(1).Scan(&rows).Error
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &pushUser{ID: rows[0].ID, Username: rows[0].Username, CircleID: rows[0].CircleID, Timezone: rows[0].Timezone}, nil
}

// choresFingerprint changes when a chore of the circle is written, added,
// removed or completed, or the settings change.
func choresFingerprint(ctx context.Context, h *Handler, circleID int, settings Settings) (string, error) {
	var chores struct {
		Count   int64
		Updated string
	}
	if err := h.db.WithContext(ctx).Table("chores").Select("COUNT(*) AS count, COALESCE(MAX(updated_at), '') AS updated").
		Where("circle_id = ?", circleID).Scan(&chores).Error; err != nil {
		return "", err
	}
	var history struct{ Mark int64 }
	if err := h.db.WithContext(ctx).Table("chore_histories").Select("COALESCE(MAX(chore_histories.id), 0) AS mark").
		Joins("JOIN chores ON chores.id = chore_histories.chore_id").
		Where("chores.circle_id = ?", circleID).Scan(&history).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("%d|%s|%d|%s", chores.Count, chores.Updated, history.Mark, settings.UpdatedAt.UTC().Format(time.RFC3339Nano)), nil
}
