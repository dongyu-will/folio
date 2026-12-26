package main

import (
	"errors"
	"os"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
)

func (a *workspace) exportBackup() {
	if a.busy || a.store == nil {
		return
	}
	fileName := "folio-backup-" + time.Now().Format("20060102-1504") + ".zip"
	a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
	a.showProgress("正在打包整库备份…")
	a.work(func() func() {
		a.drawingWrites.wait()
		if err := notebook.CheckAvailableSpace(os.TempDir(), a.store.StorageBytes()); err != nil {
			return func() { a.showError(err) }
		}
		tmp, err := os.CreateTemp("", "folio-backup-*.zip")
		if err != nil {
			return func() { a.showError(err) }
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		writeErr := a.store.ExportBackupZIP(tmp)
		if err := errors.Join(writeErr, tmp.Close()); err != nil {
			return func() { a.showError(err) }
		}
		saved, err := mygo.Dialog.SaveCopy(tmpPath, fileName)
		return func() {
			if err != nil {
				a.showError(err)
			} else if saved != "" {
				a.showMessage("已导出整库备份压缩包", false)
			} else {
				a.clearPendingMessage()
			}
		}
	})
}

func (a *workspace) restoreBackup() {
	if a.busy || a.store == nil {
		return
	}
	win := a.window()
	a.work(func() func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:  win,
			Title:   "选择整库备份压缩包",
			Filters: []mygo.FileFilter{{Name: "Folio Backup ZIP", Extensions: []string{"zip"}}},
		})
		if err != nil {
			return func() { a.showError(err) }
		}
		if len(paths) == 0 {
			return func() {}
		}
		chosen := paths[0]
		defer cleanupAndroidPickedFiles(chosen)
		res, msgErr := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             win,
			Type:               mygo.MessageWarning,
			Title:              "恢复整库备份",
			Message:            "确定要从备份恢复全部笔记本与设置吗？",
			Detail:             "当前本地的所有笔记本、手写批注、PDF 与设置将被备份内容替换，此操作无法撤销。",
			Buttons:            []string{"取消", "确认恢复"},
			CancelButton:       0,
			DestructiveButtons: []int{1},
		})
		if msgErr != nil {
			return func() { a.showError(msgErr) }
		}
		if res.Button != 1 {
			return func() {}
		}
		a.updateUI(func() {
			a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
			a.showProgress("正在恢复整库备份…")
		})
		a.restoreInFlight.Store(true)
		a.drawingWrites.suspendFlush()
		restoredOK := false
		defer func() {
			if restoredOK {
				a.clearPendingSaves()
				a.drawingWrites.resumeFlush(true)
			} else {
				a.drawingWrites.resumeFlush(false)
			}
			a.restoreInFlight.Store(false)
		}()
		closePDFRendererCache()
		lib, restoredSettings, err := a.store.RestoreBackupZIP(chosen)
		if err == nil {
			restoredOK = true
		}
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.applyRestoredLibrary(lib, restoredSettings)
		}
	})
}

func (a *workspace) applyRestoredLibrary(lib notebook.Library, restoredSettings notebook.Settings) {
	// Discard queued/failed pre-restore ink jobs so neither latest() nor OnQuit flush() replays stale strokes.
	a.drawingWrites.reset()
	a.releaseMemoryCaches()
	a.resetMediaDims()
	a.settings = restoredSettings
	a.shortcutRev++
	syncAppTheme(restoredSettings.Appearance)
	a.preferencesOpen = false
	targetID := restoredSettings.LastBookID
	if targetID == "" && len(lib.Books) > 0 {
		targetID = lib.Books[0].ID
	}
	// Clear bookID so setLibrary always runs loadDrawing and resetPDF even for the same book or topic key.
	a.bookID = ""
	a.setLibrary(lib, targetID)
	a.refreshStorageBytes()
	a.showMessage("已从备份恢复笔记库", false)
	a.notifyAll()
}
