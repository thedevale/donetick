package gtasks

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// Scopes asked to Google: Tasks, plus openid/email only to show which account
// is connected.
var Scopes = []string{"https://www.googleapis.com/auth/tasks", "openid", "email"}

// googleEndpoints are the Google URLs, replaceable in tests.
type googleEndpoints struct {
	AuthURL   string
	TokenURL  string
	RevokeURL string
	TasksAPI  string
}

var defaultEndpoints = googleEndpoints{
	AuthURL:   "https://accounts.google.com/o/oauth2/v2/auth",
	TokenURL:  "https://oauth2.googleapis.com/token",
	RevokeURL: "https://oauth2.googleapis.com/revoke",
	TasksAPI:  "https://tasks.googleapis.com/tasks/v1",
}

const stateTTL = 10 * time.Minute

// pendingAuth is a consent started by a user and not yet back from Google.
// The PKCE verifier stays here, server side; the state only carries its id.
type pendingAuth struct {
	userID   int
	verifier string
	expires  time.Time
}

// oauthFlow builds consent URLs and turns Google's answer into tokens.
type oauthFlow struct {
	config    oauth2.Config
	endpoints googleEndpoints
	sealer    *sealer
	client    *http.Client
	now       func() time.Time

	mu      sync.Mutex
	pending map[string]pendingAuth
}

func newOAuthFlow(clientID, clientSecret, redirectURL string, endpoints googleEndpoints, s *sealer, client *http.Client) *oauthFlow {
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	return &oauthFlow{
		config: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			RedirectURL:  redirectURL,
			Scopes:       Scopes,
			Endpoint:     oauth2.Endpoint{AuthURL: endpoints.AuthURL, TokenURL: endpoints.TokenURL, AuthStyle: oauth2.AuthStyleInParams},
		},
		endpoints: endpoints,
		sealer:    s,
		client:    client,
		now:       time.Now,
		pending:   map[string]pendingAuth{},
	}
}

func randomToken(size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// authURL starts a consent for userID: offline access (a refresh token),
// PKCE, and a signed, single-use state that names the user.
func (f *oauthFlow) authURL(userID int) (string, error) {
	id, err := randomToken(18)
	if err != nil {
		return "", err
	}
	verifier := oauth2.GenerateVerifier()
	now := f.now()
	f.mu.Lock()
	for key, entry := range f.pending {
		if now.After(entry.expires) {
			delete(f.pending, key)
		}
	}
	f.pending[id] = pendingAuth{userID: userID, verifier: verifier, expires: now.Add(stateTTL)}
	f.mu.Unlock()

	payload := id + "." + strconv.Itoa(userID) + "." + strconv.FormatInt(now.Add(stateTTL).Unix(), 10)
	state := payload + "." + f.sealer.sign(payload)
	return f.config.AuthCodeURL(state,
		oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"),
		oauth2.SetAuthURLParam("include_granted_scopes", "false"),
		oauth2.S256ChallengeOption(verifier),
	), nil
}

var errBadState = errors.New("the Google sign-in expired or did not start here: try again from the settings")

// takeState checks the state and consumes it: it works once.
func (f *oauthFlow) takeState(state string) (int, string, error) {
	parts := strings.Split(state, ".")
	if len(parts) != 4 {
		return 0, "", errBadState
	}
	payload := strings.Join(parts[:3], ".")
	if !f.sealer.verify(payload, parts[3]) {
		return 0, "", errBadState
	}
	userID, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0, "", errBadState
	}
	f.mu.Lock()
	entry, ok := f.pending[parts[0]]
	delete(f.pending, parts[0])
	f.mu.Unlock()
	if !ok || entry.userID != userID || f.now().After(entry.expires) {
		return 0, "", errBadState
	}
	return userID, entry.verifier, nil
}

// grant is what a finished consent gives.
type grant struct {
	RefreshToken string
	Sub          string
	Email        string
	Scopes       string
}

var errNoRefreshToken = errors.New("Google did not grant offline access: remove Donetick from https://myaccount.google.com/permissions and connect again")

func (f *oauthFlow) exchange(ctx context.Context, code, verifier string) (*grant, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, f.client)
	token, err := f.config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("Google refused the sign-in code: %s", oauthErrorSummary(err))
	}
	if token.RefreshToken == "" {
		return nil, errNoRefreshToken
	}
	scope, _ := token.Extra("scope").(string)
	if !strings.Contains(scope, "https://www.googleapis.com/auth/tasks") {
		return nil, errors.New("the Google Tasks permission was not granted: tick it on the consent screen")
	}
	out := &grant{RefreshToken: token.RefreshToken, Scopes: scope}
	if idToken, ok := token.Extra("id_token").(string); ok {
		// Straight from Google's token endpoint over TLS: the claims are
		// trusted without checking the signature (OpenID Connect 3.1.3.7).
		out.Sub, out.Email = idTokenIdentity(idToken)
	}
	return out, nil
}

func idTokenIdentity(idToken string) (string, string) {
	parts := strings.Split(idToken, ".")
	if len(parts) < 2 {
		return "", ""
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ""
	}
	var claims struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if json.Unmarshal(data, &claims) != nil {
		return "", ""
	}
	return claims.Sub, claims.Email
}

// oauthErrorSummary keeps the OAuth error code, never a token.
func oauthErrorSummary(err error) string {
	var retrieve *oauth2.RetrieveError
	if errors.As(err, &retrieve) {
		if retrieve.ErrorCode != "" {
			return retrieve.ErrorCode
		}
		if retrieve.Response != nil {
			return retrieve.Response.Status
		}
	}
	return "network error"
}

// tokenSource renews access tokens from a refresh token. Access tokens live
// only in memory.
func (f *oauthFlow) tokenSource(ctx context.Context, refreshToken string) oauth2.TokenSource {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, f.client)
	return f.config.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken})
}

// revoke asks Google to forget the grant. Lists and tasks stay on Google.
func (f *oauthFlow) revoke(ctx context.Context, refreshToken string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, f.endpoints.RevokeURL,
		strings.NewReader(url.Values{"token": {refreshToken}}.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := f.client.Do(request)
	if err != nil {
		return errors.New("Google could not be reached")
	}
	defer response.Body.Close()
	io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	// 400 invalid_token: already revoked from the Google account.
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusBadRequest {
		return fmt.Errorf("Google answered %d to the revocation", response.StatusCode)
	}
	return nil
}

// taskList is a Google Tasks list as the API returns it.
type taskList struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated string `json:"updated"`
}

// listTaskLists reads the user's lists. Read only.
func (f *oauthFlow) listTaskLists(ctx context.Context, refreshToken string) ([]taskList, error) {
	client := oauth2.NewClient(context.WithValue(ctx, oauth2.HTTPClient, f.client), f.tokenSource(ctx, refreshToken))
	var lists []taskList
	pageToken := ""
	for page := 0; page < 10; page++ {
		target := f.endpoints.TasksAPI + "/users/@me/lists?maxResults=100"
		if pageToken != "" {
			target += "&pageToken=" + url.QueryEscape(pageToken)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, fmt.Errorf("Google Tasks could not be read: %s", oauthErrorSummary(err))
		}
		var body struct {
			Items         []taskList `json:"items"`
			NextPageToken string     `json:"nextPageToken"`
		}
		decodeErr := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Google Tasks answered %d", response.StatusCode)
		}
		if decodeErr != nil {
			return nil, errors.New("Google Tasks sent an unreadable answer")
		}
		lists = append(lists, body.Items...)
		if body.NextPageToken == "" {
			break
		}
		pageToken = body.NextPageToken
	}
	return lists, nil
}
