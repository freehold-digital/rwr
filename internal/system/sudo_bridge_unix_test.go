//go:build !windows

package system

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/freehold-digital/rwr/internal/reporting"
	"github.com/freehold-digital/rwr/internal/types"
)

// fakeSudo is a sudo whose record is the file $RWR_TEST_TICKET. Like the real
// one, -n fails when the record is missing.
const fakeSudo = `#!/bin/sh
if [ "$1" = -k ]; then rm -f "$RWR_TEST_TICKET"; shift; [ $# -eq 0 ] && exit 0; fi
[ "$1" = -n ] || { echo "would prompt" >&2; exit 90; }
[ -e "$RWR_TEST_TICKET" ] || { echo "sudo: a password is required" >&2; exit 1; }
shift
[ "$1" = -v ] && exit 0
[ "$1" = -- ] && shift
exec "$@"
`

func installFakeSudo(t *testing.T) (ticket string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(fakeSudo), 0o700); err != nil {
		t.Fatal(err)
	}
	ticket = filepath.Join(dir, "ticket")
	t.Setenv("RWR_TEST_TICKET", ticket)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	resetSudoThrottleForTest()
	t.Cleanup(resetSudoThrottleForTest)
	return ticket
}

func grantTicket(t *testing.T, ticket string, count *atomic.Int32) func(context.Context) error {
	return func(context.Context) error {
		count.Add(1)
		if err := os.WriteFile(ticket, nil, 0o600); err != nil {
			t.Error(err)
		}
		return nil
	}
}

func TestDashboardAuthenticatesOnceForManyCommands(t *testing.T) {
	ticket := installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	var asked atomic.Int32
	defer SetSudoAuthenticateForTest(grantTicket(t, ticket, &asked))()

	for range 5 {
		if err := RunCommand(types.Command{Exec: "true", Elevated: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	if got := asked.Load(); got != 1 {
		t.Fatalf("sudo asked %d times for 5 packages, want 1", got)
	}
}

// sudo's record does not carry across sessions, so every captured child must
// stay in RWR's own.
func TestCapturedCommandsStayInTheSession(t *testing.T) {
	ticket := installFakeSudo(t)
	if err := os.WriteFile(ticket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	for name, cmd := range map[string]types.Command{
		"elevated":     {Elevated: true},
		"escalates":    {Escalates: true},
		"may escalate": {MayEscalate: true},
	} {
		t.Run(name, func(t *testing.T) {
			cmd.Exec, cmd.Args = "sh", []string{"-c", "true"}
			built, err := commandForRun(cmd)
			if err != nil {
				t.Fatal(err)
			}
			setupCommandEnvironment(built, cmd)
			bridge, err := installSudoBridge(built, cmd)
			if err != nil {
				t.Fatal(err)
			}
			defer bridge.Close()
			if built.SysProcAttr.Setsid {
				t.Fatal("command starts a new session, so it cannot use sudo's record")
			}
			if !built.SysProcAttr.Setpgid {
				t.Fatal("command lost its process group, so it cannot be cancelled")
			}
		})
	}
}

func TestNestedSudoAsksOnceThroughTheBridge(t *testing.T) {
	ticket := installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	var asked atomic.Int32
	defer SetSudoAuthenticateForTest(grantTicket(t, ticket, &asked))()

	run := func(script string) (string, error) {
		return runCommandOutput(types.Command{Exec: "sh", Args: []string{"-c", script}, MayEscalate: true, Stdin: "child input\n"}, false)
	}
	if out, err := run("echo plain"); err != nil || out != "plain\n" || asked.Load() != 0 {
		t.Fatalf("script without sudo: out=%q err=%v asked=%d", out, err, asked.Load())
	}
	// The wrapper must leave the script's own stdin for the command.
	out, err := run("sudo -- cat; sudo echo second")
	if err != nil || out != "child input\nsecond\n" {
		t.Fatalf("nested sudo: out=%q err=%v", out, err)
	}
	if got := asked.Load(); got != 1 {
		t.Fatalf("asked %d times, want 1", got)
	}
	// The record expires within the minute that RWR trusts its last probe.
	if err := os.Remove(ticket); err != nil {
		t.Fatal(err)
	}
	if out, err := run("sudo echo again"); err != nil || out != "again\n" || asked.Load() != 2 {
		t.Fatalf("expired record: out=%q err=%v asked=%d", out, err, asked.Load())
	}
}

func TestNestedSudoKeepsExplicitNonInteractive(t *testing.T) {
	installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	defer SetSudoAuthenticateForTest(func(context.Context) error {
		t.Error("sudo -n asked the operator")
		return nil
	})()
	if _, err := runCommandOutput(types.Command{Exec: "sh", Args: []string{"-c", "sudo -n true"}, MayEscalate: true}, false); err == nil {
		t.Fatal("sudo -n succeeded without a record")
	}
}

func TestSudoWrapperReadsFlagsAsSudoDoes(t *testing.T) {
	ticket := installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	var asked atomic.Int32
	defer SetSudoAuthenticateForTest(grantTicket(t, ticket, &asked))()
	for args, want := range map[string]int32{
		// These manage authentication themselves, so RWR must not ask.
		"-nv": 0, "-nE true": 0, "-En true": 0, "-u root -n true": 0, "-uroot -n true": 0,
		"--user root -n true": 0, "--user=root -n true": 0, "-Eu root -n true": 0,
		"-p '' -S true": 0, "-H -k": 0, "A=b -n true": 0, "--non-interactive true": 0,
		// Here -n is a value or belongs to the command.
		"true -n": 1, "-- true -n": 1, "-u root true -n": 1, "-uneon true": 1,
		"-p -n true": 1, "-E true": 1, "--user root true": 1,
		// -k with a command ignores the record, so it must ask in the popup.
		"-k true": 1, "-kE true": 1, "--reset-timestamp true": 1, "-kn true": 0, "-k": 0, "-k -H": 0, "-kv": 1, "-k -- true": 1,
	} {
		_ = os.Remove(ticket)
		asked.Store(0)
		_, _ = runCommandOutput(types.Command{Exec: "sh", Args: []string{"-c", "sudo " + args}, MayEscalate: true}, false)
		if got := asked.Load(); got != want {
			t.Errorf("sudo %s: asked %d times, want %d", args, got, want)
		}
	}
}

// An operator who is slow to answer must not end the renewal before it starts.
func TestSudoTimerIsRenewedAfterSlowAuthentication(t *testing.T) {
	installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	previous := sudoRefreshInterval
	sudoRefreshInterval = 5 * time.Millisecond
	defer func() { sudoRefreshInterval = previous }()
	var warm atomic.Bool
	var renewed atomic.Int32
	defer SetSudoProbeForTest(func(context.Context) error {
		if !warm.Load() {
			return errors.New("cold")
		}
		renewed.Add(1)
		return nil
	})()
	defer SetSudoAuthenticateForTest(func(context.Context) error {
		time.Sleep(100 * time.Millisecond)
		warm.Store(true)
		return nil
	})()
	if err := RunCommand(types.Command{Exec: "sleep", Args: []string{"0.5"}, Escalates: true}, false); err != nil {
		t.Fatal(err)
	}
	if renewed.Load() == 0 {
		t.Fatal("the timer was never renewed")
	}
}

// "sudo -k" in a script ends sudo's record, so the next command must ask
// again instead of trusting what RWR saw earlier.
func TestSudoResetInAScriptMakesTheNextCommandAsk(t *testing.T) {
	ticket := installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	var asked atomic.Int32
	defer SetSudoAuthenticateForTest(grantTicket(t, ticket, &asked))()
	run := func(cmd types.Command) {
		t.Helper()
		if _, err := runCommandOutput(cmd, false); err != nil {
			t.Fatal(err)
		}
	}
	run(types.Command{Exec: "true", Elevated: true})
	run(types.Command{Exec: "sh", Args: []string{"-c", "sudo -k"}, MayEscalate: true})
	if _, err := os.Stat(ticket); !os.IsNotExist(err) {
		t.Fatal("sudo -k did not reach sudo")
	}
	run(types.Command{Exec: "true", Elevated: true})
	if got := asked.Load(); got != 2 {
		t.Fatalf("asked %d times, want 2", got)
	}
}

func TestNestedSudoFailsVisiblyWhenDeclined(t *testing.T) {
	installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	defer SetSudoAuthenticateForTest(func(context.Context) error { return reporting.ErrPromptCancelled })()
	if _, err := runCommandOutput(types.Command{Exec: "sh", Args: []string{"-c", "sudo true"}, MayEscalate: true}, false); err == nil {
		t.Fatal("sudo ran after the operator declined")
	}
}

func TestSudoBridgeIsPrivateHoldsNoSecretAndCleansUp(t *testing.T) {
	installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	command := exec.Command("true")
	command.Env = os.Environ()
	bridge, err := installSudoBridge(command, types.Command{Escalates: true})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(environmentValue(command.Env, sudoAuthSocketEnv))
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("bridge directory mode = %v, want 0700", info.Mode().Perm())
	}
	for _, entry := range command.Env {
		if strings.HasPrefix(entry, "SUDO_ASKPASS=") && os.Getenv("SUDO_ASKPASS") == "" {
			t.Fatal("RWR still installs an askpass helper")
		}
	}
	bridge.Close()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("bridge directory survived: %v", err)
	}
}

func TestSudoBridgeCleanupCancelsPendingAuthentication(t *testing.T) {
	installFakeSudo(t)
	defer reporting.Set(&sudoInlineReporter{})()
	defer BeginRun()()
	waiting := make(chan struct{})
	defer SetSudoAuthenticateForTest(func(ctx context.Context) error {
		close(waiting)
		<-ctx.Done()
		return ctx.Err()
	})()
	command := exec.Command("sh", "-c", "sudo true")
	command.Env = os.Environ()
	bridge, err := installSudoBridge(command, types.Command{MayEscalate: true})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- command.Run() }()
	<-waiting
	bridge.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled sudo succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nested sudo survived cleanup")
	}
}

func TestOptionalSudoBridgeDoesNotRequireSudoToBeInstalled(t *testing.T) {
	defer reporting.Set(&sudoInlineReporter{})()
	t.Setenv("PATH", t.TempDir())
	command := exec.Command("/bin/sh")
	command.Env = os.Environ()
	bridge, err := installSudoBridge(command, types.Command{MayEscalate: true})
	if err != nil || bridge != nil {
		t.Fatalf("optional sudo bridge = %v, error %v; want no bridge and no error", bridge, err)
	}
	if _, err := installSudoBridge(command, types.Command{Escalates: true}); err == nil {
		t.Fatal("required sudo was silently skipped")
	}
}

// A build can outlive sudo's timer; the timer is renewed until it ends.
func TestSudoTimerIsRenewedOnlyWhileTheCommandRuns(t *testing.T) {
	defer BeginRun()()
	previous := sudoRefreshInterval
	sudoRefreshInterval = 5 * time.Millisecond
	defer func() { sudoRefreshInterval = previous }()
	renewed := make(chan struct{}, 100)
	defer SetSudoProbeForTest(func(context.Context) error { renewed <- struct{}{}; return nil })()
	stop := keepSudoFresh(types.Command{Escalates: true})
	for range 2 {
		select {
		case <-renewed:
		case <-time.After(5 * time.Second):
			t.Fatal("timer was not renewed")
		}
	}
	stop()
	time.Sleep(30 * time.Millisecond)
	for len(renewed) > 0 {
		<-renewed
	}
	time.Sleep(30 * time.Millisecond)
	if len(renewed) != 0 {
		t.Fatal("timer was still renewed after the command ended")
	}
}

func TestHeadlessWithoutTerminalDoesNotAuthenticate(t *testing.T) {
	defer reporting.Set(reporting.LogReporter{})()
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	previous := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = previous }()
	if err := sudoAuthenticate(context.Background()); !errors.Is(err, errNoSudoTerminal) {
		t.Fatalf("error = %v, want errNoSudoTerminal", err)
	}
}
