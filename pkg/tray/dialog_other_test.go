//go:build tray && !windows

package tray

import (
	"strings"
	"testing"
)

func TestDialogTextIsNeverACommandArgument(t *testing.T) {
	t.Parallel()

	const secret = "one-time-token"

	for _, goos := range []string{"linux", "darwin"} {
		name, args := dialogCommand(goos, "DMT Console")
		if name == "" {
			t.Fatalf("%s: no dialog helper", goos)
		}

		for _, arg := range args {
			if strings.Contains(arg, secret) {
				t.Errorf("%s: dialog text leaked into argument %q", goos, arg)
			}
		}

		if !strings.Contains(dialogInput(goos, "DMT Console", "token: "+secret), secret) {
			t.Errorf("%s: dialog text must be sent on stdin", goos)
		}
	}
}

func TestDialogInputQuotesAppleScript(t *testing.T) {
	t.Parallel()

	got := dialogInput("darwin", "DMT Console", `say "hi" \ bye`)
	want := `display dialog "say \"hi\" \\ bye" with title "DMT Console" buttons {"OK"} default button 1`

	if got != want {
		t.Errorf("dialogInput = %q, want %q", got, want)
	}
}
