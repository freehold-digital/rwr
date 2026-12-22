package system

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/freehold-digital/rwr/internal/reporting"
	"github.com/freehold-digital/rwr/internal/types"
)

type sudoInlineReporter struct{ recordingReporter }

func (*sudoInlineReporter) SupportsInlinePrompts() bool { return true }

// The guard decides which commands get the terminal when sudo is not already
// cached, so that a password prompt the work itself makes is visible rather
// than hidden behind the dashboard. It never causes rwr to ask on its own
// account.
func TestSudoTerminalHandoverCoversCommandsThatEscalateThemselves(t *testing.T) {
	t.Parallel()

	if runtime.GOOS == types.OSWindows {
		t.Skip("no sudo on windows")
	}

	tests := []struct {
		name string
		cmd  types.Command
		want bool
	}{
		{
			name: "rwr elevates it",
			cmd:  types.Command{Exec: "pacman", Elevated: true},
			want: true,
		},
		{
			name: "rwr runs it as another user",
			cmd:  types.Command{Exec: "makepkg", AsUser: "builder"},
			want: true,
		},
		{
			// The case that hung a real run: brew must not be elevated, and
			// still shells out to sudo for a cask install.
			name: "unprivileged but escalates itself",
			cmd:  types.Command{Exec: "brew", Escalates: true},
			want: true,
		},
		{
			name: "script may escalate",
			cmd:  types.Command{Exec: "bash", MayEscalate: true},
			want: true,
		},
		{
			name: "plain unprivileged command",
			cmd:  types.Command{Exec: "go"},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := mayPromptForSudo(tt.cmd); got != tt.want {
				t.Errorf("mayPromptForSudo = %v, want %v", got, tt.want)
			}
		})
	}
}

// rwr must never ask for a password on its own account.
//
// -n is the whole contract: it makes sudo answer from the credential cache or
// fail, and never prompt. Asserting only that the probe returns quickly does
// not pin that - on a host that cannot prompt at all, a bare `sudo -v` also
// returns immediately, so such a test passes with -n removed.
func TestSudoProbeIsNonInteractive(t *testing.T) {
	t.Parallel()

	if got := strings.Join(sudoProbeArgs, " "); got != "sudo -n -v" {
		t.Fatalf("probe = %q, want exactly \"sudo -n -v\"", got)
	}
}

func TestCancelledSudoAuthenticationMapsToRunCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{name: "streaming", run: func() error { return runCommand(types.Command{Exec: "true", Elevated: true}, false) }},
		{name: "captured", run: func() error {
			_, err := runCommandOutput(types.Command{Exec: "true", Elevated: true}, false)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := BeginRun()
			defer release()
			defer SetSudoProbeForTest(func(context.Context) error { return errors.New("cold") })()
			defer SetSudoAuthenticateForTest(func(context.Context) error {
				Cancel()
				return reporting.ErrPromptCancelled
			})()
			resetSudoThrottleForTest()
			defer resetSudoThrottleForTest()

			if err := tc.run(); !errors.Is(err, ErrCancelled) {
				t.Fatalf("error = %v, want ErrCancelled", err)
			}
		})
	}
}

// A cold cache is reported as cold, and does not prompt on the way there.
func TestSudoCredentialsCachedWhenTheProbeFails(t *testing.T) {
	defer SetSudoProbeForTest(func(context.Context) error { return errors.New("a password is required") })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	if sudoCredentialsCached() {
		t.Error("a failing probe was read as a warm cache")
	}
}

// A warm cache is reported as warm, so the command runs captured and the
// dashboard is not torn down for nothing.
func TestSudoCredentialsCachedWhenTheProbeSucceeds(t *testing.T) {
	defer SetSudoProbeForTest(func(context.Context) error { return nil })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	if !sudoCredentialsCached() {
		t.Error("a succeeding probe was read as a cold cache")
	}
}

// The probe is throttled, so a run of a hundred packages does not spawn a
// hundred sudo processes to ask a question whose answer does not change second
// to second.
func TestSudoProbeIsThrottled(t *testing.T) {
	var calls int
	defer SetSudoProbeForTest(func(context.Context) error {
		calls++
		return nil
	})()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	for range 10 {
		sudoCredentialsCached()
	}
	if calls != 1 {
		t.Errorf("probe ran %d times for 10 commands, want 1", calls)
	}
}

// A cold result is throttled as cold, not converted to warm. Every caller still
// hands its command the terminal, but a stalled policy backend is not retried
// once per package.
func TestSudoProbeIsThrottledWhileCold(t *testing.T) {
	var calls int
	defer SetSudoProbeForTest(func(context.Context) error {
		calls++
		return errors.New("a password is required")
	})()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	for range 3 {
		if sudoCredentialsCached() {
			t.Fatal("a failing probe was read as a warm cache")
		}
	}
	if calls != 1 {
		t.Errorf("probe ran %d times for 3 cold calls, want 1", calls)
	}
}

// A cold probe authenticates once through sudo itself. The
// actual commands remain captured, so raw package and user-management output
// cannot collide with the dashboard.
func TestColdProbeAuthenticatesOnceAndKeepsCommandsCaptured(t *testing.T) {
	if runtime.GOOS == types.OSWindows {
		t.Skip("no sudo on windows")
	}

	defer SetSudoProbeForTest(func(context.Context) error {
		return errors.New("a password is required")
	})()
	var authentications int
	defer SetSudoAuthenticateForTest(func(context.Context) error {
		authentications++
		return nil
	})()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	rec := &recordingReporter{}
	defer reporting.Set(rec)()
	for range 2 {
		if err := RunCommand(types.Command{Exec: "true", Escalates: true}, false); err != nil {
			t.Fatalf("RunCommand: %v", err)
		}
	}

	var handovers int
	for _, event := range rec.events {
		if _, ok := event.(reporting.TerminalReq); ok {
			handovers++
		}
	}
	if authentications != 1 {
		t.Errorf("authentications = %d, want one", authentications)
	}
	if handovers != 0 {
		t.Errorf("command terminal handovers = %d, want none", handovers)
	}
}

func TestSudoAuthenticationFailureStopsTheCommand(t *testing.T) {
	if runtime.GOOS == types.OSWindows {
		t.Skip("no sudo on windows")
	}

	defer SetSudoProbeForTest(func(context.Context) error { return errors.New("cold") })()
	defer SetSudoAuthenticateForTest(func(context.Context) error { return errors.New("denied") })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	err := RunCommand(types.Command{Exec: "true", Elevated: true}, false)
	if !errors.Is(err, ErrSudoAuthentication) {
		t.Fatalf("RunCommand error = %v, want ErrSudoAuthentication", err)
	}
}

func TestNoTerminalLeavesCommandScopedNopasswdPathAvailable(t *testing.T) {
	if runtime.GOOS == types.OSWindows {
		t.Skip("no sudo on windows")
	}

	defer SetSudoProbeForTest(func(context.Context) error { return errors.New("cold") })()
	defer SetSudoAuthenticateForTest(func(context.Context) error { return errNoSudoTerminal })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	if err := runCommand(types.Command{Exec: "true", Escalates: true}, false); err != nil {
		t.Fatalf("headless command was rejected before its own policy could run: %v", err)
	}
}

// Cancellation is stronger than the fallback deadline: ctrl-c must stop a
// blocked policy lookup now, not leave the run apparently frozen for ten more
// seconds before it can return ErrCancelled.
func TestSudoProbeStopsWhenTheRunIsCancelled(t *testing.T) {
	started := make(chan struct{})
	defer SetSudoProbeForTest(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	release := BeginRun()
	defer release()

	result := make(chan bool, 1)
	go func() { result <- sudoCredentialsCached() }()
	<-started
	Cancel()

	select {
	case warm := <-result:
		if warm {
			t.Fatal("a cancelled probe was read as a warm cache")
		}
	case <-time.After(time.Second):
		t.Fatal("sudo probe ignored run cancellation")
	}
}

// A probe that never returns must not take the run with it.
//
// -n means sudo will not prompt, but that is not the same as sudo returning:
// a policy lookup can block underneath it, and the probe holds
// sudoValidateMu while it runs. Unbounded, a stall there is not one slow
// command but every command after it, waiting on a mutex nobody releases.
func TestSudoProbeIsBounded(t *testing.T) {
	t.Parallel()

	if sudoProbeTimeout <= 0 {
		t.Fatal("the sudo probe has no deadline")
	}
	if sudoProbeTimeout > 30*time.Second {
		t.Errorf("sudoProbeTimeout = %v, too long to hold every later command behind", sudoProbeTimeout)
	}
}

// A probe that timed out is a cold cache, not a warm one. Reading a deadline
// as success would send the command down the captured path, straight back to
// the invisible prompt this all exists to avoid.
func TestSudoTimeoutReadsAsColdCache(t *testing.T) {
	defer SetSudoProbeForTest(func(context.Context) error { return context.DeadlineExceeded })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	if sudoCredentialsCached() {
		t.Error("a timed-out probe was read as a warm cache")
	}
}

// The lock is not held past the probe: a slow one delays its own caller and
// nobody else's next attempt.
func TestSudoProbeDoesNotHoldTheLockAfterReturning(t *testing.T) {
	defer SetSudoProbeForTest(func(context.Context) error { return nil })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	sudoCredentialsCached()

	done := make(chan struct{})
	go func() {
		resetSudoThrottleForTest()
		sudoCredentialsCached()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("sudoValidateMu was still held after the probe returned")
	}
}

// sudo keys its record to the session, so a command given its own session has
// to authenticate again. That was one prompt per package.
func TestDashboardSudoUsesTheRecordAndNeverPromptsOutOfSight(t *testing.T) {
	if runtime.GOOS == types.OSWindows {
		t.Skip("no sudo on windows")
	}
	defer reporting.Set(&sudoInlineReporter{})()
	defer SetSudoProbeForTest(func(context.Context) error { return errors.New("cold") })()
	var authentications int
	defer SetSudoAuthenticateForTest(func(context.Context) error { authentications++; return nil })()
	resetSudoThrottleForTest()
	defer resetSudoThrottleForTest()

	for _, tt := range []struct {
		cmd  types.Command
		want []string
	}{
		{types.Command{Exec: "pacman", Elevated: true, Stdin: "input"}, []string{"sudo", "-n", "--", "pacman"}},
		{types.Command{Exec: "makepkg", AsUser: "builder"}, []string{"sudo", "-n", "-u", "builder", "--", "makepkg"}},
		// A popup has its own terminal, so sudo prompts there, in view.
		{types.Command{Exec: "passwd", Elevated: true, Interactive: true}, []string{"sudo", "--", "passwd"}},
	} {
		command, err := commandForRun(tt.cmd)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(command.Args, tt.want) {
			t.Errorf("argv = %q, want %q", command.Args, tt.want)
		}
	}
	if authentications != 1 {
		t.Errorf("authentications = %d, want 1", authentications)
	}
}
