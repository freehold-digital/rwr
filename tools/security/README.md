Security scanners are declared as Go tools in this separate module so their
dependencies do not become application dependencies. The security job uses no
globally installed scanner. CI and the Git hooks run the same commands from
the repository root:

```sh
go tool -modfile=tools/security/go.mod gosec -quiet ./...
go tool -modfile=tools/security/go.mod govulncheck ./...
```

Gosec reads the Go toolchain's export data. golang.org/x/tools older than
v0.52.0 cannot decode Go 1.27 export data (version 5). Go picks the tools
version by minimal version selection (the highest version any dependency
requires). Run `go list -m golang.org/x/tools` in this directory to see it.
The go.sum locks the complete scanner dependency graph.
Each selected module needs its zip hash and its go.mod hash. `go get`
can leave a required zip hash missing. `go tool` refuses to build the
scanners without that hash.

To update the scanners:

1. In `tools/security`, run `go get` for the scanner you are updating.
2. In `tools/security`, run `go mod tidy`.
3. From the repository root, run both commands above. Both must exit 0.
