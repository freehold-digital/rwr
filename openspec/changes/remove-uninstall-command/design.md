# Design

## Context

See proposal.md (Why) for the reason. This section covers only what shapes the
removal.

- `cmd/uninstall.go` is the only caller of `internal/uninstall`,
  `state.Unreversed`, and `state.Writer.Reverse`.
- `state.Applies` folds `reverse` events into `Entry.Reversed`.
  `internal/status/status.go` reads `Entry.Reversed` so that it does not report
  a removed resource as stale. `rwr diff` does not read it.
- `Entry.Elevated` and `Event.Elevated` exist only for uninstall. The
  processors never set them (`journalAppend` leaves `Elevated` false), so
  nothing real is lost by removing them.
- File identities carry `sha256`. Status uses it to tell "unchanged" from
  "modified", so it stays.
- Journals on existing machines hold `reverse` events. This machine's journal
  does not, but other users' journals may.
- `internal/state/state_test.go` has five tests that call `Writer.Reverse` to
  set up reversal cases.

## Goals / Non-Goals

**Goals:**

- Remove the command and every piece of code that exists only to support it.
- Keep `rwr status` output the same for existing journals.

**Non-Goals:**

- Changing the journal format version or rewriting existing journals.
- Changing what processors journal. Packages that were already installed are
  still journaled as `ok` installs. Without uninstall, this only affects how
  `rwr status` counts them, and that is a separate issue.
- Changing blueprint `delete`/`remove` actions or provider `remove` verbs.
- Pruning `legacyEntries` (v1 run files). Status still reads them.

## Decisions

**Remove the command outright; no stub.** After this change, `rwr uninstall`
gets cobra's `unknown command "uninstall" for "rwr"` error and exits non-zero.
A hidden stub that prints a migration hint would keep a command name alive in
order to explain that the command is gone. rwr is pre-1.0, and the release
note carries the migration. Alternative considered: a hidden command that
prints the hint for one minor release. Rejected because it is more code to
remove later and adds little over the release note.

**Keep reading `reverse` events; stop writing them.** Keep the
`case "reverse"` branch and the position logic in `state.Applies`, along with
`Entry.Reversed`. Remove `Writer.Reverse`. If reverse events were dropped from
the fold, resources removed by an earlier `rwr uninstall` would show up as
stale in `rwr status`. Keeping the reader costs about ten lines. Alternative
considered: drop reverse handling and accept the one-time stale rows. Rejected
because it changes status output for existing users with no gain.

**Remove `Unreversed`.** Its only caller is uninstall. Status already filters
on `Entry.Reversed` itself.

**Remove `Elevated` from `Entry` and `Event`.** `encoding/json` ignores unknown
fields, so old journal lines that have `"elevated"` still parse. The v1
`legacyEntries` struct drops the field too.

**Rewrite the reversal tests with raw journal lines.** The five
`state_test.go` tests keep their assertions (reversal cancels an earlier apply,
re-apply revives it, matching across a content change, packages). They build
their `reverse` events by writing JSONL lines to the journal instead of calling
`Writer.Reverse`. They now test the read path that stays.

**Add a status test for recorded reversals.** No status test currently proves
that a reversed entry is not reported as stale. Add one, so the "stays the same
for existing journals" goal is guarded by a test that fails if the fold or the
status filter loses reversal handling.

## Risks / Trade-offs

- [A user relies on `rwr uninstall` in a script] → The breaking change is
  marked in the release note with the migration (blueprint `delete`/`remove` +
  `rwr all`). The command exits non-zero, so the script fails loudly instead of
  silently doing nothing.
- [Removing the command leaves no way to clean up after a run] → This is
  intended. The blueprint is the source of truth, and removal is declared there.
- [Stale entries pile up in `rwr status` with no way to clear them] → This was
  already true for anything uninstall skipped. Pruning stale records from
  status is a separate decision.

## Migration Plan

Ship it in the next minor release (v0.8.0) with a **BREAKING** release note.
There is no data migration, because existing journals are read as they are. To
roll back, revert the commit. Journals written in the meantime contain no
reverse events and no `elevated` fields, and the old reader accepts both.
