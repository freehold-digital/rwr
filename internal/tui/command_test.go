//go:build !windows

package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/freehold-digital/rwr/internal/prompts"
	"github.com/freehold-digital/rwr/internal/reporting"
	"github.com/freehold-digital/rwr/internal/system"
	"github.com/freehold-digital/rwr/internal/types"
)

// sudoFixture keeps its record per session, as real sudo does: a command that
// starts a new session does not find it. "-S -v" asks on stdin like sudo with a
// fingerprint module followed by a password.
const sudoFixture = `#!/bin/sh
record="$RWR_TEST_SUDO_DIR/record.$(ps -o sess= -p $$ | tr -d ' ')"
prompt() {
  printf 'Place your right index finger on the fingerprint reader\n' >&2
  printf 'x' >> "$RWR_TEST_SUDO_DIR/asked"
  while [ ! -e "$RWR_TEST_SUDO_DIR/finger-failed" ]; do sleep 0.02; done
  stty -echo
  printf '[sudo] password for tester: ' >&2
  IFS= read -r password
  stty echo
  [ "$password" = 'sudo-fixture-password' ] || exit 3
  : > "$record"
  while [ ! -e "$RWR_TEST_SUDO_DIR/release" ]; do sleep 0.02; done
}
case "$1 $2" in
  '-n -v') [ -e "$record" ]; exit ;;
  '-S -v') prompt; exit 0 ;;
esac
if [ "$1" = -n ]; then
  [ -e "$record" ] || { echo 'sudo: a password is required' >&2; exit 1; }
  shift
fi
[ "$1" = -u ] && shift 2
[ "$1" = -- ] && shift
exec "$@"
`

func installSudoFixture(t *testing.T) (dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(sudoFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RWR_TEST_SUDO_DIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(system.BeginRun())
	return dir
}

func timesAsked(t *testing.T, dir string) int {
	t.Helper()
	asked, err := os.ReadFile(filepath.Join(dir, "asked"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return len(asked)
}

// The whole point of sudo's timer: one visible prompt, then every package,
// alternate-user command and script uses it.
func TestSudoPromptIsVisibleAndAsksOncePerRun(t *testing.T) {
	dir := installSudoFixture(t)
	p := startFormProgram(t)
	result := make(chan error, 1)
	go func() {
		result <- func() error {
			for range 3 {
				if err := system.RunCommand(types.Command{Exec: "sh", Args: []string{"-c", "IFS= read -r in; test \"$in\" = child-input && echo package-installed"}, Stdin: "child-input\n", Elevated: true}, false); err != nil {
					return err
				}
			}
			if _, err := system.RunCommandOutput(types.Command{Exec: "true", AsUser: "builder"}, false); err != nil {
				return err
			}
			if err := system.RunCommand(types.Command{Exec: "sh", Args: []string{"-c", "sudo true"}, Escalates: true}, false); err != nil {
				return err
			}
			return system.RunCommand(types.Command{Exec: "sh", Args: []string{"-c", "sudo true"}, MayEscalate: true}, false)
		}()
	}()
	waitFormView(t, p, "sudo · Fingerprint")
	waitFormView(t, p, "Place your right index finger")
	if err := os.WriteFile(filepath.Join(dir, "finger-failed"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitFormView(t, p, "sudo · Password")
	p.Send(tea.PasteMsg{Content: "sudo-fixture-password"})
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	// Check the screen while the popup is still open, after sudo has the password.
	for deadline := time.Now().Add(10 * time.Second); ; {
		if records, _ := filepath.Glob(filepath.Join(dir, "record.*")); len(records) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sudo never accepted the password")
		}
		time.Sleep(10 * time.Millisecond)
	}
	shown := make(chan string, 1)
	p.Send(inspectForm(func(m *Model) { shown <- m.View().Content }))
	if screen := <-shown; !strings.Contains(screen, "sudo · Password") || strings.Contains(screen, "sudo-fixture-password") {
		t.Fatalf("popup closed early or shows the password:\n%s", plain(screen))
	}
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run stalled after authentication")
	}
	if got := timesAsked(t, dir); got != 1 {
		t.Fatalf("sudo asked %d times in one run, want 1", got)
	}
	leaked := make(chan bool, 1)
	p.Send(inspectForm(func(m *Model) {
		for _, record := range m.store.Records(m.store.NewView("")) {
			if strings.Contains(record.Msg, "sudo-fixture-password") {
				leaked <- true
				return
			}
		}
		leaked <- strings.Contains(m.View().Content, "sudo-fixture-password")
	}))
	if <-leaked {
		t.Fatal("the password reached the screen or the log")
	}
}

// A sudo popup right after a GitHub popup must open and take the input.
func TestSudoPromptAfterGitHubPopup(t *testing.T) {
	dir := installSudoFixture(t)
	for _, name := range []string{"finger-failed", "release"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := startFormProgram(t)
	result := make(chan error, 1)
	go func() {
		choice, err := prompts.PromptGitHubAuthMethod()
		if err == nil && choice != prompts.GitHubAuthSkip {
			err = errors.New("unexpected GitHub choice")
		}
		if err == nil {
			err = system.RunCommand(types.Command{Exec: "true", Elevated: true}, false)
		}
		result <- err
	}()
	waitFormView(t, p, "GitHub authentication required")
	p.Send(tea.KeyPressMsg{Code: tea.KeyDown})
	p.Send(tea.KeyPressMsg{Code: tea.KeyDown})
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFormView(t, p, "sudo · Password")
	p.Send(tea.PasteMsg{Content: "sudo-fixture-password"})
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sudo stalled after the GitHub popup")
	}
}

// Real sudo runs as root and cannot be killed, so cancelling must not wait for
// the fingerprint reader to time out.
func TestCancellingSudoPromptStopsTheCommand(t *testing.T) {
	installSudoFixture(t)
	p := startFormProgram(t)
	result := make(chan error, 1)
	go func() { result <- system.RunCommand(types.Command{Exec: "true", Elevated: true}, false) }()
	waitFormView(t, p, "sudo · Fingerprint")
	p.Send(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	select {
	case err := <-result:
		if !errors.Is(err, system.ErrSudoAuthentication) {
			t.Fatalf("error = %v, want ErrSudoAuthentication", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled prompt is still waiting")
	}
}

func TestSudoMethodFollowsThePrompt(t *testing.T) {
	t.Parallel()
	for screen, want := range map[string]string{
		"Place your right index finger on the fingerprint reader": "Fingerprint",
		"Swipe your finger across the reader":                     "Fingerprint",
		"Please touch the device.":                                "Security key",
		"Look at the camera":                                      "Face",
		"PIN for card:":                                           "Smart card",
		"Verification code:":                                      "One-time code",
		"[sudo] password for levi:":                               "Password",
		"Place your finger on the reader\nVerification timed out\n[sudo] password for levi:": "Password",
		"Bitte warten":                  "Authentication",
		"[sudo] password for finger:":   "Password",
		"[sudo] password for faceless:": "Password",
		"Password:":                     "Password",
	} {
		if got, _ := sudoMethodFor(screen); got.title != want {
			t.Errorf("%q = %s, want %s", screen, got.title, want)
		}
	}
}

func TestToolTextFitsItsPopup(t *testing.T) {
	p := startFormProgram(t)
	// The tool prints once, so the dashboard must know its size first.
	for sized := false; !sized; {
		seen := make(chan bool, 1)
		p.Send(inspectForm(func(m *Model) { seen <- m.width == 100 }))
		sized = <-seen
	}
	// Print a ruler as wide as the terminal: it must stay on one row.
	command := exec.Command("sh", "-c", `cols=$(stty size | cut -d" " -f2); printf "A%*s\n" "$((cols-1))" Z | tr " " "="; sleep 5`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = reporting.RunInteractiveCommand(ctx, command, nil, true) }()
	waitFormView(t, p, "A"+strings.Repeat("=", 54)+"Z")
}

func TestPopupIsAsTallAsItsContent(t *testing.T) {
	t.Parallel()
	blank := strings.Repeat("\n        ", 14)
	if got := fitScreen("one line"+blank, 0); got != "one line" {
		t.Errorf("fitScreen kept unused rows: %q", got)
	}
	if got := fitScreen("one line"+blank, 2); strings.Count(got, "\n") != 2 {
		t.Errorf("fitScreen hid the cursor row: %q", got)
	}
	if got := fitScreen("top"+blank+"\nbottom", 0); !strings.HasSuffix(got, "bottom") {
		t.Errorf("fitScreen hid output below the cursor: %q", got)
	}
}

func TestExternalToolUsesPopupPTYWithPrivateMaskedOutput(t *testing.T) {
	p := startFormProgram(t)
	result := make(chan error, 1)
	// This fixture requires a real controlling terminal, disables echo for the
	// answer, then deliberately emits a known secret to exercise redaction.
	cmd := exec.Command("sh", "-c", `test -t 0 && test -t 1 || exit 2
stty -echo
printf 'Enter verification code: '
IFS= read -r answer
test "$answer" = 'popup-secret' || exit 3
printf '\nReceived popup-secret\nPress Enter to finish: '
IFS= read -r finish
stty echo`)
	go func() {
		result <- reporting.RunInteractiveCommand(context.Background(), cmd, []string{"popup-secret"}, true)
	}()
	waitFormView(t, p, "Enter verification code")
	p.Send(tea.WindowSizeMsg{Width: 80, Height: 28})
	p.Send(tea.PasteMsg{Content: "popup-secret"})
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFormView(t, p, "Received [redacted]")
	checked := make(chan bool, 1)
	p.Send(inspectForm(func(m *Model) {
		view := m.View().Content
		logs := m.store.Records(m.store.NewView(""))
		checked <- !strings.Contains(view, "popup-secret") && len(logs) == 0
	}))
	if !<-checked {
		t.Fatal("private tool output leaked to the popup or log store")
	}
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tool did not complete inside its popup")
	}
}

func TestExternalToolPopupCancellationStopsChild(t *testing.T) {
	p := startFormProgram(t)
	result := make(chan error, 1)
	cmd := exec.Command("sh", "-c", "printf 'Waiting for external authorization'; sleep 30 & wait")
	go func() { result <- reporting.RunInteractiveCommand(context.Background(), cmd, nil, true) }()
	waitFormView(t, p, "Waiting for external authorization")
	p.Send(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	select {
	case err := <-result:
		if !errors.Is(err, reporting.ErrPromptCancelled) {
			t.Fatalf("cancel = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled tool and its child kept running")
	}
}

func TestProductionExecutorPreservesPrivateSuppliedInput(t *testing.T) {
	p := startFormProgram(t)
	result := make(chan error, 1)
	go func() {
		result <- system.RunCommand(types.Command{Exec: "sh", Interactive: true, Stdin: "prefed-private-value\nprefed-second-value\n", Args: []string{"-c", `
test -t 0 || exit 4
IFS= read -r supplied
test "$supplied" = 'prefed-private-value' || exit 2
IFS= read -r second
test "$second" = 'prefed-second-value' || exit 5
stty -echo
printf 'Supplied input accepted; enter password: '
IFS= read -r answer
test "$answer" = 'later-unknown-password' || exit 3
stty echo
printf '\nPassword accepted\nPress Enter to finish: '
IFS= read -r finish
`}}, false)
	}()
	waitFormView(t, p, "Supplied input accepted")
	checked := make(chan bool, 1)
	p.Send(inspectForm(func(m *Model) { checked <- strings.Contains(m.View().Content, "prefed-") }))
	if <-checked {
		t.Fatal("pre-fed input was echoed by the PTY")
	}
	p.Send(tea.PasteMsg{Content: "later-unknown-password"})
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFormView(t, p, "Password accepted")
	p.Send(inspectForm(func(m *Model) { checked <- strings.Contains(m.View().Content, "later-unknown-password") }))
	if <-checked {
		t.Fatal("later password was echoed despite the child's stdin echo setting")
	}
	p.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("production executor did not preserve popup input after supplied stdin")
	}
	p.Send(inspectForm(func(m *Model) {
		captured := false
		for _, record := range m.store.Records(m.store.NewView("")) {
			if strings.Contains(record.Msg, "Password accepted") {
				captured = true
			}
			if strings.Contains(record.Msg, "prefed-") || strings.Contains(record.Msg, "later-unknown-password") {
				checked <- false
				return
			}
		}
		checked <- captured
	}))
	if !<-checked {
		t.Fatal("command log capture was missing or persisted a password")
	}
}

func TestInvalidInitialInputRefusedBeforeChildStarts(t *testing.T) {
	t.Parallel()
	for name, input := range map[string]string{
		"unterminated":     "private-input",
		"oversized":        strings.Repeat("x", 4096) + "\n",
		"terminal control": "private\x03input\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command("sh", "-c", "exit 0")
			cmd.Stdin = strings.NewReader(input)
			child, err := startPopupPTY(context.Background(), cmd, 56, 16, false)
			if child != nil {
				closePopupIO(child)
			}
			if err == nil || cmd.Process != nil {
				t.Fatalf("invalid initial input launched a child: process=%v error=%v", cmd.Process, err)
			}
			if strings.Contains(err.Error(), "private") {
				t.Fatal("invalid input appeared in the error")
			}
		})
	}
}

type popupInputReader func([]byte) (int, error)

func (r popupInputReader) Read(p []byte) (int, error) { return r(p) }

func TestCanceledInitialInputDoesNotStartChild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.Command("sh", "-c", "exit 0")
	cmd.Stdin = popupInputReader(func(p []byte) (int, error) { cancel(); return copy(p, "initial\n"), io.EOF })
	child, err := startPopupPTY(ctx, cmd, 56, 16, false)
	if child != nil {
		closePopupIO(child)
	}
	if !errors.Is(err, context.Canceled) || cmd.Process != nil {
		t.Fatalf("canceled staging launched a child: process=%v error=%v", cmd.Process, err)
	}
}

func TestToolThatDoesNotReadCannotFreezeDashboardOnPaste(t *testing.T) {
	p := startFormProgram(t)
	result := make(chan error, 1)
	cmd := exec.Command("sh", "-c", "stty -echo; printf 'Ready for oversized input'; sleep 30")
	go func() { result <- reporting.RunInteractiveCommand(context.Background(), cmd, nil, true) }()
	waitFormView(t, p, "Ready for oversized input")
	p.Send(tea.PasteMsg{Content: strings.Repeat("x", 1<<20)})
	select {
	case err := <-result:
		if !errors.Is(err, reporting.ErrPromptCancelled) {
			t.Fatalf("overflow = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unread tool input froze the dashboard")
	}
}
