// Command heroldfakeimap runs internal/testfakes/fakeimap as a process for
// dev instances. It writes a key=value report (--report-file) naming the IMAP
// port and the control URL, and blocks until SIGTERM or SIGINT.
//
//	heroldfakeimap --user NAME --password PASS --report-file PATH
//
// POST <control_url>/mode?set=refused|unavailable|ok switches how sign-ins
// are answered.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hanshuebner/herold/internal/testfakes/fakeimap"
)

func main() {
	var (
		user       = flag.String("user", "import@fakeimap.test", "IMAP user name")
		password   = flag.String("password", "fakeimap-password", "IMAP password")
		reportFile = flag.String("report-file", "", "path to write key=value report (required)")
	)
	flag.Parse()
	if *reportFile == "" {
		fmt.Fprintln(os.Stderr, "heroldfakeimap: --report-file is required")
		os.Exit(1)
	}
	s, err := fakeimap.NewServer()
	if err != nil {
		log.Fatalf("heroldfakeimap: start: %v", err)
	}
	defer s.Close()
	if err := s.AddUser(*user, *password); err != nil {
		log.Fatalf("heroldfakeimap: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("heroldfakeimap: control listen: %v", err)
	}
	ctl := &http.Server{Handler: s.ControlHandler(), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = ctl.Serve(ln) }()
	defer ctl.Close()

	tmp := *reportFile + ".tmp"
	content := fmt.Sprintf("imap_addr=%s\nimap_port=%d\ncontrol_url=http://%s\nuser=%s\npassword=%s\n",
		s.Addr(), s.Port(), ln.Addr(), *user, *password)
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		log.Fatalf("heroldfakeimap: write report: %v", err)
	}
	if err := os.Rename(tmp, *reportFile); err != nil {
		log.Fatalf("heroldfakeimap: rename report: %v", err)
	}
	log.Printf("heroldfakeimap: IMAP on %s, control on http://%s", s.Addr(), ln.Addr())

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
}
