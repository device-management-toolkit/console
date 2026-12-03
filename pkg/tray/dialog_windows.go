//go:build tray && windows

package tray

import (
	"golang.org/x/sys/windows"
)

// The dialog stays on top so it is not hidden behind the browser.
const messageBoxFlags = windows.MB_OK | windows.MB_ICONINFORMATION | windows.MB_SETFOREGROUND | windows.MB_TOPMOST

// canShowDialog reports whether this platform can show a dialog. Windows
// always can, through MessageBoxW.
func canShowDialog() bool {
	return true
}

// showDialog shows text in a message box. It blocks until the user closes
// it. Windows message boxes copy their whole text with Ctrl+C.
func showDialog(title, text string) error {
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return err
	}

	textPtr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return err
	}

	_, err = windows.MessageBox(0, textPtr, titlePtr, messageBoxFlags)

	return err
}
