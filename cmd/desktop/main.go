//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"io/fs"
	"os"
	"sync/atomic"

	"github.com/mukkss/MediaFlow/frontend"
	"github.com/mukkss/MediaFlow/internal/app"
	"github.com/mukkss/MediaFlow/internal/config"
	"github.com/mukkss/MediaFlow/internal/logger"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

var version = "1.0.1"

//go:embed tray_icon.png
var trayIcon []byte

func main() {
	// 1. Load user configuration
	cfg, err := config.Load()
	if err != nil {
		cfg = config.DefaultConfig()
	}

	// 2. Initialize structured logger
	_, _ = logger.Init(cfg.LogLevel)
	logger.Get().Info("MediaFlow Desktop starting", "version", version, "input", cfg.InputDir, "workers", cfg.WorkerCount)

	// 3. Initialize engine bridge service
	service := app.NewAppService(cfg)

	// 4. Strip the "dist" prefix from embedded assets so index.html is served at "/"
	assets, err := fs.Sub(frontend.Assets, "dist")
	if err != nil {
		fmt.Fprintf(os.Stderr, "Fatal asset error: %v\n", err)
		os.Exit(1)
	}

	// 5. Initialize Wails Desktop Application
	wailsApp := application.New(application.Options{
		Name:        "MediaFlow",
		Description: "Automatic Camera Media Converter",
		Services: []application.Service{
			application.NewService(service),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
	})

	// Bridge internal service events to Wails frontend event emitter
	service.SetEventEmitter(func(event string, data any) {
		wailsApp.Event.Emit(event, data)
	})

	// Track explicit quit so close-to-tray does not block termination
	var quitting atomic.Bool

	// 6. Create Desktop Window
	window := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "MediaFlow — Camera Media Converter",
		Width:     980,
		Height:    700,
		MinWidth:  800,
		MinHeight: 520,
	})

	// 7. Close-to-Tray: Cancel close and hide window instead of terminating
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		if !quitting.Load() {
			event.Cancel()
			window.Hide()
		}
	})

	// 8. System Tray (Notification Area)
	tray := wailsApp.SystemTray.New()
	tray.SetIcon(trayIcon)
	tray.SetLabel("MediaFlow")

	trayMenu := wailsApp.NewMenu()
	trayMenu.Add("Show Dashboard").OnClick(func(ctx *application.Context) {
		window.Show()
		window.Focus()
	})
	trayMenu.AddSeparator()
	trayMenu.Add("Open Converted Folder").OnClick(func(ctx *application.Context) {
		currentCfg := service.GetConfig()
		if currentCfg == nil {
			return
		}
		_ = service.OpenFolder(currentCfg.EffectiveOutputDir())
	})
	trayMenu.AddSeparator()
	trayMenu.Add("Quit MediaFlow").OnClick(func(ctx *application.Context) {
		quitting.Store(true)
		_ = service.Stop()
		wailsApp.Quit()
	})
	tray.SetMenu(trayMenu)

	tray.OnClick(func() {
		if window.IsVisible() {
			window.Hide()
		} else {
			window.Show()
			window.Focus()
		}
	})

	// Auto-start monitoring if input directory is configured
	if cfg.InputDir != "" {
		_ = service.Start()
	}

	// Run desktop application loop
	if err := wailsApp.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Fatal desktop error: %v\n", err)
		os.Exit(1)
	}
}
