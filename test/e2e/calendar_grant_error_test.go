package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/calendargrant"
	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/directoryoidc"
	"github.com/hanshuebner/herold/internal/plugin"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/protojmap/calendars/gimport"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
	"github.com/hanshuebner/herold/internal/testharness"
	"github.com/hanshuebner/herold/test/e2e/fixtures"
)

// listFails is a calendar plugin whose calendar list holds calendars or
// answers err, and whose event listing answers changesErr.
type listFails struct {
	err        error
	calendars  []plugin.CalendarInfo
	changesErr error
}

func (l *listFails) ListCalendars(context.Context, plugin.CalendarListCalendarsParams) ([]plugin.CalendarInfo, error) {
	return l.calendars, l.err
}

func (l *listFails) ListChanges(context.Context, plugin.CalendarListChangesParams) (plugin.CalendarListChangesResult, error) {
	return plugin.CalendarListChangesResult{}, l.changesErr
}

func (l *listFails) UpsertEvent(context.Context, plugin.CalendarUpsertEventParams) (plugin.CalendarUpsertEventResult, error) {
	return plugin.CalendarUpsertEventResult{}, errors.New("unused")
}

func (l *listFails) DeleteEvent(context.Context, plugin.CalendarDeleteEventParams) error {
	return errors.New("unused")
}

// TestCalendarGrant_LastError: a failure that precedes the import of any
// calendar is stored on the grant, shown in the grant view without the cause,
// and cleared by the next successful calendar list. Calendar errors are fixed
// sentences too, and a grant stays listed and can be disconnected while the
// server is not set up for Google (issue #595).
func TestCalendarGrant_LastError(t *testing.T) {
	fixtures.Run(t, func(t *testing.T, newStore fixtures.BackendFactory) {
		st := fixtures.Prepare(t, newStore)
		ctx := context.Background()
		real := clock.NewReal()
		fake := fakegcal.New(t, fakegcal.Options{ClientID: gcalClientID, ClientSecret: gcalSecret})
		key := bytes.Repeat([]byte{7}, 32)
		svc := &calendargrant.Service{Store: st, DataKey: key, Clock: real}
		cal := &listFails{}

		h, _ := testharness.Start(t, testharness.Options{
			Store: st,
			Listeners: []testharness.ListenerSpec{
				{Name: "admin", Protocol: "http"}, {Name: "noplugin", Protocol: "http"},
			},
		})
		dir := directory.New(st.Meta(), h.Logger, h.Clock, nil)
		rp := directoryoidc.New(st.Meta(), nil, &http.Client{Timeout: 5 * time.Second}, h.Clock)
		admin := protoadmin.NewServer(st, dir, rp, nil, h.Clock, protoadmin.Options{
			BootstrapPerWindow:      1,
			BootstrapWindow:         5 * time.Minute,
			RequestsPerMinutePerKey: 1000,
			CalendarGrants:          protoadmin.CalendarGrantOptions{Service: svc, Plugin: cal},
		})
		if err := h.AttachAdmin("admin", admin, protoadmin.ListenerModePlain); err != nil {
			t.Fatalf("AttachAdmin: %v", err)
		}
		// A server without a calendar plugin, on the same store.
		bare := protoadmin.NewServer(st, dir, rp, nil, h.Clock, protoadmin.Options{
			RequestsPerMinutePerKey: 1000,
			CalendarGrants:          protoadmin.CalendarGrantOptions{Service: svc},
		})
		if err := h.AttachAdmin("noplugin", bare, protoadmin.ListenerModePlain); err != nil {
			t.Fatalf("AttachAdmin: %v", err)
		}
		client, base := h.DialAdminByName(ctx, "admin")
		bareClient, bareBase := h.DialAdminByName(ctx, "noplugin")
		res, err := client.Post(base+"/api/v1/bootstrap", "application/json",
			strings.NewReader(`{"email":"alice@example.test"}`))
		if err != nil {
			t.Fatalf("bootstrap: %v", err)
		}
		var boot struct {
			PrincipalID uint64 `json:"principal_id"`
			Key         string `json:"initial_api_key"`
		}
		err = json.NewDecoder(res.Body).Decode(&boot)
		res.Body.Close()
		if err != nil {
			t.Fatalf("bootstrap: %v", err)
		}
		pid := store.PrincipalID(boot.PrincipalID)

		sealedSecret, err := svc.SealSecret(gcalSecret)
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		oauth := store.CalendarOAuthClient{
			Provider: store.CalendarProviderGoogle, ClientID: gcalClientID, ClientSecretSealed: sealedSecret,
			AuthURL: fake.AuthURL(), TokenURL: fake.TokenURL(),
		}
		if err := st.Meta().UpsertCalendarOAuthClient(ctx, oauth); err != nil {
			t.Fatalf("oauth client: %v", err)
		}
		// A refresh token the data key cannot open: the failure arises before
		// any request leaves the server.
		if err := st.Meta().UpsertCalendarGrant(ctx, store.CalendarGrant{
			PrincipalID: pid, Provider: store.CalendarProviderGoogle,
			RefreshTokenSealed: []byte("not sealed"), Scope: calendargrant.ScopeCalendarList,
			AccountEmail: "someone@gmail.example",
		}); err != nil {
			t.Fatalf("grant: %v", err)
		}

		sup := gimport.New(gimport.Options{
			Store: st, Tokens: svc, Calendar: cal, Clock: real,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		grantsPath := "/api/v1/principals/" + strconv.FormatUint(uint64(pid), 10) + "/calendar-grants"
		call := func(c *http.Client, method, url string) (int, string) {
			t.Helper()
			req, err := http.NewRequest(method, url, nil)
			if err != nil {
				t.Fatalf("request: %v", err)
			}
			req.Header.Set("Authorization", "Bearer "+boot.Key)
			res, err := c.Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, url, err)
			}
			defer res.Body.Close()
			b, _ := io.ReadAll(res.Body)
			return res.StatusCode, string(b)
		}
		type grantView struct {
			LastError string `json:"last_error"`
			Calendars []struct {
				LastError string `json:"last_error"`
			} `json:"calendars"`
		}
		grantOf := func(status int, body string) grantView {
			t.Helper()
			var grants []grantView
			if err := json.Unmarshal([]byte(body), &grants); err != nil || status != http.StatusOK || len(grants) != 1 {
				t.Fatalf("grants: %d %s", status, body)
			}
			if strings.Contains(body, "SECRET-CAUSE") {
				t.Fatalf("the cause reached the grant view: %s", body)
			}
			return grants[0]
		}
		view := func() (body, lastError string) {
			t.Helper()
			status, body := call(client, http.MethodGet, base+grantsPath)
			return body, grantOf(status, body).LastError
		}
		sync := func(want string) {
			t.Helper()
			err := sup.SyncOnce(ctx, pid)
			if (err == nil) != (want == "") {
				t.Fatalf("SyncOnce = %v, want message %q", err, want)
			}
			body, got := view()
			if want == "" {
				if got != "" || strings.Contains(body, "last_error") {
					t.Fatalf("last_error not cleared: %s", body)
				}
				return
			}
			if !strings.Contains(got, want) {
				t.Fatalf("last_error = %q, want it to contain %q: %s", got, want, body)
			}
		}

		sync("stored access to the Google account cannot be read")

		// A token the fake accepts, obtained through its own endpoints.
		refresh := fakeRefreshToken(t, svc, fake, oauth, calendargrant.ScopeCalendarList)
		sealedRefresh, err := svc.SealSecret(refresh)
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		g, err := st.Meta().GetCalendarGrant(ctx, pid, store.CalendarProviderGoogle)
		if err != nil {
			t.Fatalf("get grant: %v", err)
		}
		g.RefreshTokenSealed = sealedRefresh
		if err := st.Meta().UpsertCalendarGrant(ctx, g); err != nil {
			t.Fatalf("grant: %v", err)
		}

		// The client secret sealed with another key.
		other, err := (&calendargrant.Service{DataKey: bytes.Repeat([]byte{9}, 32)}).SealSecret(gcalSecret)
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		broken := oauth
		broken.ClientSecretSealed = other
		if err := st.Meta().UpsertCalendarOAuthClient(ctx, broken); err != nil {
			t.Fatalf("oauth client: %v", err)
		}
		sync("credentials cannot be read")
		if err := st.Meta().UpsertCalendarOAuthClient(ctx, oauth); err != nil {
			t.Fatalf("oauth client: %v", err)
		}

		cal.err = &plugin.CalendarError{Kind: plugin.CalendarKindTransient, Message: "SECRET-CAUSE plugin not running"}
		sync("list of calendars could not be read")
		cal.err = nil
		sync("")

		// calendarError runs a failing cycle and returns the calendar's text.
		calendarError := func() string {
			t.Helper()
			if err := sup.SyncOnce(ctx, pid); err == nil && cal.changesErr == nil {
				t.Fatalf("SyncOnce succeeded")
			}
			status, body := call(client, http.MethodGet, base+grantsPath)
			g := grantOf(status, body)
			if len(g.Calendars) != 1 {
				t.Fatalf("calendars: %s", body)
			}
			return g.Calendars[0].LastError
		}
		cal.calendars = []plugin.CalendarInfo{{ID: "team", Summary: "Team", AccessRole: "owner"}}
		for _, c := range []struct {
			kind, want string
		}{
			{plugin.CalendarKindTransient, "this calendar could not be read from Google Calendar; the server retries"},
			{plugin.CalendarKindNotFound, "this calendar was not found in the Google account"},
			{plugin.CalendarKindInvalid, "Google Calendar refused the request for this calendar"},
		} {
			cal.changesErr = &plugin.CalendarError{Kind: c.kind, Message: "SECRET-CAUSE"}
			if got := calendarError(); got != c.want {
				t.Fatalf("%s: calendar last_error = %q, want %q", c.kind, got, c.want)
			}
		}
		cal.changesErr = nil
		// A failure of the calendar list puts the grant's sentence on the
		// calendars.
		cal.err = &plugin.CalendarError{Kind: plugin.CalendarKindTransient, Message: "SECRET-CAUSE"}
		if got := calendarError(); !strings.HasPrefix(got, "the list of calendars could not be read") {
			t.Fatalf("calendar last_error after a list failure = %q", got)
		}
		cal.err = nil

		// Without a calendar plugin the grant says so and stays listed.
		bareSup := gimport.New(gimport.Options{
			Store: st, Tokens: svc, Clock: real,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if err := bareSup.SyncOnce(ctx, pid); err == nil {
			t.Fatalf("SyncOnce without a calendar plugin succeeded")
		}
		status, body := call(bareClient, http.MethodGet, bareBase+grantsPath)
		g2 := grantOf(status, body)
		if !strings.Contains(g2.LastError, "no calendar connector") || len(g2.Calendars) != 1 ||
			g2.Calendars[0].LastError != g2.LastError {
			t.Fatalf("grant without a plugin: %s", body)
		}

		// Without an OAuth client the grant stays listed with the reason and
		// can be disconnected; without a grant the list answers 503.
		svc.Forget(pid, store.CalendarProviderGoogle)
		if err := st.Meta().DeleteCalendarOAuthClient(ctx, store.CalendarProviderGoogle); err != nil {
			t.Fatalf("delete oauth client: %v", err)
		}
		if err := sup.SyncOnce(ctx, pid); err == nil {
			t.Fatalf("SyncOnce without an OAuth client succeeded")
		}
		if _, got := view(); !strings.Contains(got, "not set up") {
			t.Fatalf("grant without client = %q", got)
		}
		if status, body := call(client, http.MethodDelete, base+grantsPath+"/google"); status != http.StatusNoContent {
			t.Fatalf("disconnect: %d %s", status, body)
		}
		for _, srv := range []struct {
			c    *http.Client
			base string
		}{{client, base}, {bareClient, bareBase}} {
			status, body := call(srv.c, http.MethodGet, srv.base+grantsPath)
			if status != http.StatusServiceUnavailable || !strings.Contains(body, "calendar_not_configured") {
				t.Fatalf("list without a grant: %d %s", status, body)
			}
		}
	})
}

// fakeRefreshToken runs the fake's consent and code exchange and returns the
// refresh token.
func fakeRefreshToken(t *testing.T, svc *calendargrant.Service, fake *fakegcal.Server,
	oauth store.CalendarOAuthClient, scope string,
) string {
	t.Helper()
	const redirect = "http://127.0.0.1/callback"
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	q := url.Values{
		"client_id": {oauth.ClientID}, "redirect_uri": {redirect}, "response_type": {"code"},
		"scope": {scope}, "access_type": {"offline"},
	}
	res, err := client.Get(fake.AuthURL() + "?" + q.Encode())
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	res.Body.Close()
	loc, err := res.Location()
	if err != nil {
		t.Fatalf("authorize: %d %v", res.StatusCode, err)
	}
	tr, err := svc.ExchangeCode(context.Background(), oauth, loc.Query().Get("code"), "", redirect)
	if err != nil || tr.RefreshToken == "" {
		t.Fatalf("exchange: %v", err)
	}
	return tr.RefreshToken
}
