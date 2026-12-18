# AGENTS.md

Guidance for agents working in this repository. RWR ("Rinse, Wash, Repeat") is a
Go CLI that rebuilds a workstation from version-controlled "blueprint" files
(YAML/JSON/TOML/CUE): packages, repositories, files, services, users, SSH keys,
fonts, git checkouts, scripts, and desktop (incl. Omarchy/Hyprland) configuration.
Module path: `github.com/freehold-digital/rwr`.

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
`golangci-lint run`. Coverage gate: `scripts/coverage-gate.sh` (threshold 50%,
env `COVERAGE_THRESHOLD`, ratchets only upward; baseline recorded in
`openspec/changes/archive/2026-08-03-add-coverage-reporting/baseline.md`).

Git hooks come from hk (`hk.pkl`), installed by mise postinstall: pre-commit
(fmt/vet/lint, auto-fix), pre-push (`go test -race ./...`, govulncheck, gosec).

CI reads the Go version from `go.mod` (`go-version-file`), so bump the `go`
directive to pick up standard-library security fixes.
CI uses `>=1.27.2`.

## Repository layout

- `main.go` → `cmd.Execute()` (`cmd/`). Cobra tree is built by `NewRootCmd(app)`
  against a shared `AppConfig`; `PersistentPreRunE` wires config + init-file
  resolution + OS detection. No package-level mutable state beyond the tree.
- `internal/processors/` — the blueprint execution engine. No `Processor`
  interface: each processor is a package-level `Process<X>(...)` func, wired by a
  hand-written switch in `All()` (`all.go`). Bootstrap runs first, then
  `defaultRunOrder` (`blueprints.go`; credentials → repositories → packages →
  ssh_keys → users → files → fonts → services → git → scripts → configuration).
  The `packageManager` step runs *before* the loop (`preparePackageManagers`).
- `internal/system/` — executor, dry-run, cancellation, OS detection, sudo
  bridge, and the provider system. `providers.go` loads provider definitions
  (embedded CUE from `internal/system/definitions/*.cue`, overridable from disk);
  `embedded.go` evaluates and validates them with cuelang.org/go. `managers.go`
  assembles `OSInfo.PackageManager`; `linux.go`/`macos.go`/`windows.go` and
  `detect.go` build per-platform info. Platform-suffixed files
  (`*_unix.go` = `!windows`, `*_windows.go`) plus matching `//go:build` tags;
  `sudo_peer_{linux,darwin,other}.go` use OS-specific peer-cred checks.
- `internal/types/` — data model (`Command`, `Provider`, blueprint types).
  `BlueprintType*` constants double as directory names and dispatch keys.
- `internal/state/` — append-only JSONL journal (`<configdir>/state/journal.jsonl`,
  v2 events: run/apply/finish; `reverse` is read-only history from the removed
  `uninstall` command). Evidence for `status`/`diff`, not an undo log.
- `internal/exectest/` — `Recorder`, a `system.Executor` test double recording
  exact argv/elevation/stdin; processors take an injected executor.
- `cmd/tui_run.go`, `internal/tui/`, `internal/reporting/` — bubbletea dashboard
  vs headless `LogReporter`; both consume the same `reporting` event stream.
- `openspec/` — specs and changes (see below). `docs/` — user documentation.
  `examples/` — the compatibility contract, validated in CI.

## Control and data flow

`rwr all` → `cmd/run.go` (`runEverything`) → TUI or headless →
`processors.All()` → `SelectRun` (profiles/`--run`/`--only` filtering) →
`GetBlueprints` → `ResolveStage1` (preflight plan; fails before touching the
machine) → bootstrap (if any) → per-processor: resolve blueprint files →
`DecodeBlueprintInto` (strict decode, `schema-version` checked) →
`FilterByProfiles` → progress tracker → processor → journal append via
`progress.go`. Dry-run is enforced centrally in `system.RunCommand` plus an
`IsDryRun()` check inline in every processor; the state writer is nil in
dry-run, so nothing is journaled. Failures are collected in a ledger
(`failures.go`); interactive runs may halt per item, headless runs continue and
surface the aggregate as the exit error.

Key non-obvious properties:

- Blueprint files are routed by path segment matching a known type; unknown
  paths are content-sniffed and multi-type files are subset per processor
  (`subsetForProcessor`). Files must set `schema-version`.
- There is no undo. `rwr uninstall` was removed in v0.8.0 because it reversed
  every journaled apply by deleting or disabling it, ignoring the recorded
  action. Removal is declared in blueprints (`action: delete`/`remove`).
- Interactive vs headless is decided per-item via `reporting`; `system.Cancelled()`
  is checked at file boundaries; Ctrl-C cancels, second Ctrl-C exits 130.
- Config precedence (viper): `--init-file` flag > `repository.init-file`
  (config/env `RWR_REPOSITORY_INIT_FILE`) > deprecated `rwr.init-file` > probe
  CWD for `init.yaml|yml|json|toml|cue`. Unrelated to `config.yaml` itself
  (CLI prefs: `repository.*`, `rwr.configdir`, `log.level`). `RWR_*` env keys map
  dots/hyphens to `_`. A config file cannot name its own directory; `configdir`
  comes from env/flag only.

## Testing

- Table-driven, `t.Parallel()` where safe. Test artifacts in `t.TempDir()`.
- Command-executing tests use `exectest.Recorder` via `system.SetExecutor(rec)`
  and assert recorded `Call{Exec, Args, Elevated, AsUser, Stdin}` — never a real
  sudo/package install.
- Cross-format parity: `internal/processors/testdata/blueprints/{yaml,json,toml}/`
  loaded via `testdata_helpers_test.go`; most tests exercise all formats.
- Inject failures with `exectest.Recorder{Err: ...}`; assert `failures.go` ledger
  surfaces in the returned error.
- Platform: `_unix_test.go`/`_windows_test.go` variants exist; the suite assumes
  POSIX in places, so Windows CI is `continue-on-error` (not gating); macOS is
  gating. Build for all three with `go vet ./...` per-platform (CI does).
- `examples/` trees are CI-validated; keep them in sync with behavior changes.

## CI and release

`.github/workflows/go.yml`: build matrix (ubuntu/macos/windows), `go vet`,
`go test -race` + coverage gate (ubuntu only), macOS gating tests, Windows
non-gating, cross-compile of every release target via `goreleaser build
--snapshot`, full `goreleaser release --snapshot` (incl. cosign signing) on
pushes/same-repo PRs, `cue vet` job, golangci-lint job (v2.15.0, same config as
local). Release/ nightly via tag push + goreleaser; `main.version/commit/date/
builtBy/treeState` are injected via `-ldflags` and must stay in sync with
`.goreleaser.yaml` and the var block in `main.go`.

`tools/security/go.mod` pins govulncheck/gosec; CI fails if its `go.sum` is not
tidy. Security posture (gosec, govulncheck) is part of the normal gate, not
optional.

## OpenSpec workflow

Behavior changes are spec-driven. `openspec/specs/<capability>/spec.md` is the
current truth; never edit it directly. Create a change under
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
- **Decode strictly**: unknown keys in blueprints are errors. Don't relax this.
- **Converge, don't fail once**: running `rwr all` twice is the norm; handle
  already-in-desired-state gracefully. Log-and-exit-0 on a failed item is a bug;
  record it in the failure ledger.
- **Dry-run**: `system.IsDryRun()` must be checked by any processor touching the
  filesystem or network; the state writer is nil under dry-run.
- **Processors vs system**: processors stay platform-agnostic
  (`runtime.GOOS` switches where needed); platform mechanics live in
  `internal/system` with build-tag suffix files. Deliberate exception: user
  management backends (`user_shadowutils.go`, `user_opendirectory.go`) are
  runtime-selected, not build-tagged, to keep cross-platform validation working.
- **Naming**: `packageManager.go` is camelCase while siblings are snake_case;
  `package_manager_prompt_test.go` vs `packageManager_checksum_test.go` — match
  the file you're editing. `plan.go` vs `plan_stage2.go`, `repository.go` vs
  `repository_steps.go` are role splits, not duplication.
- **Blueprint type constants** (`internal/types/constants.go`) double as
  directory names and dispatch keys; renaming one touches constants, dispatch
  switches, docs, and examples.
- **Provider definitions** (`internal/system/definitions/*.cue`): schema-closed,
  no `/tmp/` paths in `#InstallStep`, `distributions:` targeting, `#PacmanFamily`
  etc. Run `mise run providers:vet` after editing. Overrides on disk must be
  non-group/world-writable and root- or self-owned; CWD is deliberately not a
  search path.
- **Windows note**: `process_group_windows.go` and siblings often rely on the
  `_windows.go` suffix alone without explicit `//go:build` lines; keep both the
  suffix and tag when adding new files.
- **Journal/state is nil-safe**: dry-run and missing config dir yield nil
  writers; never branch on "journal exists", rely on the no-op.
- **TUI vs headless**: `tui.Active` requires a TTY and honours `--no-tui`/`CI`/
  `TERM=dumb`; both paths must stay behavior-identical (same `reporting` events).
- **Lint exclusions**: `.golangci.yml` runs errcheck except in `_test.go`;
  everything else (govet, staticcheck, ineffassign, unused, misspell) applies to
  tests too. golangci-lint is pinned to 2.15.0 locally, in hk, and in CI.
- **Exit codes**: a run with failed items exits non-zero even if most items
  succeeded; the interactive halt prompt only appears on a TTY.
- `docs/` describes behavior that exists today — don't document aspirations
  there; spec gaps go in openspec "Known Gaps". README and `examples/` are user
  contracts.

## Where to look

- Commands reference: `docs/cli/command-and-flags.md`; docs index `docs/README.md`.
- Run records: `docs/state.md`; journal: `internal/state/`.
- Init file / tree layout: `docs/init-file.md`, `docs/blueprints-general.md`.
- Provider authoring: `docs/providers.md`; CUE sources in
  `internal/system/definitions/`.
- Security model: `SECURITY.md`, `openspec/config.yaml` (context section).
