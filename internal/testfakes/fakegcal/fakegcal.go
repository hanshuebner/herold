// Package fakegcal is a stand-in for the Google endpoints herold's calendar
// integration talks to, for tests and development: the OAuth 2.0 authorize,
// token and revoke endpoints, and the subset of the Calendar API v3 events
// resource that plugins/herold-calendar-google uses (re #574).
//
// One server provides everything on a single origin:
//
//	GET  /o/oauth2/v2/auth   authorize; auto-consents and redirects to
//	                         redirect_uri with code and state
//	POST /token              authorization_code (PKCE S256 checked) and
//	                         refresh_token grants
//	POST /revoke             revokes a refresh or access token
//	POST /_revoke            revokes every token (test control)
//	GET    /calendar/v3/users/me/calendarList
//	GET    /calendar/v3/calendars/{cal}/events
//	POST   /calendar/v3/calendars/{cal}/events/import
//	PATCH  /calendar/v3/calendars/{cal}/events/{id}
//	GET    /calendar/v3/calendars/{cal}/events/{id}
//	DELETE /calendar/v3/calendars/{cal}/events/{id}
//	GET    /_events          inspection: JSON array of stored events
//	DELETE /_events          clears stored events
//	POST /_inject          {"status":503,"count":1,"reason":"x"}: fail the
//	                         next Calendar API calls with that status and
//	                         error reason (default backendError)
//	POST /_expire_sync       {"calendar_id":"x"}: expire the sync tokens
//	                         of that calendar (of all calendars without one)
//
// The account has a primary calendar, listed under the account address and
// addressed by it or by "primary", plus those added with AddCalendar. Every
// write (through the API or through PutEvent, DeleteEvent, PutException and
// CancelInstance) enters the calendar's change log, which events.list serves:
// all events without a syncToken, the changes since it with one, paged by
// maxResults and pageToken. Removed events are listed with status cancelled
// and only the members Google guarantees. An expired or unknown sync token is
// answered with 410 and reason fullSyncRequired. An access token whose scope
// does not cover the calendar list gets 403 insufficientPermissions from
// calendarList.list.
//
// Calendar API calls require a live access token minted by the token
// endpoint (or by NewAccessToken); anything else gets 401.
//
// Every token belongs to one Google account whose address is
// Options.UserEmail (AccountEmail reads it back). events.patch refuses an
// event whose organizer is another account with 403 and reason
// forbiddenForNonOrganizer (NonOrganizerMessage); an event without an
// organizer belongs to the account. events.import of an iCalUID the calendar
// already holds updates that copy and keeps its event id. events.import enforces
// Google's rule that the calendar owner must be the event's organizer or an
// attendee: otherwise it answers 400 with ImportOwnerMessage. When the
// requested scope includes openid, the token endpoint also returns an
// id_token: an unsigned JWT (alg "none", empty signature) whose claims carry
// iss, sub, aud, iat, exp, email and email_verified.
//
// For tests use New, which registers cleanup on testing.TB. For standalone
// dev tooling use NewServer and call Close.
package fakegcal

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Options configures a Server. The zero value is usable and accepts any
// OAuth client.
type Options struct {
	// ClientID and ClientSecret, when set, are enforced on the authorize
	// and token endpoints.
	ClientID     string
	ClientSecret string
	// UserEmail is the address of the Google account the fake consents as
	// and that every token belongs to. Defaults to "user@gmail.example".
	UserEmail string
	// PageSize, when positive, caps the page size of the list methods.
	PageSize int
}

// ImportOwnerMessage is the error message events.import answers with when the
// calendar owner is neither organizer nor attendee of the imported event.
const ImportOwnerMessage = "The owner of the calendar must either be the organizer or an attendee of an event that is imported."

// NonOrganizerMessage is the error message events.patch answers with when the
// token's account is not the organizer of the event.
const NonOrganizerMessage = "You need to have organizer privileges to perform this action."

// Event is one stored calendar event.
type Event struct {
	CalendarID string `json:"calendar_id"`
	ID         string `json:"id"`
	// Body is the event resource as the Calendar API returns it: the
	// fields last written by import or patch plus id and iCalUID.
	Body map[string]any `json:"body"`
}

// AttendeeStatus returns the responseStatus stored for the attendee with the
// given address (compared case-insensitively, mailto: removed) and whether
// the event lists that attendee.
func (e Event) AttendeeStatus(email string) (string, bool) {
	atts, _ := e.Body["attendees"].([]any)
	for _, a := range atts {
		if m, ok := a.(map[string]any); ok && normEmail(m["email"]) == normEmail(email) {
			st, _ := m["responseStatus"].(string)
			return st, true
		}
	}
	return "", false
}

type injected struct {
	status int
	reason string
}

type authCode struct {
	challenge   string
	redirectURI string
	scope       string
	offline     bool
	clientID    string
}

type tokenInfo struct {
	scope   string
	refresh string
	email   string
	expires time.Time
}

// Server is a running fake Google endpoint.
type Server struct {
	ln   net.Listener
	srv  *http.Server
	opts Options

	mu       sync.Mutex
	codes    map[string]authCode
	refresh  map[string]string    // refresh token -> scope
	refEmail map[string]string    // refresh token -> account email, when not the default
	access   map[string]tokenInfo // access token -> info
	events   []*Event
	deleted  map[string]bool // calendar+"/"+id of deleted events
	nextID   int
	failures []injected // queued injected failures

	calendars []*Calendar
	seq       int64                     // position in the change log
	changed   map[string]int64          // calendar+"/"+id -> seq of the last write
	tombs     map[string]map[string]any // calendar+"/"+id -> removed event
	epochs    map[string]int            // calendar -> sync token generation
	epoch     int                       // generation shared by all calendars
}

// NewServer starts a fake Google server on 127.0.0.1 at a kernel-picked port.
func NewServer(opts Options) (*Server, error) {
	if opts.UserEmail == "" {
		opts.UserEmail = "user@gmail.example"
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("fakegcal: listen: %w", err)
	}
	s := &Server{
		ln:       ln,
		opts:     opts,
		codes:    map[string]authCode{},
		refresh:  map[string]string{},
		refEmail: map[string]string{},
		access:   map[string]tokenInfo{},
		deleted:  map[string]bool{},
		changed:  map[string]int64{},
		tombs:    map[string]map[string]any{},
		epochs:   map[string]int{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/o/oauth2/v2/auth", s.handleAuthorize)
	mux.HandleFunc("/token", s.handleToken)
	mux.HandleFunc("/revoke", s.handleRevoke)
	mux.HandleFunc("POST /_revoke", func(w http.ResponseWriter, _ *http.Request) {
		s.RevokeAll()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/calendar/v3/calendars/", s.handleCalendar)
	mux.HandleFunc("/_events", s.handleEvents)
	mux.HandleFunc("/_inject", s.handleInject)
	mux.HandleFunc("/calendar/v3/users/me/calendarList", s.handleCalendarList)
	mux.HandleFunc("/_expire_sync", s.handleExpireSync)
	s.srv = &http.Server{Handler: mux}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// New starts a server and registers cleanup on t.
func New(t testing.TB, opts Options) *Server {
	t.Helper()
	s, err := NewServer(opts)
	if err != nil {
		t.Fatalf("fakegcal.New: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// Close stops the server.
func (s *Server) Close() { _ = s.srv.Close() }

// Addr is the "host:port" the server listens on.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Port is the listening TCP port.
func (s *Server) Port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// BaseURL is the origin to configure as the plugin's api_base_url.
func (s *Server) BaseURL() string { return "http://" + s.Addr() }

// AuthURL is the OAuth authorize endpoint.
func (s *Server) AuthURL() string { return s.BaseURL() + "/o/oauth2/v2/auth" }

// TokenURL is the OAuth token endpoint.
func (s *Server) TokenURL() string { return s.BaseURL() + "/token" }

// RevokeURL is the OAuth revoke endpoint.
func (s *Server) RevokeURL() string { return s.BaseURL() + "/revoke" }

// EventsURL is the inspection endpoint listing stored events.
func (s *Server) EventsURL() string { return s.BaseURL() + "/_events" }

// Events returns a snapshot of the stored events.
func (s *Server) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Event, 0, len(s.events))
	for _, e := range s.events {
		out = append(out, Event{CalendarID: e.CalendarID, ID: e.ID, Body: cloneMap(e.Body)})
	}
	return out
}

// AccountEmail is the address of the Google account the fake's tokens belong
// to (Options.UserEmail, defaulted).
func (s *Server) AccountEmail() string { return s.opts.UserEmail }

// SetAccountEmail makes later consents sign in to another Google account.
// Call it between requests.
func (s *Server) SetAccountEmail(email string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.UserEmail = email
}

// NewAccessToken mints a valid access token (with a backing refresh token)
// for the AccountEmail account without going through the authorize flow.
func (s *Server) NewAccessToken() string { return s.NewAccessTokenFor("") }

// NewAccessTokenFor mints a valid access token for the account with the given
// address; an empty address means AccountEmail.
func (s *Server) NewAccessTokenFor(email string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt := "rt-" + randHex(8)
	s.refresh[rt] = ""
	if email != "" {
		s.refEmail[rt] = email
	}
	return s.mintAccessLocked(rt, "")
}

// RevokeAll invalidates every refresh and access token.
func (s *Server) RevokeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refresh = map[string]string{}
	s.refEmail = map[string]string{}
	s.access = map[string]tokenInfo{}
}

func (s *Server) mintAccessLocked(refresh, scope string) string {
	at := "ya29." + randHex(12)
	email := s.opts.UserEmail
	if e, ok := s.refEmail[refresh]; ok {
		email = e
	}
	s.access[at] = tokenInfo{scope: scope, refresh: refresh, email: email, expires: time.Now().Add(time.Hour)}
	return at
}

// idToken builds the unsigned JWT the token endpoint returns for openid
// scopes.
func (s *Server) idToken(clientID string) string {
	enc := base64.RawURLEncoding
	hdr, _ := json.Marshal(map[string]string{"alg": "none", "typ": "JWT"})
	now := time.Now()
	claims, _ := json.Marshal(map[string]any{
		"iss":            "https://accounts.google.com",
		"sub":            "fakegcal-" + s.opts.UserEmail,
		"aud":            clientID,
		"iat":            now.Unix(),
		"exp":            now.Add(time.Hour).Unix(),
		"email":          s.opts.UserEmail,
		"email_verified": true,
	})
	return enc.EncodeToString(hdr) + "." + enc.EncodeToString(claims) + "."
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect := q.Get("redirect_uri")
	if redirect == "" {
		http.Error(w, "redirect_uri required", http.StatusBadRequest)
		return
	}
	if q.Get("response_type") != "code" {
		http.Error(w, "response_type must be code", http.StatusBadRequest)
		return
	}
	if s.opts.ClientID != "" && q.Get("client_id") != s.opts.ClientID {
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge") != "" && q.Get("code_challenge_method") != "S256" {
		http.Error(w, "code_challenge_method must be S256", http.StatusBadRequest)
		return
	}
	code := "4/" + randHex(10)
	s.mu.Lock()
	s.codes[code] = authCode{
		challenge:   q.Get("code_challenge"),
		redirectURI: redirect,
		scope:       q.Get("scope"),
		offline:     q.Get("access_type") == "offline",
		clientID:    q.Get("client_id"),
	}
	s.mu.Unlock()
	u, err := url.Parse(redirect)
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	rq := u.Query()
	rq.Set("code", code)
	if st := q.Get("state"); st != "" {
		rq.Set("state", st)
	}
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code, "error_description": desc})
}

func (s *Server) clientCreds(r *http.Request) (id, secret string) {
	if u, p, ok := r.BasicAuth(); ok {
		return u, p
	}
	return r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	id, secret := s.clientCreds(r)
	if s.opts.ClientID != "" && (id != s.opts.ClientID || secret != s.opts.ClientSecret) {
		oauthError(w, http.StatusUnauthorized, "invalid_client", "unauthorized")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		code := r.PostForm.Get("code")
		ac, ok := s.codes[code]
		if !ok {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "bad code")
			return
		}
		delete(s.codes, code) // single use
		if r.PostForm.Get("redirect_uri") != ac.redirectURI {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
			return
		}
		if ac.challenge != "" {
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != ac.challenge {
				oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
				return
			}
		}
		resp := map[string]any{"token_type": "Bearer", "expires_in": 3599, "scope": ac.scope}
		rt := ""
		if ac.offline {
			rt = "1//" + randHex(12)
			s.refresh[rt] = ac.scope
			resp["refresh_token"] = rt
		}
		resp["access_token"] = s.mintAccessLocked(rt, ac.scope)
		for _, sc := range strings.Fields(ac.scope) {
			if sc == "openid" {
				resp["id_token"] = s.idToken(ac.clientID)
				break
			}
		}
		writeJSON(w, http.StatusOK, resp)
	case "refresh_token":
		rt := r.PostForm.Get("refresh_token")
		scope, ok := s.refresh[rt]
		if !ok {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "Token has been expired or revoked.")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"access_token": s.mintAccessLocked(rt, scope),
			"token_type":   "Bearer",
			"expires_in":   3599,
			"scope":        scope,
		})
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "unsupported grant_type")
	}
}

func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	tok := r.Form.Get("token")
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.refresh[tok]; ok {
		delete(s.refresh, tok)
		delete(s.refEmail, tok)
		for at, info := range s.access {
			if info.refresh == tok {
				delete(s.access, at)
			}
		}
	} else if info, ok := s.access[tok]; ok {
		delete(s.access, tok)
		if info.refresh != "" {
			delete(s.refresh, info.refresh)
		}
	} else {
		oauthError(w, http.StatusBadRequest, "invalid_token", "Token expired or revoked")
		return
	}
	w.WriteHeader(http.StatusOK)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, status int, reason, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{
		"code":    status,
		"message": msg,
		"errors":  []map[string]string{{"reason": reason, "message": msg}},
	}})
}

// authorized checks the bearer token and applies queued failure injection.
// It reports false after writing the error response.
// On success it returns the account email the token belongs to.
func (s *Server) authorized(w http.ResponseWriter, r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	tok := strings.TrimPrefix(h, "Bearer ")
	s.mu.Lock()
	info, ok := s.access[tok]
	if ok && time.Now().After(info.expires) {
		ok = false
	}
	var inject injected
	if ok && len(s.failures) > 0 {
		inject, s.failures = s.failures[0], s.failures[1:]
	}
	s.mu.Unlock()
	if !strings.HasPrefix(h, "Bearer ") || !ok {
		apiError(w, http.StatusUnauthorized, "authError", "Invalid Credentials")
		return "", false
	}
	if inject.status != 0 {
		apiError(w, inject.status, inject.reason, "injected failure")
		return "", false
	}
	return info.email, true
}

// handleCalendar serves /calendar/v3/calendars/{cal}/events/...
func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	account, ok := s.authorized(w, r)
	if !ok {
		return
	}
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/calendar/v3/calendars/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[1] != "events" {
		http.NotFound(w, r)
		return
	}
	cal, err := url.PathUnescape(parts[0])
	if err != nil {
		http.NotFound(w, r)
		return
	}
	cal = s.canonical(cal)
	switch {
	case len(parts) == 2 && r.Method == http.MethodGet:
		s.listEvents(w, r, cal)
	case len(parts) == 3 && parts[2] == "import" && r.Method == http.MethodPost:
		s.importEvent(w, r, cal, account)
	case len(parts) == 3 && parts[2] != "":
		id, err := url.PathUnescape(parts[2])
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodGet:
			s.getEvent(w, cal, id)
		case http.MethodPatch:
			s.patchEvent(w, r, cal, id, account)
		case http.MethodDelete:
			s.deleteEvent(w, cal, id)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) findLocked(cal, id string) *Event {
	for _, e := range s.events {
		if e.CalendarID == cal && e.ID == id {
			return e
		}
	}
	return nil
}

func (s *Server) importEvent(w http.ResponseWriter, r *http.Request, cal, account string) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		apiError(w, http.StatusBadRequest, "parseError", err.Error())
		return
	}
	uid, _ := body["iCalUID"].(string)
	if uid == "" {
		apiError(w, http.StatusBadRequest, "required", "Missing iCalUID")
		return
	}
	if body["start"] == nil || body["end"] == nil {
		apiError(w, http.StatusBadRequest, "required", "Missing start or end")
		return
	}
	if !ownerInvolved(body, account) {
		apiError(w, http.StatusBadRequest, "invalid", ImportOwnerMessage)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.events {
		if e.CalendarID == cal && e.Body["iCalUID"] == uid && e.Body["recurringEventId"] == nil {
			// Import of a known iCalUID replaces the stored event.
			body["id"] = e.ID
			e.Body = body
			s.touchLocked(cal, e.ID)
			writeJSON(w, http.StatusOK, cloneMap(e.Body))
			return
		}
	}
	s.nextID++
	id := fmt.Sprintf("evt%04d%s", s.nextID, randHex(3))
	body["id"] = id
	e := &Event{CalendarID: cal, ID: id, Body: body}
	s.events = append(s.events, e)
	s.touchLocked(cal, id)
	writeJSON(w, http.StatusOK, cloneMap(e.Body))
}

func normEmail(v any) string {
	a, _ := v.(string)
	a = strings.TrimSpace(a)
	if len(a) >= 7 && strings.EqualFold(a[:7], "mailto:") {
		a = a[7:]
	}
	return strings.ToLower(a)
}

// ownerInvolved reports whether email is the organizer or an attendee of the
// event body, comparing case-insensitively with any mailto: prefix removed.
func ownerInvolved(body map[string]any, email string) bool {
	norm := normEmail
	want := norm(email)
	if want == "" {
		return false
	}
	if org, ok := body["organizer"].(map[string]any); ok && norm(org["email"]) == want {
		return true
	}
	if atts, ok := body["attendees"].([]any); ok {
		for _, a := range atts {
			if m, ok := a.(map[string]any); ok && norm(m["email"]) == want {
				return true
			}
		}
	}
	return false
}

func (s *Server) missing(w http.ResponseWriter, cal, id string) {
	if s.deleted[cal+"/"+id] {
		apiError(w, http.StatusGone, "deleted", "Resource has been deleted")
		return
	}
	apiError(w, http.StatusNotFound, "notFound", "Not Found")
}

func (s *Server) getEvent(w http.ResponseWriter, cal, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.findLocked(cal, id)
	if e == nil {
		s.missing(w, cal, id)
		return
	}
	writeJSON(w, http.StatusOK, cloneMap(e.Body))
}

func (s *Server) patchEvent(w http.ResponseWriter, r *http.Request, cal, id, account string) {
	var patch map[string]any
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		apiError(w, http.StatusBadRequest, "parseError", err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.findLocked(cal, id)
	if e == nil {
		s.missing(w, cal, id)
		return
	}
	if org, ok := e.Body["organizer"].(map[string]any); ok && normEmail(org["email"]) != "" &&
		normEmail(org["email"]) != normEmail(account) {
		apiError(w, http.StatusForbidden, "forbiddenForNonOrganizer", NonOrganizerMessage)
		return
	}
	for k, v := range patch {
		if k == "id" || k == "iCalUID" {
			continue
		}
		if v == nil {
			delete(e.Body, k) // JSON null clears the field
			continue
		}
		e.Body[k] = v
	}
	s.touchLocked(cal, e.ID)
	writeJSON(w, http.StatusOK, cloneMap(e.Body))
}

func (s *Server) deleteEvent(w http.ResponseWriter, cal, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.removeLocked(cal, id) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.missing(w, cal, id)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.Events())
	case http.MethodDelete:
		s.mu.Lock()
		s.events = nil
		s.deleted = map[string]bool{}
		s.changed = map[string]int64{}
		s.tombs = map[string]map[string]any{}
		s.epoch++
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleInject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Status int    `json:"status"`
		Count  int    `json:"count"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Status < 400 || in.Status > 599 {
		http.Error(w, "need {status:4xx|5xx,count:N}", http.StatusBadRequest)
		return
	}
	if in.Count <= 0 {
		in.Count = 1
	}
	if in.Reason == "" {
		in.Reason = "backendError"
	}
	s.mu.Lock()
	for i := 0; i < in.Count; i++ {
		s.failures = append(s.failures, injected{status: in.Status, reason: in.Reason})
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func cloneMap(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
