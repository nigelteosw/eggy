package ports

import (
	"context"
	"errors"
	"strings"
)

// ErrNoPrincipal is returned when a private operation is attempted with no
// account on the context. Every private read and write fails closed on it:
// there is no default account, so a missing one is a bug in the caller, never
// a request on somebody's behalf.
var ErrNoPrincipal = errors.New("no account principal on context")

// Principal is who a request or turn is acting as. It is resolved once at a
// trusted ingress -- a verified browser session, a verified Telegram sender,
// the stored owner of a schedule -- and carried unchanged through the core.
// Nothing downstream may derive it from a JSON body, a URL, a tool argument
// or message text.
//
// Admin is the account's role, read from the live account directory at the
// same ingress. Every event through the dispatcher carries it, a scheduled
// turn included: a schedule runs as its owner, with the owner's real role.
// Contexts built elsewhere (the scheduler's own bookkeeping, heartbeats, the
// agent runner's worker) leave it false. What keeps an unprompted turn away
// from admin-only tools is not this flag but its allowlist
// (turns.ReadOnlyTools, turns.ScheduledTools), which names none of them.
type Principal struct {
	AccountID string
	Admin     bool
}

// ErrAdminOnly is returned when an action needs the admin role and the
// principal does not hold it.
var ErrAdminOnly = errors.New("admin only")

// JoinNames reads "a", "a or b", "a, b or c", and "" for none. It is the one
// spelling of a list of people to ask, shared by every refusal that names them.
func JoinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// AdminRefusal is the one wording for a person reaching something that needs
// the admin role, naming who can help: "That needs an Eggy admin: Nigel." The
// panel, chat commands and tools all answer with it.
func AdminRefusal(names []string) string {
	if len(names) == 0 {
		return "That needs an Eggy admin."
	}
	return "That needs an Eggy admin: " + JoinNames(names) + "."
}

// IsAdmin reports whether ctx carries an admin principal. No principal is not
// an admin: the role check fails closed like every ownership check.
func IsAdmin(ctx context.Context) bool {
	p, err := PrincipalFromContext(ctx)
	return err == nil && p.Admin
}

type principalKey struct{}

// WithPrincipal returns ctx carrying p.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// PrincipalFromContext returns the acting account or ErrNoPrincipal. A
// principal with an empty account ID counts as absent, so a zero value stored
// by mistake cannot become an account that owns nothing and reads everything.
func PrincipalFromContext(ctx context.Context) (Principal, error) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	if !ok || strings.TrimSpace(p.AccountID) == "" {
		return Principal{}, ErrNoPrincipal
	}
	return p, nil
}
