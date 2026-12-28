// Command herold-calendar-google is the first-party calendar plugin for
// Google Calendar. It implements calendar.list_calendars and
// calendar.list_changes (read.go) and calendar.upsert_event and
// calendar.delete_event against the Calendar API v3: events.import creates an
// event keyed by its iCalendar UID and, repeated with the same UID, updates
// the existing copy (an event the Google account does not organize is always
// written this way); events.patch updates an event the account organizes, and
// events.delete removes one. The server owns the user's Google grant and
// passes a fresh OAuth access token on every call; the plugin holds no
// credentials.
//
// Failures are classified in the JSON-RPC error's data.kind: 401 and the 403s
// whose reason says the token lacks access (authError,
// insufficientPermissions) become "unauthorized" (the grant needs
// re-consent), 404 and 410 become "not_found", 5xx, 429, rate-limit 403s and
// network errors become "transient", and every other 4xx response, including
// any other 403, becomes "invalid" with Google's message. A 410 answer to an
// event listing is "sync-token-expired".
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	plug "github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/plugins/sdk"
)

const (
	pluginName            = "herold-calendar-google"
	pluginVersion         = "0.1.0"
	defaultAPIBaseURL     = "https://www.googleapis.com"
	defaultCalendarID     = "primary"
	defaultRequestTimeout = 30
	maxResponseBytes      = 1 << 20
)

var knownOptions = map[string]struct{}{
	"api_base_url":            {},
	"request_timeout_seconds": {},
}

type options struct {
	apiBaseURL     string
	requestTimeout time.Duration
}

type handler struct {
	mu     sync.RWMutex
	opts   options
	client *http.Client
}

func newHandler() *handler {
	h := &handler{}
	h.opts = options{apiBaseURL: defaultAPIBaseURL, requestTimeout: defaultRequestTimeout * time.Second}
	h.client = &http.Client{}
	return h
}

func (h *handler) OnConfigure(_ context.Context, raw map[string]any) error {
	for k := range raw {
		if _, ok := knownOptions[k]; !ok {
			return fmt.Errorf("unknown option %q", k)
		}
	}
	o := options{apiBaseURL: defaultAPIBaseURL, requestTimeout: defaultRequestTimeout * time.Second}
	if v, ok := raw["api_base_url"]; ok {
		s, isStr := v.(string)
		if !isStr || strings.TrimSpace(s) == "" {
			return errors.New("api_base_url must be a non-empty string")
		}
		u, err := url.Parse(strings.TrimSpace(s))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("api_base_url %q is not an http(s) URL", s)
		}
		o.apiBaseURL = strings.TrimRight(u.String(), "/")
	}
	if v, ok := raw["request_timeout_seconds"]; ok {
		n, err := intOption(v)
		if err != nil || n <= 0 {
			return errors.New("request_timeout_seconds must be a positive integer")
		}
		o.requestTimeout = time.Duration(n) * time.Second
	}
	h.mu.Lock()
	h.opts = o
	h.mu.Unlock()
	sdk.Logf("info", "%s configured api_base_url=%s", pluginName, o.apiBaseURL)
	return nil
}

func intOption(v any) (int, error) {
	switch t := v.(type) {
	case float64:
		return int(t), nil
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case string:
		return strconv.Atoi(strings.TrimSpace(t))
	}
	return 0, fmt.Errorf("not an integer: %T", v)
}

func (h *handler) OnHealth(context.Context) error   { return nil }
func (h *handler) OnShutdown(context.Context) error { return nil }

func (h *handler) options() options {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.opts
}

func (h *handler) CalendarUpsertEvent(ctx context.Context, in sdk.CalendarUpsertEventParams) (sdk.CalendarUpsertEventResult, error) {
	if in.AccessToken == "" {
		return sdk.CalendarUpsertEventResult{}, sdk.NewKindError(sdk.KindUnauthorized, "no access token")
	}
	ev, err := icsToEvent(in.ICS)
	if err != nil {
		return sdk.CalendarUpsertEventResult{}, sdk.NewKindError(sdk.KindInvalid, "%v", err)
	}
	if in.ICalUID != "" {
		ev.ICalUID = in.ICalUID
	}
	if in.Sequence > 0 {
		ev.Sequence = in.Sequence
	}
	if ev.ICalUID == "" {
		return sdk.CalendarUpsertEventResult{}, sdk.NewKindError(sdk.KindInvalid, "event has no UID")
	}
	switch in.ResponseStatus {
	case "", plug.CalendarResponseAccepted, plug.CalendarResponseTentative, plug.CalendarResponseNeedsAction:
	default:
		return sdk.CalendarUpsertEventResult{}, sdk.NewKindError(sdk.KindInvalid, "unknown response_status %q", in.ResponseStatus)
	}
	ev.ensureOwnerAttendee(in.OwnerEmail, in.ResponseStatus)
	cal := in.CalendarID
	if cal == "" {
		cal = defaultCalendarID
	}
	base := h.options().apiBaseURL + "/calendar/v3/calendars/" + url.PathEscape(cal) + "/events"

	var (
		method = http.MethodPost
		target = base + "/import"
		body   any
	)
	if in.RemoteEventID != "" && ev.organizedBy(in.OwnerEmail) {
		method = http.MethodPatch
		target = base + "/" + url.PathEscape(in.RemoteEventID)
		body = ev.patchBody()
	} else {
		body = ev
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := h.do(ctx, method, target, in.AccessToken, body, &out); err != nil {
		return sdk.CalendarUpsertEventResult{}, err
	}
	if out.ID == "" {
		return sdk.CalendarUpsertEventResult{}, sdk.NewKindError(sdk.KindTransient, "calendar API returned no event id")
	}
	return sdk.CalendarUpsertEventResult{RemoteEventID: out.ID}, nil
}

func (h *handler) CalendarDeleteEvent(ctx context.Context, in sdk.CalendarDeleteEventParams) error {
	if in.AccessToken == "" {
		return sdk.NewKindError(sdk.KindUnauthorized, "no access token")
	}
	if in.RemoteEventID == "" {
		return sdk.NewKindError(sdk.KindInvalid, "remote_event_id empty")
	}
	cal := in.CalendarID
	if cal == "" {
		cal = defaultCalendarID
	}
	target := h.options().apiBaseURL + "/calendar/v3/calendars/" + url.PathEscape(cal) + "/events/" + url.PathEscape(in.RemoteEventID)
	err := h.do(ctx, http.MethodDelete, target, in.AccessToken, nil, nil)
	var ke *sdk.KindError
	if errors.As(err, &ke) && ke.Kind == sdk.KindNotFound {
		return nil
	}
	return err
}

// do performs one Calendar API request and maps the outcome onto the
// plugin's error kinds. A non-nil out receives the decoded JSON response.
func (h *handler) do(ctx context.Context, method, target, token string, body, out any) error {
	return h.doLimited(ctx, method, target, token, body, out, maxResponseBytes)
}

// doLimited is do with a bound on the response size.
func (h *handler) doLimited(ctx context.Context, method, target, token string, body, out any, limit int64) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return sdk.NewKindError(sdk.KindInvalid, "encode request: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, h.options().requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return sdk.NewKindError(sdk.KindInvalid, "build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return sdk.NewKindError(sdk.KindTransient, "calendar API request: %v", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return sdk.NewKindError(sdk.KindTransient, "read calendar API response: %v", err)
	}
	if int64(len(data)) > limit {
		return sdk.NewKindError(sdk.KindInvalid, "calendar API response exceeds %d bytes", limit)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if out != nil && len(data) > 0 {
			if err := json.Unmarshal(data, out); err != nil {
				return sdk.NewKindError(sdk.KindTransient, "decode calendar API response: %v", err)
			}
		}
		return nil
	}
	return &statusKindError{status: resp.StatusCode, kind: statusError(resp.StatusCode, data)}
}

// statusKindError keeps the HTTP status beside the classified failure, so a
// caller can single one status out. The SDK reports the wrapped KindError.
type statusKindError struct {
	status int
	kind   *sdk.KindError
}

func (e *statusKindError) Error() string { return e.kind.Error() }
func (e *statusKindError) Unwrap() error { return e.kind }

// statusError classifies a non-2xx Calendar API response.
func statusError(status int, data []byte) *sdk.KindError {
	reason, message := apiErrorDetail(data)
	desc := fmt.Sprintf("calendar API status %d", status)
	if reason != "" {
		desc += " (" + reason + ")"
	}
	if message != "" {
		desc += ": " + message
	}
	switch {
	case status == http.StatusUnauthorized:
		return sdk.NewKindError(sdk.KindUnauthorized, "%s", desc)
	case status == http.StatusForbidden:
		switch reason {
		case "rateLimitExceeded", "userRateLimitExceeded", "quotaExceeded", "dailyLimitExceeded":
			return sdk.NewKindError(sdk.KindTransient, "%s", desc)
		case "authError", "insufficientPermissions":
			return sdk.NewKindError(sdk.KindUnauthorized, "%s", desc)
		}
		return sdk.NewKindError(sdk.KindInvalid, "%s", desc)
	case status == http.StatusNotFound || status == http.StatusGone:
		return sdk.NewKindError(sdk.KindNotFound, "%s", desc)
	case status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status >= 500:
		return sdk.NewKindError(sdk.KindTransient, "%s", desc)
	default:
		return sdk.NewKindError(sdk.KindInvalid, "%s", desc)
	}
}

// apiErrorDetail extracts the first error reason and the message from a
// Google API error body.
func apiErrorDetail(data []byte) (reason, message string) {
	var e struct {
		Error struct {
			Message string `json:"message"`
			Errors  []struct {
				Reason string `json:"reason"`
			} `json:"errors"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &e) != nil {
		return "", ""
	}
	if len(e.Error.Errors) > 0 {
		reason = e.Error.Errors[0].Reason
	}
	return reason, e.Error.Message
}

func main() {
	manifest := sdk.Manifest{
		Name:                  pluginName,
		Version:               pluginVersion,
		Type:                  plug.TypeCalendar,
		Lifecycle:             plug.LifecycleLongRunning,
		MaxConcurrentRequests: 8,
		ABIVersion:            plug.ABIVersion,
		ShutdownGraceSec:      10,
		HealthIntervalSec:     60,
		Capabilities: []string{
			sdk.MethodCalendarUpsertEvent, sdk.MethodCalendarDeleteEvent,
			sdk.MethodCalendarListCalendars, sdk.MethodCalendarListChanges,
		},
		OptionsSchema: map[string]plug.OptionSchema{
			"api_base_url":            {Type: "string", Default: defaultAPIBaseURL},
			"request_timeout_seconds": {Type: "integer", Default: defaultRequestTimeout},
		},
	}
	if err := sdk.Run(manifest, newHandler()); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", pluginName, err)
		os.Exit(1)
	}
}
