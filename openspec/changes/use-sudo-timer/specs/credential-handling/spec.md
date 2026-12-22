## MODIFIED Requirements

### Requirement: Sudo bridge authentication creates no stored secret

RWR SHALL NOT hold an administrator password in memory, files, logs, arguments,
or environment variables. The operator's input SHALL go only to sudo's own
terminal. The nested sudo socket SHALL carry only a request to authenticate and
its result. Child environments MAY carry the non-secret socket path.

#### Scenario: A managed sudo child is launched

- **WHEN** RWR configures the wrapper for a command that may call sudo
- **THEN** the environment contains only paths for this protocol
- **AND** no capability token or sudo password is exported
