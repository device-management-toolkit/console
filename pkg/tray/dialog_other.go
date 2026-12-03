//go:build tray && !windows

package tray

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

const goosDarwin = "darwin"

// dialogCommand returns the helper that shows a dialog on this platform. The
// text is always written to the helper's stdin, never passed as an argument,
// so other local users cannot read it from the process list.
func dialogCommand(goos, title string) (name string, args []string) {
	switch goos {
	case goosDarwin:
		// osascript reads the script, which carries the text, from stdin.
		return "osascript", []string{"-"}
	default:
		return "zenity", []string{"--text-info", "--title=" + title, "--width=640", "--height=240"}
	}
}

// dialogInput returns what the helper reads from stdin.
func dialogInput(goos, title, text string) string {
	if goos != goosDarwin {
		return text
	}

	quote := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
	}

	return "display dialog " + quote(text) + " with title " + quote(title) + ` buttons {"OK"} default button 1`
}

// canShowDialog reports whether the dialog helper is installed.
func canShowDialog() bool {
	name, _ := dialogCommand(runtime.GOOS, "")
	_, err := exec.LookPath(name)

	return err == nil
}

// showDialog shows text in a dialog and blocks until the user closes it.
func showDialog(title, text string) error {
	name, args := dialogCommand(runtime.GOOS, title)
	cmd := exec.CommandContext(context.Background(), name, args...)
	cmd.Stdin = strings.NewReader(dialogInput(runtime.GOOS, title, text))

	// Closing the dialog with Cancel exits non-zero; that is not a failure.
	var exitErr *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exitErr) {
		return err
	}

	return nil
}
