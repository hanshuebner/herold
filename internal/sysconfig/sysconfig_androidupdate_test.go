package sysconfig

import (
	"testing"
	"time"
)

// --- Android update config tests (re #583) ---

func TestAndroidUpdate_OffByDefault(t *testing.T) {
	c, err := Parse([]byte(minimalCfgWithTranslation))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.AndroidUpdate.Enabled() {
		t.Error("Enabled = true for absent block, want false")
	}
}

func TestAndroidUpdate_DefaultPollInterval(t *testing.T) {
	cfg := minimalCfgWithTranslation + `
[android_update]
releases_api_url = "https://code.example.com/o/r/releases"
token_ref = "$ANDROID_TOKEN"
`
	c, err := Parse([]byte(cfg))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !c.AndroidUpdate.Enabled() {
		t.Fatal("Enabled = false, want true")
	}
	if got := c.AndroidUpdate.PollInterval.AsDuration(); got != time.Hour {
		t.Errorf("PollInterval = %s, want 1h", got)
	}
}

// Any absolute http(s) address is a valid configuration: whether it serves a
// release list shows when the poller asks, after the server has started.
func TestAndroidUpdate_AcceptsAnyAbsoluteURL(t *testing.T) {
	for _, u := range []string{
		"https://code.example.com/o/r/releases",
		"https://code.example.com/api/v1/repos/o/r/releases",
	} {
		c, err := Parse([]byte(minimalCfgWithTranslation + "\n[android_update]\nreleases_api_url = \"" + u + "\"\n"))
		if err != nil {
			t.Errorf("Parse(%s): %v", u, err)
		} else if c.AndroidUpdate.ReleasesAPIURL != u {
			t.Errorf("ReleasesAPIURL = %q, want %q", c.AndroidUpdate.ReleasesAPIURL, u)
		}
	}
}

func TestAndroidUpdate_Rejects(t *testing.T) {
	cases := map[string]string{
		"inline token": "releases_api_url = \"https://h/r\"\ntoken_ref = \"literal\"",
		"relative url": "releases_api_url = \"/releases\"",
		"short poll":   "releases_api_url = \"https://h/r\"\npoll_interval = \"5s\"",
		"inline w/off": "token_ref = \"literal\"",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(minimalCfgWithTranslation + "\n[android_update]\n" + body + "\n")); err == nil {
				t.Fatal("Parse accepted an invalid [android_update] block")
			}
		})
	}
}
