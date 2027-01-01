package sesinbound

// Test-only injection points for internal/sesinbound's own tests and for
// internal/admin, which runs the webhook of a whole server. Production
// wiring uses New.

import (
	"log/slog"
	"os"
	"time"

	"github.com/hanshuebner/herold/internal/observe"
)

// NewForTest constructs a Handler with its outbound protections off, so
// that tests can stand in for SNS and S3 with local servers and ephemeral
// self-signed certificates. The Handler skips:
//   - x509 chain verification of the SNS signing certificate;
//   - TLS verification of the certificate fetch;
//   - netguard on the certificate fetch and on the S3 client, which is
//     pointed at s3EndpointURL.
//
// The SNS signature, replay dedupe, the certificate-host, bucket and topic
// allowlists and netguard on SubscribeURL stay in force.
func NewForTest(
	cfg Config,
	pipeline Pipeline,
	seenStore SeenStore,
	audit AuditLogger,
	s3EndpointURL string,
) *Handler {
	observe.RegisterSESMetrics()
	return &Handler{
		cfg:      cfg,
		ver:      newVerifierForTest(cfg.SignatureCertHostAllowlist),
		ded:      newDeduper(seenStore, 8192, 25*time.Hour),
		fetcher:  newS3FetcherWithEndpoint(cfg.AWSRegion, cfg.AWSAccessKeyID, cfg.AWSSecretAccessKey, cfg.AWSSessionToken, cfg.S3BucketAllowlist, s3EndpointURL),
		pipeline: pipeline,
		log:      slog.New(slog.NewTextHandler(os.Stderr, nil)),
		audit:    audit,
	}
}
