package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
)

func (a *workspace) exportBackup() {
	if a.busy || a.store == nil || !a.hasUI() {
		return
	}
	a.enqueuePendingPDFPageSave()
	if !a.flushPendingSplitSave() {
		return
	}
	fileName := "folio-backup-" + time.Now().Format("20060102-1504") + ".zip"
	saveCopyFn := a.saveBackupDialogFn
	if saveCopyFn == nil {
		saveCopyFn = mygo.Dialog.SaveCopy
	}
	a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
	a.showProgress("正在打包整库备份…")
	a.work(func() func() {
		if err := a.flushBackgroundWrites(); err != nil {
			return func() { a.showError(err) }
		}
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
		a.updateUI(func() {
			a.clearWorkProgress()
			a.clearPendingMessage()
		})
		saved, err := saveCopyFn(tmpPath, fileName)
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
	if a.editing() {
		a.showMessage("请先保存或关闭当前编辑中的笔记，再恢复备份", true)
		a.notify()
		return
	}
	win := a.window()
	localCount := len(a.books)
	openFn := a.openBackupDialogFn
	if openFn == nil {
		openFn = mygo.Dialog.Open
	}
	a.work(func() func() {
		var filters []mygo.FileFilter
		if runtime.GOOS != "android" {
			filters = []mygo.FileFilter{{Name: "Folio 备份压缩包", Extensions: []string{"zip"}}}
		}
		paths, err := openFn(mygo.OpenDialogOptions{
			Parent:  win,
			Title:   "选择整库备份压缩包",
			Filters: filters,
		})
		if err != nil {
			return func() { a.showError(err) }
		}
		if len(paths) == 0 {
			return func() {}
		}
		chosen := paths[0]
		defer cleanupAndroidPickedFiles(chosen)
		return a.confirmAndRestoreBackup(chosen, localCount, win)
	})
}

func (a *workspace) restoreBackupFromPath(path string) {
	if a.busy || a.store == nil || strings.TrimSpace(path) == "" {
		return
	}
	if a.editing() {
		a.showMessage("请先保存或关闭当前编辑中的笔记，再恢复备份", true)
		a.notify()
		return
	}
	win := a.window()
	localCount := len(a.books)
	a.work(func() func() {
		return a.confirmAndRestoreBackup(path, localCount, win)
	})
}

func (a *workspace) confirmAndRestoreBackup(chosen string, localCount int, win *mygo.Window) func() {
	summary, inspectErr := notebook.InspectBackupZIP(chosen)
	if inspectErr != nil {
		return func() { a.showError(inspectErr) }
	}
	baseName := filepath.Base(chosen)
	var metaParts []string
	if summary.ExportedAt > 0 {
		metaParts = append(metaParts, time.Unix(summary.ExportedAt, 0).Local().Format("2006-01-02 15:04")+" 备份")
	}
	metaParts = append(metaParts, fmt.Sprintf("含 %d 本笔记本", summary.BookCount))
	metaDesc := ""
	for i, part := range metaParts {
		if i > 0 {
			metaDesc += "，"
		}
		metaDesc += part
	}
	msgOpts := mygo.MessageOptions{
		Parent:       win,
		Title:        "恢复整库备份",
		Message:      "确定要从这份备份恢复笔记库吗？",
		Buttons:      []string{"取消", "确认恢复"},
		CancelButton: 0,
	}
	if localCount > 0 {
		msgOpts.Type = mygo.MessageWarning
		msgOpts.Detail = fmt.Sprintf("将用「%s」（%s）替换当前本地的 %d 本笔记本、手写批注、PDF 与设置，此操作无法撤销。", baseName, metaDesc, localCount)
		msgOpts.DestructiveButtons = []int{1}
	} else {
		msgOpts.Type = mygo.MessageInfo
		msgOpts.Detail = fmt.Sprintf("将从「%s」（%s）恢复笔记库与设置。", baseName, metaDesc)
	}
	messageFn := a.messageBackupDialogFn
	if messageFn == nil {
		messageFn = mygo.Dialog.Message
	}
	res, msgErr := messageFn(msgOpts)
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
	// Serialize the restore boundary with the timer's handoff to the writer.
	// Keep both debounced values until the replacement has actually committed.
	a.pdfPageSaveMu.Lock()
	a.restoreInFlight.Store(true)
	if a.pdfPageSaveTimer != nil {
		a.pdfPageSaveTimer.Stop()
		a.pdfPageSaveTimer = nil
	}
	a.pdfPageSaveMu.Unlock()
	a.drawingWrites.suspendFlush()
	a.settingsWrites.suspendFlush()
	a.pdfPageWrites.suspendFlush()
	closePDFRendererCache()
	lib, restoredSettings, err := a.store.RestoreBackupZIP(chosen)
	var partialRollback *notebook.PartialRollbackError
	if errors.As(err, &partialRollback) {
		_, _ = messageFn(mygo.MessageOptions{
			Parent:  win,
			Type:    mygo.MessageError,
			Title:   "恢复备份未完成",
			Message: "回滚原数据时遇到异常，请手动保留以下目录以恢复数据：",
			Detail:  partialRollback.BackupDir,
			Buttons: []string{"知道了"},
		})
	}
	return func() {
		// Do not reopen writers between the directory swap and the UI callback.
		// A queued update check could otherwise save the old settings to the new store.
		if err == nil {
			a.applyRestoredLibrary(lib, restoredSettings)
		}
		a.drawingWrites.resumeFlush(false)
		a.settingsWrites.resumeFlush(false)
		a.pdfPageWrites.resumeFlush(false)
		a.restoreInFlight.Store(false)
		if err != nil {
			if partialRollback == nil {
				a.enqueuePendingPDFPageSave()
				a.flushPendingSplitSave()
			}
			a.showError(err)
		}
	}
}

func (a *workspace) applyRestoredLibrary(lib notebook.Library, restoredSettings notebook.Settings) {
	// Discard queued/failed pre-restore jobs so neither latest() nor OnQuit flush() replays stale writes.
	a.clearPendingSaves()
	a.settingsRev++
	a.releaseMemoryCaches()
	a.resetMediaDims()
	a.settings = cloneSettings(restoredSettings)
	a.persistedSettings = cloneSettings(restoredSettings)
	a.hasPersistedSettings = true
	a.settingsLoadFailed = false
	a.shortcutRev++
	syncAppTheme(restoredSettings.Appearance)
	if win := a.window(); win != nil {
		_ = win.SetBackgroundColor(windowBackgroundForAppearance(restoredSettings.Appearance))
	}
	a.preferencesOpen = false
	targetID := restoredSettings.LastBookID
	if targetID == "" && len(lib.Books) > 0 {
		targetID = lib.Books[0].ID
	}
	// Clear bookID so setLibrary always runs loadDrawing and resetPDF even for the same book or topic key.
	a.bookID = ""
	a.setLibrary(lib, targetID)
	a.refreshStorageBytes()
	if len(lib.Books) > 0 {
		a.showMessage(fmt.Sprintf("已从备份恢复 %d 本笔记本", len(lib.Books)), false)
	} else {
		a.showMessage("已从备份恢复设置", false)
	}
	a.notifyAll()
}
