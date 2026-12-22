package tui

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/freehold-digital/rwr/internal/reporting"
)

// minPopupWidth keeps a popup with one short line readable.
const minPopupWidth = 36

// sudoMethod is one way sudo can ask the operator to authenticate.
type sudoMethod struct {
	icon, ascii, title, hint string
	// words identify the method in the prompt PAM prints. sudo does not report
	// which module is asking, so the text is all there is.
	words []string
}

// sudoMethods is ordered: a security key PIN is a key, not a smart card, and
// "password" comes last because other modules mention it in passing.
var sudoMethods = []sudoMethod{
	{"👆", "[finger]", "Fingerprint", "Touch the fingerprint reader", []string{"finger", "swipe"}},
	{"🔐", "[key]", "Security key", "Use your security key", []string{"touch the device", "security key", "u2f", "fido", "yubikey", "insert your"}},
	{"👤", "[face]", "Face", "Look at the camera", []string{"face", "camera", "howdy"}},
	{"💳", "[card]", "Smart card", "Enter your card PIN", []string{"smart card", "smartcard", "pin:", "pin for"}},
	{"📱", "[code]", "One-time code", "Type your code, then Enter", []string{"verification code", "one-time", "otp", "passcode", "token"}},
	{"🔑", "[password]", "Password", "Typing is hidden · Enter submit", []string{"password", "passphrase"}},
}

// sudoPasswordPrompt matches sudo's prompt and the PAM password prompt.
var sudoPasswordPrompt = regexp.MustCompile(`(^|\] )password( for [^:]*)?:\s*$`)

var sudoUnknown = sudoMethod{icon: "🔒", ascii: "[sudo]", title: "Authentication", hint: "Answer sudo's prompt"}

// sudoMethodFor reads the newest recognizable line: sudo can move from a
// fingerprint to a password within one prompt.
func sudoMethodFor(screen string) (sudoMethod, bool) {
	lines := strings.Split(strings.ToLower(ansi.Strip(screen)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		// sudo's own prompt names the user, who can be called "finger".
		if sudoPasswordPrompt.MatchString(lines[i]) {
			return sudoMethods[len(sudoMethods)-1], true
		}
		for _, method := range sudoMethods {
			for _, word := range method.words {
				if strings.Contains(lines[i], word) {
					return method, true
				}
			}
		}
	}
	return sudoUnknown, false
}

// popupHeading titles a tool popup. A tool RWR runs through sudo in its own
// popup gets the sudo heading only while sudo is the one asking.
func (m *Model) popupHeading(req reporting.TerminalReq, screen string) (title, hint string) {
	name := filepath.Base(req.Cmd.Path)
	method, known := sudoMethodFor(screen)
	if !req.SudoAuth && (name != "sudo" || !known) {
		return "INTERACTIVE TOOL · " + sanitizePromptText(name), "Input goes to this tool · Ctrl-C cancel"
	}
	icon := method.icon
	if m.theme.Glyphs.Done == "+" {
		icon = method.ascii
	}
	return icon + "  sudo · " + method.title, method.hint + " · Ctrl-C cancel"
}

// fitScreen drops the unused rows below a tool's output, so the popup is as
// tall as what it shows. The cursor's row always stays.
func fitScreen(screen string, cursorRow int) string {
	lines := strings.Split(screen, "\n")
	last := min(cursorRow, len(lines)-1)
	for i := len(lines) - 1; i > last; i-- {
		if strings.TrimSpace(ansi.Strip(lines[i])) != "" {
			last = i
			break
		}
	}
	return strings.Join(lines[:last+1], "\n")
}
