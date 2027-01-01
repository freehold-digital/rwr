package status

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/freehold-digital/rwr/internal/display"
	"github.com/freehold-digital/rwr/internal/state"
	"github.com/freehold-digital/rwr/internal/system"
	"github.com/freehold-digital/rwr/internal/types"
)

func TestFileState(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "f")
	if err := os.WriteFile(dest, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := system.HashFileSHA256(dest)
	if err != nil {
		t.Fatal(err)
	}

	if got := FileState(dest, sum); got != Present {
		t.Fatalf("matching hash = %s, want present", got)
	}
	if got := FileState(dest, "deadbeef"); got != Modified {
		t.Fatalf("differing hash = %s, want modified", got)
	}
	if got := FileState(filepath.Join(dir, "gone"), sum); got != Absent {
		t.Fatalf("missing file = %s, want absent", got)
	}
	if got := FileState(dest, ""); got != Present {
		t.Fatalf("no recorded hash on existing file = %s, want present", got)
	}
	if got := FileState("", "x"); got != Unknown {
		t.Fatalf("empty dest = %s, want unknown", got)
	}
}

func TestRenderAlignsAndTruncatesUnicodeNames(t *testing.T) {
	t.Parallel()

	rendered := Render([]Row{
		{Processor: "packages", Name: strings.Repeat("界", 21), Class: InSync, Note: "wide"},
		{Processor: "packages", Name: "café", Class: Missing, Note: "accent"},
	}, true)
	lines := strings.Split(strings.TrimSpace(rendered), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3:\n%s", len(lines), rendered)
	}
	for _, line := range lines[1:] {
		note := "wide"
		if strings.Contains(line, "accent") {
			note = "accent"
		}
		prefix, _, ok := strings.Cut(line, note)
		if !ok {
			t.Fatalf("line is missing note %q: %s", note, line)
		}
		if width := display.Width(prefix); width != 67 {
			t.Fatalf("note %q starts at display column %d, want 67:\n%s", note, width, rendered)
		}
	}
	if !utf8.ValidString(rendered) {
		t.Fatalf("rendered output is not valid UTF-8:\n%s", rendered)
	}
}

// The package query never guesses: a provider without a list command is
// unknown, and the parse strips dpkg's :arch qualifier.
func TestPackagePresent(t *testing.T) {
	q := NewQuerier()
	if got := q.PackagePresent(&types.Provider{Name: "x"}, "git"); got != Unknown {
		t.Fatalf("no list command = %s, want unknown", got)
	}

	// A fake provider whose list binary is a script emitting dpkg-style
	// output; the binary is resolved via the first list field.
	dir := t.TempDir()
	fake := filepath.Join(dir, "fakelist")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf 'git:amd64\\tinstall\\nvim\\tinstall\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	provider := &types.Provider{Name: "fake", BinPath: "/nonexistent"}
	provider.Commands.List = fake

	if got := q.PackagePresent(provider, "git"); got != Present {
		t.Fatalf("listed package = %s, want present", got)
	}
	if got := q.PackagePresent(provider, "tmux"); got != Absent {
		t.Fatalf("unlisted package = %s, want absent", got)
	}
}

// Queries must never run a mutating command: the querier only ever executes
// the provider's list verb, and a provider with none stays unqueried.
func TestQueryNeverRunsNonListCommands(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "mutated")
	trap := filepath.Join(dir, "trap")
	if err := os.WriteFile(trap, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	provider := &types.Provider{Name: "trap", BinPath: trap}
	provider.Commands.Install = "install"
	provider.Commands.Remove = "remove"
	// No List command: the querier must not fall back to anything else.
	if got := NewQuerier().PackagePresent(provider, "git"); got != Unknown {
		t.Fatalf("got %s, want unknown", got)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("query executed a non-list command")
	}
}

func TestRowsClassification(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	present := filepath.Join(dir, "present")
	if err := os.WriteFile(present, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, _ := system.HashFileSHA256(present)
	stale := filepath.Join(dir, "stale")

	missing := filepath.Join(dir, "gone")
	plan := &types.Plan{Resources: []types.Resource{
		{Processor: types.BlueprintTypeFiles, Name: "present", Location: present},
		{Processor: types.BlueprintTypeFiles, Name: "missing", Location: missing},
		{Processor: types.BlueprintTypeScripts, Name: "setup.sh"},
	}}
	applies := []state.Entry{
		{Processor: types.BlueprintTypeFiles, OK: true, Outcome: "ok",
			Identity: map[string]string{"name": "present", "dest": present, "sha256": sum}},
		{Processor: types.BlueprintTypeFiles, OK: true, Outcome: "ok",
			Identity: map[string]string{"name": "missing", "dest": missing, "sha256": sum}},
		{Processor: types.BlueprintTypeFiles, OK: true, Outcome: "ok",
			Identity: map[string]string{"name": "stale-one", "dest": stale, "sha256": sum}},
	}

	rows := Rows(plan, applies, NewQuerier())
	byName := map[string]Row{}
	for _, row := range rows {
		byName[row.Name] = row
	}
	if byName["present"].Class != InSync {
		t.Errorf("present = %s", byName["present"].Class)
	}
	if byName["missing"].Class != Missing {
		t.Errorf("missing = %s", byName["missing"].Class)
	}
	if byName["setup.sh"].Class != UnknownItem {
		t.Errorf("script = %s, want unknown (not queryable)", byName["setup.sh"].Class)
	}
	if byName["stale-one"].Class != Stale {
		t.Errorf("stale-one = %s, want stale", byName["stale-one"].Class)
	}
	if !Drifted(rows) {
		t.Error("missing+stale rows did not count as drift")
	}
}

// Journals written before v0.8.0 can hold reverse events from `rwr uninstall`.
// rwr no longer writes them, but a resource such an event removed must not
// come back as stale, and an apply after the reversal must count again.
func TestRowsHonorRecordedReversal(t *testing.T) {
	t.Parallel()

	apply := `{"v":2,"kind":"apply","run":"r1","processor":"files","action":"create","identity":{"name":"rc","dest":"/tmp/rwr-status-rc","sha256":"aaa"},"outcome":"ok","ok":true}`
	reverse := `{"v":2,"kind":"reverse","run":"r2","processor":"files","identity":{"name":"rc","dest":"/tmp/rwr-status-rc","sha256":"aaa"}}`

	cases := []struct {
		name      string
		lines     []string
		wantStale bool
	}{
		{name: "reversed after the apply", lines: []string{apply, reverse}, wantStale: false},
		{name: "applied again after the reversal", lines: []string{apply, reverse, apply}, wantStale: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			journal := state.JournalPath(dir)
			if err := os.MkdirAll(filepath.Dir(journal), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(journal, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			applies, err := state.Applies(dir)
			if err != nil {
				t.Fatal(err)
			}

			// The blueprints no longer declare the file.
			rows := Rows(&types.Plan{}, applies, NewQuerier())
			stale := false
			for _, row := range rows {
				if row.Name == "rc" && row.Class == Stale {
					stale = true
				}
			}
			if stale != tc.wantStale {
				t.Fatalf("stale = %v, want %v; rows = %+v", stale, tc.wantStale, rows)
			}
		})
	}
}

// A display name is not a file identity. Two tools can both manage an
// init.lua, and the journal entry for one path must never classify the other.
func TestRowsMatchSameNamedFilesByDestination(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	present := filepath.Join(dir, "nvim", "init.lua")
	missing := filepath.Join(dir, "wezterm", "init.lua")
	if err := os.MkdirAll(filepath.Dir(present), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(present, []byte("live"), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, err := system.HashFileSHA256(present)
	if err != nil {
		t.Fatal(err)
	}

	plan := &types.Plan{Resources: []types.Resource{
		{Processor: types.BlueprintTypeFiles, Name: "init.lua", Location: present},
		{Processor: types.BlueprintTypeFiles, Name: "init.lua", Location: missing},
	}}
	applies := []state.Entry{
		{Processor: types.BlueprintTypeFiles, Identity: map[string]string{"name": "init.lua", "dest": present, "sha256": sum}},
		{Processor: types.BlueprintTypeFiles, Identity: map[string]string{"name": "init.lua", "dest": missing, "sha256": sum}},
	}

	rows := Rows(plan, applies, NewQuerier())
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	if rows[0].Class != InSync || rows[1].Class != Missing {
		t.Fatalf("classes = [%s, %s], want [in-sync, missing]", rows[0].Class, rows[1].Class)
	}
}
