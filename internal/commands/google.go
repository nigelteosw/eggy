package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/config"
)

// GoogleRuntime is the owner's half of the Google integration: one grant to
// start, finish, inspect, or discard. There is no per-product command because
// there is no per-product grant -- authorizing once covers every configured
// product, which is the difference that made this path worth building.
type GoogleRuntime interface {
	BeginLogin(ctx context.Context) (string, error)
	CompleteLogin(ctx context.Context, code, state string) error
	Status() (GoogleStatus, error)
	Logout() error
}

type GoogleStatus struct {
	Authorized bool
	Scopes     []string
	Expiry     time.Time
	// Email is the verified address the shared grant belongs to; empty until
	// a grant written before verification existed has been verified.
	Email string
	// ExpectedEmail is the configured Eggy identity, if any.
	ExpectedEmail string
	Generation    uint64
	// Callback is true for a Web client, whose login lands back on Eggy by
	// itself; false for a Desktop client, whose login is finished by paste.
	Callback bool
}

func (s *CommandService) googleCommand(ctx context.Context, args []string) (string, bool, error) {
	action := "status"
	if len(args) > 0 {
		action = args[0]
	}
	if (action == "status" || action == "logout") && len(args) > 1 {
		return "Usage: /google " + action, true, nil
	}
	// Status is everyone's; configuring, connecting and disconnecting the
	// shared identity is an admin's.
	if action == "set" || action == "login" || action == "logout" {
		if refusal, ok := s.requireAdmin(ctx); !ok {
			return refusal, true, nil
		}
	}
	// Configuration is reachable before the capability exists -- that is the
	// point of having it here. Everything else needs a running adapter, which
	// only a restart after a config write can produce.
	if action == "set" {
		return s.googleSet(args[1:])
	}
	if s.Google == nil {
		return "Google Workspace is not configured.\n\n" + googleUsage(), true, nil
	}
	switch action {
	case "status":
		return s.googleStatus()
	case "login":
		return s.googleLogin(ctx, args[1:])
	case "logout":
		if err := s.Google.Logout(); err != nil {
			return fmt.Sprintf("Could not sign out of Google: %v", err), true, nil
		}
		return "Signed out of Google. Run /google login to authorize again.", true, nil
	default:
		return googleUsage(), true, nil
	}
}

// googleLogin serves both client types. A Desktop client is the Hermes flow:
// the redirect is a loopback address nothing is listening on, so the browser
// fails to connect and the owner pastes the URL it failed on, and nothing has
// to be registered, reachable, or public. A Web client redirects to Eggy's own
// callback, which finishes the login, so the reply only says whose account to
// sign in as.
func (s *CommandService) googleLogin(ctx context.Context, args []string) (string, bool, error) {
	if len(args) > 1 {
		return "Usage: /google login [pasted redirect URL or code]", true, nil
	}
	if len(args) == 0 {
		authorizationURL, err := s.Google.BeginLogin(ctx)
		if err != nil {
			return fmt.Sprintf("Could not start the Google login: %v", err), true, nil
		}
		// A status read failure only costs the better wording: the paste
		// instructions below are still right for a Desktop client and
		// harmless for a Web one, whose callback finishes regardless.
		if status, err := s.Google.Status(); err == nil && status.Callback {
			account := "Eggy's own Google account"
			if status.ExpectedEmail != "" {
				account = status.ExpectedEmail
			}
			return strings.Join([]string{
				"Authorize Google here:",
				authorizationURL,
				"",
				"Sign in as " + account + ". Google returns you to Eggy and the connection finishes by itself.",
			}, "\n"), true, nil
		}
		return strings.Join([]string{
			"Authorize Google here:",
			authorizationURL,
			"",
			"The browser will fail to load the page it lands on — that is expected, nothing is listening there.",
			"Copy that failed page's address and send:",
			"/google login <paste the whole URL>",
		}, "\n"), true, nil
	}
	code, state, _, err := parseOAuthRedirect(args[0])
	if err != nil {
		return fmt.Sprintf("Could not finish the Google login: %v", err), true, nil
	}
	if err := s.Google.CompleteLogin(ctx, code, state); err != nil {
		return fmt.Sprintf("Could not finish the Google login: %v", err), true, nil
	}
	return "Authorized Google. Its tools are available on the next turn.", true, nil
}

func (s *CommandService) googleStatus() (string, bool, error) {
	status, err := s.Google.Status()
	if err != nil {
		return fmt.Sprintf("Could not read Google status: %v", err), true, nil
	}
	if !status.Authorized {
		return "**Google** — not authorized\nRun /google login", true, nil
	}
	lines := []string{"**Google** — authorized"}
	switch {
	case status.Email != "":
		// One grant, every user: say so where the connection is described,
		// so nobody mistakes Eggy's mailbox for a private one.
		lines = append(lines, "connected as "+status.Email+" (shared with all Eggy users)")
		if status.ExpectedEmail != "" && status.Email != status.ExpectedEmail {
			lines = append(lines, "⚠ expected "+status.ExpectedEmail+"; reconnect as Eggy")
		}
	case status.ExpectedEmail != "":
		lines = append(lines, "identity not yet verified; expected "+status.ExpectedEmail)
	}
	if !status.Expiry.IsZero() {
		// The access token's expiry, not the grant's. Saying so avoids a weekly
		// panic about a token that renews itself every hour.
		lines = append(lines, "access token renews at "+status.Expiry.UTC().Format(time.RFC3339))
	}
	if len(status.Scopes) > 0 {
		lines = append(lines, "granted scopes:\n"+strings.Join(status.Scopes, "\n"))
	}
	return strings.Join(lines, "\n"), true, nil
}

// googleSet is why an owner holding a phone can set this up at all. It writes
// through the same internal/config helper the web panel calls, under the same
// lock and the same validation -- one administration authority, two views onto
// it, exactly as /mcp add does.
func (s *CommandService) googleSet(args []string) (string, bool, error) {
	if s.ConfigPath == "" {
		return "Google configuration is unavailable.", true, nil
	}
	if len(args) == 0 {
		return googleSetUsage, true, nil
	}
	values, ok := namedArguments(args)
	if !ok {
		return "Arguments are key=value pairs. " + googleSetUsage, true, nil
	}
	input, err := values.GoogleInput()
	if err != nil {
		return fieldErrorReply(err, googleSetUsage), true, nil
	}
	if err := config.SetGoogle(s.ConfigPath, input); err != nil {
		if errors.Is(err, config.ErrGoogleIdentityRequired) {
			return "Not saved: name my own Workspace address, the only account my Google connection may belong to. Add expected_email=eggy@yourdomain to the same command.", true, nil
		}
		return fmt.Sprintf("Could not save Google configuration: %v", err), true, nil
	}
	message := "Saved Google Workspace. " + restartNotice
	if input.ClientSecretEnv != "" {
		message += fmt.Sprintf("\nSet %s in the deployment's environment — Eggy reads the client secret from there, never from chat.", input.ClientSecretEnv)
	}
	if input.Enabled {
		message += "\nThen run /google login to authorize it."
	}
	return message, true, nil
}

const googleSetUsage = "/google set client_id=<desktop client id> [client_secret_env=VAR] " +
	"[expected_email=<Eggy's Workspace address>] [products=calendar,gmail,drive,docs,sheets,contacts] [enabled=true|false]"

func googleUsage() string {
	return strings.Join([]string{
		"Usage:",
		"/google — whether Google is authorized, and with which scopes",
		googleSetUsage,
		"/google login — start authorization and return the URL to approve",
		"/google login <pasted redirect URL or code> — finish it",
		"/google logout — discard the stored grant",
		"",
		"The OAuth client must be a Desktop app client. A Web application client cannot authorize this way.",
	}, "\n")
}
