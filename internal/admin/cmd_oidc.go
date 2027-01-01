package admin

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func newOIDCCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "oidc",
		Short: "external OIDC provider management",
	}
	prov := &cobra.Command{
		Use:   "provider",
		Short: "OIDC provider CRUD",
	}
	c.AddCommand(prov)

	addCmd := &cobra.Command{
		Use:   "add <name>",
		Short: "register a new OIDC provider",
		Long: "Register an external OpenID Connect provider for per-user sign-in and\n" +
			"account linking. The provider must allow the redirect URI\n" +
			"<public_base_url>/api/v1/oidc/callback. Pass the client secret as a\n" +
			"reference with --client-secret-ref (\"file:/path\" or \"$VAR\", resolved\n" +
			"by the server) so the provider keeps working across restarts.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			issuer, _ := cmd.Flags().GetString("issuer")
			clientID, _ := cmd.Flags().GetString("client-id")
			clientSecret, _ := cmd.Flags().GetString("client-secret")
			clientSecretRef, _ := cmd.Flags().GetString("client-secret-ref")
			redirectURL, _ := cmd.Flags().GetString("redirect-url")
			scopes, _ := cmd.Flags().GetStringSlice("scopes")
			if (clientSecret == "") == (clientSecretRef == "") {
				return errors.New("oidc provider add: exactly one of --client-secret-ref or --client-secret is required")
			}
			body := map[string]any{
				"name":      args[0],
				"issuer":    issuer,
				"client_id": clientID,
			}
			if clientSecretRef != "" {
				body["client_secret_ref"] = clientSecretRef
			} else {
				body["client_secret"] = clientSecret
			}
			if redirectURL != "" {
				body["redirect_url"] = redirectURL
			}
			if len(scopes) > 0 {
				body["scopes"] = scopes
			}
			if v, _ := cmd.Flags().GetBool("second-factor"); v {
				body["second_factor"] = true
			}
			if v, _ := cmd.Flags().GetStringSlice("second-factor-amr"); len(v) > 0 {
				body["second_factor_amr"] = v
			}
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			err = client.do(cmd.Context(), "POST", "/api/v1/oidc/providers", body, nil)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			writeLine(cmd.OutOrStdout(), g, "provider added: "+args[0])
			return nil
		},
	}
	addCmd.Flags().String("issuer", "", "OIDC issuer URL (discovery at <issuer>/.well-known/openid-configuration)")
	addCmd.Flags().String("client-id", "", "OAuth2 client ID")
	addCmd.Flags().String("client-secret-ref", "", "client secret reference resolved by the server: \"file:/path\" or \"$VAR\"")
	addCmd.Flags().String("client-secret", "", "OAuth2 client secret (held in server memory only; lost on restart)")
	addCmd.Flags().String("redirect-url", "", "redirect URI for flows started through the API without one")
	addCmd.Flags().StringSlice("scopes", nil, "OAuth2 scopes in addition to openid (e.g. email,profile)")
	addCmd.Flags().Bool("second-factor", false, "sign-ins and step-ups at this provider count as a second factor")
	addCmd.Flags().StringSlice("second-factor-amr", nil, "accepted amr values (default phr, a passkey)")
	_ = addCmd.MarkFlagRequired("issuer")
	_ = addCmd.MarkFlagRequired("client-id")
	prov.AddCommand(addCmd)

	prov.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "list OIDC providers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			var out map[string]any
			err = client.do(cmd.Context(), "GET", "/api/v1/oidc/providers", nil, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeOIDCProviderListHuman(cmd.OutOrStdout(), out)
		},
	})
	prov.AddCommand(&cobra.Command{
		Use:   "remove <name-or-id>",
		Short: "remove an OIDC provider",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			err = client.do(cmd.Context(), "DELETE", "/api/v1/oidc/providers/"+args[0], nil, nil)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			writeLine(cmd.OutOrStdout(), g, "provider removed: "+args[0])
			return nil
		},
	})

	prov.AddCommand(&cobra.Command{
		Use:   "show <id-or-name>",
		Short: "show one OIDC provider's configuration (secret omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			var out map[string]any
			err = client.do(cmd.Context(), "GET", "/api/v1/oidc/providers/"+args[0], nil, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeOIDCProviderHuman(cmd.OutOrStdout(), out)
		},
	})

	updCmd := &cobra.Command{
		Use:   "update <id-or-name>",
		Short: "update mutable provider fields (the second-factor setting)",
		Long: "--second-factor makes sign-ins and step-ups at the provider count as a\n" +
			"second factor (superadmin only): a linked account confirms admin rights\n" +
			"and sensitive changes there in place of a TOTP code.\n" +
			"--second-factor=false switches it off. --second-factor-amr names the\n" +
			"accepted amr values of the ID token; the default is phr (a passkey).",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			body := map[string]any{}
			if cmd.Flags().Changed("client-secret-env") {
				v, _ := cmd.Flags().GetString("client-secret-env")
				body["client_secret_env"] = v
			}
			if cmd.Flags().Changed("second-factor") {
				v, _ := cmd.Flags().GetBool("second-factor")
				body["second_factor"] = v
			}
			if cmd.Flags().Changed("second-factor-amr") {
				v, _ := cmd.Flags().GetStringSlice("second-factor-amr")
				body["second_factor_amr"] = v
			}
			if len(body) == 0 {
				return errors.New("oidc provider update: one of --second-factor, --second-factor-amr, --client-secret-env is required")
			}
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			var out map[string]any
			err = client.do(cmd.Context(), "PATCH", "/api/v1/oidc/providers/"+args[0], body, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeOIDCProviderHuman(cmd.OutOrStdout(), out)
		},
	}
	updCmd.Flags().String("client-secret-env", "", "name of the environment variable holding the new client secret")
	updCmd.Flags().Bool("second-factor", false, "sign-ins and step-ups at this provider count as a second factor")
	updCmd.Flags().StringSlice("second-factor-amr", nil, "accepted amr values (default phr, a passkey)")
	prov.AddCommand(updCmd)

	// External-IdP claim-to-grant mapping (epic #188, REQ-AC-60..70): the
	// per-provider authz_trusted flag, the authorization-claim allowlist,
	// and mapping-rule CRUD. See docs/design/server/requirements/07-access-control.md.
	trustCmd := &cobra.Command{
		Use:   "trust <name-or-id>",
		Short: "flag a provider authz_trusted (superadmin only, REQ-AC-66)",
		Long: "Claim-to-grant mapping is inert for a provider until a server:superadmin\n" +
			"explicitly flags it authz_trusted. A provider usable for login is not\n" +
			"thereby usable to confer grants (REQ-AC-66). Pass --untrust to revert.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			untrust, _ := cmd.Flags().GetBool("untrust")
			body := map[string]any{"authz_trusted": !untrust}
			var out map[string]any
			err = client.do(cmd.Context(), "PUT", "/api/v1/oidc/providers/"+args[0]+"/authz-trusted", body, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeOIDCProviderHuman(cmd.OutOrStdout(), out)
		},
	}
	trustCmd.Flags().Bool("untrust", false, "clear authz_trusted instead of setting it")
	prov.AddCommand(trustCmd)

	allowlistCmd := &cobra.Command{
		Use:   "claim-allowlist",
		Short: "manage a provider's authorization-claim allowlist (REQ-AC-67)",
	}
	c.AddCommand(allowlistCmd)
	allowlistCmd.AddCommand(&cobra.Command{
		Use:   "list <provider>",
		Short: "list a provider's allowlisted claims",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			var out map[string]any
			err = client.do(cmd.Context(), "GET", "/api/v1/oidc/providers/"+args[0]+"/claim-allowlist", nil, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeClaimAllowlistHuman(cmd.OutOrStdout(), out)
		},
	})
	allowlistCmd.AddCommand(&cobra.Command{
		Use:   "add <provider> <claim>",
		Short: "add a claim to a provider's allowlist",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			body := map[string]any{"claim": args[1]}
			err = client.do(cmd.Context(), "POST", "/api/v1/oidc/providers/"+args[0]+"/claim-allowlist", body, nil)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			writeLine(cmd.OutOrStdout(), g, "claim allowlisted: "+args[0]+" -> "+args[1])
			return nil
		},
	})
	allowlistCmd.AddCommand(&cobra.Command{
		Use:   "remove <provider> <claim>",
		Short: "remove a claim from a provider's allowlist",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			err = client.do(cmd.Context(), "DELETE", "/api/v1/oidc/providers/"+args[0]+"/claim-allowlist/"+args[1], nil, nil)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			writeLine(cmd.OutOrStdout(), g, "claim removed from allowlist: "+args[0]+" -> "+args[1])
			return nil
		},
	})

	ruleCmd := &cobra.Command{
		Use:   "claim-mapping-rule",
		Short: "manage a provider's claim-to-grant mapping rules (REQ-AC-60)",
	}
	c.AddCommand(ruleCmd)
	ruleCmd.AddCommand(&cobra.Command{
		Use:   "list <provider>",
		Short: "list a provider's claim-mapping rules",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			var out map[string]any
			err = client.do(cmd.Context(), "GET", "/api/v1/oidc/providers/"+args[0]+"/claim-mapping-rules", nil, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeClaimMappingRuleListHuman(cmd.OutOrStdout(), out)
		},
	})
	addRuleCmd := &cobra.Command{
		Use:   "add <provider>",
		Short: "author a new claim-mapping rule (bounded by the caller's own delegable authority, REQ-AC-64)",
		Long: "Adds a rule that, on a future OIDC login against <provider>, maps a claim\n" +
			"match onto a grant. The caller must currently hold delegable authority\n" +
			"(owner/superadmin) over the named resource -- you cannot author a rule\n" +
			"granting access to a domain or list you do not own (REQ-AC-64). resource-kind\n" +
			"\"server\" is always refused: server:superadmin is never IdP-derivable.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			claim, _ := cmd.Flags().GetString("claim")
			matchValue, _ := cmd.Flags().GetString("match-value")
			resourceKind, _ := cmd.Flags().GetString("resource-kind")
			resourceID, _ := cmd.Flags().GetString("resource-id")
			level, _ := cmd.Flags().GetString("level")
			body := map[string]any{
				"claim":         claim,
				"match_value":   matchValue,
				"resource_kind": resourceKind,
				"resource_id":   resourceID,
				"level":         level,
			}
			var out map[string]any
			err = client.do(cmd.Context(), "POST", "/api/v1/oidc/providers/"+args[0]+"/claim-mapping-rules", body, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeClaimMappingRuleHuman(cmd.OutOrStdout(), out)
		},
	}
	addRuleCmd.Flags().String("claim", "", "claim name to inspect, e.g. \"groups\" (must be on the provider's allowlist)")
	addRuleCmd.Flags().String("match-value", "", "string the claim's value must contain (array) or equal (scalar)")
	addRuleCmd.Flags().String("resource-kind", "", "domain | list | mailbox (never server, REQ-AC-64)")
	addRuleCmd.Flags().String("resource-id", "", "domain name / list id / mailbox id")
	addRuleCmd.Flags().String("level", "", "grant level to confer when the rule matches, e.g. operator, owner, moderator, read, write, admin")
	_ = addRuleCmd.MarkFlagRequired("claim")
	_ = addRuleCmd.MarkFlagRequired("match-value")
	_ = addRuleCmd.MarkFlagRequired("resource-kind")
	_ = addRuleCmd.MarkFlagRequired("resource-id")
	_ = addRuleCmd.MarkFlagRequired("level")
	ruleCmd.AddCommand(addRuleCmd)
	ruleCmd.AddCommand(&cobra.Command{
		Use:   "remove <provider> <rule-id>",
		Short: "remove a claim-mapping rule (author, a current resource-authority holder, or superadmin)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			err = client.do(cmd.Context(), "DELETE", "/api/v1/oidc/providers/"+args[0]+"/claim-mapping-rules/"+args[1], nil, nil)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			writeLine(cmd.OutOrStdout(), g, "claim-mapping rule removed: "+args[1])
			return nil
		},
	})

	c.AddCommand(&cobra.Command{
		Use:   "link-list <principal-email>",
		Short: "list a principal's external OIDC link mappings",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			pid, err := resolvePrincipalID(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			var out map[string]any
			err = client.do(cmd.Context(), "GET", "/api/v1/principals/"+pid+"/oidc-links", nil, &out)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			if g.jsonOut || !isTerminal(cmd.OutOrStdout()) {
				return writeResult(cmd.OutOrStdout(), g, out)
			}
			return writeOIDCLinkListHuman(cmd.OutOrStdout(), out)
		},
	})

	c.AddCommand(&cobra.Command{
		Use:   "link-delete <principal-email> <provider-name>",
		Short: "remove one external-sub link from a principal",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			g := globals(cmd.Context())
			client, err := clientFromGlobals(g)
			if err != nil {
				return err
			}
			pid, err := resolvePrincipalID(cmd.Context(), client, args[0])
			if err != nil {
				return err
			}
			err = client.do(cmd.Context(), "DELETE", "/api/v1/principals/"+pid+"/oidc-links/"+args[1], nil, nil)
			if err != nil {
				return wrapPendingRESTError(err)
			}
			writeLine(cmd.OutOrStdout(), g, "oidc link removed: "+args[0]+" -> "+args[1])
			return nil
		},
	})
	return c
}

// resolvePrincipalID accepts either a numeric principal id or a canonical
// email and resolves it to the numeric id by listing principals through
// the admin REST API. Numeric ids are returned verbatim.
func resolvePrincipalID(ctx context.Context, client *Client, ref string) (string, error) {
	if ref == "" {
		return "", errors.New("principal reference required")
	}
	if _, err := strconv.ParseUint(ref, 10, 64); err == nil {
		return ref, nil
	}
	// List principals (the admin REST does not expose a by-email lookup
	// endpoint in Phase 1; we scan the first page, which is enough for the
	// 'list members of a small operator team' case the CLI is built for).
	var out struct {
		Items []struct {
			ID             uint64 `json:"id"`
			CanonicalEmail string `json:"canonical_email"`
		} `json:"items"`
	}
	if err := client.do(ctx, "GET", "/api/v1/principals?limit=1000", nil, &out); err != nil {
		return "", fmt.Errorf("resolve principal %q: %w", ref, err)
	}
	target := strings.ToLower(strings.TrimSpace(ref))
	for _, p := range out.Items {
		if strings.EqualFold(p.CanonicalEmail, target) {
			return strconv.FormatUint(p.ID, 10), nil
		}
	}
	return "", fmt.Errorf("principal %q not found", ref)
}
