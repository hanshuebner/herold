package sysconfig

import "testing"

func TestIMAPImportConsentProviderFor(t *testing.T) {
	full := IMAPImportOAuthProvider{AuthURL: "https://a.test/auth", Scopes: []string{"s"}}
	one := IMAPImportConfig{OAuth: map[string]IMAPImportOAuthProvider{"corp": full}}
	two := IMAPImportConfig{OAuth: map[string]IMAPImportOAuthProvider{"google": full, "microsoft": {}}}
	cases := []struct {
		name         string
		cfg          IMAPImportConfig
		stored, host string
		xoauth2      bool
		want         string
	}{
		{"stored", two, "google", "x.test", true, "google"},
		{"stored without client", two, "microsoft", "imap.gmail.com", true, ""},
		{"host", two, "", "IMAP.gmail.com", false, "google"},
		{"host without client", two, "", "outlook.office365.com", true, ""},
		{"single, xoauth2", one, "", "mail.corp.test", true, "corp"},
		{"single, password", one, "", "mail.corp.test", false, ""},
		{"ambiguous", two, "", "mail.corp.test", true, ""},
		{"none configured", IMAPImportConfig{}, "", "imap.gmail.com", true, ""},
	}
	for _, c := range cases {
		got, ok := c.cfg.ConsentProviderFor(c.stored, c.host, c.xoauth2)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: got %q, %v; want %q", c.name, got, ok, c.want)
		}
	}
}

func TestValidateIMAPImportOAuthConsentSettings(t *testing.T) {
	base := IMAPImportOAuthProvider{ClientID: "c", ClientSecretRef: "$S", TokenEndpoint: "https://a.test/token"}
	cases := []struct {
		name    string
		authURL string
		scopes  []string
		wantErr bool
	}{
		{"neither", "", nil, false},
		{"both", "https://a.test/auth", []string{"s"}, false},
		{"auth_url only", "https://a.test/auth", nil, true},
		{"scopes only", "", []string{"s"}, true},
		{"relative auth_url", "auth", []string{"s"}, true},
	}
	for _, c := range cases {
		p := base
		p.AuthURL, p.Scopes = c.authURL, c.scopes
		ii := IMAPImportConfig{ConcurrentAccounts: 1, PollInterval: 1, OAuth: map[string]IMAPImportOAuthProvider{"x": p}}
		if err := validateIMAPImport(&ii); (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
}
