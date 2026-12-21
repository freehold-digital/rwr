## MODIFIED Requirements

### Requirement: An entry may override interactive mode

RWR SHALL resolve whether an operation prompts by taking the entry's own
`interactive` field when it is set, and the global `--interactive` flag when it
is not. Packages, repositories, scripts, services, and users SHALL default to
captured execution whatever the flag is, because their tools do not prompt and an
interactive popup makes sudo authenticate again. Packages, repositories, directories (in `files`), services, users,
scripts, and `ssh_keys` entries read the field.

This lets a mostly-interactive run declare a known-noisy entry non-interactive,
and the reverse.

#### Scenario: An entry that opts out

- **WHEN** `--interactive` is on and an entry declares `interactive: false`
- **THEN** that entry runs without prompting
- **AND** other entries that follow the flag still prompt

#### Scenario: An entry with no setting

- **WHEN** a directory or `ssh_keys` entry does not set `interactive`
- **THEN** the global flag decides

#### Scenario: A user or service with no setting

- **WHEN** a `users` or `services` entry does not set `interactive`
- **THEN** its commands run captured, whatever the global flag is
