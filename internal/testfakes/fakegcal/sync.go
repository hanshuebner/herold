package fakegcal

// sync.go holds the read side of the fake: the calendar list, the per-calendar
// change log behind events.list, and the hooks tests use to shape both.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	primaryID = "primary"
	// defaultPageSize is the page size of the list methods without
	// maxResults.
	defaultPageSize = 250
	scopePrefix     = "https://www.googleapis.com/auth/"
)

// Calendar is one entry of the account's calendar list.
type Calendar struct {
	ID              string `json:"id"`
	Summary         string `json:"summary,omitempty"`
	SummaryOverride string `json:"summaryOverride,omitempty"`
	Description     string `json:"description,omitempty"`
	TimeZone        string `json:"timeZone,omitempty"`
	BackgroundColor string `json:"backgroundColor,omitempty"`
	AccessRole      string `json:"accessRole,omitempty"`
	Primary         bool   `json:"primary,omitempty"`
	Hidden          bool   `json:"hidden,omitempty"`
	Deleted         bool   `json:"deleted,omitempty"`
}

// canonical maps the account address, which names the primary calendar, onto
// "primary", the id events are stored under.
func (s *Server) canonical(cal string) string {
	if strings.EqualFold(cal, s.opts.UserEmail) {
		return primaryID
	}
	return cal
}

// AddCalendar adds a calendar to the account's list, or replaces the entry
// with the same id.
func (s *Server) AddCalendar(c Calendar) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, have := range s.calendars {
		if have.ID == c.ID {
			s.calendars[i] = &c
			return
		}
	}
	s.calendars = append(s.calendars, &c)
}

// RemoveCalendar marks an added calendar as deleted.
func (s *Server) RemoveCalendar(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.calendars {
		if c.ID == id {
			c.Deleted = true
		}
	}
}

// PutEvent creates or replaces an event in cal and returns its id. body is an
// Event resource; a missing id or iCalUID is generated.
func (s *Server) PutEvent(cal string, body map[string]any) string {
	cal = s.canonical(cal)
	body = cloneMap(body)
	s.mu.Lock()
	defer s.mu.Unlock()
	id, _ := body["id"].(string)
	if id == "" {
		s.nextID++
		id = fmt.Sprintf("evt%04d%s", s.nextID, randHex(3))
		body["id"] = id
	}
	if uid, _ := body["iCalUID"].(string); uid == "" {
		body["iCalUID"] = id + "@google.com"
	}
	if e := s.findLocked(cal, id); e != nil {
		e.Body = body
	} else {
		s.events = append(s.events, &Event{CalendarID: cal, ID: id, Body: body})
		delete(s.tombs, cal+"/"+id)
		delete(s.deleted, cal+"/"+id)
	}
	s.touchLocked(cal, id)
	return id
}

// DeleteEvent removes an event (a series together with its modified
// occurrences) and reports whether it existed.
func (s *Server) DeleteEvent(cal, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removeLocked(s.canonical(cal), id)
}

// PurgeDeleted forgets the removed events, as Google does after a while: later
// listings no longer report them as cancelled.
func (s *Server) PurgeDeleted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.tombs)
}

// PutException stores a modified occurrence of the series seriesID. original
// is the originalStartTime object; body holds the occurrence's members. The
// instance id is returned. It panics when the series does not exist.
func (s *Server) PutException(cal, seriesID string, original, body map[string]any) string {
	cal = s.canonical(cal)
	id := instanceID(seriesID, original)
	body = cloneMap(body)
	s.mu.Lock()
	series := s.findLocked(cal, seriesID)
	if series == nil {
		s.mu.Unlock()
		panic("fakegcal: PutException: no such series " + seriesID)
	}
	body["iCalUID"] = series.Body["iCalUID"]
	s.mu.Unlock()
	body["id"] = id
	body["recurringEventId"] = seriesID
	body["originalStartTime"] = original
	return s.PutEvent(cal, body)
}

// CancelInstance removes one occurrence of the series seriesID and returns the
// instance id.
func (s *Server) CancelInstance(cal, seriesID string, original map[string]any) string {
	cal = s.canonical(cal)
	id := instanceID(seriesID, original)
	s.mu.Lock()
	defer s.mu.Unlock()
	key := cal + "/" + id
	s.events = slices.DeleteFunc(s.events, func(e *Event) bool { return e.CalendarID == cal && e.ID == id })
	s.deleted[key] = true
	s.tombs[key] = cloneMap(map[string]any{
		"id": id, "status": "cancelled", "recurringEventId": seriesID, "originalStartTime": original,
	})
	s.touchLocked(cal, id)
	return id
}

// instanceID is Google's id of an occurrence: the series id and the original
// start in basic format.
func instanceID(seriesID string, original map[string]any) string {
	if d, ok := original["date"].(string); ok {
		return seriesID + "_" + strings.ReplaceAll(d, "-", "")
	}
	v, _ := original["dateTime"].(string)
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return seriesID + "_" + t.UTC().Format("20060102T150405Z")
	}
	return seriesID + "_" + strings.NewReplacer("-", "", ":", "").Replace(v)
}

// ExpireSyncTokens makes every sync token handed out for cal unusable; an
// empty cal expires the tokens of all calendars.
func (s *Server) ExpireSyncTokens(cal string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cal == "" {
		s.epoch++
		return
	}
	s.epochs[s.canonical(cal)]++
}

func (s *Server) touchLocked(cal, id string) {
	s.seq++
	s.changed[cal+"/"+id] = s.seq
}

// removeLocked deletes the event and, for a series, its modified occurrences.
func (s *Server) removeLocked(cal, id string) bool {
	found := false
	var gone []*Event
	s.events = slices.DeleteFunc(s.events, func(e *Event) bool {
		if e.CalendarID != cal || (e.ID != id && e.Body["recurringEventId"] != id) {
			return false
		}
		found = found || e.ID == id
		gone = append(gone, e)
		return true
	})
	for _, e := range gone {
		key := cal + "/" + e.ID
		s.deleted[key] = true
		// A removed event is guaranteed to carry its id and status. An
		// occurrence removed while its series stays is a cancelled exception,
		// which also names the series and the original start.
		tomb := map[string]any{"id": e.ID, "status": "cancelled"}
		// Occurrences that go with their series carry id and status only.
		if series := e.Body["recurringEventId"]; series != nil && e.ID == id {
			tomb["recurringEventId"] = series
			tomb["originalStartTime"] = e.Body["originalStartTime"]
		}
		s.tombs[key] = cloneMap(tomb)
		s.touchLocked(cal, e.ID)
	}
	return found
}

// pageSize is the page size of a list request.
func (s *Server) pageSize(r *http.Request) int {
	n := defaultPageSize
	if v, err := strconv.Atoi(r.URL.Query().Get("maxResults")); err == nil && v > 0 {
		n = v
	}
	if s.opts.PageSize > 0 {
		n = min(n, s.opts.PageSize)
	}
	return n
}

func (s *Server) handleCalendarList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if _, ok := s.authorized(w, r); !ok {
		return
	}
	if !s.listScopeGranted(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
		apiError(w, http.StatusForbidden, "insufficientPermissions", "Request had insufficient authentication scopes.")
		return
	}
	q := r.URL.Query()
	s.mu.Lock()
	all := []Calendar{{
		ID: s.opts.UserEmail, Summary: s.opts.UserEmail, TimeZone: "Europe/Berlin",
		BackgroundColor: "#9fe1e7", AccessRole: "owner", Primary: true,
	}}
	for _, c := range s.calendars {
		if c.Deleted && q.Get("showDeleted") != "true" || c.Hidden && q.Get("showHidden") != "true" {
			continue
		}
		all = append(all, *c)
	}
	s.mu.Unlock()
	from := 0
	if t := q.Get("pageToken"); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || n < 0 || n > len(all) {
			apiError(w, http.StatusBadRequest, "invalid", "Invalid page token")
			return
		}
		from = n
	}
	to := min(from+s.pageSize(r), len(all))
	resp := map[string]any{"items": all[from:to]}
	if to < len(all) {
		resp["nextPageToken"] = strconv.Itoa(to)
	}
	writeJSON(w, http.StatusOK, resp)
}

// listScopeGranted reports whether the access token may list calendars. A
// token minted without a scope (NewAccessToken) may.
func (s *Server) listScopeGranted(token string) bool {
	s.mu.Lock()
	scope := s.access[token].scope
	s.mu.Unlock()
	if scope == "" {
		return true
	}
	return slices.ContainsFunc(strings.Fields(scope), func(sc string) bool {
		switch strings.TrimPrefix(sc, scopePrefix) {
		case "calendar", "calendar.readonly", "calendar.calendarlist", "calendar.calendarlist.readonly":
			return true
		}
		return false
	})
}

func (s *Server) knownCalendarLocked(cal string) bool {
	if cal == primaryID {
		return true
	}
	for _, c := range s.calendars {
		if c.ID == cal {
			return !c.Deleted
		}
	}
	return slices.ContainsFunc(s.events, func(e *Event) bool { return e.CalendarID == cal })
}

// listEvents serves events.list. A sync token names the generation and the log
// position it was handed out at. A page token carries the position reached and
// the position the listing ends at, so writes between two pages surface in the
// next sync.
func (s *Server) listEvents(w http.ResponseWriter, r *http.Request, cal string) {
	q := r.URL.Query()
	showDeleted := q.Get("showDeleted") == "true"
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.knownCalendarLocked(cal) {
		apiError(w, http.StatusNotFound, "notFound", "Not Found")
		return
	}
	generation := fmt.Sprintf("%d.%d", s.epoch, s.epochs[cal])
	expired := func() {
		apiError(w, http.StatusGone, "fullSyncRequired", "Sync token is no longer valid, a full sync is required.")
	}
	var since int64
	if t := q.Get("syncToken"); t != "" {
		rest, ok := strings.CutPrefix(t, "sync:"+cal+":"+generation+":")
		n, err := strconv.ParseInt(rest, 10, 64)
		if !ok || err != nil {
			expired()
			return
		}
		since = n
		// An incremental listing reports removals.
		showDeleted = true
	}
	after, upto := since, s.seq
	if t := q.Get("pageToken"); t != "" {
		if _, err := fmt.Sscanf(t, "page-%d-%d", &after, &upto); err != nil {
			apiError(w, http.StatusBadRequest, "invalid", "Invalid page token")
			return
		}
	}

	type entry struct {
		seq  int64
		body map[string]any
	}
	var entries []entry
	for _, e := range s.events {
		if e.CalendarID != cal {
			continue
		}
		seq := s.changed[cal+"/"+e.ID]
		if seq > after && seq <= upto {
			body := cloneMap(e.Body)
			if body["status"] == nil {
				body["status"] = "confirmed"
			}
			entries = append(entries, entry{seq, body})
		}
	}
	for key, tomb := range s.tombs {
		if !showDeleted || !strings.HasPrefix(key, cal+"/") {
			continue
		}
		if seq := s.changed[key]; seq > after && seq <= upto {
			entries = append(entries, entry{seq, cloneMap(tomb)})
		}
	}
	slices.SortFunc(entries, func(a, b entry) int { return int(a.seq - b.seq) })

	resp := map[string]any{}
	if n := s.pageSize(r); len(entries) > n {
		entries = entries[:n]
		resp["nextPageToken"] = fmt.Sprintf("page-%d-%d", entries[n-1].seq, upto)
	} else {
		resp["nextSyncToken"] = fmt.Sprintf("sync:%s:%s:%d", cal, generation, upto)
	}
	items := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		items = append(items, e.body)
	}
	resp["items"] = items
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleExpireSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		CalendarID string `json:"calendar_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "need a JSON object", http.StatusBadRequest)
		return
	}
	s.ExpireSyncTokens(in.CalendarID)
	w.WriteHeader(http.StatusNoContent)
}
