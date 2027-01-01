package email_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hanshuebner/herold/internal/extimg"
	"github.com/hanshuebner/herold/internal/mailparse"
	"github.com/hanshuebner/herold/internal/protojmap"
)

func TestEmail_Get_InternalizedLatin1Body_SQLite(t *testing.T) {
	testGetInternalizedLatin1Body(t, setupFixture(t))
}

func TestEmail_Get_InternalizedLatin1Body_Postgres(t *testing.T) {
	testGetInternalizedLatin1Body(t, setupFixturePostgres(t))
}

// testGetInternalizedLatin1Body delivers a correctly labelled Latin-1
// HTML message through image internalization and reads its body with
// Email/get (re #622).
func testGetInternalizedLatin1Body(t *testing.T, f *fixture) {
	images := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes())
	}))
	defer images.Close()
	cfg := extimg.Config{
		Mode:                   extimg.ModeInternalize,
		AllowPrivate:           true,
		MaxPerImageBytes:       1 << 20,
		PerImageConnectTimeout: 2 * time.Second,
		PerImageTotalTimeout:   5 * time.Second,
		PerMessageTimeout:      10 * time.Second,
		ConcurrentFetches:      1,
		MaxPerMessageImages:    10,
		MaxPerMessageBytes:     1 << 20,
		HostHeader:             "test.local",
	}

	// "\xe4" is a-umlaut in ISO-8859-1; the trailing non-breaking space
	// is an entity, so the source of it is pure ASCII.
	raw := []byte("From: releases@example.test\r\nTo: alice@example.test\r\n" +
		"Subject: =?UTF-8?Q?Aleksi_Per=C3=A4l=C3=A4?=\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=iso-8859-1\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
		"<html><body><p>Aleksi Per\xe4l\xe4</p><img src=\"" + images.URL + "/a.png\"><p>&nbsp;</p></body></html>\r\n")

	src := bytes.NewReader(raw)
	msg, err := mailparse.Parse(src, mailparse.NewParseOptions())
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	r, sum, err := extimg.InternalizeReader(context.Background(), src, int64(len(raw)), msg, cfg, extimg.DKIMVerdict{})
	if err != nil || !sum.Modified {
		t.Fatalf("InternalizeReader: err=%v sum=%+v", err, sum)
	}
	rewritten, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	m := f.insertMessage(t, string(rewritten), "Aleksi Per\u00e4l\u00e4", "releases@example.test", "alice@example.test", nil, "")
	_, resp := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{fmt.Sprintf("%d", m.ID)},
		"properties":          []string{"htmlBody", "bodyValues"},
		"fetchHTMLBodyValues": true,
	})
	var got struct {
		List []struct {
			BodyValues map[string]struct {
				Value string `json:"value"`
			} `json:"bodyValues"`
		} `json:"list"`
	}
	if err := json.Unmarshal(resp, &got); err != nil {
		t.Fatalf("unmarshal: %v: %s", err, resp)
	}
	if len(got.List) != 1 || len(got.List[0].BodyValues) != 1 {
		t.Fatalf("unexpected response: %s", resp)
	}
	for _, v := range got.List[0].BodyValues {
		if !strings.Contains(v.Value, "Aleksi Per\u00e4l\u00e4") {
			t.Errorf("body lost the sender's characters: %q", v.Value)
		}
		if !strings.Contains(v.Value, "<p>\u00a0</p>") || strings.Contains(v.Value, "\u00c2") {
			t.Errorf("non-breaking space changed: %q", v.Value)
		}
	}
}

func TestEmail_Get_MislabelledRewrite_SQLite(t *testing.T) {
	testGetMislabelledRewrite(t, setupFixture(t))
}

func TestEmail_Get_MislabelledRewrite_Postgres(t *testing.T) {
	testGetMislabelledRewrite(t, setupFixturePostgres(t))
}

// testGetMislabelledRewrite reads a message as image internalization
// stored it before re #622: UTF-8 bytes under the sender's Latin-1
// label, marked with X-Herold-Body-Modified.
func testGetMislabelledRewrite(t *testing.T, f *fixture) {
	raw := "From: releases@example.test\r\nTo: alice@example.test\r\n" +
		"Subject: =?UTF-8?Q?Aleksi_Per=C3=A4l=C3=A4?=\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/html; charset=\"iso-8859-1\"\r\nContent-Transfer-Encoding: quoted-printable\r\n" +
		"X-Herold-Body-Modified: image-internalization\r\n\r\n" +
		"<html><body><p>Aleksi Per=C3=A4l=C3=A4</p><p>=C2=A0</p></body></html>\r\n"
	m := f.insertMessage(t, raw, "Aleksi Per\u00e4l\u00e4", "releases@example.test", "alice@example.test", nil, "")
	_, resp := f.invoke(t, "Email/get", map[string]any{
		"accountId":           protojmap.AccountIDForPrincipal(f.pid),
		"ids":                 []string{fmt.Sprintf("%d", m.ID)},
		"properties":          []string{"htmlBody", "bodyValues"},
		"fetchHTMLBodyValues": true,
	})
	body := string(resp)
	if !strings.Contains(body, "Aleksi Per\u00e4l\u00e4") || strings.Contains(body, "\u00c2") || strings.Contains(body, "\u00c3") {
		t.Errorf("body not read as UTF-8: %s", body)
	}
}
