## Terminal interactions

This page targets contributors who write processors or credential providers.
Operators never call these APIs directly.

The dashboard owns the terminal throughout a run. All operator interaction goes
through `internal/reporting`, so processors and credential providers share the
same popup behavior, cancellation handling, and headless fallback.

| Interaction | API |
| --- | --- |
| Choices, text entry, masked credentials, confirmations | `reporting.RunForm(form)` |
| Instructions while an asynchronous task runs, such as OAuth | `reporting.RunFormWithTask(form, task)` |
| Masked credential outside a form | `reporting.RequestSecretContext(ctx, prompt)` |
| `sudo` authentication | `reporting.RunSudoAuthentication(ctx, command)`, called only by `internal/system` |
| File overwrite with diff and apply-to-all choices | `reporting.RequestConfirmationAllWithDetails(prompt, details)` |
| External tool with its own prompts, such as MFA | `reporting.RunInteractiveCommand(ctx, command, secrets, private)` |

Forms render inside the dashboard's modal frame and use its colors. Esc or Ctrl-C
cancels a form. A waiting task receives a canceled context and must stop its
network requests. Form submission never quits the parent dashboard.

When dialogs overlap, masked credential entry takes priority over confirmations
and forms for both rendering and keyboard/paste input. Closing a dialog restores
any waiting interaction underneath it. OAuth completion cannot hide a pending
masked credential prompt.

## sudo

RWR never reads, stores, or forwards the administrator password. `sudo` authenticates the operator and keeps its own timer. RWR uses that timer.

Before a command that needs `sudo`, RWR runs `sudo -n -v`, which checks the timer without a prompt. RWR trusts the result for one minute. If `sudo` needs authentication, RWR runs `sudo -S -v` in a popup. The popup shows the text that `sudo` prints and an icon for the method. Supported methods are fingerprint, security key, face, smart card, one-time code, and password. RWR recognizes the method from English prompt text. Other text gets a generic icon.

`sudo` ties its timer to the terminal and session. The authentication popup and all captured commands therefore stay in RWR's session. Do not start them with `Setsid`: each command then needs its own authentication.

Captured commands run as `sudo -n`, so `sudo` cannot prompt where the operator cannot see it. For a script or package helper that calls `sudo` itself, RWR puts a `sudo` wrapper first in `PATH`. The wrapper asks RWR to open the popup when the timer expires. No password passes through the wrapper.

An `interactive: true` command has a separate terminal session in its popup. `sudo` asks again in that popup.

Limits:

- With `timestamp_timeout=0`, `sudo` keeps no timer, and captured elevated commands fail. Use `--no-tui`.
- A captured script that calls `sudo` by absolute path does not use the wrapper.

## External tools

External tools run in a private pseudoterminal displayed inside a popup. Their output, cursor movement, choices, and password echo settings stay inside that pane. Keyboard input and paste go to the tool. Resizing updates the pane and its pseudoterminal.

Ctrl-C or Ctrl-Esc cancels the tool. Esc remains available to the tool's menus. Unix cancellation kills the child process group.

Unix commands retain a TTY on stdin when initial input is supplied. RWR queues initial lines with echo disabled before starting the child or popup input. It then restores normal terminal settings for the child to control.

Initial input must be newline-terminated text, no larger than 4 KiB, and fit intact in the terminal input buffer. Use non-interactive execution for other input.

Windows ConPTY commands currently require unsupplied stdin. Commands that provide stdin must use non-interactive execution on Windows.

List known credentials in `secrets` so output is scrubbed across write boundaries.
Set `private` for authentication commands: their output is displayed but never
sent to the run log. Password echo is controlled by the tool's pseudoterminal
settings. RWR's own credential fields always use masked input.

Canceling a choice returns an error, never its default selection. A dismissed
package-manager chooser cannot approve installation of the default manager.

In headless mode these APIs use the existing terminal interaction. During a
dashboard run, `WithTerminal` refuses raw handoffs. New code must not call
standalone form `Run`, `tea.Exec`, `tea.ExecProcess`, or read `os.Stdin` directly.
The architecture regression test guards terminal handoffs and standalone forms. The approved raw-input paths are headless fallbacks and pre-dashboard CLI setup.

Tests run real Bubble Tea event loops and local tool fixtures. They cover
selection, token validation and masking, OAuth cancellation, a tool requiring a
controlling TTY, private output, redaction, resize, and child cancellation.
