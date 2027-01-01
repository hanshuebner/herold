package admin

import (
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/hanshuebner/herold/internal/clock"
	"github.com/hanshuebner/herold/internal/directory"
	"github.com/hanshuebner/herold/internal/protoadmin"
	"github.com/hanshuebner/herold/internal/store"
	"github.com/hanshuebner/herold/internal/sysconfig"
)

// recoveryKeyTTL is how long a key minted by recover authenticates.
const recoveryKeyTTL = time.Hour

// newRecoverCmd builds the `herold recover` subcommand. It opens the
// store directly (offline, like `bootstrap`) so no running server is
// needed. Host access is already full trust; the command makes recovery
// formal, audited, and safer than direct DB edits (re #24).
//
// Supported recovery actions:
//
//   - --reset-totp    clear the TOTP secret and disable the TOTPEnabled flag
//   - --mint-api-key  mint a fresh one-shot Bearer key for TOTP re-enrollment
//
// The key is valid for one hour (recoveryKeyTTL).
//
// At least one of the two action flags must be supplied. The command
// composes cleanly with the one-shot bootstrap-key model (re #21): a
// minted recovery key is also one-shot and is consumed on the first
// successful POST /api/v1/principals/{pid}/totp/confirm.
func newRecoverCmd() *cobra.Command {
	var adminEmail string
	var resetTOTP bool
	var mintAPIKey bool
	var grantSuperAdmin bool
	var saveCredentialsFlag bool
	var serverURL string

	c := &cobra.Command{
		Use:   "recover",
		Short: "offline admin-access recovery: reset TOTP, mint a one-shot API key, grant super-admin",
		Long: `Opens the store referenced by --system-config without a running server.
Finds the named principal by email and applies the requested recovery
actions.  Requires host access (same trust level as direct DB surgery).

At least one of --reset-totp, --mint-api-key and --grant-super-admin must be
supplied.

--reset-totp clears the principal's TOTP secret and disables the
TOTPEnabled flag, and ends the principal's web sessions.  The principal
can subsequently re-enroll via the TOTP endpoints.

--mint-api-key mints a fresh one-shot Bearer token for the principal.
The key is valid for one hour and is consumed automatically after the first successful
POST /api/v1/principals/{pid}/totp/confirm (re #21).  The key is
printed and optionally saved to ~/.herold/credentials.toml.

--grant-super-admin makes the principal a super-admin and enables the
account.  Signing in as an admin needs a second factor; an account without
one enrols TOTP with a key from --mint-api-key.

Audit entries are written to the store for every action performed.
`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !resetTOTP && !mintAPIKey && !grantSuperAdmin {
				return errors.New("recover: at least one of --reset-totp, --mint-api-key or --grant-super-admin is required")
			}
			if adminEmail == "" {
				return errors.New("recover: --email is required")
			}
			g := globals(cmd.Context())
			cfg, err := requireConfig(g)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			clk := clock.NewReal()
			st, err := openStore(ctx, cfg, discardLogger(), clk)
			if err != nil {
				return err
			}
			defer st.Close()

			p, err := st.Meta().GetPrincipalByEmail(ctx, adminEmail)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("recover: principal %q not found", adminEmail)
				}
				return fmt.Errorf("recover: look up principal: %w", err)
			}

			w := cmd.OutOrStdout()

			if resetTOTP {
				p.TOTPSecret = nil
				p.Flags &^= store.PrincipalFlagTOTPEnabled
				if err := st.Meta().UpdatePrincipal(ctx, p); err != nil {
					return fmt.Errorf("recover: clear TOTP: %w", err)
				}
				// A session opened before the reset must not be the one that
				// enrols the next TOTP.
				sessions, err := st.Meta().ListSessionsByPrincipal(ctx, p.ID, clk.Now().UnixMicro())
				if err != nil {
					return fmt.Errorf("recover: list sessions: %w", err)
				}
				for _, row := range sessions {
					if err := st.Meta().DeleteSession(ctx, row.SessionID); err != nil {
						return fmt.Errorf("recover: end session: %w", err)
					}
					if err := st.Meta().DeleteElevation(ctx, row.SessionID); err != nil && !errors.Is(err, store.ErrNotFound) {
						return fmt.Errorf("recover: end elevation: %w", err)
					}
				}
				entry := store.AuditLogEntry{
					At:        clk.Now(),
					ActorKind: store.ActorSystem,
					ActorID:   "system",
					Action:    "principal.totp.reset",
					Subject:   fmt.Sprintf("principal:%d", p.ID),
					Outcome:   store.OutcomeSuccess,
					Message:   "TOTP enrollment cleared by herold recover (re #24)",
				}
				_ = st.Meta().AppendAuditLog(ctx, entry)
				fmt.Fprintf(w, "recover: TOTP enrollment cleared for %s\n", adminEmail)
			}

			if grantSuperAdmin {
				// An account a domain operator had access to gets a new
				// password, and loses what the operator may have set up.
				reset := p.Flags.Has(store.PrincipalFlagOperatorAccess)
				var password string
				var removed map[string]string
				if reset {
					if removed, err = protoadmin.AccessResetRecord(ctx, st.Meta(), p); err != nil {
						return fmt.Errorf("recover: %w", err)
					}
					if password, err = generateRandomPassword(); err != nil {
						return fmt.Errorf("recover: %w", err)
					}
					if p.PasswordHash, err = directory.HashPassword(rand.Reader, password); err != nil {
						return fmt.Errorf("recover: hash password: %w", err)
					}
				}
				p.Flags |= store.SuperAdminFlags
				p.Flags &^= store.PrincipalFlagDisabled | store.PrincipalFlagOperatorAccess
				// Before the key below is minted, which stays.
				if err := st.Meta().GainRights(ctx, store.RightsGain{Principal: p, ResetAccess: reset, Now: clk.Now()}); err != nil {
					return fmt.Errorf("recover: grant super-admin: %w", err)
				}
				if reset {
					_ = st.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
						At:        clk.Now(),
						ActorKind: store.ActorSystem,
						ActorID:   "system",
						Action:    "principal.access_reset",
						Subject:   fmt.Sprintf("principal:%d", p.ID),
						Outcome:   store.OutcomeSuccess,
						Message:   "access reset by herold recover",
						Metadata:  removed,
					})
					if p.Flags.Has(store.PrincipalFlagTOTPEnabled) {
						fmt.Fprintf(w, "recover: the second factor of %s stays; --reset-totp clears it.\n", adminEmail)
					}
					fmt.Fprintf(w, "recover: a domain operator had access to %s; its sign-in links, shares and forwarding are removed.\n  new password: %s\n", adminEmail, password)
				}
				_ = st.Meta().AppendAuditLog(ctx, store.AuditLogEntry{
					At:        clk.Now(),
					ActorKind: store.ActorSystem,
					ActorID:   "system",
					Action:    "principal.super_admin.grant",
					Subject:   fmt.Sprintf("principal:%d", p.ID),
					Outcome:   store.OutcomeSuccess,
					Message:   "super-admin granted by herold recover",
				})
				fmt.Fprintf(w, "recover: %s is a super-admin\n", adminEmail)
				if !p.Flags.Has(store.PrincipalFlagTOTPEnabled) && !mintAPIKey {
					fmt.Fprintln(w, "the account has no TOTP; enrol it with a key from --mint-api-key before signing in as admin.")
				}
			}

			if mintAPIKey {
				keyPlain, keyHash, err := generateAPIKey()
				if err != nil {
					return fmt.Errorf("recover: generate api key: %w", err)
				}
				expires := clk.Now().Add(recoveryKeyTTL).UTC().Truncate(time.Second)
				if _, err := st.Meta().InsertAPIKey(ctx, store.APIKey{
					PrincipalID: p.ID,
					Hash:        keyHash,
					Name:        "recovery",
					OneShot:     true,
					ExpiresAt:   expires,
				}); err != nil {
					return fmt.Errorf("recover: insert api key: %w", err)
				}
				entry := store.AuditLogEntry{
					At:        clk.Now(),
					ActorKind: store.ActorSystem,
					ActorID:   "system",
					Action:    "apikey.recovery.create",
					Subject:   fmt.Sprintf("principal:%d", p.ID),
					Outcome:   store.OutcomeSuccess,
					Message:   "one-shot recovery API key minted by herold recover (re #24)",
				}
				_ = st.Meta().AppendAuditLog(ctx, entry)

				effectiveServerURL := serverURL
				if effectiveServerURL == "" {
					if derived, warns, ok := sysconfig.AdminRESTURL(cfg); ok {
						effectiveServerURL = derived
						for _, warn := range warns {
							fmt.Fprintf(cmd.ErrOrStderr(), "recover: warn: %s\n", warn)
						}
					}
				}
				fmt.Fprintln(w, "recover: one-shot recovery API key minted")
				fmt.Fprintf(w, "  email:   %s\n", adminEmail)
				fmt.Fprintf(w, "  api_key: %s\n", keyPlain)
				fmt.Fprintf(w, "the key is valid until %s and is consumed after the first successful TOTP confirm.\n",
					expires.Format(time.RFC3339))

				if saveCredentialsFlag {
					path, savedURL, err := saveCredentials(keyPlain, effectiveServerURL, cmd.ErrOrStderr())
					if err != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "recover: warn: could not save credentials: %v\n", err)
					} else {
						fmt.Fprintf(w, "credentials saved to %s\n", path)
						if savedURL != "" {
							fmt.Fprintf(w, "  server_url: %s\n", savedURL)
						}
					}
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&adminEmail, "email", "", "principal email address (required)")
	c.Flags().BoolVar(&resetTOTP, "reset-totp", false, "clear TOTP enrollment for the principal")
	c.Flags().BoolVar(&mintAPIKey, "mint-api-key", false, "mint a one-shot Bearer key for TOTP re-enrollment")
	c.Flags().BoolVar(&grantSuperAdmin, "grant-super-admin", false, "make the principal a super-admin")
	c.Flags().BoolVar(&saveCredentialsFlag, "save-credentials", true, "write the API key to ~/.herold/credentials.toml")
	c.Flags().StringVar(&serverURL, "server-url", "", "record this URL in the saved credentials file")
	return c
}
