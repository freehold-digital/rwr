package reporting

import (
	"context"
	"io"
	"os/exec"
	"sync/atomic"
)

// RunInteractiveCommand gives a tool an embedded terminal popup, or the real
// terminal in headless mode. Private authentication output never enters logs.
func RunInteractiveCommand(ctx context.Context, command *exec.Cmd, secrets []string, private bool) error {
	return RunInteractiveCommandWithStart(ctx, command, secrets, private, nil)
}

// RunInteractiveCommandWithStart calls started once the child is running.
func RunInteractiveCommandWithStart(ctx context.Context, command *exec.Cmd, secrets []string, private bool, started func(*exec.Cmd)) error {
	return RunInteractiveCommandWithDiagnostics(ctx, command, secrets, private, nil, started)
}

// RunInteractiveCommandWithDiagnostics retains redacted command diagnostics
// while preserving the existing terminal output and child-session callback.
func RunInteractiveCommandWithDiagnostics(ctx context.Context, command *exec.Cmd, secrets []string, private bool, diagnostic io.Writer, started func(*exec.Cmd)) error {
	return runTerminalRequest(TerminalReq{Cmd: command, Context: ctx, Secrets: secrets, Private: private, Started: started, Diagnostic: diagnostic})
}

// RunSudoAuthentication shows sudo's own fingerprint and password prompts in a
// popup, or on the real terminal in headless mode. Nothing typed is logged.
func RunSudoAuthentication(ctx context.Context, command *exec.Cmd) error {
	return runTerminalRequest(TerminalReq{Cmd: command, Context: ctx, Private: true, SudoAuth: true})
}

func runTerminalRequest(req TerminalReq) error {
	inline := SupportsInlinePrompts()
	done := make(chan error, 1)
	claim := &atomic.Bool{}
	req.Done, req.Claim = done, claim
	Emit(req)
	select {
	case err := <-done:
		return err
	case <-TerminalLost():
		if claim.CompareAndSwap(false, true) {
			if inline {
				return ErrPromptUnavailable
			}
			req.Claim = nil // already claimed above
			LogReporter{}.Emit(req)
		}
		return <-done
	}
}
