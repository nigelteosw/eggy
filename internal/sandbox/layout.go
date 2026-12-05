package sandbox

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
)

// This file is the one description of where the shared workspace keeps
// things. The terminal and the agent runner both build their paths here, and
// the confinement reads the same rules back from a path, so the three cannot
// drift apart.

// WorkspaceDir holds one directory per account under the data directory:
// <account>/{ws,home,tmp} for the account's terminals and working copies,
// and <account>/runs/<id>/ for its agent runs, all owned by the account's
// own uid. See docs/superpowers/specs/2026-11-20-shared-workspace-design.md.
const WorkspaceDir = "workspace"

// LegacyTerminalDir is where terminals lived before the shared workspace;
// MigrateLayout moves it once.
const LegacyTerminalDir = "terminal"

// runsDir is the account subdirectory holding its agent runs.
const runsDir = "runs"

// MirrorsDir holds the read-only repository mirrors under the data directory.
const MirrorsDir = "mirrors"

// mirrorsFor is the mirrors directory a workspace path may read: for an
// account directory or a run in one. Anything else reads no mirror.
func mirrorsFor(dir string) (string, bool) {
	dir = filepath.Clean(dir)
	if account, ok := AccountOf(dir); ok {
		dir = account
	}
	workspace := filepath.Dir(dir)
	if filepath.Base(workspace) != WorkspaceDir {
		return "", false
	}
	return filepath.Join(filepath.Dir(workspace), MirrorsDir), true
}

// AccountOf reports the account directory a run directory belongs to, when
// it is <data>/workspace/<account>/runs/<id>. It is a rule on the path
// alone, so the parent and the sandbox-exec child always agree on it.
func AccountOf(runDir string) (string, bool) {
	runDir = filepath.Clean(runDir)
	runs := filepath.Dir(runDir)
	account := filepath.Dir(runs)
	if filepath.Base(runs) != runsDir || filepath.Base(filepath.Dir(account)) != WorkspaceDir {
		return "", false
	}
	return account, true
}

// Workspace is the shared per-account workspace under one data directory.
// An account's directory is named by a keyed hash of its id, so the account
// ids stay out of paths every program in the container can see. Each
// account's programs run as its own uid, which is what keeps accounts apart;
// the unguessable name is defence in depth.
type Workspace struct {
	dataDir string
	key     []byte
}

// NewWorkspace describes the workspace under dataDir, naming account
// directories with key (the deployment's encryption key).
func NewWorkspace(dataDir, key string) (Workspace, error) {
	if key == "" {
		return Workspace{}, errors.New("workspace: needs the encryption key to name account directories")
	}
	return Workspace{dataDir: dataDir, key: []byte(key)}, nil
}

// Root is <data>/workspace, which holds every account's directory.
func (w Workspace) Root() string { return filepath.Join(w.dataDir, WorkspaceDir) }

// Mirrors is <data>/mirrors, the read-only repository mirrors.
func (w Workspace) Mirrors() string { return filepath.Join(w.dataDir, MirrorsDir) }

// Name is the account's directory name under Root: stable across restarts,
// and different for every key.
func (w Workspace) Name(account string) string {
	mac := hmac.New(sha256.New, w.key)
	// The label predates the shared workspace and stays, so existing
	// directories keep their names.
	mac.Write([]byte("eggy terminal directory\x00" + account))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

// Account is the account's directory.
func (w Workspace) Account(account string) string { return filepath.Join(w.Root(), w.Name(account)) }

// SpaceDir is a space's folder in an account directory: a configured
// repository's working copy, or a folder the owner made.
func SpaceDir(accountDir, name string) string { return filepath.Join(accountDir, "ws", name) }

// RunDir is an agent run's directory in an account directory.
func RunDir(accountDir, runID string) string { return filepath.Join(accountDir, runsDir, runID) }

// RunCheckout is the working tree of an agent run in an account directory.
func RunCheckout(accountDir, runID string) string {
	return filepath.Join(RunDir(accountDir, runID), "ws")
}
