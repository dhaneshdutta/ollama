//go:build windows || darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/ollama/ollama/app/updater"
	"github.com/ollama/ollama/app/version"
	"golang.org/x/sys/windows"
)

var (
	appPath         = filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Ollama")
	appLogPath      = filepath.Join(os.Getenv("LOCALAPPDATA"), "Ollama", "app.log")
	startupShortcut = filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup", "Ollama.lnk")
	ollamaPath      string
	DesktopAppName  = "ollama app.exe"
)

func init() {
	if len(os.Args) == 3 && os.Args[1] == updater.HelperFlag {
		if err := updater.RunHelper(os.Args[2]); err != nil {
			if os.Args[2] == "true" {
				switch {
				case errors.Is(err, updater.ErrRelaunchFailed):
					showUpdateError("Ollama couldn’t restart. Open Ollama again.")
				case errors.Is(err, updater.ErrSetupFailed):
					showUpdateError("Setup couldn’t finish installing the update. You can try again from the tray.")
				}
			}
			fmt.Fprintln(os.Stdout, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	// With alternate install location use executable location
	exe, err := os.Executable()
	if err != nil {
		slog.Warn("error discovering executable directory", "error", err)
	} else {
		appPath = filepath.Dir(exe)
	}
	ollamaPath = filepath.Join(appPath, "ollama.exe")

	// Handle developer mode (go run ./cmd/app)
	if _, err := os.Stat(ollamaPath); err != nil {
		pwd, err := os.Getwd()
		if err != nil {
			slog.Warn("missing ollama.exe and failed to get pwd", "error", err)
			return
		}
		distAppPath := filepath.Join(pwd, "dist", "windows-"+runtime.GOARCH)
		distOllamaPath := filepath.Join(distAppPath, "ollama.exe")
		if _, err := os.Stat(distOllamaPath); err == nil {
			slog.Info("detected developer mode")
			appPath = distAppPath
			ollamaPath = distOllamaPath
		}
	}
}

func maybeMoveAndRestart() appMove {
	return 0
}

// handleExistingInstance checks for existing instances and optionally focuses them
func handleExistingInstance(startHidden bool) bool {
	if focusExistingInstance(!startHidden) {
		slog.Info("existing instance found, exiting")
		os.Exit(0)
	}
	return true
}

func installSymlink() {}

// appCallbacks is what the tray asks of the app.
type appCallbacks struct {
	tray atomic.Pointer[trayIcon] // set once the tray is up
}

var app = &appCallbacks{}

func (ac *appCallbacks) UIRun(path string) {
	openUI(path)
}

func (app *appCallbacks) Quit() {
	if t := app.tray.Load(); t != nil {
		t.Quit()
	}
	terminateUI()
}

// TODO - reconcile with above for consistency between mac/windows
func quit() {
	terminateUI()
}

func (app *appCallbacks) EndSession() {
	// Windows can end the process as soon as WM_ENDSESSION returns.
	closeChats()
}

func showUpdateError(message string) {
	text, _ := windows.UTF16PtrFromString(message)
	title, _ := windows.UTF16PtrFromString("Ollama update")
	_, _ = windows.MessageBox(0, text, title, mbIconWarning|mbSetForeground)
}

func (app *appCallbacks) DoUpdate() {
	prepareWindowsUpdate(func() bool {
		if err := appUpdater.Install(); err != nil {
			slog.Warn("upgrade handoff failed", "error", err)
			return false
		}
		return true
	}, app.Quit)
}

// HandleURLScheme opens an ollama:// URL another instance was given.
func (app *appCallbacks) HandleURLScheme(urlScheme string) {
	handleURLSchemeInCurrentInstance(urlScheme)
}

func UpdateAvailable(ver string) error {
	// The page offers the update too, as on macOS.
	if page != nil {
		page.UpdateReady()
	}
	t := app.tray.Load()
	if t == nil {
		slog.Debug("tray not yet initialized, skipping update notification")
		return nil
	}
	t.UpdateAvailable(ver)
	return nil
}

func osRun(startUpdates func(), hasCompletedFirstRun, startHidden bool, urlSchemeRequest string) {
	tray, err := newTrayIcon(app)
	if err != nil {
		log.Fatalf("Failed to start: %s", err)
	}
	app.tray.Store(tray)

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)

	// TODO - can this be generalized?
	go func() {
		<-signals
		slog.Debug("shutting down due to signal")
		app.Quit()
	}()

	// On windows, we run the final tasks in the main thread
	// before starting the tray event loop.  These final tasks
	// may trigger the UI, and must do that from the main thread.
	if !startHidden {
		// Determine if the process was started from a shortcut
		// ~\AppData\Roaming\Microsoft\Windows\Start Menu\Programs\Startup\Ollama
		const STARTF_TITLEISLINKNAME = 0x00000800
		var info windows.StartupInfo
		if err := windows.GetStartupInfo(&info); err != nil {
			slog.Debug("unable to retrieve startup info", "error", err)
		} else if info.Flags&STARTF_TITLEISLINKNAME == STARTF_TITLEISLINKNAME {
			linkPath := windows.UTF16PtrToString(info.Title)
			if strings.Contains(linkPath, "Startup") {
				startHidden = true
			}
		}
	}
	if !startHidden || urlSchemeRequest != "" {
		appUpdater.NotifyPending(UpdateAvailable)
	}
	runInitialWindowsUI(startHidden, urlSchemeRequest, func() {
		prepareWindowsUpdate(startHiddenTasks, app.Quit)
	}, handleURLSchemeInCurrentInstance, openUI)

	if !hasCompletedFirstRun {
		// Only create the login shortcut on first start
		// so we can respect users deletion of the link
		err = createLoginShortcut()
		if err != nil {
			slog.Warn("unable to create login shortcut", "error", err)
		}
	}

	startUpdates()
	tray.Run() // This will block the main thread
}

func createLoginShortcut() error {
	// The installer lays down a shortcut for us so we can copy it without
	// having to resort to calling COM APIs to establish the shortcut
	shortcutOrigin := filepath.Join(appPath, "lib", "Ollama.lnk")

	_, err := os.Stat(startupShortcut)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			in, err := os.Open(shortcutOrigin)
			if err != nil {
				return fmt.Errorf("unable to open shortcut %s : %w", shortcutOrigin, err)
			}
			defer in.Close()
			out, err := os.Create(startupShortcut)
			if err != nil {
				return fmt.Errorf("unable to open startup link %s : %w", startupShortcut, err)
			}
			defer out.Close()
			_, err = io.Copy(out, in)
			if err != nil {
				return fmt.Errorf("unable to copy shortcut %s : %w", startupShortcut, err)
			}
			err = out.Sync()
			if err != nil {
				return fmt.Errorf("unable to sync shortcut %s : %w", startupShortcut, err)
			}
			slog.Info("Created Startup shortcut", "shortcut", startupShortcut)
		} else {
			slog.Warn("unexpected error looking up Startup shortcut", "error", err)
		}
	} else {
		slog.Debug("Startup link already exists", "shortcut", startupShortcut)
	}
	return nil
}

// revealCommand shows a folder, or a file in its folder. File Explorer reads
// its command line its own way: only the path can be in quotes.
func revealCommand(path string, folder bool) *exec.Cmd {
	cmd := exec.Command("explorer.exe")
	line := `explorer.exe "` + path + `"`
	if !folder {
		line = `explorer.exe /select,"` + path + `"`
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd
}

func logStartup() {
	slog.Info("starting Ollama", "app", appPath, "version", version.Version, "OS", updater.UserAgentOS())
}

func runInBackground() {
	exe, err := os.Executable()
	if err != nil {
		slog.Error("failed to get executable path", "error", err)
		os.Exit(1)
	}
	cmd := exec.Command(exe, "hidden")
	if cmd != nil {
		err = cmd.Run()
		if err != nil {
			slog.Error("failed to run Ollama", "exe", exe, "error", err)
			os.Exit(1)
		}
	} else {
		slog.Error("failed to start Ollama", "exe", exe)
		os.Exit(1)
	}
}

// checkAndHandleExistingInstance checks if another instance is running and sends the URL to it
func checkAndHandleExistingInstance(urlSchemeRequest string) {
	if urlSchemeRequest == "" {
		return
	}

	// Try to send URL to existing instance
	if sendToExistingInstance(urlSchemeRequest) {
		os.Exit(0)
	}
}
