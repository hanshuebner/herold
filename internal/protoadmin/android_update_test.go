package protoadmin_test

// android_update_test.go covers GET /api/v1/android/update and
// /api/v1/android/update/apk (re #583), including the end-to-end flow
// fake releases API -> poller -> endpoint -> FCM fake on every available
// store backend (SQLite always, Postgres when HEROLD_PG_DSN is set).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/hanshuebner/herold/internal/androidupdate"
	"github.com/hanshuebner/herold/internal/fcm"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/testfakes/fakefcm"
	"github.com/hanshuebner/herold/internal/testfakes/fakereleases"
)

func TestAndroidUpdate_Off(t *testing.T) {
	h := newHarness(t)
	_, key := h.bootstrap("admin@example.com")

	res, buf := h.doRequest("GET", "/api/v1/android/update", key, nil)
	if res.StatusCode != http.StatusNoContent || len(buf) != 0 {
		t.Errorf("update with feature off: %d %q, want 204 empty", res.StatusCode, buf)
	}
	res, buf = h.doRequest("GET", "/api/v1/android/update/apk", key, nil)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("apk with feature off: %d %s, want 404", res.StatusCode, buf)
	}
}

func TestAndroidUpdate_AuthRequired(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	fake.AddAndroidRelease("1.2.3", []byte("apk"))
	p, err := androidupdate.New(androidupdate.Options{ReleasesURL: fake.ReleasesURL(), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := newHarnessWithOpts(t, func(o *protoadmin.Options) { o.AndroidUpdate = p })
	for _, path := range []string{"/api/v1/android/update", "/api/v1/android/update/apk"} {
		res, buf := h.doRequest("GET", path, "", nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without credentials: %d %s, want 401", path, res.StatusCode, buf)
		}
		res, buf = h.doRequest("GET", path, "not-a-real-key", nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s with a bogus key: %d %s, want 401", path, res.StatusCode, buf)
		}
	}
}

func TestAndroidUpdate_NoReleaseYet(t *testing.T) {
	fake := fakereleases.New(t, fakereleases.Options{})
	p, err := androidupdate.New(androidupdate.Options{ReleasesURL: fake.ReleasesURL(), Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarnessWithOpts(t, func(o *protoadmin.Options) { o.AndroidUpdate = p })
	_, key := h.bootstrap("admin@example.com")
	if res, buf := h.doRequest("GET", "/api/v1/android/update", key, nil); res.StatusCode != http.StatusNoContent {
		t.Errorf("update with no release: %d %s, want 204", res.StatusCode, buf)
	}
	if res, buf := h.doRequest("GET", "/api/v1/android/update/apk", key, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("apk with no release: %d %s, want 404", res.StatusCode, buf)
	}
}

// TestAndroidUpdate_FlowBothBackends drives fake releases API -> poller ->
// endpoint -> FCM fake: a registered Android subscription receives the
// app-update data message exactly once for a new release, and the endpoint
// then serves the verified build.
func TestAndroidUpdate_FlowBothBackends(t *testing.T) {
	for _, be := range openSubmissionBackends(t) {
		be := be
		t.Run(be.name, func(t *testing.T) {
			ctx := context.Background()
			gw := fakefcm.New(t, fakefcm.Options{})
			sender, err := fcm.New(fcm.Options{Tokens: fcm.StaticTokenSource("t"), BaseURL: gw.SendURL()})
			if err != nil {
				t.Fatal(err)
			}
			fake := fakereleases.New(t, fakereleases.Options{RequireToken: "read-token"})
			wantSum := fake.AddAndroidRelease("99.0.0", []byte("integration apk"))
			p, err := androidupdate.New(androidupdate.Options{
				ReleasesURL: fake.ReleasesURL(),
				Token:       func() (string, error) { return "read-token", nil },
				Dir:         t.TempDir(),
				Clock:       be.clk,
				Announcer:   &androidupdate.FCMAnnouncer{Store: be.fs, Sender: sender},
			})
			if err != nil {
				t.Fatal(err)
			}

			sh := newSubmissionHarnessWithStore(t, be.fs, be.clk, protoadmin.Options{AndroidUpdate: p})
			_, key := sh.bootstrap("admin@example.com")

			pr, err := be.fs.Meta().InsertPrincipal(ctx, store.Principal{
				Kind: store.PrincipalKindUser, CanonicalEmail: "phone@example.com",
			})
			if err != nil {
				t.Fatalf("InsertPrincipal: %v", err)
			}
			insert := func(device, token string, verified bool, tr store.PushTransport) {
				if _, err := be.fs.Meta().InsertPushSubscription(ctx, store.PushSubscription{
					PrincipalID: pr.ID, DeviceClientID: device, Transport: tr,
					FCMToken: token, Verified: verified,
				}); err != nil {
					t.Fatalf("InsertPushSubscription(%s): %v", device, err)
				}
			}
			insert("phone", "fcm-token-1", true, store.PushTransportFCM)
			insert("unverified", "fcm-token-2", false, store.PushTransportFCM)

			if res, _ := sh.doRequest("GET", "/api/v1/android/update", key, nil); res.StatusCode != http.StatusNoContent {
				t.Fatalf("before the first poll: %d, want 204", res.StatusCode)
			}
			if err := p.PollOnce(ctx); err != nil {
				t.Fatalf("PollOnce: %v", err)
			}

			res, buf := sh.doRequest("GET", "/api/v1/android/update", key, nil)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("update: %d %s", res.StatusCode, buf)
			}
			var got map[string]any
			if err := json.Unmarshal(buf, &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{
				"versionName": "99.0.0", "versionCode": float64(990000),
				"sha256": wantSum, "downloadUrl": "/api/v1/android/update/apk",
			}
			if len(got) != len(want) {
				t.Errorf("response fields = %v, want exactly %v", got, want)
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("%s = %v, want %v", k, got[k], v)
				}
			}

			req, _ := http.NewRequest("GET", sh.baseURL+"/api/v1/android/update/apk", nil)
			req.Header.Set("Authorization", "Bearer "+key)
			ares, err := sh.client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer ares.Body.Close()
			body, _ := io.ReadAll(ares.Body)
			if ares.StatusCode != http.StatusOK || string(body) != "integration apk" {
				t.Errorf("apk: %d %q", ares.StatusCode, body)
			}
			if ct := ares.Header.Get("Content-Type"); ct != "application/vnd.android.package-archive" {
				t.Errorf("apk Content-Type = %q", ct)
			}
			if ares.ContentLength != int64(len("integration apk")) {
				t.Errorf("apk Content-Length = %d", ares.ContentLength)
			}

			msgs := gw.Messages()
			if len(msgs) != 1 {
				t.Fatalf("FCM messages = %+v, want exactly one (verified subscription only)", msgs)
			}
			if msgs[0].Token != "fcm-token-1" {
				t.Errorf("FCM token = %q", msgs[0].Token)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(msgs[0].Data["payload"]), &payload); err != nil {
				t.Fatalf("data.payload: %v", err)
			}
			if payload["kind"] != "app-update" || payload["versionName"] != "99.0.0" || payload["versionCode"] != float64(990000) || len(payload) != 3 {
				t.Errorf("data.payload = %v", payload)
			}

			// A repeat poll with nothing new sends nothing.
			if err := p.PollOnce(ctx); err != nil {
				t.Fatal(err)
			}
			if n := len(gw.Messages()); n != 1 {
				t.Errorf("FCM messages after repoll = %d, want 1", n)
			}
		})
	}
}
