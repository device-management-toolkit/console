//go:build tray

package tray

import (
	"context"
	"log"
	"os/exec"
	"runtime"
	"sync"

	"fyne.io/systray"
)

// Config holds the configuration for the system tray.
type Config struct {
	AppName  string
	URL      string
	Headless bool
	OnQuit   func()
	OnReady  func()

	// SetupMessage, when set, adds "Show setup token…" while first-run setup
	// is pending. It is called on each click, so the dialog always shows the
	// current state; the text is never logged or written to a file.
	SetupMessage func() string
	// SetupDone is closed when first-run setup completes. The menu then drops
	// the token item, Open switches to DoneURL, and DoneMessage is shown.
	SetupDone   <-chan struct{}
	DoneURL     string
	DoneMessage string
}

// Manager handles the system tray lifecycle.
type Manager struct {
	config   Config
	quitOnce sync.Once
}

// New creates a new tray manager.
func New(cfg Config) *Manager {
	return &Manager{config: cfg}
}

// Run starts the system tray - this blocks until quit. OnQuit is wired into
// the systray exit callback so it fires regardless of how shutdown was
// triggered (menu click, Manager.Quit, OS session end, etc.).
func (m *Manager) Run() {
	systray.Run(m.onReady, m.onExit)
}

// Quit exits the system tray. OnQuit runs once via onExit when systray stops.
func (m *Manager) Quit() {
	systray.Quit()
}

// onExit fires after systray.Run unwinds. Guarded so OnQuit only runs once
// even if a menu handler also called it.
func (m *Manager) onExit() {
	m.quitOnce.Do(func() {
		if m.config.OnQuit != nil {
			m.config.OnQuit()
		}
	})
}

func (m *Manager) onReady() {
	// SetTemplateIcon makes macOS treat it as a template image so it auto-inverts
	// for light/dark menu bars; on Windows/Linux it falls back to a normal icon.
	systray.SetTemplateIcon(getIcon(), getIcon())
	systray.SetTooltip(m.config.AppName)

	if m.config.Headless {
		m.onReadyHeadless()
	} else {
		m.onReadyFull()
	}
}

func (m *Manager) onReadyFull() {
	// Menu items
	mOpen := systray.AddMenuItem("Open "+m.config.AppName, "Open the web interface")
	mToken := m.addSetupTokenItem()

	systray.AddSeparator()

	mStatus := systray.AddMenuItem("Running on "+m.config.URL, "Server status")
	mStatus.Disable()
	systray.AddSeparator()

	mQuit := systray.AddMenuItem("Quit", "Stop the server and exit")

	// Call the onReady callback if provided
	if m.config.OnReady != nil {
		m.config.OnReady()
	}

	go m.handleMenu(menu{open: mOpen, token: mToken, status: mStatus, statusPrefix: "Running on ", quit: mQuit})
}

func (m *Manager) onReadyHeadless() {
	mMode := systray.AddMenuItem("Running in headless mode", "No web UI available")
	mMode.Disable()

	mToken := m.addSetupTokenItem()

	systray.AddSeparator()

	mStatus := systray.AddMenuItem("API on "+m.config.URL, "Server status")
	mStatus.Disable()
	systray.AddSeparator()

	mQuit := systray.AddMenuItem("Quit", "Stop the server and exit")

	// Call the onReady callback if provided
	if m.config.OnReady != nil {
		m.config.OnReady()
	}

	go m.handleMenu(menu{token: mToken, status: mStatus, statusPrefix: "API on ", quit: mQuit})
}

// addSetupTokenItem adds "Show setup token…" while first-run setup is
// pending and this platform can show a dialog; otherwise it returns nil.
func (m *Manager) addSetupTokenItem() *systray.MenuItem {
	if m.config.SetupMessage == nil || !canShowDialog() {
		return nil
	}

	return systray.AddMenuItem("Show setup token…", "Show the one-time setup token")
}

// menu holds the items handleMenu reacts to; open and token may be nil.
type menu struct {
	open, token, status, quit *systray.MenuItem
	statusPrefix              string
}

// clicks returns the item's click channel, or nil (never ready) for a missing item.
func clicks(item *systray.MenuItem) <-chan struct{} {
	if item == nil {
		return nil
	}

	return item.ClickedCh
}

// handleMenu serves menu clicks until Quit. OnQuit runs from onExit after
// systray unwinds.
func (m *Manager) handleMenu(items menu) {
	url := m.config.URL
	done := m.config.SetupDone
	tokenClicked := clicks(items.token)

	for {
		select {
		case <-clicks(items.open):
			_ = openBrowser(url)
		case <-tokenClicked:
			go m.dialog(m.config.SetupMessage())
		case <-done:
			done = nil

			if items.token != nil {
				items.token.Hide()

				tokenClicked = nil
			}

			if m.config.DoneURL != "" {
				url = m.config.DoneURL
				items.status.SetTitle(items.statusPrefix + url)
			}

			if m.config.DoneMessage != "" && canShowDialog() {
				go m.dialog(m.config.DoneMessage)
			}
		case <-items.quit.ClickedCh:
			systray.Quit()

			return
		}
	}
}

// dialog shows text and logs only a failure, never the text.
func (m *Manager) dialog(text string) {
	if err := showDialog(m.config.AppName, text); err != nil {
		log.Printf("tray - show dialog: %v", err)
	}
}

// openBrowser opens the default browser to the given URL.
func openBrowser(url string) error {
	var (
		cmd  string
		args []string
	)

	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
		args = []string{url}
	case "windows":
		// rundll32 invokes the URL handler directly, avoiding cmd.exe's
		// metacharacter parsing that affects "cmd /c start <url>".
		cmd = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	default:
		cmd = "xdg-open"
		args = []string{url}
	}

	return exec.CommandContext(context.Background(), cmd, args...).Start()
}

// getIcon returns the icon bytes for the system tray.
func getIcon() []byte {
	return iconData
}
