Security scanners are declared as Go tools in this separate module so their
dependencies do not become application dependencies. CI and the Git hooks run
the same commands from the repository root:

```sh
go tool -modfile=tools/security/go.mod gosec -quiet ./...
go tool -modfile=tools/security/go.mod govulncheck ./...
```

Gosec reads the Go toolchain's export data. golang.org/x/tools older than
v0.52.0 cannot decode Go 1.27 export data (version 5). Minimal version
selection decides the tools version; golang.org/x/vuln v1.10.0 currently
selects v0.53.0. The go.sum locks the complete scanner dependency graph.
Each selected module needs its zip hash and its go.mod hash. `go get`
writes only the go.mod hash, and `go tool` refuses to build the scanners
without the zip hash.

To update the scanners, run `go get` and then `go mod tidy` inside this
directory, then verify both commands above from the repository root. No
globally installed scanner is used.
