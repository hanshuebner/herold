// Command heroldfakereleases is a standalone deterministic fake of the
// releases API of code.netzhansa.com for dev instances. It runs the same
// server as internal/testfakes/fakereleases as an independent process that
// scripts/dev-instance.sh can build and manage (re #583).
//
// On startup it binds a kernel-picked port on 127.0.0.1, publishes one
// android-v<version> release carrying a small stand-in APK and its
// .sha256, writes a key=value report file (--report-file), and blocks
// until SIGTERM or SIGINT.
//
// Usage:
//
//	heroldfakereleases [--version 99.0.0] [--token T] --report-file PATH
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/hanshuebner/herold/internal/testfakes/fakereleases"
)

func main() {
	var (
		version    = flag.String("version", "99.0.0", "android release version to publish (X.Y.Z)")
		token      = flag.String("token", "", "API token the fake requires (empty accepts any request)")
		reportFile = flag.String("report-file", "", "path to write key=value report (required)")
	)
	flag.Parse()
	if *reportFile == "" {
		fmt.Fprintln(os.Stderr, "heroldfakereleases: --report-file is required")
		os.Exit(1)
	}

	s, err := fakereleases.NewServer(fakereleases.Options{RequireToken: *token})
	if err != nil {
		log.Fatalf("heroldfakereleases: start: %v", err)
	}
	defer s.Close()
	apk := []byte("herold dev instance stand-in APK " + *version + "\n")
	sum := s.AddAndroidRelease(*version, apk)

	// Atomic write so wait_for_file never sees a partial report.
	tmp := *reportFile + ".tmp"
	content := fmt.Sprintf("http_addr=%s\nreleases_url=%s\nversion=%s\nsha256=%s\n",
		s.Addr(), s.ReleasesURL(), *version, sum)
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		log.Fatalf("heroldfakereleases: write report: %v", err)
	}
	if err := os.Rename(tmp, *reportFile); err != nil {
		log.Fatalf("heroldfakereleases: rename report: %v", err)
	}
	log.Printf("heroldfakereleases: releases at %s; report written to %s", s.ReleasesURL(), *reportFile)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	<-sig
	log.Printf("heroldfakereleases: shutting down")
}
