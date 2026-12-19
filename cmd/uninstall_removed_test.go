package cmd

import (
	"io"
	"strings"
	"testing"
)

// `rwr uninstall` was removed in v0.8.0. It reversed every recorded apply by
// deleting or disabling the resource and ignored the recorded action. A script
// that still calls it must fail loudly, not appear to succeed.
func TestUninstallCommandIsGone(t *testing.T) {
	t.Parallel()

	// Config loading runs before the command is rejected and creates the config
	// directory, so point it at a temporary one instead of ~/.config/rwr.
	root := NewRootCmd(NewAppConfig())
	root.SetArgs([]string{"--config", t.TempDir(), "uninstall"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)

	err := root.Execute()
	if err == nil {
		t.Fatal("`rwr uninstall` succeeded; it should be an unknown command")
	}
	if msg := err.Error(); !strings.Contains(msg, "unknown command") || !strings.Contains(msg, `"uninstall"`) {
		t.Fatalf("error = %v, want an unknown-command error", err)
	}
}
