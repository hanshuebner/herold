// Command heroldfakegcal is a standalone deterministic fake of Google's
// OAuth endpoints and Calendar API v3 events subset for dev instances. It
// runs the same server as internal/testfakes/fakegcal as an independent
// process that scripts/dev-instance.sh can build and manage (re #574).
//
// On startup it binds a kernel-picked port on 127.0.0.1, writes a key=value
// report file (--report-file), and blocks until SIGTERM or SIGINT. The report
// carries the URLs needed to seed the OAuth client row and to configure the
// calendar plugin's api_base_url.
//
// Usage:
//
//	heroldfakegcal [--client-id ID --client-secret SECRET] [--user-email E] [--demo] --report-file PATH
//
// --demo seeds the account with two calendars and events, recurring ones
// among them.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hanshuebner/herold/internal/testfakes/fakegcal"
)

func main() {
	var (
		clientID     = flag.String("client-id", "", "OAuth client id to enforce (empty accepts any)")
		clientSecret = flag.String("client-secret", "", "OAuth client secret to enforce")
		userEmail    = flag.String("user-email", "", "identity the fake consents as")
		demo         = flag.Bool("demo", false, "seed two calendars with events around today")
		reportFile   = flag.String("report-file", "", "path to write key=value report (required)")
	)
	flag.Parse()
	if *reportFile == "" {
		fmt.Fprintln(os.Stderr, "heroldfakegcal: --report-file is required")
		os.Exit(1)
	}

	s, err := fakegcal.NewServer(fakegcal.Options{ClientID: *clientID, ClientSecret: *clientSecret, UserEmail: *userEmail})
	if err != nil {
		log.Fatalf("heroldfakegcal: start: %v", err)
	}
	defer s.Close()
	if *demo {
		seedDemo(s, time.Now())
	}

	// Atomic write so wait_for_file never sees a partial report.
	tmp := *reportFile + ".tmp"
	content := fmt.Sprintf("http_addr=%s\nbase_url=%s\nauth_url=%s\ntoken_url=%s\nrevoke_url=%s\nevents_url=%s\n",
		s.Addr(), s.BaseURL(), s.AuthURL(), s.TokenURL(), s.RevokeURL(), s.EventsURL())
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		log.Fatalf("heroldfakegcal: write report: %v", err)
	}
	if err := os.Rename(tmp, *reportFile); err != nil {
		log.Fatalf("heroldfakegcal: rename report: %v", err)
	}
	log.Printf("heroldfakegcal: listening on %s; report written to %s", s.BaseURL(), *reportFile)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
	log.Printf("heroldfakegcal: shutting down")
}
