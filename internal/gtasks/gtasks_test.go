package gtasks

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"donetick.com/core/config"
	chModel "donetick.com/core/internal/chore/model"
	chRepo "donetick.com/core/internal/chore/repo"
	lModel "donetick.com/core/internal/label/model"
	projModel "donetick.com/core/internal/project/model"
	uModel "donetick.com/core/internal/user/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func testKey(t *testing.T) string {
	t.Helper()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	return base64.StdEncoding.EncodeToString(key)
}

func TestSealer(t *testing.T) {
	s, err := newSealer(testKey(t))
	require.NoError(t, err)

	sealed, err := s.seal(1, "1//refresh-token")
	require.NoError(t, err)
	require.NotContains(t, string(sealed), "refresh-token")

	plain, err := s.open(1, sealed)
	require.NoError(t, err)
	require.Equal(t, "1//refresh-token", plain)

	_, err = s.open(2, sealed)
	require.Error(t, err, "a token sealed for user 1 must not open as user 2")

	other, err := newSealer(testKey(t))
	require.NoError(t, err)
	_, err = other.open(1, sealed)
	require.Error(t, err, "another key must not open it")

	for _, bad := range []string{"", "short", base64.StdEncoding.EncodeToString([]byte("sixteen bytes!!!"))} {
		_, err := newSealer(bad)
		require.ErrorIs(t, err, errBadKey, bad)
	}
}

func TestOAuthState(t *testing.T) {
	s, err := newSealer(testKey(t))
	require.NoError(t, err)
	flow := newOAuthFlow("client", "secret", "https://dt.example/cb", defaultEndpoints, s, nil)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	flow.now = func() time.Time { return now }

	stateOf := func(t *testing.T, userID int) string {
		target, err := flow.authURL(userID)
		require.NoError(t, err)
		parsed, err := url.Parse(target)
		require.NoError(t, err)
		q := parsed.Query()
		require.Equal(t, "offline", q.Get("access_type"))
		require.Equal(t, "consent", q.Get("prompt"))
		require.Equal(t, "S256", q.Get("code_challenge_method"))
		require.NotEmpty(t, q.Get("code_challenge"))
		require.Contains(t, q.Get("scope"), "https://www.googleapis.com/auth/tasks")
		require.NotContains(t, target, "secret")
		return q.Get("state")
	}

	t.Run("works once", func(t *testing.T) {
		state := stateOf(t, 1)
		userID, verifier, err := flow.takeState(state)
		require.NoError(t, err)
		require.Equal(t, 1, userID)
		require.NotEmpty(t, verifier)
		require.NotContains(t, state, verifier, "the PKCE verifier never travels in the state")
		_, _, err = flow.takeState(state)
		require.ErrorIs(t, err, errBadState)
	})

	t.Run("tampered user", func(t *testing.T) {
		parts := strings.Split(stateOf(t, 1), ".")
		parts[1] = "2"
		_, _, err := flow.takeState(strings.Join(parts, "."))
		require.ErrorIs(t, err, errBadState)
	})

	t.Run("expired", func(t *testing.T) {
		state := stateOf(t, 1)
		now = now.Add(stateTTL + time.Second)
		_, _, err := flow.takeState(state)
		require.ErrorIs(t, err, errBadState)
	})

	t.Run("garbage", func(t *testing.T) {
		for _, state := range []string{"", "a.b.c", "a.b.c.d"} {
			_, _, err := flow.takeState(state)
			require.ErrorIs(t, err, errBadState)
		}
	})
}

func intPtr(v int) *int              { return &v }
func strPtr(v string) *string        { return &v }
func timePtr(v time.Time) *time.Time { return &v }

func TestBuildPreview(t *testing.T) {
	rome, _ := time.LoadLocation("Europe/Rome")
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, rome)
	tz := &chModel.FrequencyMetadata{Timezone: "Europe/Rome"}
	chore := func(id int, name string, mutate func(*chModel.Chore)) *chModel.Chore {
		c := &chModel.Chore{ID: id, Name: name, IsActive: true, FrequencyType: chModel.FrequencyTypeOnce,
			AssignedTo: intPtr(1), FrequencyMetadataV2: tz}
		if mutate != nil {
			mutate(c)
		}
		return c
	}
	allDay := func(day string) *time.Time {
		d, _ := time.ParseInLocation("2006-01-02", day, rome)
		return timePtr(chModel.EndOfDate(d, rome).UTC())
	}
	chores := []*chModel.Chore{
		chore(1, "Montare il video https://app.notion.com/p/x", func(c *chModel.Chore) {
			c.NextDueDate = timePtr(time.Date(2026, 12, 16, 20, 30, 0, 0, rome).UTC())
			c.SourceSystem = strPtr("review-server")
			c.SourceExternalID = strPtr("todo:1")
			c.Actions = []chModel.ChoreAction{{Type: "link", Label: "Apri Notion", URL: "https://x"}}
			c.Description = strPtr("<p>segreto</p>")
		}),
		chore(2, "Di qualcun altro", func(c *chModel.Chore) { c.AssignedTo = intPtr(2) }),
		chore(3, "Privata", func(c *chModel.Chore) { c.IsPrivate = true; c.NextDueDate = allDay("2026-12-20") }),
		chore(4, "Senza data", nil),
		chore(5, "Ricorrente", func(c *chModel.Chore) {
			c.FrequencyType = chModel.FrequencyTypeWeekly
			c.NextDueDate = allDay("2026-12-18")
			c.AllDay = true
		}),
		chore(6, "Pianificata", func(c *chModel.Chore) {
			c.NextDueDate = allDay("2027-01-06")
			c.AllDay = true
			c.PlannedDate = strPtr("2026-12-17")
		}),
		chore(7, "Lontana", func(c *chModel.Chore) { c.NextDueDate = allDay("2027-06-01"); c.AllDay = true }),
		chore(8, "Assegnata tra più persone", func(c *chModel.Chore) {
			c.AssignedTo = intPtr(2)
			c.Assignees = []chModel.ChoreAssignees{{UserID: 2}, {UserID: 1}}
			c.NextDueDate = allDay("2026-12-15")
			c.AllDay = true
		}),
		chore(9, "Archiviata", func(c *chModel.Chore) { c.IsActive = false }),
	}
	in := previewInput{Chores: chores, UserID: 1, UserTimezone: "Europe/Rome", Now: now,
		BaseURL: "https://dt.example", Settings: DefaultSettings(1), ProjectNames: map[int]string{}}

	byID := func(p Preview) (map[int]PreviewTask, map[int]string) {
		tasks, excluded := map[int]PreviewTask{}, map[int]string{}
		for _, task := range p.Tasks {
			tasks[task.ChoreID] = task
		}
		for _, e := range p.Excluded {
			excluded[e.ChoreID] = e.Reason
		}
		return tasks, excluded
	}

	t.Run("defaults", func(t *testing.T) {
		p := buildPreview(in)
		require.True(t, p.DryRun)
		tasks, excluded := byID(p)
		require.Equal(t, map[int]string{2: ReasonNotAssigned, 3: ReasonPrivate}, excluded)
		require.Len(t, tasks, 6)

		timed := tasks[1]
		require.Equal(t, "Montare il video", timed.Title)
		require.Equal(t, "2026-12-16", *timed.Due)
		require.Equal(t, "Apri Notion: https://x\nhttps://app.notion.com/p/x\n\n⏰ Entro le 20:30\nFonte: Review Server\nhttps://dt.example/chores/1", timed.Notes)
		require.NotContains(t, timed.Notes, "segreto")

		planned := tasks[6]
		require.Equal(t, "2026-12-17", *planned.Due, "the planned day goes to Google")
		require.Equal(t, "⏰ Scadenza: 06/01\nhttps://dt.example/chores/6", planned.Notes)

		require.Nil(t, tasks[4].Due)
		require.True(t, tasks[5].Recurring)
		require.Equal(t, "2026-12-15", *tasks[8].Due)

		var order []int
		for _, task := range p.Tasks {
			order = append(order, task.ChoreID)
		}
		require.Equal(t, []int{8, 1, 6, 5, 7, 4}, order, "by day, undated last")
	})

	t.Run("filters", func(t *testing.T) {
		filtered := in
		filtered.Settings.IncludeUndated = false
		filtered.Settings.IncludeRecurring = false
		filtered.Settings.HorizonDays = intPtr(30)
		_, excluded := byID(buildPreview(filtered))
		require.Equal(t, ReasonUndated, excluded[4])
		require.Equal(t, ReasonRecurring, excluded[5])
		require.Equal(t, ReasonHorizon, excluded[7])
		require.NotContains(t, excluded, 6, "planned for 17/12: inside the horizon")
	})

	t.Run("projects", func(t *testing.T) {
		chores[0].ProjectID = intPtr(3)
		defer func() { chores[0].ProjectID = nil }()
		filtered := in
		filtered.Settings.ProjectIDs = []int{3}
		filtered.ProjectNames = map[int]string{3: "AleMrX"}
		tasks, excluded := byID(buildPreview(filtered))
		require.Len(t, tasks, 1)
		require.Equal(t, "AleMrX", tasks[1].Project)
		require.Equal(t, ReasonProject, excluded[4])
	})

	t.Run("description only when asked", func(t *testing.T) {
		withDescription := in
		withDescription.Settings.NotesExcerpt = true
		tasks, _ := byID(buildPreview(withDescription))
		require.Equal(t, "Apri Notion: https://x\nhttps://app.notion.com/p/x\n\nsegreto\n\n⏰ Entro le 20:30\nFonte: Review Server\nhttps://dt.example/chores/1", tasks[1].Notes)
	})
}

func TestNotesLinksThenDescription(t *testing.T) {
	in := previewInput{UserID: 1, UserTimezone: "Europe/Rome", BaseURL: "https://dt.example", Settings: DefaultSettings(1)}
	in.Settings.NotesExcerpt = true
	chore := &chModel.Chore{ID: 7, Name: "Ticket", Description: strPtr("<p>Primo</p><p>Vedi <a href=\"https://doc\">il documento</a></p>"),
		Actions: []chModel.ChoreAction{
			{Type: "link", Label: "Apri ticket", URL: "https://crm/1"},
			{Type: "chatgpt", Label: "Programma con ChatGPT", Prompt: "vedi https://crm/1"},
		}}
	chore.SourceSystem, chore.SourceExternalID, chore.SourceURL = strPtr("my-invoices"), strPtr("ticket:1"), strPtr("https://crm/1")
	require.Equal(t, "Apri ticket: https://crm/1\n\nPrimo\nVedi il documento (https://doc)\n\nFonte: My-Invoices\nAzioni: Programma con ChatGPT\nhttps://dt.example/chores/7", taskNotes(chore, in))

	chore.Actions = nil
	require.True(t, strings.HasPrefix(taskNotes(chore, in), "My-Invoices: https://crm/1\n\nPrimo"), "the source page when no action opens it")

	chore.Description = strPtr(strings.Repeat("è", 9000))
	notes := taskNotes(chore, in)
	require.LessOrEqual(t, utf8.RuneCountInString(notes), maxNotes)
	require.True(t, strings.HasPrefix(notes, "My-Invoices: https://crm/1\n\nè"))
	require.True(t, strings.HasSuffix(notes, "…\n\nFonte: My-Invoices\nhttps://dt.example/chores/7"), "only the description is cut")
}

func TestPlainText(t *testing.T) {
	require.Equal(t, "Uno\n\n• due\n- tre <mese> a < b", plainText("Uno\r\n\r\n\r\n\r\n• due  \r\n- tre <mese> a < b\r\n"))
	require.Equal(t, "l'uno & due\n• a\n• b\nhttps://x", plainText("<p>l&#x27;uno &amp; <em>due</em></p><ul><li><p>a</p></li><li>b</li></ul><p><a href=\"https://x\">https://x</a></p>"))
}

func TestSummaryNotes(t *testing.T) {
	in := previewInput{UserID: 1, UserTimezone: "Europe/Rome", BaseURL: "https://dt.example", Settings: DefaultSettings(1)}
	in.Settings.NotesExcerpt = true
	chores := map[int]*chModel.Chore{}
	var members []PreviewTask
	var heads []string
	for id := 1; id <= 3; id++ {
		chores[id] = &chModel.Chore{ID: id, Description: strPtr("Testo\nlungo"),
			Actions: []chModel.ChoreAction{{Type: "link", Label: "Apri", URL: fmt.Sprintf("https://x/%d", id)}}}
		members = append(members, PreviewTask{ChoreID: id})
		heads = append(heads, fmt.Sprintf("• Post %d", id))
	}
	notes := summaryNotes(heads, members, chores, in)
	require.True(t, strings.HasPrefix(notes, "• Post 1\n  Apri: https://x/1\n  Testo\n  lungo\n  https://dt.example/chores/1\n\n• Post 2\n"), notes)

	chores[1].Description = strPtr(strings.Repeat("riga\n", 3000))
	notes = summaryNotes(heads, members, chores, in)
	require.LessOrEqual(t, utf8.RuneCountInString(notes), maxNotes)
	require.Contains(t, notes, "https://dt.example/chores/3", "a long description never hides the others")
	require.Contains(t, notes, "Riepilogo:")

	chores[2].Actions[0].URL = "https://x/" + strings.Repeat("a", 9000)
	notes = summaryNotes(heads, members, chores, in)
	require.Contains(t, notes, "https://dt.example/chores/3")
	require.NotContains(t, notes, "https://x/")
}

// fakeGoogle answers the token, revoke and Tasks endpoints.
type fakeGoogle struct {
	mu        sync.Mutex
	revoked   []string
	verifiers []string
	refreshed int
	lists     []string
}

func (f *fakeGoogle) server(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		require.NoError(t, r.ParseForm())
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			if r.Form.Get("grant_type") == "refresh_token" {
				f.refreshed++
				json.NewEncoder(w).Encode(map[string]any{"access_token": "access-2", "token_type": "Bearer", "expires_in": 3600})
				return
			}
			f.verifiers = append(f.verifiers, r.Form.Get("code_verifier"))
			if r.Form.Get("code") == "no-refresh" {
				json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer", "expires_in": 3600,
					"scope": "https://www.googleapis.com/auth/tasks"})
				return
			}
			claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"123","email":"ale@example.com"}`))
			json.NewEncoder(w).Encode(map[string]any{"access_token": "access-1", "token_type": "Bearer", "expires_in": 3600,
				"refresh_token": "1//refresh-secret", "scope": "openid https://www.googleapis.com/auth/tasks email",
				"id_token": "e30." + claims + ".sig"})
		case "/revoke":
			f.revoked = append(f.revoked, r.Form.Get("token"))
		case "/tasks/users/@me/lists":
			require.Equal(t, "Bearer access-2", r.Header.Get("Authorization"))
			var items []map[string]string
			for i, title := range f.lists {
				items = append(items, map[string]string{"id": fmt.Sprint(i), "title": title})
			}
			json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			http.NotFound(w, r)
		}
	}))
}

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&chModel.Chore{}, &chModel.ChoreAssignees{}, &projModel.Project{},
		&projModel.ProjectMember{}, &lModel.Label{}, &chModel.ChoreLabels{}, &chModel.ChoreGroup{}))
	require.NoError(t, db.AutoMigrate(Models()...))
	return db
}

type harness struct {
	router *gin.Engine
	db     *gorm.DB
	google *fakeGoogle
	h      *Handler
}

func newHarness(t *testing.T, cfg config.GoogleTasksConfig) *harness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	google := &fakeGoogle{}
	server := google.server(t)
	t.Cleanup(server.Close)
	db := testDB(t)
	endpoints := googleEndpoints{AuthURL: server.URL + "/auth", TokenURL: server.URL + "/token",
		RevokeURL: server.URL + "/revoke", TasksAPI: server.URL + "/tasks"}
	h := newHandler(cfg, "dt.example", db, chRepo.NewChoreRepository(db, &config.Config{}), endpoints, server.Client())

	router := gin.New()
	authenticated := router.Group(basePath)
	authenticated.Use(func(c *gin.Context) {
		var id int
		fmt.Sscan(c.GetHeader("X-Test-User"), &id)
		if id == 0 {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set("id", &uModel.UserDetails{User: uModel.User{ID: id, CircleID: 1, Timezone: "Europe/Rome"}})
		c.Next()
	}, h.gate)
	authenticated.GET("", h.GetStatus)
	authenticated.PUT("/settings", h.UpdateSettings)
	authenticated.POST("/connect", h.Connect)
	authenticated.DELETE("", h.Disconnect)
	authenticated.GET("/preview", h.Preview)
	router.GET("/"+basePath+"/callback", h.Callback)
	return &harness{router: router, db: db, google: google, h: h}
}

func (x *harness) do(t *testing.T, method, path string, user int, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	request := httptest.NewRequest(method, "/"+basePath+path, reader)
	if user != 0 {
		request.Header.Set("X-Test-User", fmt.Sprint(user))
	}
	recorder := httptest.NewRecorder()
	x.router.ServeHTTP(recorder, request)
	return recorder
}

func fullConfig(t *testing.T) config.GoogleTasksConfig {
	return config.GoogleTasksConfig{Enabled: true, AllowedUserIDs: []int{1}, ClientID: "client-id",
		ClientSecret: "client-secret-value", EncryptionKey: testKey(t)}
}

func TestHandlerAccess(t *testing.T) {
	t.Run("not allowed users and disabled installs see nothing", func(t *testing.T) {
		x := newHarness(t, fullConfig(t))
		for _, path := range []string{"", "/preview"} {
			require.Equal(t, http.StatusNotFound, x.do(t, http.MethodGet, path, 2, "").Code)
		}
		require.Equal(t, http.StatusNotFound, x.do(t, http.MethodPost, "/connect", 2, "").Code)

		cfg := fullConfig(t)
		cfg.Enabled = false
		require.Equal(t, http.StatusNotFound, newHarness(t, cfg).do(t, http.MethodGet, "", 1, "").Code)
	})

	t.Run("missing secrets are named, never shown", func(t *testing.T) {
		cfg := fullConfig(t)
		cfg.ClientSecret = ""
		cfg.EncryptionKey = "not-a-key"
		x := newHarness(t, cfg)
		res := x.do(t, http.MethodGet, "", 1, "")
		require.Equal(t, http.StatusOK, res.Code)
		require.Contains(t, res.Body.String(), `"configured":false`)
		require.NotContains(t, res.Body.String(), "not-a-key")
		require.Equal(t, http.StatusConflict, x.do(t, http.MethodPost, "/connect", 1, "").Code)
	})
}

func TestHandlerSettings(t *testing.T) {
	x := newHarness(t, fullConfig(t))
	res := x.do(t, http.MethodGet, "", 1, "")
	require.Contains(t, res.Body.String(), `"includeUndated":true`)

	require.Equal(t, http.StatusConflict, x.do(t, http.MethodPut, "/settings", 1, `{"enabled":true}`).Code, "no account: the push cannot be turned on")
	require.Equal(t, http.StatusBadRequest, x.do(t, http.MethodPut, "/settings", 1, `{"horizonDays":0}`).Code)
	require.Equal(t, http.StatusBadRequest, x.do(t, http.MethodPut, "/settings", 1, `{"token":"x"}`).Code)

	res = x.do(t, http.MethodPut, "/settings", 1, `{"projectIds":[3,3,0],"includeUndated":false,"includeRecurring":false,"horizonDays":30}`)
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	settings, err := x.h.loadSettings(t.Context(), 1)
	require.NoError(t, err)
	require.Equal(t, []int{3}, settings.ProjectIDs)
	require.False(t, settings.IncludeUndated, "a saved false must not turn back into the default true")
	require.False(t, settings.IncludeRecurring)
	require.Equal(t, 30, *settings.HorizonDays)

	res = x.do(t, http.MethodPut, "/settings", 1, `{"includeUndated":true,"includeRecurring":true}`)
	require.Equal(t, http.StatusOK, res.Code)
	settings, _ = x.h.loadSettings(t.Context(), 1)
	require.True(t, settings.IncludeUndated)
	require.Nil(t, settings.HorizonDays)
}

func TestHandlerConnectAndDisconnect(t *testing.T) {
	x := newHarness(t, fullConfig(t))

	res := x.do(t, http.MethodPost, "/connect", 1, "")
	require.Equal(t, http.StatusOK, res.Code)
	var connect struct {
		Res struct{ URL string } `json:"res"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &connect))
	require.NotContains(t, connect.Res.URL, "client-secret-value")
	consent, _ := url.Parse(connect.Res.URL)
	require.Equal(t, "https://dt.example/api/v1/integrations/google-tasks/callback", consent.Query().Get("redirect_uri"))
	state := consent.Query().Get("state")

	callback := func(query string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		x.router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/"+basePath+"/callback?"+query, nil))
		return recorder
	}

	res = callback(url.Values{"code": {"good"}, "state": {state}}.Encode())
	require.Equal(t, http.StatusFound, res.Code)
	require.Equal(t, "https://dt.example/settings/google-tasks?googleTasks=connected", res.Header().Get("Location"))
	require.Len(t, x.google.verifiers, 1)
	require.NotEmpty(t, x.google.verifiers[0], "PKCE verifier sent with the code")

	var stored Account
	require.NoError(t, x.db.Take(&stored, "user_id = ?", 1).Error)
	require.Equal(t, "ale@example.com", stored.Email)
	require.NotContains(t, string(stored.RefreshTokenEnc), "refresh-secret", "the refresh token is stored encrypted")

	res = callback(url.Values{"code": {"good"}, "state": {state}}.Encode())
	require.Contains(t, res.Header().Get("Location"), "reason=state", "a state works once")

	status := x.do(t, http.MethodGet, "", 1, "").Body.String()
	require.Contains(t, status, "ale@example.com")
	for _, secret := range []string{"refresh-secret", "access-1", "client-secret-value", base64.StdEncoding.EncodeToString(stored.RefreshTokenEnc)} {
		require.NotContains(t, status, secret)
	}

	x.google.lists = []string{"Le mie attività", "donetick "}
	res = x.do(t, http.MethodGet, "/preview", 1, "")
	require.Equal(t, http.StatusOK, res.Code, res.Body.String())
	var preview Preview
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &preview))
	require.True(t, preview.DryRun)
	require.Equal(t, PreviewList{Title: "Donetick", Action: "create", SameNameExists: true}, preview.List)
	require.Empty(t, preview.ListError)
	require.NotContains(t, res.Body.String(), "access-2")

	res = x.do(t, http.MethodDelete, "", 1, "")
	require.Equal(t, http.StatusOK, res.Code)
	require.Contains(t, res.Body.String(), `"revoked":true`)
	require.Equal(t, []string{"1//refresh-secret"}, x.google.revoked)
	var count int64
	x.db.Model(&Account{}).Count(&count)
	require.Zero(t, count)

	t.Run("no offline access", func(t *testing.T) {
		target, err := x.h.flow.authURL(1)
		require.NoError(t, err)
		parsed, _ := url.Parse(target)
		res := callback(url.Values{"code": {"no-refresh"}, "state": {parsed.Query().Get("state")}}.Encode())
		require.Contains(t, res.Header().Get("Location"), "reason=exchange")
		x.db.Model(&Account{}).Count(&count)
		require.Zero(t, count)
	})

	t.Run("consent refused", func(t *testing.T) {
		res := callback("error=access_denied")
		require.Contains(t, res.Header().Get("Location"), "reason=consent_access_denied")
	})
}

// fork alexdev: what was started and not finished is on Google today, every day
// until it is done. Other planned days stay where they are.
func TestDueDayFollowsWhatIsInProgress(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC) // already 1 January in Rome
	for _, tc := range []struct {
		status        chModel.Status
		planned, want string
	}{
		{chModel.ChoreStatusNoStatus, "2026-12-30", "2026-12-30"},
		{chModel.ChoreStatusInProgress, "2026-12-30", "2027-01-01"},
		{chModel.ChoreStatusPaused, "2026-12-30", "2027-01-01"},
		{chModel.ChoreStatusInProgress, "2027-01-05", "2027-01-05"},
	} {
		chore := &chModel.Chore{Status: tc.status, ChoreMetadata: chModel.ChoreMetadata{PlannedDate: &tc.planned}}
		if got := dueDay(chore, "Europe/Rome", now); got == nil || *got != tc.want {
			t.Errorf("%v planned %s: %v, want %s", tc.status, tc.planned, got, tc.want)
		}
	}
}

// fork alexdev: a chore put aside is on Google on the day it comes back, says
// so in its notes and goes on to today once it is back.
func TestWaitingOnGoogle(t *testing.T) {
	rome, err := time.LoadLocation("Europe/Rome")
	if err != nil {
		t.Fatal(err)
	}
	at := func(month time.Month, day int) time.Time { return time.Date(2027, month, day, 10, 0, 0, 0, rome) }
	due := time.Date(2027, 1, 20, 23, 59, 59, 0, rome)
	planned, user := "2027-01-02", 1
	chore := &chModel.Chore{ID: 5, Name: "Offerta", IsActive: true, AllDay: true, AssignedTo: &user, NextDueDate: &due,
		FrequencyType: chModel.FrequencyTypeOnce, ChoreMetadata: chModel.ChoreMetadata{PlannedDate: &planned}}
	chore.NotificationMetadataV2 = chore.NotificationMetadataV2.WithWaiting(&chModel.Waiting{Until: "2027-01-08", For: "il fornitore", Since: at(1, 1), Due: &due, Planned: planned})
	task := func(now time.Time) PreviewTask {
		t.Helper()
		out := buildPreview(previewInput{Chores: []*chModel.Chore{chore}, UserID: 1, UserTimezone: "Europe/Rome", Now: now})
		if len(out.Tasks) != 1 {
			t.Fatalf("%+v", out)
		}
		return out.Tasks[0]
	}
	waiting := task(at(1, 3))
	if *waiting.Due != "2027-01-08" || !strings.Contains(waiting.Notes, "In attesa di il fornitore: torna il 08/01") || !strings.Contains(waiting.Notes, "Scadenza: 20/01") {
		t.Errorf("%s %s", *waiting.Due, waiting.Notes)
	}
	if back := task(at(1, 10)); *back.Due != "2027-01-10" || strings.Contains(back.Notes, "In attesa") {
		t.Errorf("%s %s", *back.Due, back.Notes)
	}
	planned = "2027-01-15"
	if replanned := task(at(1, 10)); *replanned.Due != "2027-01-15" {
		t.Errorf("a day planned afterwards counts: %s", *replanned.Due)
	}

	// With no date to come back: on the due day, or with no date at all.
	chore.NotificationMetadataV2 = chore.NotificationMetadataV2.WithWaiting(&chModel.Waiting{Since: at(1, 1), Due: &due, Planned: planned})
	if open := task(at(1, 3)); *open.Due != "2027-01-20" || !strings.Contains(open.Notes, "In attesa: torna il 20/01") {
		t.Errorf("%s %s", *open.Due, open.Notes)
	}
	chore.NextDueDate = nil
	chore.NotificationMetadataV2 = chore.NotificationMetadataV2.WithWaiting(&chModel.Waiting{Since: at(1, 1), Planned: planned})
	out := buildPreview(previewInput{Chores: []*chModel.Chore{chore}, UserID: 1, UserTimezone: "Europe/Rome", Now: at(1, 30), Settings: Settings{IncludeUndated: true}})
	if len(out.Tasks) != 1 || out.Tasks[0].Due != nil || !strings.Contains(out.Tasks[0].Notes, "In attesa, senza data, dal 01/01") {
		t.Errorf("%+v", out)
	}
	if out := buildPreview(previewInput{Chores: []*chModel.Chore{chore}, UserID: 1, UserTimezone: "Europe/Rome", Now: at(1, 30)}); len(out.Excluded) != 1 || out.Excluded[0].Reason != ReasonUndated {
		t.Errorf("%+v", out)
	}
}

// fork alexdev: what Claude or ChatGPT reported stays in Donetick.
func TestOutcomeIsNotOnGoogle(t *testing.T) {
	user, description := 1, "Descrizione"
	chore := &chModel.Chore{ID: 5, Name: "Offerta", Description: &description, IsActive: true, AssignedTo: &user, FrequencyType: chModel.FrequencyTypeOnce}
	preview := func() Preview {
		return buildPreview(previewInput{Chores: []*chModel.Chore{chore}, UserID: 1, UserTimezone: "Europe/Rome", Now: time.Date(2027, 1, 3, 9, 0, 0, 0, time.UTC)})
	}
	before := preview()
	chore.NotificationMetadataV2 = chore.NotificationMetadataV2.WithOutcomes([]chModel.Outcome{{Text: "Bozza pronta", Link: "https://example.org/bozza", By: "claude"}})
	if after := preview(); !reflect.DeepEqual(before, after) {
		t.Errorf("before %+v\nafter %+v", before, after)
	}
}
