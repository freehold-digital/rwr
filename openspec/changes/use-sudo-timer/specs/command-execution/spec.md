## ADDED Requirements

### Requirement: RWR uses sudo's own timer

RWR SHALL NOT read, store, or forward an administrator password. When sudo
needs authentication, RWR SHALL run sudo itself in a visible popup, or on the
terminal when headless. Later commands SHALL use the timer that sudo keeps.

sudo ties its timer to the terminal and session. The authentication popup and
every captured command SHALL therefore run in RWR's own session, each in its own
process group so that it can be cancelled.

The popup SHALL show the text sudo prints, and an icon and title for the method
it recognizes in that text: fingerprint, security key, face, smart card, one-time
code, or password. Unrecognized text SHALL get a generic icon. The ASCII theme
SHALL use text labels.

While a self-escalating command runs, RWR SHALL renew the timer with `sudo -n -v`
and SHALL stop when the command ends.

#### Scenario: Many packages in one run

- **WHEN** a run installs several packages, manages users, and runs a script that calls sudo
- **THEN** sudo authenticates the operator once while its timer is valid

#### Scenario: Fingerprint falls back to password

- **WHEN** sudo asks for a fingerprint and then for a password
- **THEN** both prompts appear in the popup
- **AND** the icon and title change with the method

#### Scenario: The operator cancels authentication

- **WHEN** the operator presses Ctrl-C in the popup
- **THEN** the waiting command fails at once, without waiting for sudo's reader to time out

### Requirement: The log follows the run

The dashboard log SHALL show the running section and its newest line. Selecting a
section or scrolling SHALL pin the log only until the next section starts.
Scrolling or paging back to the bottom SHALL resume following.

Each log record SHALL take exactly one row. The log panel SHALL stay on screen at
its minimum height; checklist rows SHALL give way first.

#### Scenario: A section starts while the log is pinned

- **WHEN** the operator has pinned the log on a section and the next section starts
- **THEN** the log shows the new section, live

#### Scenario: Records wider than the panel

- **WHEN** log records are longer than the panel is wide
- **THEN** each is cut to one row and the newest record stays visible

### Requirement: Checks of sudo's timer never prompt or delay cancellation

Before running a command that is elevated, runs as another user, or may invoke
`sudo` itself, RWR SHALL check sudo's timer using exactly `sudo -n -v`. The check
SHALL NOT prompt.

The check SHALL use the active run context and a bounded timeout. Cancelling the
run SHALL cancel an in-flight check immediately. RWR SHALL cache both a warm and
a cold result for one minute so a stalled policy backend cannot impose its full
timeout once per package. A cached cold result SHALL NOT be treated as warm. A
command that may call sudo itself SHALL clear the cached result when it ends,
because it may have reset sudo's timer.

Command stdin SHALL never carry authentication input.

A provider-wide escalation declaration SHALL be narrowed when the operation can
be classified: Homebrew formulae run without a sudo check, while casks keep it.

#### Scenario: Sudo needs authentication

- **WHEN** `sudo -n -v` reports that authentication is needed
- **THEN** RWR runs `sudo -S -v` in a popup, or `sudo -v` on the terminal when headless
- **AND** the actual command then runs captured by the TUI

#### Scenario: A Homebrew formula with an expired sudo timer

- **WHEN** Homebrew metadata classifies a package operation as a formula
- **THEN** the command remains captured by the TUI
- **AND** sudo does not prompt for that package

#### Scenario: The sudo policy backend stalls

- **WHEN** the non-interactive sudo check reaches its timeout
- **THEN** the result is cached briefly as cold
- **AND** adjacent package commands do not each repeat the stalled check

#### Scenario: No terminal is available

- **WHEN** sudo needs authentication and stdin is not a terminal
- **THEN** RWR does not attempt to authenticate
- **AND** the command proceeds so command-scoped `NOPASSWD` policies still work

#### Scenario: The operator cancels during the sudo check

- **WHEN** the operator cancels the run while the sudo check is blocked
- **THEN** the check stops through the run context without waiting for its
  fallback timeout

### Requirement: Nested sudo calls use the same popup

A captured command that calls `sudo` by name under the dashboard SHALL find RWR's
wrapper first in `PATH`. When sudo's timer has expired, the wrapper SHALL ask the
running RWR, over a socket in a private `0700` directory, to authenticate in the
popup, and SHALL then run the real `sudo -n`. No password SHALL pass through the
wrapper or the socket.

An explicit `sudo -n` SHALL stay noninteractive. A command that never calls sudo
SHALL NOT prompt and SHALL NOT require sudo to be installed, unless its provider
declares `escalates`. RWR SHALL remove the wrapper and cancel its pending requests
when the command ends.

#### Scenario: A script calls sudo with an expired timer

- **WHEN** a captured script calls `sudo` and sudo needs authentication
- **THEN** the popup opens once and the script's sudo command runs
- **AND** the script's stdin remains available to its commands

#### Scenario: A script never calls sudo

- **WHEN** a captured script does not call `sudo`
- **THEN** no prompt appears

## MODIFIED Requirements

### Requirement: Operator interaction stays inside the dashboard

While the dashboard is active, RWR SHALL retain terminal ownership. Forms,
credential entry, confirmations, and asynchronous authentication instructions
SHALL use shared modal APIs. An interactive external command SHALL receive a
private pseudoterminal rendered inside a modal, with keyboard input, paste,
terminal sizing, and password echo behavior preserved. RWR SHALL NOT suspend
the dashboard to let a prompt or tool own the real terminal.

A tool's popup SHALL be sized to the tool's visible output, and its terminal
width SHALL equal the width shown, so output does not wrap twice.

Known secrets SHALL be redacted from tool output across write boundaries.
Authentication output marked private SHALL be displayed without entering run
logs. Cancellation or loss of the dashboard SHALL stop the modal's background
work and child process; Unix cancellation SHALL stop the child process group.
Headless invocations SHALL retain direct terminal interaction.

A failed captured command SHALL include a bounded, redacted tail of stderr in
its returned error. A package processor SHALL stop issuing commands when that
error proves the package manager is systemically unavailable, including a locked
pacman database or failed sudo authorization.

Pacman package installation SHALL use the system's existing synchronized package
databases and SHALL mark already up-to-date packages as satisfied. Installing an
individual package SHALL NOT refresh databases or create an Arch partial-upgrade
state.

Visible masked credential prompts SHALL own keyboard and paste input ahead of
underlying forms. Completing an overlay or asynchronous form SHALL preserve any
other pending interaction instead of returning the dashboard to running state.

Pre-supplied interactive input SHALL be staged without echo before starting the
child or forwarding operator input. The child SHALL retain a TTY on stdin and
control echo for subsequent input. RWR SHALL refuse input that cannot be queued
intact. Canceling an operator choice SHALL propagate cancellation, never approve
its default action.

#### Scenario: An external tool asks for MFA

- **WHEN** an interactive credential tool requests a verification code
- **THEN** its instructions and input appear in a modal terminal pane
- **AND** the dashboard remains visible and owns the terminal

#### Scenario: A tool popup is canceled

- **WHEN** the operator presses Ctrl-C in the external-tool popup
- **THEN** the tool is stopped and the dashboard remains active

#### Scenario: Sudo and GitHub authentication overlap

- **WHEN** sudo needs authentication after a GitHub form closes
- **THEN** the sudo popup opens and receives keyboard and paste input

#### Scenario: A raw terminal handoff is attempted

- **WHEN** code requests a raw terminal callback while the dashboard is active
- **THEN** the callback is refused without releasing the terminal

#### Scenario: Pacman's database is locked

- **WHEN** pacman reports that its database cannot be locked
- **THEN** the failure shown by the dashboard includes that diagnostic
- **AND** remaining pacman and AUR package commands are not attempted

#### Scenario: Initial input is followed by a password prompt

- **WHEN** an interactive command receives pre-supplied input and later disables
  echo through stdin to request a new password
- **THEN** neither the initial input nor that password appears in the popup or log

#### Scenario: The package-manager chooser is canceled

- **WHEN** an operator cancels the chooser on a fresh Mac
- **THEN** RWR returns cancellation without installing the default package manager

### Requirement: Elevation is per-command and terminates option parsing

RWR SHALL apply elevation per command, from the command's own `Elevated` and
`AsUser` fields. RWR SHALL NOT acquire elevation for the whole run.

On a non-Windows host:

- `Elevated: true` SHALL produce `sudo -- <exec> <args...>`.
- `AsUser: "<name>"` SHALL produce `sudo -u <name> -- <exec> <args...>`.
- A captured elevated command under the dashboard SHALL add `-n` before these
  options, so sudo cannot prompt out of sight.
- Neither set SHALL produce `<exec> <args...>` with no `sudo`.

The `--` separator SHALL be present so a program whose name begins with a dash
cannot be absorbed as a `sudo` option.

On Windows, `Elevated` SHALL be a no-op at this layer: there is no `sudo`
equivalent. A processor that genuinely needs elevation on Windows SHALL raise it
itself through `Start-Process -Verb RunAs`, and SHALL pass the elevated process
its inputs as data rather than as command text - the elevated shell tokenizes its
argument list a second time, so any value interpolated into it becomes code
running as administrator. The Windows registry processor does this by writing a
JSON payload and invoking a constant script via `-EncodedCommand`.

#### Scenario: An elevated command on Linux

- **WHEN** a command with `Elevated: true` runs `pacman` with `-S git` headless
- **THEN** the argv is `sudo -- pacman -S git`
- **AND** the captured dashboard argv is `sudo -n -- pacman -S git`

#### Scenario: A command run as another user

- **WHEN** a command with `AsUser: "levi"` runs `paru` with `-S foo`
- **THEN** the argv is `sudo -u levi -- paru -S foo`

#### Scenario: An unelevated command

- **WHEN** a command with `Elevated: false` and no `AsUser` runs
- **THEN** the argv contains no `sudo` and no shell

#### Scenario: Elevation on Windows

- **WHEN** `GOOS` is `windows` and a command declares `Elevated: true`
- **THEN** the program is spawned directly
- **AND** the argv contains no `sh`, no `cmd /C`, and no `sudo`

### Requirement: Interactive commands reach the terminal

RWR SHALL connect an interactive command's stdin, stdout, and stderr to the
terminal. RWR SHALL NOT buffer stderr for an interactive command.

This exists because `sudo` writes its password prompt to stderr. Capturing it
leaves the run blocked with no indication of what it waits for.

#### Scenario: A command that prompts for a password

- **WHEN** an interactive elevated command runs and `sudo` requires a password
- **THEN** sudo prompts in the command's own popup, or on the terminal when headless
- **AND** the command receives the same terminal for its own interaction

## REMOVED Requirements

### Requirement: Sudo readiness checks never prompt or delay cancellation

**Reason**: It required a masked prompt, a stored password, and askpass.
**Migration**: "RWR uses sudo's own timer" and "Checks of sudo's timer never prompt or delay cancellation" replace it.

### Requirement: Captured nested sudo uses managed prompts

**Reason**: It required RWR to pass the password to nested sudo through askpass.
**Migration**: "Nested sudo calls use the same popup" replaces it.
