# Spec Delta

## MODIFIED Requirements

### Requirement: Applies are journaled to a run record

RWR SHALL record every resource it applies during a non-dry-run to a versioned,
append-only run record under the configuration directory, with per-resource
identity sufficient to recognize the resource later (package name and provider,
file destination and content hash, service name and action, repository name,
font name, git target). The record SHALL be written incrementally so an
interrupted run still leaves a truthful partial record, and SHALL contain no
secret values.

The record is evidence of what ran. It is not an undo log: RWR does not reverse
applies from it.

#### Scenario: A run journals what it applied

- **WHEN** `rwr all` installs a package and writes a file
- **THEN** the run record contains an entry for each, identifying the package
  by name and provider and the file by destination and content hash

#### Scenario: Dry-run leaves no record

- **WHEN** `rwr all --dry-run` completes
- **THEN** no run record is written

## ADDED Requirements

### Requirement: Recorded reversals are honored when reading the record

RWR SHALL NOT write reverse events. When it reads a run record, RWR SHALL still
treat an apply as reversed if the record holds a reverse event for the same
identity after that apply. Records written by earlier versions contain these
events, and ignoring them would make `rwr status` list deliberately removed
resources as stale.

#### Scenario: A resource removed by an earlier uninstall is not stale

- **GIVEN** a run record in which a file was applied and later reversed by an
  earlier version of RWR
- **AND** the current blueprints no longer declare that file
- **WHEN** `rwr status` runs
- **THEN** the file is not reported as stale

#### Scenario: A re-apply after a recorded reversal counts again

- **GIVEN** a run record in which a file was applied, reversed, and applied
  again
- **WHEN** `rwr status` reads the record
- **THEN** the file is treated as applied

#### Scenario: New runs write no reverse events

- **WHEN** any RWR command completes
- **THEN** the run record contains no new reverse event

## REMOVED Requirements

### Requirement: Uninstall reverses only what is honestly reversible

**Reason**: Uninstall reversed every recorded apply by deleting or disabling the
resource and ignored the recorded action. It deleted files that a blueprint only
`chmod`ed, disabled services that a blueprint only started, deleted checkouts
that rwr only pulled, and removed packages that were installed before rwr ran. A
correct undo needs provenance and prior state that rwr does not record and, as a
provisioning tool for fresh machines, does not need.

**Migration**: `rwr uninstall` no longer exists. To remove something, declare it
in a blueprint and run `rwr all`: `action: delete` for files and directories,
`action: remove` for packages and fonts, and `action: stop` or
`action: disable` to shut a service down. A service `action: delete` removes
the service definition named in its `file` field. To see what rwr applied, use
`rwr status`.
