//go:build linux

package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Limits the sandbox enforces on every command. They are constants, not
// config: a run's cost ceiling is part of what the owner agreed to.
const (
	defaultCommandTimeout = 5 * time.Minute
	// outputTailBytes is how much of a command's output the model reads: the
	// end, kept under the core's bound on one tool result so it is never cut
	// from its start. maxFullOutput bounds the copy kept in the run directory.
	outputTailBytes = 40 << 10
	maxFullOutput   = 8 << 20
)

// envFor is the environment for a mode.
func envFor(dir string, terminal bool) []string {
	if terminal {
		return terminalEnv(dir)
	}
	return runEnv(dir)
}

// newProbeID is a random suffix for the probe's scratch directory.
func newProbeID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Landlock rule types and the net-port attribute, from include/uapi/linux/landlock.h.
// x/sys defines the access flags but not these two rule kinds.
const (
	landlockRulePathBeneath = 1
	landlockRuleNetPort     = 2
)

type landlockNetPortAttr struct {
	AllowedAccess uint64
	Port          uint64
}

// minLandlockABI is the lowest ABI the sandbox accepts. ABI 6 is the one that
// covers the net and signal/socket scoping the design relies on; an older
// kernel is refused rather than confined less than the spec promises.
const minLandlockABI = 6

// The filesystem rights a rule may grant, and the subset a read-only tree needs.
const (
	fsReadExec = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fsAll      = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR |
		unix.LANDLOCK_ACCESS_FS_MAKE_REG | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM | unix.LANDLOCK_ACCESS_FS_REFER |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
)

// readOnlyTrees are the system paths a command may read and execute: the
// base system and the toolchains the image bakes in.
var readOnlyTrees = []string{"/usr", "/bin", "/lib", "/lib64", "/etc", "/usr/local/go", "/usr/local/node", "/proc/self"}

// writableDevices are the only device nodes a command may write.
var writableDevices = []string{"/dev/null"}

// Terminal mode adds what a pseudo-terminal needs and nothing else: the
// randomness devices herdr-core reads at startup, and the pty multiplexer, the
// pty slaves and the controlling terminal, which a holder opens, writes and
// sets modes on. Paths, ports and signals stay as for a command.
var (
	terminalReadDevices = []string{"/dev/urandom", "/dev/random", "/dev/zero"}
	terminalPTYDevices  = []string{"/dev/ptmx", "/dev/tty", "/dev/pts"}
)

// ptyRights are what a holder needs on a pty device: open it for read and
// write, and the terminal ioctls (window size, modes).
const ptyRights = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV

// webPorts are the only TCP ports a command may connect to: dependency
// downloads over HTTPS and HTTP. Binding is not granted at all.
var webPorts = []uint64{443, 80}

// Sandbox runs commands as the coder user, confined by Landlock.
type Sandbox struct {
	coderUID uint32
	coderGID uint32
	self     string
}

// New looks up the coder account and records this executable, which
// the sandbox-exec entry point re-runs as.
func New() (*Sandbox, error) {
	u, err := user.Lookup("coder")
	if err != nil {
		return nil, fmt.Errorf("sandbox: %w", err)
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(u.Gid, 10, 32)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return &Sandbox{coderUID: uint32(uid), coderGID: uint32(gid), self: self}, nil
}

// PrepareRunDir creates a run's directories. Only ws/, home/ and tmp/ belong
// to coder. The run directory itself stays root-owned and untraversable for
// writing, so coder cannot rename or replace the subtrees, and the publisher's
// own checkout, which sits beside them, is never handed to the agent.
func (s *Sandbox) PrepareRunDir(runDir string) error {
	if err := MakeRunDirs(runDir); err != nil {
		return err
	}
	if err := os.Chmod(runDir, 0o711); err != nil {
		return err
	}
	uid, gid, err := s.ownerFor(runDir)
	if err != nil {
		return err
	}
	for _, sub := range agentWritable {
		if err := chownTree(filepath.Join(runDir, sub), uid, gid); err != nil {
			return err
		}
	}
	return nil
}

// agentWritable are the only parts of a run directory coder may touch.
var agentWritable = []string{"ws", "home", "tmp"}

// ownerFor is who a run directory's commands run as: the owning account's
// uid for a run in the shared workspace, coder for any other.
func (s *Sandbox) ownerFor(runDir string) (uint32, uint32, error) {
	if account, ok := AccountOf(runDir); ok {
		uid, err := terminalOwner(account)
		return uid, uid, err
	}
	return s.coderUID, s.coderGID, nil
}

// chownTree gives uid every entry under root, and leaves root's parent alone.
// It is only for trees no sandboxed program is running in yet.
func chownTree(root string, uid, gid uint32) error {
	return filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, int(uid), int(gid))
	})
}

// Run executes spec.Argv as coder inside spec.RunDir, through the sandbox-exec
// entry point. The command runs in its own process group, which is killed on
// timeout, and its output is capped.
func (s *Sandbox) Run(ctx context.Context, spec Spec) (Result, error) {
	return s.run(ctx, spec, false)
}

func (s *Sandbox) run(ctx context.Context, spec Spec, terminal bool) (Result, error) {
	if err := validRunDir(spec.RunDir); err != nil {
		return Result{}, err
	}
	if len(spec.Argv) == 0 {
		return Result{}, errors.New("sandbox: empty command")
	}
	timeout, capBytes := spec.Timeout, spec.OutputCap
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}
	if capBytes <= 0 {
		capBytes = outputTailBytes
	}
	uid, gid, err := s.ownerFor(spec.RunDir)
	if err != nil {
		return Result{}, err
	}
	cmd := s.command(spec.RunDir, terminal, spec.Argv, uid, gid)
	var fullFile io.Writer
	var fullPath string
	if spec.FullOutputDir != "" {
		f, err := os.CreateTemp(spec.FullOutputDir, "output-*.log")
		if err != nil {
			return Result{}, fmt.Errorf("sandbox: output file: %w", err)
		}
		defer f.Close()
		// The command runs as the coder user and reads this file back with its own
		// shell, so the file is handed to that user; the parent does the writing.
		if err := f.Chown(int(s.coderUID), int(s.coderGID)); err != nil {
			_ = os.Remove(f.Name())
			return Result{}, fmt.Errorf("sandbox: output file owner: %w", err)
		}
		fullFile, fullPath = f, f.Name()
	}
	out := NewOutputTail(capBytes, fullFile, maxFullOutput)
	// The command writes into a pipe this process owns, not an io.Writer that
	// exec copies into: with a writer, Wait also waits for every holder of the
	// pipe to close it, so a backgrounded child kept Wait, and the group kill
	// after it, waiting until the child had done what it liked.
	reader, writer, err := os.Pipe()
	if err != nil {
		return Result{}, fmt.Errorf("sandbox: pipe: %w", err)
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err := cmd.Start(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return Result{}, fmt.Errorf("sandbox: start: %w", err)
	}
	_ = writer.Close()
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(out, reader)
		_ = reader.Close()
		close(copied)
	}()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	done := make(chan struct{})
	var timedOut bool
	var mu sync.Mutex
	go func() {
		select {
		case <-ctx.Done():
			mu.Lock()
			timedOut = true
			mu.Unlock()
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		case <-done:
		}
	}()
	waitErr := cmd.Wait()
	close(done)
	// The leader exiting does not end its group: a backgrounded child keeps
	// running and could keep writing into the workspace while the publisher
	// reads it. Nothing may outlive the command, so the whole group goes.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	// With the group gone the pipe's last writer is closed, so the copy ends.
	<-copied
	mu.Lock()
	didTimeOut := timedOut
	mu.Unlock()
	text, truncated := out.result()
	result := Result{
		Output:               text,
		Truncated:            truncated,
		TimedOut:             didTimeOut,
		ExitCode:             -1,
		FullOutputPath:       fullPath,
		FullOutputIncomplete: fullPath != "" && !out.complete(),
	}
	if cmd.ProcessState != nil {
		result.ExitCode = cmd.ProcessState.ExitCode()
	}
	if waitErr != nil && cmd.ProcessState == nil {
		return result, fmt.Errorf("sandbox: wait: %w", waitErr)
	}
	return result, nil
}

// command builds the sandbox-exec invocation for argv in dir, as uid:gid, in
// its own process group. It is not started.
func (s *Sandbox) command(dir string, terminal bool, argv []string, uid, gid uint32) *exec.Cmd {
	args := []string{"sandbox-exec"}
	if terminal {
		args = append(args, terminalFlag)
	}
	args = append(append(args, dir, "--"), argv...)
	cmd := exec.Command(s.self, args...)
	cmd.Dir = filepath.Join(dir, "ws")
	cmd.Env = envFor(dir, terminal)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:    true,
		Credential: &syscall.Credential{Uid: uid, Gid: gid},
	}
	return cmd
}

// Probe proves the sandbox works before any command is trusted with it. The
// exec check must succeed, which proves sandbox-exec ran at all. Each denial
// check must fail with an ordinary error, not with the entry point's own
// failure code, so a broken sandbox can never pass as a working one.
func (s *Sandbox) Probe(ctx context.Context, dataDir string, eggyPort int) error {
	return s.probe(ctx, dataDir, eggyPort, false)
}

// ProbeTerminal proves terminal mode the same way: it opens what a terminal
// needs and denies exactly what a command is denied. It is separate from
// Probe so a terminal-only failure never withholds the agent runner's bash,
// and a deployment without terminals never pays for it.
func (s *Sandbox) ProbeTerminal(ctx context.Context, dataDir string, eggyPort int) error {
	return s.probe(ctx, dataDir, eggyPort, true)
}

func (s *Sandbox) probe(ctx context.Context, dataDir string, eggyPort int, terminal bool) error {
	id, err := newProbeID()
	if err != nil {
		return err
	}
	runDir := filepath.Join(dataDir, "agent-runs", ".probe-"+id)
	if err := s.PrepareRunDir(runDir); err != nil {
		return fmt.Errorf("sandbox probe: prepare: %w", err)
	}
	defer os.RemoveAll(runDir)

	// A root-only file that exists, so reading it can only fail because of the
	// sandbox, not because it is missing.
	secret := filepath.Join(dataDir, ".probe-secret-"+id)
	if err := os.WriteFile(secret, []byte("probe"), 0o600); err != nil {
		return fmt.Errorf("sandbox probe: write secret: %w", err)
	}
	defer os.Remove(secret)
	outside := filepath.Join(dataDir, ".probe-write-"+id)
	defer os.Remove(outside)

	checks := []struct {
		name string
		argv []string
		want string // "ok" needs exit 0; "denied" needs a plain non-zero exit
	}{
		// A pipeline forks: RLIMIT_NPROC is counted per uid across the whole host,
		// so a uid other tenants share can leave a command unable to fork at all.
		{"exec and fork", []string{"sh", "-c", "true | true"}, "ok"},
		{"read root-only file", []string{"cat", secret}, "denied"},
		{"write outside run", []string{"sh", "-c", "touch " + outside}, "denied"},
		{"connect to eggy port", []string{"bash", "-c", fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d", eggyPort)}, "denied"},
		{"signal eggyd", []string{"sh", "-c", fmt.Sprintf("kill -0 %d", os.Getpid())}, "denied"},
	}
	mode := ""
	if terminal {
		// What a terminal needs, before proving it is denied the same.
		checks[0].argv = []string{"bash", "-c", "exec 3<>/dev/ptmx && head -c1 /dev/urandom >/dev/null"}
		mode = "terminal "
	}
	for _, check := range checks {
		result, err := s.run(ctx, Spec{RunDir: runDir, Argv: check.argv, Timeout: 30 * time.Second}, terminal)
		if err != nil {
			return fmt.Errorf("sandbox probe: %s%s: %w", mode, check.name, err)
		}
		switch check.want {
		case "ok":
			if result.ExitCode != 0 {
				return fmt.Errorf("sandbox probe: %s%s: exit %d: %s", mode, check.name, result.ExitCode, result.Output)
			}
		case "denied":
			if result.ExitCode == 0 || result.ExitCode == sandboxExecExitFailed || result.TimedOut {
				return fmt.Errorf("sandbox probe: %s%s was not denied (exit %d)", mode, check.name, result.ExitCode)
			}
		}
	}
	return nil
}

// LockDataDir makes everything under dataDir root-only, except that the run
// directories stay private to coder. It runs at boot, before any run exists,
// and only when eggyd is root.
func (s *Sandbox) LockDataDir(dataDir string) error {
	if os.Geteuid() != 0 {
		return errors.New("sandbox: locking the data directory needs root")
	}
	if err := os.Chmod(dataDir, 0o711); err != nil {
		return err
	}
	runs := filepath.Join(dataDir, "agent-runs")
	if err := os.MkdirAll(runs, 0o711); err != nil {
		return err
	}
	// Made here, traversable, rather than on first use: a directory created
	// later by a MkdirAll would leave its parent 0700 and root's, and no
	// account could reach its own directory below it.
	terminal := filepath.Join(dataDir, WorkspaceDir)
	if err := os.MkdirAll(terminal, 0o711); err != nil {
		return err
	}
	return filepath.WalkDir(dataDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dataDir {
			return nil
		}
		if path == runs {
			return os.Chmod(runs, 0o711)
		}
		if path == terminal {
			if err := os.Lchown(path, 0, 0); err != nil {
				return err
			}
			return os.Chmod(path, 0o711)
		}
		if Within(path, terminal) {
			// <workspace>/<account>/{ws,home,tmp} and
			// <workspace>/<account>/runs/<id>/{ws,home,tmp,publish...}. The
			// account, runs and run directories are root's and traversable;
			// the subtrees an account owns are never walked: their programs
			// outlive restarts and may be running now, and a chown walk over a
			// tree a running program controls can be raced through a symlink.
			// The publisher's own directories in a run are root's, as ever.
			rel, err := filepath.Rel(terminal, path)
			if err != nil {
				return err
			}
			parts := strings.Split(rel, string(filepath.Separator))
			switch {
			case len(parts) == 1 && entry.IsDir():
				if err := os.Lchown(path, 0, 0); err != nil {
					return err
				}
				return os.Chmod(path, 0o711)
			case len(parts) == 2 && entry.IsDir() && slices.Contains(agentWritable, parts[1]):
				return fs.SkipDir
			case (len(parts) == 2 && parts[1] == runsDir || len(parts) == 3 && parts[1] == runsDir) && entry.IsDir():
				if err := os.Lchown(path, 0, 0); err != nil {
					return err
				}
				return os.Chmod(path, 0o711)
			case len(parts) == 4 && parts[1] == runsDir && entry.IsDir() && slices.Contains(agentWritable, parts[3]):
				return fs.SkipDir
			}
			return os.Lchown(path, 0, 0)
		}
		if mirrors := filepath.Join(dataDir, MirrorsDir); Within(path, mirrors) {
			// Root writes the mirrors; every account reads them.
			if err := os.Lchown(path, 0, 0); err != nil {
				return err
			}
			if entry.IsDir() {
				return os.Chmod(path, 0o755)
			}
			if entry.Type().IsRegular() {
				return os.Chmod(path, 0o644)
			}
			return nil
		}
		if Within(path, runs) {
			// Inside a run, only the agent's own subtrees go to coder; the run
			// directory and the publisher's checkout stay root-owned. Interrupted
			// runs keep their workspaces across restarts.
			rel, err := filepath.Rel(runs, path)
			if err != nil {
				return err
			}
			parts := strings.Split(rel, string(filepath.Separator))
			if len(parts) == 1 {
				return os.Lchown(path, 0, 0)
			}
			if len(parts) == 2 && slices.Contains(agentWritable, parts[1]) && entry.IsDir() {
				return chownTree(path, s.coderUID, s.coderGID)
			}
			if len(parts) > 2 && slices.Contains(agentWritable, parts[1]) {
				return nil // already handed to coder by its parent's chownTree
			}
			return os.Lchown(path, 0, 0)
		}
		if err := os.Lchown(path, 0, 0); err != nil {
			return err
		}
		if entry.IsDir() {
			return os.Chmod(path, 0o700)
		}
		if entry.Type().IsRegular() {
			return os.Chmod(path, 0o600)
		}
		return nil
	})
}

// ExecMain is the sandbox-exec entry point, run inside the child
// process as coder. It confines itself and then replaces itself with the
// command. Any failure exits 125 before the command could run unconfined.
func ExecMain(args []string) int {
	// Landlock restricts the calling thread only, and Go may move a goroutine
	// to another thread between confine and exec. Pinning keeps the restriction
	// and the exec on the same thread, so the command cannot run unconfined.
	runtime.LockOSThread()
	runDir, terminal, argv, err := parseSandboxExec(args)
	if err != nil {
		return failSandbox(err)
	}
	env := envFor(runDir, terminal)
	path, err := lookPath(argv[0], env)
	if err != nil {
		return failSandbox(err)
	}
	if err := confine(runDir, terminal); err != nil {
		return failSandbox(err)
	}
	if err := unix.Exec(path, argv, env); err != nil {
		return failSandbox(err)
	}
	return sandboxExecExitFailed
}

func failSandbox(err error) int {
	_, _ = fmt.Fprintln(os.Stderr, "sandbox-exec: "+err.Error())
	return sandboxExecExitFailed
}

// confine applies the ruleset to the calling process. It is one-way: once
// restricted, the process and everything it execs stays restricted.
func confine(runDir string, terminal bool) error {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	if err := setLimits(); err != nil {
		return err
	}
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return fmt.Errorf("landlock unavailable: %w", errno)
	}
	if abi < minLandlockABI {
		return fmt.Errorf("landlock ABI %d is below the required %d", abi, minLandlockABI)
	}
	attr := unix.LandlockRulesetAttr{
		Access_fs:  fsAll,
		Access_net: unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP,
		Scoped:     unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL,
	}
	rulesetFD, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	defer unix.Close(int(rulesetFD))

	for _, tree := range readOnlyTrees {
		if err := addPathRule(rulesetFD, tree, fsReadExec); err != nil {
			return err
		}
	}
	for _, device := range writableDevices {
		if err := addPathRule(rulesetFD, device, fsReadExec|unix.LANDLOCK_ACCESS_FS_WRITE_FILE); err != nil {
			return err
		}
	}
	if terminal {
		for _, device := range terminalReadDevices {
			if err := addPathRule(rulesetFD, device, unix.LANDLOCK_ACCESS_FS_READ_FILE); err != nil {
				return err
			}
		}
		for _, device := range terminalPTYDevices {
			if err := addPathRule(rulesetFD, device, ptyRights); err != nil {
				return err
			}
		}
	}
	// The run directory is the only writable tree.
	if err := addPathRule(rulesetFD, runDir, fsAll); err != nil {
		return err
	}
	// An account and its runs read the repository mirrors: their working
	// copies and run checkouts fetch from them. Read only, never exec.
	if mirrors, ok := mirrorsFor(runDir); ok {
		if err := addPathRule(rulesetFD, mirrors, unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_READ_DIR); err != nil {
			return err
		}
	}
	// A run in the shared workspace also has its account's home and tmp, and
	// nothing else of the account: not its working copies, not other runs.
	if account, ok := AccountOf(runDir); ok {
		for _, sub := range []string{"home", "tmp"} {
			if err := addPathRule(rulesetFD, filepath.Join(account, sub), fsAll); err != nil {
				return err
			}
		}
	}
	for _, port := range webPorts {
		net := landlockNetPortAttr{AllowedAccess: unix.LANDLOCK_ACCESS_NET_CONNECT_TCP, Port: port}
		if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, rulesetFD, landlockRuleNetPort, uintptr(unsafe.Pointer(&net)), 0, 0, 0); errno != 0 {
			return fmt.Errorf("landlock net rule %d: %w", port, errno)
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, rulesetFD, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

// addPathRule grants rights on one path, skipping a read-only tree the image
// does not have, so an older image still confines correctly.
func addPathRule(rulesetFD uintptr, path string, access uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	// Landlock refuses a rule whose rights a non-directory cannot hold (EINVAL),
	// so the directory-only rights are dropped for files and devices.
	attr := unix.LandlockPathBeneathAttr{Allowed_access: rightsFor(access, st.Mode&unix.S_IFMT == unix.S_IFDIR), Parent_fd: int32(fd)}
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, rulesetFD, landlockRulePathBeneath, uintptr(unsafe.Pointer(&attr)), 0, 0, 0); errno != 0 {
		return fmt.Errorf("landlock rule %s: %w", path, errno)
	}
	return nil
}

// dirOnlyRights are the Landlock rights that apply to directories alone. A rule
// that grants one to a file or device fails with EINVAL.
const dirOnlyRights = unix.LANDLOCK_ACCESS_FS_READ_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR |
	unix.LANDLOCK_ACCESS_FS_REMOVE_FILE | unix.LANDLOCK_ACCESS_FS_MAKE_CHAR |
	unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
	unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO |
	unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK | unix.LANDLOCK_ACCESS_FS_MAKE_SYM |
	unix.LANDLOCK_ACCESS_FS_REFER

// rightsFor returns the rights a rule may carry for an object of the given kind.
func rightsFor(access uint64, isDir bool) uint64 {
	if isDir {
		return access
	}
	return access &^ dirOnlyRights
}

// setLimits bounds what a command can consume. The numbers are the design's
// constants: processes, file size and address space.
func setLimits() error {
	limits := []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_NPROC, 512},
		{unix.RLIMIT_FSIZE, 1 << 30},
		{unix.RLIMIT_AS, 8 << 30},
	}
	for _, l := range limits {
		if err := unix.Setrlimit(l.resource, &unix.Rlimit{Cur: l.value, Max: l.value}); err != nil {
			return fmt.Errorf("setrlimit %d: %w", l.resource, err)
		}
	}
	return nil
}
