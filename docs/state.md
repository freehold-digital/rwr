# Run records

Every real run (`rwr all`, `rwr run <processor>`) adds what it applied to an
append-only journal under `<configdir>/state/`. Dry runs write nothing.

The record is evidence, not desired state. Blueprints define the desired machine
state. `rwr status` and `rwr diff` use the record to recognize what RWR applied.
The record is not an undo log: RWR does not reverse changes from it. To remove
something, declare it in a blueprint and run `rwr all`: `action: delete` for
files and directories, `action: remove` for packages and fonts, and
`action: stop` or `action: disable` to shut a service down. A service
`action: delete` removes the service definition named in its `file` field.

## Format

One append-only event log: `<configdir>/state/journal.jsonl`. Every line is
a self-contained JSON event. Nothing is ever rewritten or mutated.

```json
{"v":2,"kind":"run","id":"20260803-204243-7b0f","started":"...","location":"/path/to/blueprints"}
{"v":2,"kind":"apply","run":"20260803-204243-7b0f","processor":"files","action":"create","identity":{"name":"h.txt","dest":"/home/user/h.txt","sha256":"2d71..."},"outcome":"ok","ok":true}
{"v":2,"kind":"finish","run":"20260803-204243-7b0f","finished":"..."}
{"v":2,"kind":"reverse","run":"20260803-2050-1a2b","processor":"files","identity":{"name":"h.txt","dest":"/home/user/h.txt","sha256":"2d71..."}}
```

- Appends are O(1). A crash loses at most a partial last line, and every
  complete line before it still counts. A run without a `finish` event is
  unfinalized.
- `identity` carries what a later run needs to find the thing again:
  `provider` + `name` for packages, `dest` + `sha256` for files and
  templates, `dest` for directories, `target` for git checkouts, `dir` for
  fonts.
- Before v0.8.0, the `uninstall` command wrote `reverse` events. RWR no
  longer writes them. Readers still fold existing ones over the applies, so a
  resource that an earlier uninstall removed does not show up as `stale`.
  History is never edited.
- The journal is user-only (`0600`, directory `0700`). Legacy v1 per-run
  record files under `state/runs/` are still read and folded in.

## `rwr status`

Read-only, never elevates, exits 1 on drift. Classes per item:

| Class | Meaning |
|-------|---------|
| `in-sync` | present and (where a hash is recorded) unmodified |
| `missing` | desired but not found |
| `modified` | found, but content differs from the recorded apply |
| `unknown` | Not queryable: scripts, configuration, users, SSH keys, repositories, or a provider without a usable list operation |
| `stale` | recorded by a past run, no longer in the tree |
