# Change: use sudo's own timer and show every sudo prompt

## Why

In 0.7.1 the dashboard starts each elevated command in a new session. sudo ties
its timer to the session, so it authenticates again for every command. With a
fingerprint reader the request is written to the log, where the operator misses
it and waits for a 30-second timeout. RWR also keeps the typed password in memory
to answer these repeated requests.

The log also stays on a finished section after a click or scroll, and long lines
wrap and push the newest records off the screen.

## What Changes

- RWR no longer reads or keeps the administrator password. sudo prompts in a
  popup, and later commands use sudo's timer.
- The popup shows an icon for the authentication method and is sized to its content.
- Commands for users and services run captured unless the entry sets `interactive: true`.
- The log returns to the running section when a new section starts. Log records
  never wrap. Page Down works.

## Breakage

- `users` and `services` entries no longer follow the global `--interactive` flag.
- With `timestamp_timeout=0`, captured elevated commands fail in the dashboard.
  Use `--no-tui`.

## Impact

- Affected specs: `command-execution`, `credential-handling`, `blueprint-processing`.
- Affected code: `internal/system`, `internal/tui`, `internal/reporting`, `internal/processors`.
