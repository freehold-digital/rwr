# Tasks

## 1. Guard the behavior that stays

- [x] 1.1 Add a test in `internal/status/status_test.go`: a journal with a file apply followed by a `reverse` event for the same identity, and a plan that no longer declares the file, yields no stale row. A second case (apply, reverse, apply) yields a stale row. Verify: `go test ./internal/status/ -run Reversal` passes, and fails if the `!entry.Reversed` filter in `Rows` is removed.
- [x] 1.2 Rewrite the five `internal/state/state_test.go` reversal tests (`TestJournal_ReversalIsAnEvent`, `_ReversalMatchesAcrossAContentChange`, `_ReapplyAfterReversalIsLiveAgain`, `_ReapplyAfterReversalIsLiveAgainForPackages`, `_ReversalAfterTheLastApplyStillCancelsIt`) to write `reverse` events as raw JSONL lines through a small test helper instead of `Writer.Reverse`, and replace `Unreversed` assertions with a `live` test helper that filters `Applies(...)` on `!Reversed`. Verify: `go test ./internal/state/` passes before any production code is removed.

## 2. Remove the command

- [x] 2.1 Add a test in `cmd/` that runs `NewRootCmd(app)` with args `uninstall` and asserts a non-zero result with an unknown-command error. Verify: the test fails on the current tree.
- [x] 2.2 Delete `cmd/uninstall.go` and its `AddCommand(newUninstallCmd(app))` line in `cmd/root.go`. Verify: the 2.1 test passes and `go build ./...` succeeds.
- [x] 2.3 Delete `internal/uninstall/` (`uninstall.go`, `uninstall_test.go`, `uninstall_service_test.go`). Verify: `go build ./...` and `go vet ./...` succeed, and `grep -rn "internal/uninstall" --include=*.go .` returns nothing.

## 3. Remove reversal-only journal code

- [x] 3.1 Remove `Writer.Reverse` from `internal/state/state.go` and update the event-kind comment so `reverse` is described as read-only (written by versions before v0.8.0). Keep the `case "reverse"` fold in `read.go`. Verify: the 1.1 and 1.2 tests still pass.
- [x] 3.2 Remove `state.Unreversed`. Verify: `go build ./...` succeeds and `grep -rn "Unreversed" --include=*.go .` returns nothing.
- [x] 3.3 Remove `Elevated` from `state.Entry`, `state.Event`, the v1 `legacyEntries` struct, and the places that copy it. Add a state test that reads a journal line carrying `"elevated":true` and asserts it still parses as an apply. Verify: `go test ./internal/state/` passes.
- [x] 3.4 Update the comments in `internal/processors/journal.go` (`fileJournalIdentity`) and `internal/processors/progress.go` that justify identities by uninstall, so they cite `rwr status` instead. Verify: `grep -rni "uninstall" internal/processors/*.go` returns nothing.

## 4. Documentation

- [x] 4.1 README: remove the `rwr uninstall` feature line, its command-table row, and rename the docs link to "Run records and status". Verify: `grep -n uninstall README.md` returns nothing.
- [x] 4.2 `docs/state.md`: fix the intro (it describes per-run JSON files; the current format is the JSONL journal), drop the "`rwr uninstall`" section, and describe `reverse` events as historical and read-only. Verify: the page describes only behavior the code has.
- [x] 4.3 `docs/cli/command-and-flags.md`: remove the `rwr uninstall` section. `docs/blueprints/omarchy.md`: remove the sentence about generic uninstall. Verify: `grep -rn "rwr uninstall" docs/` returns nothing.
- [x] 4.4 `AGENTS.md`: remove uninstall from the journal description, the "Uninstall never reads blueprints" bullet, and the "Where to look" pointer. Verify: `grep -n -i uninstall AGENTS.md` shows only the note that the command was removed and why, and that `reverse` events are read-only history.

## 5. Integration check

- [x] 5.1 Run `mise run ci` (tests, lint, govulncheck) and `mise run test:coverage:summary`. Verify: all pass, and total coverage stays at or above the 50% gate.
- [x] 5.2 Build the binary and run `./rwr uninstall` and `./rwr status` against a copy of a real journal that contains `reverse` events. Verify: uninstall exits non-zero with an unknown-command error, and status output matches what the previous release prints for the same journal.

## Workflow follow-up

- Mark the change **BREAKING** in the v0.8.0 release note, with the migration from the REMOVED requirement.
- Archive the change with `openspec archive remove-uninstall-command`, then replace the `TBD` Purpose in `openspec/specs/state-tracking/spec.md`.
