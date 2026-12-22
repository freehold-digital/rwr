// Package system provides system-level operations and abstractions for rwr.
// It handles command execution, operating system detection, package manager
// discovery, file operations, and cross-platform compatibility. The package
// supports Linux, macOS, and Windows systems, providing utilities for path
// management, embedded file handling, and interactive user prompts.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/freehold-digital/rwr/internal/reporting"
	"github.com/freehold-digital/rwr/internal/types"
	"golang.org/x/term"
)

// buildCommand creates an *exec.Cmd from the given types.Command.
//
// Commands are built as argv and handed directly to the kernel - no shell is
// interposed. Every element of cmd.Args reaches the target program as exactly one
// argument, so blueprint-supplied values (package names, paths, comments, password
// hashes) cannot be reinterpreted as shell syntax and arguments containing spaces
// survive intact.
//
// A shell is still available when a provider genuinely wants one; it just has to
// say so explicitly, e.g. exec = "sh" with args = ["-c", "cd /tmp/paru && makepkg"].
//
// Elevation is unchanged in policy - it remains per-command via Elevated/AsUser -
// only the spawn differs. "--" terminates sudo's own option parsing so a command
// whose name begins with a dash cannot be absorbed as a sudo flag. Windows has no
// sudo: Elevated is a no-op there and the process must already be elevated, which
// matches the previous behavior of running through `cmd /C` without any elevation.
func buildCommand(cmd types.Command) *exec.Cmd {
	built := spawn(cmd)
	configureCommandCancellation(built)
	return built
}

func configureCommandCancellation(built *exec.Cmd) {
	// Cancelling the run kills the command's whole process group, not just the
	// process rwr spawned: `brew install` is a shell that forks curl and git,
	// and `sudo pacman` is sudo with pacman underneath. Killing only the direct
	// child orphans the real work, which carries on holding the terminal it
	// inherited.
	intoOwnProcessGroup(built)
	built.Cancel = func() error { return terminateProcessGroup(built) }
	// Bound how long a killed command's pipes are held. Without it, a child
	// that leaks a descriptor to a grandchild keeps Wait blocked and the
	// cancellation the operator asked for never completes.
	built.WaitDelay = 5 * time.Second
}

// spawn builds the *exec.Cmd for a command, before cancellation is wired onto
// it. Every path goes through CommandContext so the run's context can kill it.
func spawn(cmd types.Command) *exec.Cmd {
	ctx := RunContext()
	if runtime.GOOS != "windows" {
		if cmd.Elevated {
			log.Debugf("Running command as sudo - Running Command: %v %v", cmd.Exec, cmd.LogArgs())
			return exec.CommandContext(ctx, "sudo", append([]string{"-n", "--", cmd.Exec}, cmd.Args...)...) // #nosec G204 -- argv, not a shell string: args are passed as discrete arguments
		}
		if cmd.AsUser != "" {
			log.Debugf("Running command as user: %v - Running Command: %v %v", cmd.AsUser, cmd.Exec, cmd.LogArgs())
			return exec.CommandContext(ctx, "sudo", append([]string{"-n", "-u", cmd.AsUser, "--", cmd.Exec}, cmd.Args...)...) // #nosec G204 -- argv, not a shell string: args are passed as discrete arguments
		}
	} else if cmd.Elevated {
		log.Debugf("Elevated requested on Windows; running in-process (no sudo equivalent): %v %v", cmd.Exec, cmd.LogArgs())
	}

	log.Debugf("Running command: %v %v", cmd.Exec, cmd.LogArgs())
	return exec.CommandContext(ctx, cmd.Exec, cmd.Args...) // #nosec G204 -- argv, not a shell string: args are passed as discrete arguments
}

// setupCommandEnvironment configures the environment variables and PATH for the
// given *exec.Cmd. It copies the current process environment, appends any additional
// variables defined in the types.Command, and enhances the PATH with common binary
// directories.
func setupCommandEnvironment(command *exec.Cmd, cmd types.Command) {
	// Get the current environment variables
	env := make([]string, 0)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !types.IsCredentialEnvironmentKey(key) {
			env = append(env, entry)
		}
	}

	// Append the additional variables from cmd.Variables
	for key, value := range cmd.Variables {
		if !types.IsCredentialEnvironmentKey(key) {
			env = append(env, fmt.Sprintf("%s=%s", key, value))
		}
	}

	for key, value := range types.ExportedCredentialEnv() {
		env = append(env, key+"="+value)
	}

	// Add common paths to the PATH environment variable
	updatedPath := AddCommonPaths()
	env = append(env, fmt.Sprintf("PATH=%s", updatedPath))

	// Set the environment variables for the command
	command.Env = env
}

// The latest probe result is cached briefly whether it was warm or cold. A
// failed policy lookup is no more likely to change between adjacent packages
// than a successful one, and retrying a ten-second timeout for every package
// turns the bound into an unbounded run-level delay. A warm probe also renews
// sudo's own timer, so a minute-old answer is still good.
var (
	sudoValidateMu sync.Mutex
	sudoProbedAt   time.Time
	sudoProbeWarm  bool
)

// ErrSudoAuthentication reports that a command requiring sudo could not be
// authenticated.
var ErrSudoAuthentication = errors.New("sudo authentication failed")

var errNoSudoTerminal = errors.New("sudo credentials are not cached and no terminal is available")

// Escalates is the case the elevation flags alone miss: a command rwr runs
// unprivileged that calls sudo itself. brew refuses to run as root, so
// Elevated is false and validation never ran, and then a cask install shelled
// out to sudo, prompted on /dev/tty behind the dashboard, and hung the run
// with no visible prompt.
func mayPromptForSudo(cmd types.Command) bool {
	if runtime.GOOS == "windows" {
		return false
	}
	return cmd.Elevated || cmd.AsUser != "" || cmd.Escalates || cmd.MayEscalate
}

// needsSudoBeforeStart covers commands that call sudo themselves. Elevated
// ones are authenticated by commandForRun, and a dashboard popup is its own
// terminal, where sudo asks directly.
func needsSudoBeforeStart(cmd types.Command) bool {
	return cmd.Escalates && !cmd.Elevated && cmd.AsUser == "" &&
		(!cmd.Interactive || !reporting.SupportsInlinePrompts())
}

// sudoRequired distinguishes commands RWR itself must manage authentication for
// from commands that only gain a nested-sudo safety net. A required-command
// bridge failure fails the command; an optional one degrades to no bridge, so
// a script that never calls sudo still runs when bridge setup fails.
func sudoRequired(cmd types.Command) bool {
	return cmd.Elevated || cmd.AsUser != "" || cmd.Escalates
}

// sudoCredentialsCached reports whether sudo would run without asking.
//
// It never prompts. A cold result is handled separately by letting sudo ask
// the operator, and only for a command known to need or invoke sudo. Homebrew formulae are classified before this point and never reach it.
//
// sudoProbeArgs is the probe rwr runs. -n is the whole contract: it makes sudo
// answer from the credential cache or fail, and never prompt. Losing it would
// turn the probe back into the thing this replaced.
var sudoProbeArgs = []string{"sudo", "-n", "-v"}

// sudoProbeTimeout bounds the probe.
//
// -n means sudo will not prompt, but that is not the same as sudo returning.
// A policy lookup can block underneath it - PAM against a directory server,
// NSS resolving a group over the network - and the probe holds
// sudoValidateMu while it runs, so a stall there is not one slow command but
// every command after it, waiting on a mutex that is never released.
const sudoProbeTimeout = 10 * time.Second

// sudoProbe runs the probe. Its context is rooted in the run context so ctrl-c
// interrupts a blocked PAM/NSS lookup immediately instead of waiting for the
// probe deadline. A var lets tests substitute a probe without touching the
// host's sudo policy or credential state.
var sudoProbe = func(ctx context.Context) error {
	return exec.CommandContext(ctx, sudoProbeArgs[0], sudoProbeArgs[1:]...).Run() // #nosec G204 -- fixed argv, not input
}

// sudoAuthenticate lets sudo authenticate the operator and start its own timer.
//
// sudo shows its fingerprint or password prompt itself, in a popup under the
// dashboard or on the terminal when headless. RWR never stores a password. The
// child stays in RWR's session: sudo keys its record to the session and
// controlling terminal, so a new one would make the record useless to every
// later command. In the popup, -S makes sudo use the popup rather than /dev/tty.
var sudoAuthenticate = func(ctx context.Context) error {
	args := []string{"-v"}
	if reporting.SupportsInlinePrompts() {
		args = []string{"-S", "-v"}
	} else if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errNoSudoTerminal
	}
	return reporting.RunSudoAuthentication(ctx, exec.CommandContext(ctx, "sudo", args...)) // #nosec G204 -- fixed argv
}

// SetSudoProbeForTest substitutes the probe and returns the restore func.
func SetSudoProbeForTest(probe func(context.Context) error) (restore func()) {
	previous := sudoProbe
	sudoProbe = probe
	return func() { sudoProbe = previous }
}

// SetSudoAuthenticateForTest substitutes authentication and returns the restore func.
func SetSudoAuthenticateForTest(authenticate func(context.Context) error) (restore func()) {
	previous := sudoAuthenticate
	sudoAuthenticate = authenticate
	return func() { sudoAuthenticate = previous }
}

// resetSudoThrottleForTest clears the probe throttle so a test observes the
// probe rather than a cached answer from an earlier one.
func resetSudoThrottleForTest() {
	forgetSudoProbe()
}

func forgetSudoProbe() {
	sudoValidateMu.Lock()
	defer sudoValidateMu.Unlock()
	sudoProbedAt = time.Time{}
	sudoProbeWarm = false
}

func sudoCredentialsCached() bool {
	sudoValidateMu.Lock()
	defer sudoValidateMu.Unlock()

	if time.Since(sudoProbedAt) < time.Minute {
		return sudoProbeWarm
	}

	ctx, cancel := context.WithTimeout(RunContext(), sudoProbeTimeout)
	defer cancel()
	sudoProbeWarm = sudoProbe(ctx) == nil
	sudoProbedAt = time.Now()
	return sudoProbeWarm
}

// sudoAuthenticationMu keeps concurrent commands from each asking.
var sudoAuthenticationMu sync.Mutex

func ensureSudoCredentials() error { return ensureSudoCredentialsContext(RunContext()) }

func ensureSudoCredentialsContext(ctx context.Context) error {
	sudoAuthenticationMu.Lock()
	defer sudoAuthenticationMu.Unlock()
	if err := ctx.Err(); err != nil {
		if Cancelled() {
			return ErrCancelled
		}
		return err
	}
	if sudoCredentialsCached() {
		return nil
	}
	if err := sudoAuthenticate(ctx); err != nil {
		if Cancelled() {
			return ErrCancelled
		}
		return err
	}
	markSudoWarm()
	return nil
}

// keepSudoFresh renews sudo's timer while a command that calls sudo itself is
// running. A long AUR build or cask download would otherwise outlive the timer
// and prompt underneath the dashboard. It never prompts and stops with the
// command.
func keepSudoFresh(cmd types.Command) (stop func()) {
	if !cmd.Escalates || cmd.Interactive || runtime.GOOS == "windows" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(RunContext())
	go func() {
		ticker := time.NewTicker(sudoRefreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := sudoProbe(ctx); err != nil {
					return
				}
			}
		}
	}()
	return cancel
}

var sudoRefreshInterval = time.Minute

func markSudoWarm() {
	sudoValidateMu.Lock()
	sudoProbeWarm = true
	sudoProbedAt = time.Now()
	sudoValidateMu.Unlock()
}

func commandForRun(cmd types.Command) (*exec.Cmd, error) {
	if runtime.GOOS == "windows" || (!cmd.Elevated && cmd.AsUser == "") {
		return buildCommand(cmd), nil
	}
	inline := reporting.SupportsInlinePrompts()
	if inline && cmd.Interactive {
		// A popup is a separate terminal with its own sudo record, so sudo
		// asks inside the popup, where the operator can see it.
		return withSudoPrompt(buildCommand(cmd)), nil
	}
	if err := ensureSudoCredentials(); err != nil {
		if errors.Is(err, errNoSudoTerminal) {
			return buildCommand(cmd), nil
		}
		return nil, fmt.Errorf("%w: %w", ErrSudoAuthentication, err)
	}
	command := buildCommand(cmd)
	if !inline && term.IsTerminal(int(os.Stdin.Fd())) {
		return withSudoPrompt(command), nil
	}
	// Under the dashboard -n stays: sudo uses its record or fails with a
	// message, and can never prompt where nobody can see it.
	return command, nil
}

// withSudoPrompt drops -n so sudo may use the terminal it runs on.
func withSudoPrompt(command *exec.Cmd) *exec.Cmd {
	command.Args = append(command.Args[:1], command.Args[2:]...)
	return command
}

// commandExecutionError preserves the useful part of a failed command's
// stderr. The TUI streams command output into its scrollback, but an operator
// can easily land on a final failure screen after the relevant line has moved
// out of view. Returning only exec.ExitError ("exit status 1") also leaves
// processors unable to distinguish a missing package from a system-wide
// package-manager failure.
type commandExecutionError struct {
	err    error
	stderr string
}

func (e *commandExecutionError) Error() string {
	if e.stderr == "" {
		return e.err.Error()
	}
	return fmt.Sprintf("%v: %s", e.err, e.stderr)
}

func (e *commandExecutionError) Unwrap() error { return e.err }

// IsPackageManagerUnavailable identifies failures that make retrying every
// package through the same manager pointless. In particular, pacman returns
// immediately for every package while its database is locked; continuing into
// yay then makes a broken run look hung because yay uses that same database.
func IsPackageManagerUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrSudoAuthentication) {
		return true
	}
	message := strings.ToLower(ansi.Strip(err.Error()))
	var commandErr *commandExecutionError
	if errors.As(err, &commandErr) {
		message = strings.ToLower(ansi.Strip(commandErr.stderr))
		for _, rawLine := range strings.Split(message, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "unable to lock database" ||
				line == "could not lock database" ||
				strings.HasPrefix(line, "error: unable to lock database") ||
				strings.HasPrefix(line, "error: could not lock database") ||
				strings.HasPrefix(line, "error: failed to synchronize all databases") ||
				strings.HasPrefix(line, "error: failed to init transaction (unable to lock database") ||
				strings.HasPrefix(line, "e: could not get lock ") ||
				strings.HasPrefix(line, "e: unable to acquire the dpkg") {
				return true
			}
			if !strings.HasPrefix(line, "sudo:") {
				continue
			}
			for _, fragment := range []string{
				"a password is required",
				"no password was provided",
				"authentication failure",
				"incorrect password attempt",
				"not in the sudoers file",
				"not allowed to execute",
			} {
				if strings.Contains(line, fragment) {
					return true
				}
			}
		}
		return false
	}
	for _, fragment := range []string{
		"unable to lock database",
		"could not lock database",
		"failed to synchronize all databases",
		"could not get lock",
		"unable to acquire the dpkg",
		"a password is required",
		"no password was provided",
		"authentication failure",
		"incorrect password attempt",
		"not in the sudoers file",
		"not allowed to execute",
	} {
		if strings.Contains(message, fragment) {
			return true
		}
	}
	return false
}

const commandErrorTailLimit = 32 * 1024

// tailBuffer retains only the end of a stream. Package builds can emit
// megabytes, while the diagnostic that explains a failure is normally in the
// final lines. Keeping a bounded tail avoids turning error reporting into an
// unbounded allocation.
type tailBuffer struct {
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	written := len(p)
	if len(p) >= commandErrorTailLimit {
		b.buf = append(b.buf[:0], p[len(p)-commandErrorTailLimit:]...)
		return written, nil
	}
	if overflow := len(b.buf) + len(p) - commandErrorTailLimit; overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
	}
	b.buf = append(b.buf, p...)
	return written, nil
}

func (b *tailBuffer) String(commandSecrets []string) string {
	return strings.TrimSpace(scrubCommandText(string(b.buf), commandSecrets))
}

func commandFailure(err error, stderr *tailBuffer, commandSecrets []string) error {
	if err == nil {
		return nil
	}
	return &commandExecutionError{err: err, stderr: stderr.String(commandSecrets)}
}

func scrubCommandText(text string, commandSecrets []string) string {
	text = types.ScrubCredentialText(text)
	for _, secret := range commandSecrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, types.RedactedPlaceholder)
		}
	}
	return text
}

// runOnTerminal routes tool interaction through the shared popup API.
func runOnTerminal(command *exec.Cmd, secrets []string, diagnostic io.Writer) error {
	return reporting.RunInteractiveCommandWithDiagnostics(RunContext(), command, secrets, false, diagnostic, nil)
}

// dryRunMode controls whether commands are actually executed.
// When true, RunCommand and RunCommandOutput log the command but skip execution.
var dryRunMode bool

// SetDryRun enables or disables dry-run mode globally.
func SetDryRun(enabled bool) {
	dryRunMode = enabled
}

// IsDryRun returns whether dry-run mode is enabled.
func IsDryRun() bool {
	return dryRunMode
}

// RunCommand executes a system command with the specified configuration.
// It handles elevated (sudo) execution, running commands as specific users,
// setting environment variables, and configuring input/output streams based
// on the interactive flag and debug mode. Returns an error if the command fails.
// In dry-run mode, it logs the command without executing it.
func RunCommand(cmd types.Command, debug bool) error {
	return current.Run(cmd, debug)
}

// runCommand is the real implementation behind osExecutor.Run.
func runCommand(cmd types.Command, debug bool) error {
	// Refuse before spawning, so a cancelled run stops rather than launching
	// every remaining command only to have each one killed.
	if Cancelled() {
		return ErrCancelled
	}
	if dryRunMode {
		log.Infof("[DRY-RUN] Would execute: %s %s", cmd.Exec, strings.Join(cmd.LogArgs(), " "))
		return nil
	}

	command, err := commandForRun(cmd)
	if err != nil {
		if Cancelled() {
			return ErrCancelled
		}
		return err
	}
	setupCommandEnvironment(command, cmd)
	bridge, bridgeErr := installSudoBridge(command, cmd)
	if bridgeErr != nil {
		if sudoRequired(cmd) {
			return fmt.Errorf("sudo bridge setup: %w", bridgeErr)
		}
		// Optional nested sudo degrades to no bridge: the script then runs
		// without the bridge and only fails if it actually calls sudo.
		log.Warnf("Sudo bridge setup failed; continuing without it: %v", bridgeErr)
		bridge = nil
	}
	defer bridge.Close()

	if cmd.Stdin != "" {
		// Supplied input wins over the terminal even for an interactive command:
		// the caller is feeding the tool something specific, and inheriting
		// os.Stdin instead would hang waiting for a human.
		command.Stdin = strings.NewReader(cmd.Stdin)
	}
	if needsSudoBeforeStart(cmd) {
		if err := ensureSudoCredentials(); err != nil {
			if Cancelled() {
				return ErrCancelled
			}
			if !errors.Is(err, errNoSudoTerminal) {
				return fmt.Errorf("%w: %v", ErrSudoAuthentication, err)
			}
		}
	}

	// Only after authentication: a renewal that finds no record stops.
	defer keepSudoFresh(cmd)()

	if cmd.Interactive {
		stderrTail := &tailBuffer{}
		// Tool-owned prompts use the dashboard's private terminal popup.
		// Headless runs retain direct terminal interaction. Per-item
		// interactive: true uses this path too.
		if err := runOnTerminal(command, cmd.Secrets, stderrTail); err != nil {
			// An interactive command reaches the terminal directly, so a
			// cancelled one comes back as its kill status rather than through
			// the context. Without this it reports "signal: killed" and gets
			// logged as an error, which is the same contract break the
			// captured path guards against below.
			if Cancelled() {
				return ErrCancelled
			}
			failure := commandFailure(err, stderrTail, cmd.Secrets)
			log.Errorf("Error running command: %v", failure)
			return failure
		}
		return nil
	}

	stderrTail := &tailBuffer{}
	{
		// Under the TUI, captured stderr streams into the log view (the `≫`
		// lines); headless it streams to the real stderr like the pre-TUI
		// wiring did. No buffer: the error path points at the stream, and
		// accumulating hundreds of KB of compiler progress just to discard
		// it unread was pure memory overhead.
		if w := reporting.CommandOutputWriter(reporting.SrcStderr); w != nil {
			command.Stderr = io.MultiWriter(w, stderrTail)
		} else {
			command.Stderr = io.MultiWriter(os.Stderr, stderrTail)
		}
		logFile, err := setOutputStreams(command, debug, cmd.LogName)
		if err != nil {
			return err
		}
		if logFile != nil {
			// Closed after Run, not before it: the command writes to this
			// descriptor while it executes.
			defer func() {
				if cerr := logFile.Close(); cerr != nil {
					log.Errorf("Error closing log file: %v", cerr)
				}
			}()
		}
	}

	flushCredentialOutput := protectCredentialOutput(command, cmd.Secrets)
	defer flushCredentialOutput()
	if err := command.Run(); err != nil {
		// A command killed by cancellation exits non-zero like any failure.
		// Reporting it as one would fill the summary with "signal: killed"
		// for work the operator deliberately stopped.
		if Cancelled() {
			return ErrCancelled
		}
		flushCredentialOutput()
		failure := commandFailure(err, stderrTail, cmd.Secrets)
		log.Errorf("Error running command: %v", failure)
		return failure
	}

	return nil
}

// RunCommandOutput executes a system command and returns its output as a string.
// It handles elevated execution and running as specific users, similar to RunCommand,
// but captures and returns stdout instead of streaming it. Returns the command output
// and an error if the command fails.
func RunCommandOutput(cmd types.Command, debug bool) (string, error) {
	return current.Output(cmd, debug)
}

// runCommandOutput is the real implementation behind osExecutor.Output.
func runCommandOutput(cmd types.Command, debug bool) (string, error) {
	if Cancelled() {
		return "", ErrCancelled
	}
	if dryRunMode {
		log.Infof("[DRY-RUN] Would execute: %s %s", cmd.Exec, strings.Join(cmd.LogArgs(), " "))
		return "", nil
	}
	if needsSudoBeforeStart(cmd) {
		if err := ensureSudoCredentials(); err != nil {
			if Cancelled() {
				return "", ErrCancelled
			}
			if !errors.Is(err, errNoSudoTerminal) {
				return "", fmt.Errorf("%w: %v", ErrSudoAuthentication, err)
			}
		}
	}

	command, err := commandForRun(cmd)
	if err != nil {
		if Cancelled() {
			return "", ErrCancelled
		}
		return "", err
	}
	setupCommandEnvironment(command, cmd)
	bridge, bridgeErr := installSudoBridge(command, cmd)
	if bridgeErr != nil {
		if sudoRequired(cmd) {
			return "", fmt.Errorf("sudo bridge setup: %w", bridgeErr)
		}
		// Optional nested sudo degrades to no bridge: the script then runs
		// without the bridge and only fails if it actually calls sudo.
		log.Warnf("Sudo bridge setup failed; continuing without it: %v", bridgeErr)
		bridge = nil
	}
	defer bridge.Close()
	defer keepSudoFresh(cmd)()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if cmd.Stdin != "" {
		command.Stdin = strings.NewReader(cmd.Stdin)
	}
	command.Stdout = &stdout
	command.Stderr = &stderr

	err = command.Run()
	if err != nil {
		if Cancelled() {
			return "", ErrCancelled
		}
		errMsg := fmt.Sprintf("Error running command: %v\nStderr: %s", err, scrubCommandText(stderr.String(), cmd.Secrets))
		log.Error(errMsg)
		return "", err
	}

	return stdout.String(), nil
}

// setOutputStreams points the command's stdout at the terminal (debug) or at the
// blueprint's log file. When a log file is opened it is returned so the caller can
// close it *after* the command has run - closing it here would hand the command a
// dead descriptor and silently discard everything it wrote.
func setOutputStreams(cmd *exec.Cmd, debug bool, logName string) (*os.File, error) {
	log.Debugf("Debug: %v", debug)
	log.Debugf("Log Name: %v", logName)

	// Under the TUI, command stdout is captured into the store so it renders
	// in the log view at debug display level, instead of tearing the frame.
	// Headless (no sink), it streams to the real stdout - the pre-TUI
	// contract is that `rwr all > install.log` carries the package-manager
	// output, and a nil writer here silently threw it away.
	captured := reporting.CommandOutputWriter(reporting.SrcStdout)

	if debug {
		log.Debugf("Debug set, configuring stdout for command: %v", cmd.Path)
		if captured != nil {
			cmd.Stdout = captured
		} else {
			cmd.Stdout = os.Stdout
		}
		return nil, nil
	}

	if logName == "" {
		if captured != nil {
			cmd.Stdout = captured
		} else {
			cmd.Stdout = os.Stdout
		}
		return nil, nil
	}

	// The log path comes from the blueprint (`log:` on a script), so it is
	// attacker-influenced whenever the blueprint is. Appending through a symlink
	// would let command output be written into ~/.ssh/authorized_keys or ~/.bashrc
	// without the blueprint containing anything that looks like it writes a file.
	// Refuse to follow a symlink, and create at 0600 - command output routinely
	// contains more than the operator expects.
	if info, err := os.Lstat(logName); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to write command log through symlink %q", logName)
	}

	// A `log:` path usually sits under the operator's home
	// (~/.config/rwr/logs/...) and may not exist yet - a first run is exactly
	// when there is something worth logging. Create the parent; MkdirAll on
	// an existing directory is a no-op. 0700, because the log carries the
	// same content the file at 0600 would.
	if err := os.MkdirAll(filepath.Dir(logName), 0o700); err != nil {
		return nil, fmt.Errorf("creating log directory for %q: %w", logName, err)
	}

	file, err := os.OpenFile(logName, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600) // #nosec G304 -- path is operator-supplied blueprint input; symlinks refused above
	if err != nil {
		log.Errorf("Error opening log file: %v", err)
		return nil, fmt.Errorf("error opening log file %q: %w", logName, err)
	}

	if captured != nil {
		cmd.Stdout = io.MultiWriter(file, captured)
	} else {
		cmd.Stdout = file
	}
	return file, nil
}

// CommandExists checks if a command exists in the system's PATH.
// It returns true if the command is found, false otherwise.
func CommandExists(cmd string) bool {
	_, err := exec.LookPath(cmd)
	return err == nil
}

// GetBinPath returns the absolute path to the specified binary.
// It searches for the binary in the system's PATH and returns a cleaned
// absolute path. Returns an error if the binary is not found.
func GetBinPath(binName string) (string, error) {
	path, err := exec.LookPath(binName)
	if err != nil {
		return "", err
	}
	return filepath.Clean(path), nil
}

func protectCredentialOutput(command *exec.Cmd, commandSecrets []string) func() {
	secrets := append(types.ResolvedSecrets(), commandSecrets...)
	if len(secrets) == 0 {
		return func() {}
	}
	var writers []*types.SecretWriter
	if command.Stdout != nil {
		w := types.NewSecretWriter(command.Stdout, secrets)
		command.Stdout = w
		writers = append(writers, w)
	}
	if command.Stderr != nil {
		w := types.NewSecretWriter(command.Stderr, secrets)
		command.Stderr = w
		writers = append(writers, w)
	}
	return func() {
		for _, w := range writers {
			w.Flush()
		}
	}
}
