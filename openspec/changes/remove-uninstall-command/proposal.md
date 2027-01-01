# Proposal

## Why

`rwr uninstall` deletes things that rwr never created. It reverses every
journaled apply the same way and ignores the action that was recorded:

- A `chmod`, `chown`, or `chgrp` on a file the blueprint kept is reversed by
  deleting that file.
- A service action such as `start` is reversed with `systemctl disable --now`.
- A `pull` into an existing checkout is reversed by deleting the checkout.
- A package that was already installed is journaled as an install, and
  uninstall removes it.

The hash guard only proves that the content is unchanged. It does not prove that
deleting the file was intended. To make uninstall a true undo, rwr would need to
track provenance and prior state for every resource. rwr is a provisioning tool
for fresh machines, and the blueprint is the source of truth. An undo command
does not fit that design, so this change removes it instead of fixing it.

## What Changes

- **BREAKING** Remove the `rwr uninstall` command. Running it now fails as an
  unknown command and changes nothing.
- Remove the reversal code that only uninstall uses: the `internal/uninstall`
  package, the journal's reverse-event writer, the "unreversed" view of the
  journal, and the `elevated` field on journal entries.
- Keep the run journal. `rwr status` and `rwr diff` still read it. New runs
  write `run`, `apply`, and `finish` events, and no longer write `reverse`
  events.
- Keep reading `reverse` events that are already in existing journals, so
  `rwr status` does not start listing previously uninstalled resources as
  stale.
- Keep the blueprint actions that remove things unchanged: `action: delete` for
  files and directories, `action: remove` for packages and fonts, and
  `action: stop` or `action: disable` for services. A service `action: delete`
  removes the service definition named in its `file` field. These actions are
  how a blueprint removes things.
- Remove uninstall from the README, `docs/state.md`,
  `docs/cli/command-and-flags.md`, `docs/blueprints/omarchy.md`, and
  `AGENTS.md`.

Existing blueprints: nothing breaks. No blueprint key, type, or action changes,
and every `examples/` tree stays valid. Only scripts or habits that call
`rwr uninstall` are affected.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `state-tracking`: the "Uninstall reverses only what is honestly reversible"
  requirement is removed. The journaling requirement no longer promises an
  identity that is "sufficient to reverse" an apply. A new requirement says how
  reverse events already in a journal are read.

## Impact

- Code: `cmd/uninstall.go` and its registration in `cmd/root.go`;
  `internal/uninstall/` and its tests; `internal/state` (`Writer.Reverse`,
  `Unreversed`, `Entry.Elevated`, `Event.Elevated`); comments in
  `internal/processors/journal.go` and `progress.go` that refer to uninstall.
- Unchanged: `internal/status` (it still folds reverse events), `rwr diff`,
  file `sha256` identities (status uses them to detect changes), and provider
  `remove` verbs in `internal/system/definitions/*.cue` (package managers' own
  uninstall commands, used by blueprint `action: remove`).
- Docs: README, `docs/state.md`, `docs/cli/command-and-flags.md`,
  `docs/blueprints/omarchy.md`, `AGENTS.md`.
- Release: v0.x, so this ships in a minor release with a release note.
