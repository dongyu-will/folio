package main

import (
	"errors"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/androidopen"
	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func isMobilePlatform() bool {
	return runtime.GOOS == "android" || runtime.GOOS == "ios"
}

func resolveImportArgs(args []string, workingDir string) []string {
	var paths []string
	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" || strings.HasPrefix(trimmed, "-") {
			continue
		}
		p := arg
		if u, err := url.Parse(trimmed); err == nil && u.Scheme == "file" {
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				p = filepath.FromSlash("//" + u.Host + u.Path)
			} else {
				p = filepath.FromSlash(u.Path)
				if len(p) >= 3 && (p[0] == '/' || p[0] == '\\') && p[2] == ':' &&
					((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) {
					p = p[1:]
				}
			}
		}
		if !filepath.IsAbs(p) && workingDir != "" {
			p = filepath.Join(workingDir, p)
		}
		paths = append(paths, filepath.Clean(p))
	}
	return paths
}

func isMyGoHandledOpenFile(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	switch ext {
	case "marginpkg", "marginnotes", "pdf":
		info, err := os.Stat(path)
		return err == nil && info.Mode().IsRegular()
	default:
		return false
	}
}

func enqueueManualImportArgs(app *workspace, args []string, workingDir string) {
	var manual []string
	for _, p := range resolveImportArgs(args, workingDir) {
		if !isMyGoHandledOpenFile(p) {
			manual = append(manual, p)
		}
	}
	if len(manual) > 0 {
		app.enqueueImport(manual...)
	}
}

func runStartupTempCleanup(app *workspace, maxAge time.Duration) {
	if app == nil || app.store == nil {
		return
	}
	app.store.CleanupStaleTempFiles(maxAge)
	if runtime.GOOS == "android" {
		cleanupStaleAndroidPicked(androidCacheDirs(), maxAge)
	}
	app.refreshStorageBytes()
}

func main() {
	mygo.App.SetName("Folio")
	if !isMobilePlatform() && !mygo.App.RequestSingleInstanceLock() {
		return
	}

	dir := os.Getenv("MGNOTE_DATA_DIR")
	if dir == "" {
		if appData, err := mygo.App.Path(mygo.PathAppData); err == nil {
			legacy := filepath.Join(appData, "MGNote")
			if info, statErr := os.Stat(legacy); statErr == nil && info.IsDir() {
				dir = legacy
			}
		}
	}
	if dir == "" {
		var err error
		dir, err = mygo.App.Path(mygo.PathUserData)
		if err != nil {
			log.Fatal(err)
		}
	}
	store := notebook.NewStore(dir)
	if runtime.GOOS == "darwin" {
		if resources, err := mygo.App.Path(mygo.PathResources); err == nil {
			for _, path := range []string{filepath.Join(resources, "mgnote-ink"), filepath.Join(resources, "darwin", "mgnote-ink")} {
				if _, err := os.Stat(path); err == nil {
					store.SetInkRenderer(path)
					break
				}
			}
		}
	}
	app := &workspace{store: store}
	if os.Getenv("MYGO_GENERATE") == "" {
		mathfmt.Warmup()
		go runStartupTempCleanup(app, time.Hour)
	}
	wd, _ := os.Getwd()
	enqueueManualImportArgs(app, os.Args[1:], wd)

	mygo.App.OnQuit(func() {
		_ = app.flushPendingWrites()
		closePDFRendererCache()
	})
	mygo.App.OnDidResignActive(func() {
		_ = app.flushPendingWrites()
	})
	if !isMobilePlatform() {
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if app.handleBeforeQuit(e.SessionEnding) {
				e.PreventDefault()
			}
		})
	}
	var startupErr error
	settings, err := store.ReadSettings()
	if err != nil {
		if errors.Is(err, notebook.ErrSettingsCorrupt) {
			if _, bkErr := store.BackupCorruptSettings(); bkErr != nil {
				log.Printf("folio warning: backup corrupt settings.json: %v", bkErr)
				app.settingsLoadFailed = true
				startupErr = errors.New("设置文件损坏且无法备份原文件，已暂停保存设置以保护原文件")
			} else {
				startupErr = errors.New("设置文件损坏，已恢复默认设置（原文件已另存备份）")
			}
		} else {
			app.settingsLoadFailed = true
			startupErr = err
		}
	}
	app.settings = settings
	startup, err := store.ReadStartup(settings.LastBookID)
	if err != nil && startupErr == nil {
		startupErr = err
	}
	startupBooks := slices.Clone(startup.Books)
	initialBookID := ""
	if startup.Active != nil {
		initialBookID = startup.Active.ID
	}
	app.setStartupLibrary(startup)
	if runtime.GOOS == "android" {
		app.androidFramePending.Store(true)
		mygo.Native(androidopen.PluginID).On("stylus", app.onAndroidStylus)
		mygo.Native(androidopen.PluginID).On("ready", func([]byte) {
			app.notifyDownloadsReady()
		})
		mygo.Native(androidopen.PluginID).On("importProgress", app.onAndroidImportProgress)
		mygo.Native(androidopen.PluginID).On("installState", app.onAndroidInstallState)
		mygo.Native(androidopen.PluginID).On("surfaceResumed", app.onAndroidSurfaceResumed)
		mygo.Native(androidopen.PluginID).On("activityResumed", app.onAndroidActivityResumed)
	}
	mygo.App.SetOpenFileExtensions("marginpkg", "marginnotes", "pdf")
	if !isMobilePlatform() {
		mygo.App.OnActivate(func(bool) {
			app.focusWindow()
		})
	}
	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		enqueueManualImportArgs(app, args, workingDir)
		app.focusWindow()
	})
	mygo.App.OnOpenFiles(func(paths []string) {
		if len(paths) == 0 {
			return
		}
		app.enqueueImport(paths...)
		app.focusWindow()
	})
	mygo.App.OnSaveState(app.marshalSessionState)
	mygo.App.WhenReady(func() {
		if restored := mygo.App.RestoredState(); len(restored) > 0 {
			app.restoreSessionState(restored)
		}
		// Sync theme inside WhenReady (after App.Run initialized the backend)
		// because mygo.Theme.SetSource calls onMain/backend() which would
		// prematurely construct mobile.Backend if invoked before App.Run.
		syncAppTheme(app.settings.Appearance)
		if runtime.GOOS == "darwin" {
			mygo.App.SetMenu(app.buildMacAppMenu().menu)
		}
		mygo.App.OnMemoryWarning(func() {
			app.releaseMemoryCaches()
		})
		winOpts := mygo.WindowOptions{
			Title: "Folio", Content: ui.View(app.view),
			Width: 1280, Height: 800, MinWidth: 560, MinHeight: 480,
			BackgroundColor: windowBackgroundForAppearance(app.settings.Appearance),
		}
		if !isMobilePlatform() {
			winOpts.StateKey = "workspace"
			winOpts.Vibrancy = mygo.VibrancySidebar
		}
		win := mygo.NewWindow(winOpts)
		app.setWindow(win)
		if !isMobilePlatform() {
			win.OnClose(func(e *mygo.CloseEvent) {
				if app.handleWindowClose(e.Quitting) {
					e.PreventDefault()
				}
			})
		}
		if startupErr != nil {
			err := startupErr
			win.Update(func() { app.showError(err) })
		}
		win.OnFileDrop(func(e *mygo.FileDropEvent) {
			app.enqueueImport(e.Paths...)
		})
		if os.Getenv("MYGO_GENERATE") == "" && runtime.GOOS != "android" {
			if downloads, err := mygo.App.Path(mygo.PathDownloads); err == nil {
				go func() {
					changed, err := store.RecoverMedia(downloads, startupBooks)
					if err != nil {
						log.Print(err)
					}
					if !changed {
						return
					}
					var applyRecovered func(targetID string)
					applyRecovered = func(targetID string) {
						updated, readErr := store.ReadStartup(targetID)
						if readErr != nil {
							log.Printf("folio warning: reload after media recovery: %v", readErr)
							return
						}
						app.updateUI(func() {
							if app.busy || app.editing() {
								return
							}
							if app.bookID != "" && (updated.Active == nil || updated.Active.ID != app.bookID) {
								nextTarget := app.bookID
								if nextTarget != targetID {
									go applyRecovered(nextTarget)
									return
								}
							}
							app.setStartupLibrary(updated)
						})
					}
					applyRecovered(initialBookID)
				}()
			}
		}
		if runtime.GOOS == "android" {
			app.notifyDownloadsReady()
		} else {
			app.flushImports()
		}
		app.scheduleAutoCheckUpdates()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
