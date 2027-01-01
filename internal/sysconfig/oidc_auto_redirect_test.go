package sysconfig

// oidc_auto_redirect_test.go covers [server.ui] oidc_auto_redirect
// (REQ-AUTH-59): off unless set.

import "testing"

func TestUIConfig_OIDCAutoRedirect(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, extra string
		want        bool
	}{
		{"unset", "", false},
		{"on", "\n[server.ui]\noidc_auto_redirect = true\n", true},
		{"off", "\n[server.ui]\noidc_auto_redirect = false\n", false},
	}
	for _, tc := range cases {
		cfg, err := Parse([]byte(minimalNoObs + tc.extra))
		if err != nil {
			t.Fatalf("%s: Parse: %v", tc.name, err)
		}
		if got := cfg.Server.UI.OIDCAutoRedirect; got != tc.want {
			t.Errorf("%s: OIDCAutoRedirect = %t, want %t", tc.name, got, tc.want)
		}
	}
}
