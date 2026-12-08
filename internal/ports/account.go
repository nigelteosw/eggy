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
// Admin is the account's role, read from config at the same ingress. It is
// false everywhere else -- schedules, heartbeats, the agent runner -- so an
// unprompted turn never acts as an admin.
type Principal struct {
	AccountID string
	Admin     bool
}

// ErrAdminOnly is returned when an action needs the admin role and the
// principal does not hold it.
var ErrAdminOnly = errors.New("admin only")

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
