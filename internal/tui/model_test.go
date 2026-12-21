package tui

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/freehold-digital/rwr/internal/reporting"
	"github.com/freehold-digital/rwr/internal/types"
)

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// plain strips styling so assertions see the text a human reads.
func plain(s string) string { return ansiSeq.ReplaceAllString(s, "") }

func testModel(t *testing.T) *Model {
	t.Helper()
	plan := &types.Plan{
		Init:  &types.InitConfig{},
		Order: []string{"packages", "files"},
		Resources: []types.Resource{
			{Processor: "packages", Provider: "pacman", Name: "git", Action: "install", Status: types.StatusOK},
			{Processor: "files", Name: "rc", Action: "create", Status: types.StatusFailed},
		},
	}
	store := reporting.NewStore(100)
	model := New(mustTheme("rwr"), plan, store, false, "")
	model.width, model.height = 100, 30
	return model
}

// Every frame renders from one model: running (with a failure row), summary,
// dry-run vocabulary, compact - and the ASCII theme - without panicking and
// with the load-bearing content present.
func TestModel_FramesRender(t *testing.T) {
	m := testModel(t)

	m.apply(reporting.ProcStarted{Processor: "packages"})
	m.apply(reporting.LaneUpdate{Processor: "packages", Provider: "pacman", Done: 3, Total: 10, Status: types.StatusOK})
	m.apply(reporting.ProcFinished{Processor: "packages", Dur: 2 * time.Second})
	m.apply(reporting.ProcStarted{Processor: "files"})
	m.apply(reporting.ProcFinished{Processor: "files", Err: errors.New("boom")})

	running := plain(m.render())
	for _, want := range []string{"rwr", "packages", "boom"} {
		if !strings.Contains(running, want) {
			t.Errorf("running frame missing %q:\n%s", want, running)
		}
	}

	m.apply(reporting.RunFinished{Errs: []types.StepError{{Processor: "files", Err: errors.New("boom")}}})
	summary := plain(m.render())
	for _, want := range []string{"failures", "boom", "applied"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary frame missing %q:\n%s", want, summary)
		}
	}

	m.dryRun = true
	if dry := plain(m.render()); !strings.Contains(dry, "DRY RUN") || !strings.Contains(dry, "would apply") {
		t.Errorf("dry-run frame missing badge/vocabulary:\n%s", dry)
	}

	m.compact = true
	if compact := plain(m.render()); compact == "" || strings.Count(compact, "\n") > m.height {
		t.Errorf("compact frame wrong shape:\n%s", compact)
	}
}

func TestResourceDoneMatchesSameNamedFilesByLocation(t *testing.T) {
	plan := &types.Plan{
		Init:  &types.InitConfig{},
		Order: []string{types.BlueprintTypeFiles},
		Resources: []types.Resource{
			{Processor: types.BlueprintTypeFiles, Name: "init.lua", Location: "/one/init.lua", Status: types.StatusPlanned},
			{Processor: types.BlueprintTypeFiles, Name: "init.lua", Location: "/two/init.lua", Status: types.StatusPlanned},
		},
	}
	m := New(mustTheme("rwr"), plan, reporting.NewStore(10), false, "")
	m.apply(reporting.ResourceDone{Resource: types.Resource{
		Processor: types.BlueprintTypeFiles,
		Name:      "init.lua",
		Location:  "/two/init.lua",
		Status:    types.StatusOK,
	}})

	if plan.Resources[0].Status != types.StatusPlanned {
		t.Errorf("first same-named file status = %s, want planned", plan.Resources[0].Status)
	}
	if plan.Resources[1].Status != types.StatusOK {
		t.Errorf("second same-named file status = %s, want ok", plan.Resources[1].Status)
	}
}

func TestResourceDoneWithoutLocationDoesNotMatchLocationIdentifiedFiles(t *testing.T) {
	plan := &types.Plan{
		Init:  &types.InitConfig{},
		Order: []string{types.BlueprintTypeFiles},
		Resources: []types.Resource{
			{Processor: types.BlueprintTypeFiles, Name: "init.lua", Location: "/one/init.lua", Status: types.StatusPlanned},
			{Processor: types.BlueprintTypeFiles, Name: "init.lua", Location: "/two/init.lua", Status: types.StatusPlanned},
		},
	}
	m := New(mustTheme("rwr"), plan, reporting.NewStore(10), false, "")
	m.apply(reporting.ResourceDone{Resource: types.Resource{
		Processor: types.BlueprintTypeFiles,
		Name:      "init.lua",
		Status:    types.StatusOK,
	}})

	if plan.Resources[0].Status != types.StatusPlanned || plan.Resources[1].Status != types.StatusPlanned {
		t.Fatalf("location-identified file statuses = [%s, %s], want both planned", plan.Resources[0].Status, plan.Resources[1].Status)
	}
	if len(plan.Resources) != 3 || plan.Resources[2].Status != types.StatusOK {
		t.Fatalf("resources = %+v, want unmatched result appended", plan.Resources)
	}
}

// Resize below either threshold trips compact mode live and back.
func TestModel_CompactModeOnResize(t *testing.T) {
	m := testModel(t)
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	if !m.compact {
		t.Error("50 cols did not trip compact mode")
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if m.compact {
		t.Error("resize back did not leave compact mode")
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 10})
	if !m.compact {
		t.Error("10 rows did not trip compact mode")
	}
}

// First manual input pins the selection; g unpins and snaps to live.
func TestModel_PinningFollowsDesign(t *testing.T) {
	m := testModel(t)
	m.apply(reporting.ProcStarted{Processor: "packages"})
	if m.pinned || m.cursor != 0 {
		t.Fatalf("selection did not follow execution: pinned=%v cursor=%d", m.pinned, m.cursor)
	}
	m.key(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if !m.pinned {
		t.Error("manual input did not pin")
	}
	m.scrollOffset = 7
	m.apply(reporting.LaneUpdate{Processor: "packages", Provider: "pacman", Done: 1, Total: 2})
	if !m.pinned || m.scrollOffset != 7 {
		t.Error("the pin did not hold within its own section")
	}
	m.apply(reporting.ProcStarted{Processor: "files"})
	if m.pinned || m.cursor != 1 || m.scrollOffset != 0 {
		t.Errorf("log stayed on a finished section: pinned=%v cursor=%d scroll=%d", m.pinned, m.cursor, m.scrollOffset)
	}
	m.key(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m.key(tea.KeyPressMsg{Code: 'g', Text: "g"})
	if m.pinned || m.cursor != m.live {
		t.Error("g did not unpin and snap to live")
	}
}

func TestModel_PageDownToBottomFollowsAgain(t *testing.T) {
	m := testModel(t)
	m.apply(reporting.ProcStarted{Processor: "files"})
	m.key(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if !m.pinned {
		t.Fatal("page up did not pin")
	}
	m.key(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.pinned || m.cursor != m.live {
		t.Fatal("paging back to the bottom did not resume following")
	}
}

// Long lines used to wrap by one column, and each wrap pushed one of the
// newest log lines off the bottom of the panel.
func TestModel_LongLogLinesNeverWrap(t *testing.T) {
	m := testModel(t)
	m.apply(reporting.ProcStarted{Processor: "packages"})
	for i := range 40 {
		m.store.Append(reporting.LogRecord{Processor: "packages", Level: "INFO", Msg: fmt.Sprintf("line-%02d %s", i, strings.Repeat("word ", 60))})
	}
	for _, width := range []int{60, 61, 80, 100, 133} {
		m.width = width
		panel := plain(m.viewPanel(12))
		if got := strings.Count(panel, "\n") + 1; got > 12 {
			t.Errorf("width %d: panel is %d rows, want at most 12:\n%s", width, got, panel)
		}
		if !strings.Contains(panel, "line-39") {
			t.Errorf("width %d: newest line is missing:\n%s", width, panel)
		}
	}
}

// A checklist taller than the screen must not push the log off it.
func TestModel_LogStaysOnScreenWithLongChecklist(t *testing.T) {
	order := make([]string, 16)
	for i := range order {
		order[i] = fmt.Sprintf("section-%02d", i)
	}
	m := New(mustTheme("rwr"), &types.Plan{Init: &types.InitConfig{}, Order: order}, reporting.NewStore(100), false, "")
	m.width, m.height = 100, 18
	for _, name := range order {
		m.apply(reporting.ProcStarted{Processor: name})
		m.store.Append(reporting.LogRecord{Processor: name, Level: "INFO", Msg: "newest line of " + name})
		frame := plain(m.render())
		if rows := strings.Count(frame, "\n") + 1; rows > m.height {
			t.Fatalf("%s: frame is %d rows on an %d-row screen:\n%s", name, rows, m.height, frame)
		}
		for _, want := range []string{"newest line of " + name, "LOG · " + name} {
			if !strings.Contains(frame, want) {
				t.Fatalf("%s: frame is missing %q:\n%s", name, want, frame)
			}
		}
		m.apply(reporting.ProcFinished{Processor: name})
	}
}

// Trimming the checklist must keep the running section's name.
func TestModel_TrimmedChecklistKeepsTheRunningSection(t *testing.T) {
	plan := &types.Plan{Init: &types.InitConfig{}, Order: []string{"bootstrap", "packages"}}
	for _, provider := range []string{"apt", "brew", "cargo", "npm"} {
		plan.Resources = append(plan.Resources, types.Resource{Processor: "packages", Provider: provider, Name: provider})
	}
	m := New(mustTheme("rwr"), plan, reporting.NewStore(10), false, "")
	m.width, m.height = 100, 14
	m.apply(reporting.ProcStarted{Processor: "bootstrap"})
	m.apply(reporting.ProcFinished{Processor: "bootstrap"})
	m.apply(reporting.ProcStarted{Processor: "packages"})
	frame := plain(m.render())
	if rows := strings.Count(frame, "\n") + 1; rows > m.height {
		t.Fatalf("frame is %d rows on a %d-row screen:\n%s", rows, m.height, frame)
	}
	if !strings.Contains(frame, "packages      ") {
		t.Fatalf("running section's row was trimmed:\n%s", frame)
	}
}

func TestModel_ArrowKeysSelectProcessorAndPin(t *testing.T) {
	m := testModel(t)
	m.cursor = 0
	m.pinned = false

	m.key(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.cursor != 1 || !m.pinned {
		t.Fatalf("down arrow: cursor=%d pinned=%v, want cursor=1 pinned=true", m.cursor, m.pinned)
	}
	m.key(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.cursor != 0 || !m.pinned {
		t.Fatalf("up arrow: cursor=%d pinned=%v, want cursor=0 pinned=true", m.cursor, m.pinned)
	}
}

func TestModel_LogContextNamesProcessorProvidersAndMode(t *testing.T) {
	m := testModel(t)
	label := plain(m.logContextLabel(m.procs[0]))
	for _, want := range []string{"LOG · packages", "providers: pacman", "LIVE"} {
		if !strings.Contains(label, want) {
			t.Fatalf("context label %q missing %q", label, want)
		}
	}

	m.pinned = true
	if label := plain(m.logContextLabel(m.procs[0])); !strings.Contains(label, "PINNED") {
		t.Fatalf("pinned context label = %q", label)
	}
}

// The ASCII theme renders every frame without unicode glyphs.
func TestModel_ASCIITheme(t *testing.T) {
	m := testModel(t)
	m.theme = mustThemeASCII("rwr")
	m.apply(reporting.ProcFinished{Processor: "packages", Dur: time.Second})
	out := plain(m.render())
	for _, glyph := range []string{"✓", "✗", "▰"} {
		if strings.Contains(out, glyph) {
			t.Errorf("ASCII theme leaked unicode glyph %q", glyph)
		}
	}
}
