package agentrunner

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/nigelteosw/eggy/internal/config"
)

// mirrorName is what a repository's name must look like to name its mirror:
// one path element, no dots at the start.
var mirrorName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// mirrorLocks serializes fetches of one mirror, so two runs starting on the
// same repository do not fetch into it at once.
var mirrorLocks sync.Map

// WithMirrors keeps a bare mirror of each repository under root and clones
// runs from it. Only Mirror, as root, holds the token; nothing cloned from the
// mirror ever sees it. See the shared-workspace design.
func (w *Workspaces) WithMirrors(root string) *Workspaces {
	w.mirrors = root
	return w
}

// Mirror brings the repository's mirror up to date with cloneURL and returns
// its path: created by a bare clone the first time, then fetched. The URL is
// given on every fetch rather than read from the mirror's config, and hooks
// are disabled, so nothing stored in the mirror decides what root runs.
func (w *Workspaces) Mirror(ctx context.Context, name, cloneURL, token string) (string, error) {
	if !mirrorName.MatchString(name) {
		return "", fmt.Errorf("repository name %q cannot name a mirror", name)
	}
	lock, _ := mirrorLocks.LoadOrStore(name, &sync.Mutex{})
	lock.(*sync.Mutex).Lock()
	defer lock.(*sync.Mutex).Unlock()

	// Readable by every account (its working copies fetch from here),
	// writable by root alone.
	if err := os.MkdirAll(w.mirrors, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(w.mirrors, name+".git")
	home, err := os.MkdirTemp(w.root, ".mirror-home-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	env, cleanup, err := gitEnv(w.root, home, token)
	if err != nil {
		return "", err
	}
	defer cleanup()

	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		partial := path + ".partial"
		_ = os.RemoveAll(partial)
		if err := gitRun(ctx, env, "", token, "clone", "--bare", "--no-tags", cloneURL, partial); err != nil {
			_ = os.RemoveAll(partial)
			return "", err
		}
		if err := gitRun(ctx, env, partial, token, "config", "core.hooksPath", "/dev/null"); err != nil {
			return "", err
		}
		if err := os.Rename(partial, path); err != nil {
			return "", err
		}
		return path, nil
	} else if err != nil {
		return "", err
	}
	if err := gitRun(ctx, env, path, token, "-c", "core.hooksPath=/dev/null", "fetch", "--prune", "--no-tags", cloneURL, "+refs/heads/*:refs/heads/*"); err != nil {
		return "", err
	}
	return path, nil
}

// MirrorFor brings the configured repository name's mirror up to date with
// the calling account's GitHub token and returns its path. An account with no
// token still fetches, which works for a public repository.
func (s *Service) MirrorFor(ctx context.Context, name string) (string, error) {
	if s.opts.Workspaces.mirrors == "" {
		return "", errors.New("agent runner: no repository mirrors")
	}
	for _, repo := range s.opts.Repositories() {
		if repo.Name != name {
			continue
		}
		token, _, err := s.opts.Credentials.token(ctx)
		if err != nil {
			token = ""
		}
		path, err := s.opts.Workspaces.Mirror(ctx, repo.Name, repo.CloneURL, token)
		if err != nil {
			return "", explainMirrorError(repo, token != "", err)
		}
		return path, nil
	}
	return "", fmt.Errorf("%s is not a configured repository", name)
}

// githubRefusals are what git prints when GitHub will not let the token (or,
// with none, an anonymous request) read the repository. GitHub says "write
// access ... not granted" with a 403 even for a clone, when a token it
// accepts cannot reach the repository.
var githubRefusals = []string{
	"Write access to repository not granted",
	"returned error: 403",
	"Repository not found",
	"Authentication failed",
	"could not read Username",
	"Invalid username or token",
}

// explainMirrorError turns GitHub's refusal into what the owner can do about
// it: the mirror is fetched with their own token, and only they can change
// what it reaches. Any other failure is returned as it was.
func explainMirrorError(repo config.RepositoryConfig, hasToken bool, err error) error {
	refused := false
	for _, r := range githubRefusals {
		if strings.Contains(err.Error(), r) {
			refused = true
			break
		}
	}
	if !refused {
		return err
	}
	where := repo.Name
	owner, name, perr := ParseCloneURL(repo.CloneURL)
	if perr == nil {
		where = owner + "/" + name
	}
	const card = "My settings → GitHub token for Agent Runner"
	if !hasToken {
		return fmt.Errorf("GitHub would not share %s, and this account has no GitHub token connected. Connect one with read access to it under %s", where, card)
	}
	hint := "give it read access to that repository"
	if perr == nil {
		hint += fmt.Sprintf(" (a fine-grained token must have %s as its resource owner, and the organization may need to approve it)", owner)
	}
	return fmt.Errorf("GitHub refused %s to your GitHub token: %s, then save it again under %s", where, hint, card)
}

// RepositoryNames are the configured repositories, by name.
func (s *Service) RepositoryNames() []string {
	var out []string
	for _, repo := range s.opts.Repositories() {
		out = append(out, repo.Name)
	}
	return out
}
