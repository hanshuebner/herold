package sysconfig

import "testing"

// A [[plugin]] of type "calendar" is accepted (re #574).
func TestValidate_CalendarPluginType(t *testing.T) {
	const doc = `
[server]
hostname = "mail.example.com"
data_dir = "/var/lib/herold"

[server.admin_tls]
source = "file"
cert_file = "/a"
key_file = "/b"

[[listener]]
name = "l"
address = ":25"
protocol = "smtp"
tls = "starttls"

[[plugin]]
name = "calendar-google"
path = "/usr/lib/herold/plugins/herold-calendar-google"
type = "calendar"
lifecycle = "long-running"
options.api_base_url = "https://www.googleapis.com"
`
	cfg, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(cfg.Plugin) != 1 || cfg.Plugin[0].Type != "calendar" {
		t.Fatalf("plugin parse: %+v", cfg.Plugin)
	}
}
