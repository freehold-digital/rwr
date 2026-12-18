# AGENTS.md

Guidance for agents working in this repository. RWR ("Rinse, Wash, Repeat") is a
Go CLI that rebuilds a workstation from version-controlled "blueprint" files
(YAML/JSON/TOML/CUE): packages, repositories, files, services, users, SSH keys,
fonts, git checkouts, scripts, and desktop configuration, including
Omarchy/Hyprland. Module path: `github.com/freehold-digital/rwr`.

## Commands

Development tooling is managed by [mise](https://mise.jdx.dev/) (`mise install`).
Prefer the mise tasks over raw go commands:

```sh
mise run build            # go build .
mise run test             # gotestsum ./... (all packages)
mise run test:unit        # internal/... only
mise run test:watch       # gotestsum --watch
mise run lint             # golangci-lint (pinned v2.15.0, same as CI)
mise run ci               # test + lint + govulncheck (full local gate)
mise run security         # govulncheck via tools/security/go.mod
mise run providers:vet    # cue vet ./internal/system/definitions/
mise run test:coverage:summary  # go tool cover total + scripts/coverage-gate.sh
mise run start -- <args>  # go run . <args>
```

Raw equivalents: `go build ./...`, `go test ./...`, `go test -race ./...`,
`golangci-lint run`. Coverage gate: `scripts/coverage-gate.sh`. The threshold is
50% (env `COVERAGE_THRESHOLD`) and only ratchets upward. The baseline is
recorded in
`openspec/changes/archive/2026-08-03-add-coverage-reporting/baseline.md`.

Git hooks come from hk (`hk.pkl`), installed by mise postinstall: pre-commit
(fmt/vet/lint, auto-fix), pre-push (`go test -race ./...`, govulncheck, gosec).

There is no Makefile. `mise.toml` is the task list. CI reads the Go version
from `go.mod` (`go-version-file`), so bump the `go` directive to pick up
standard-library security fixes.

## Repository layout

- `main.go` → `cmd.Execute()` (`cmd/`). The Cobra tree is built by
  `NewRootCmd(app)` against a shared `AppConfig`. `PersistentPreRunE` wires
  config, init-file resolution, and OS detection. There is no package-level
  mutable state beyond the tree.
- `internal/processors/`: the blueprint execution engine. There is no
  `Processor` interface. Each processor is a package-level `Process<X>(...)`
  func, wired by a hand-written switch in `All()` (`all.go`). Bootstrap runs
  first, then `defaultRunOrder` in `blueprints.go` (credentials → repositories
  → packages → ssh_keys → users → files → fonts → services → git → scripts →
  configuration). The `packageManager` step runs *before* the loop
  (`preparePackageManagers`).
- `internal/system/`: executor, dry-run, cancellation, OS detection, sudo
  bridge, and the provider system. `providers.go` loads provider definitions:
  embedded CUE from `internal/system/definitions/*.cue`, overridable from disk.
  `embedded.go` evaluates and validates them with cuelang.org/go. `managers.go`
  assembles `OSInfo.PackageManager`. `linux.go`/`macos.go`/`windows.go` and
  `detect.go` build per-platform info. Platform-suffixed files
  (`*_unix.go` = `!windows`, `*_windows.go`) carry matching `//go:build` tags.
  `sudo_peer_{linux,darwin,other}.go` use OS-specific peer-cred checks.
- `internal/types/`: data model (`Command`, `Provider`, blueprint types).
  `BlueprintType*` constants double as directory names and dispatch keys.
- `internal/state/`: append-only JSONL journal
  (`<configdir>/state/journal.jsonl`). v2 events are run, apply, and finish.
  `reverse` events are read-only history from the removed `uninstall` command.
  The journal is evidence for `status`/`diff`, not an undo log.
- `internal/exectest/`: `Recorder`, a `system.Executor` test double that
  records exact argv, elevation, and stdin. Processors take an injected
  executor.
- `cmd/tui_run.go`, `internal/tui/`, `internal/reporting/`: the bubbletea
  dashboard and the headless `LogReporter`. Both consume the same `reporting`
  event stream.
- `openspec/`: specs and changes (see below). `docs/`: user documentation.
  `examples/`: the compatibility contract, validated in CI.

## Control and data flow

`rwr all` → `cmd/run.go` (`runEverything`) → TUI or headless →
`processors.All()` → `SelectRun` (profiles/`--run`/`--only` filtering) →
`GetBlueprints` → `ResolveStage1` (preflight plan, fails before touching the
machine) → bootstrap (if any) → per-processor: resolve blueprint files →
`DecodeBlueprintInto` (strict decode, `schema_version` checked) →
`FilterByProfiles` → progress tracker → processor → journal append via
`progress.go`. Dry-run is enforced centrally in `system.RunCommand` plus an
`IsDryRun()` check inline in every processor. The state writer is nil in
dry-run, so nothing is journaled. Failures are collected in a ledger
(`failures.go`). Interactive runs may halt per item. Headless runs continue and
surface the aggregate as the exit error.

Key non-obvious properties:

- Blueprint files are routed by a path segment that matches a known type.
  Unknown paths are content-sniffed, and multi-type files are subset per
  processor (`subsetForProcessor`). `schema_version` is optional: a file
  without it uses the init file's version, or the latest supported version.
- There is no undo. `rwr uninstall` was removed in v0.8.0 because it reversed
  every journaled apply by deleting or disabling it, ignoring the recorded
  action. Removal is declared in blueprints (`action: delete`/`remove`).
- Interactive vs headless is decided per item via `reporting`.
  `system.Cancelled()` is checked at file boundaries. Ctrl-C cancels, and a
  second Ctrl-C exits 130.
- Config precedence (viper): `--init-file` flag > `repository.init-file`
  (config/env `RWR_REPOSITORY_INIT_FILE`) > deprecated `rwr.init-file` > probe
  CWD for `init.yaml|yml|json|toml|cue`. This is unrelated to `config.yaml`
  itself (CLI prefs: `repository.*`, `rwr.configdir`, `log.level`). `RWR_*` env
  keys map dots and hyphens to `_`. A config file cannot name its own
  directory: `configdir` comes from env or flag only.

## Testing

- Table-driven, `t.Parallel()` where safe. Test artifacts go in `t.TempDir()`.
- Command-executing tests use `exectest.Recorder` via `system.SetExecutor(rec)`
  and assert recorded `Call{Exec, Args, Elevated, AsUser, Stdin}`. Never run a
  real sudo or package install.
- Cross-format parity: `internal/processors/testdata/blueprints/{yaml,json,toml}/`
  is loaded via `testdata_helpers_test.go`. Most tests exercise all formats.
- Inject failures with `exectest.Recorder{Err: ...}`, and assert that the
  `failures.go` ledger surfaces in the returned error.
- Platform: `_unix_test.go`/`_windows_test.go` variants exist. The suite assumes
  POSIX in places, so Windows CI is `continue-on-error` (not gating). macOS is
  gating. Build for all three with `go vet ./...` per platform (CI does).
- `examples/` trees are CI-validated. Keep them in sync with behavior changes.

## CI and release

`.github/workflows/go.yml`: build matrix (ubuntu/macos/windows), `go vet`,
`go test -race` + coverage gate (ubuntu only), macOS gating tests, Windows
non-gating, cross-compile of every release target via `goreleaser build
--snapshot`, full `goreleaser release --snapshot` (including cosign signing) on
pushes and same-repo PRs, `cue vet` job, golangci-lint job (v2.15.0, same
config as local). Releases and nightlies run on tag push through goreleaser.
`main.version/commit/date/builtBy/treeState` are injected via `-ldflags` and
must stay in sync with `.goreleaser.yaml` and the var block in `main.go`.

`tools/security/go.mod` pins govulncheck and gosec. CI fails if its `go.sum` is
not tidy. Security posture (gosec, govulncheck) is part of the normal gate, not
optional.

## OpenSpec workflow

Behavior changes are spec-driven. `openspec/specs/<capability>/spec.md` is the
current truth. Never edit it directly. Create a change under
`openspec/changes/<name>/` (proposal/design/tasks + delta specs with `## ADDED/
MODIFIED Requirements`, `### Requirement:` + `#### Scenario: WHEN/THEN`), get it
done, then archive (`openspec archive`), which merges deltas into `specs/`.
Every behavior change needs a test that fails without it. Requirements not yet
implemented are marked "Known Gaps", not described as done.
`openspec/config.yaml` holds the schema and conventions.

## Conventions and gotchas

- **Commands are argv arrays** (`types.Command`), never shell strings. A shell
  is used only when explicitly declared (`exec = "sh"`). Anything concatenating
  a command string is a bug.
- **Blueprints are untrusted input**: no blueprint value may change an elevated
  command, escape a destination directory, or redirect credentials. Secrets are
  withheld from template scope, redacted from logs, never passed in argv
  (stdin only) and not exported to children unless `exposeCredentials` is set.
- **Decode strictly**: unknown keys in blueprints are errors. Do not relax this.
- **Converge, do not fail once**: running `rwr all` twice is the norm, so
  handle already-in-desired-state gracefully. Log-and-exit-0 on a failed item
  is a bug. Record it in the failure ledger.
- **Dry-run**: any processor touching the filesystem or network must check
  `system.IsDryRun()`. The state writer is nil under dry-run.
- **Processors vs system**: processors stay platform-agnostic
  (`runtime.GOOS` switches where needed). Platform mechanics live in
  `internal/system` with build-tag suffix files. Deliberate exception: user
  management backends (`user_shadowutils.go`, `user_opendirectory.go`) are
  runtime-selected, not build-tagged, to keep cross-platform validation working.
- **Naming**: `packageManager.go` is camelCase while siblings are snake_case,
  and `package_manager_prompt_test.go` sits next to
  `packageManager_checksum_test.go`. Match the file you are editing. `plan.go`
  vs `plan_stage2.go` and `repository.go` vs `repository_steps.go` are role
  splits, not duplication.
- **Blueprint type constants** (`internal/types/constants.go`) double as
  directory names and dispatch keys. Renaming one touches constants, dispatch
  switches, docs, and examples.
- **Provider definitions** (`internal/system/definitions/*.cue`): schema-closed,
  no `/tmp/` paths in `#InstallStep`, `distributions:` targeting, `#PacmanFamily`
  etc. Run `mise run providers:vet` after editing. Overrides on disk must not be
  group- or world-writable and must be owned by root or the current user. CWD
  is deliberately not a search path.
- **Windows note**: `process_group_windows.go` and siblings often rely on the
  `_windows.go` suffix alone without explicit `//go:build` lines. Keep both the
  suffix and the tag when adding new files.
- **Journal/state is nil-safe**: dry-run and a missing config dir yield nil
  writers. Never branch on "journal exists". Rely on the no-op.
- **TUI vs headless**: `tui.Active` requires a TTY and honours `--no-tui`/`CI`/
  `TERM=dumb`. Both paths must stay behavior-identical (same `reporting`
  events).
- **Lint exclusions**: `.golangci.yml` runs errcheck except in `_test.go`.
  Everything else (govet, staticcheck, ineffassign, unused, misspell) applies to
  tests too. golangci-lint is pinned to 2.15.0 locally, in hk, and in CI.
- **Exit codes**: a run with failed items exits non-zero even if most items
  succeeded. The interactive halt prompt only appears on a TTY.
- `docs/` describes behavior that exists today. Do not document aspirations
  there. Spec gaps go in openspec "Known Gaps". README and `examples/` are user
  contracts.

## Where to look

- Commands reference: `docs/cli/command-and-flags.md`. Docs index:
  `docs/README.md`.
- Run records: `docs/state.md`. Journal: `internal/state/`.
- Init file / tree layout: `docs/init-file.md`, `docs/blueprints-general.md`.
- Provider authoring: `docs/providers.md`. CUE sources:
  `internal/system/definitions/`.
- Security model: `SECURITY.md`, `openspec/config.yaml` (context section).
