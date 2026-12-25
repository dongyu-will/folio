package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
)

const webdavSecretKey = "folio.webdav.password"

func (a *workspace) loadWebDAVDraft() {
	if a.webdavURL == "" && a.settings.WebDAVURL != "" {
		a.webdavURL = a.settings.WebDAVURL
	}
	if a.webdavUser == "" && a.settings.WebDAVUsername != "" {
		a.webdavUser = a.settings.WebDAVUsername
	}
	if a.webdavPasswordLoaded {
		return
	}
	a.webdavPasswordLoaded = true
	if raw, err := mygo.Secrets.Get(webdavSecretKey); err == nil {
		a.webdavPassword = string(raw)
	}
}

func (a *workspace) saveWebDAVDraft() (notebook.WebDAVConfig, bool) {
	urlStr := strings.TrimSpace(a.webdavURL)
	user := strings.TrimSpace(a.webdavUser)
	pw := a.webdavPassword
	next := a.settings
	if next.WebDAVURL != urlStr || next.WebDAVUsername != user {
		next.WebDAVURL = urlStr
		next.WebDAVUsername = user
		if !a.saveSettings(next) {
			return notebook.WebDAVConfig{}, false
		}
	}
	if pw != "" {
		if err := mygo.Secrets.Set(webdavSecretKey, []byte(pw)); err != nil && !errors.Is(err, errors.ErrUnsupported) {
			// Keep the password in memory for the current session even if keychain storage fails.
			a.webdavStatus = "密码仅在本次运行期间有效（系统凭据库不可用）"
		}
	}
	return notebook.WebDAVConfig{
		BaseURL:  urlStr,
		Username: user,
		Password: pw,
	}, true
}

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
	a.settings = restoredSettings
	a.shortcutRev++
	syncAppTheme(restoredSettings.Appearance)
	a.webdavURL = restoredSettings.WebDAVURL
	a.webdavUser = restoredSettings.WebDAVUsername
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

func (a *workspace) testWebDAVConnection() {
	if a.webdavBusy || a.busy {
		return
	}
	cfg, ok := a.saveWebDAVDraft()
	if !ok {
		return
	}
	a.webdavBusy = true
	a.webdavStatus = "正在测试 WebDAV 连接…"
	a.work(func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		err := notebook.TestWebDAV(ctx, cfg)
		return func() {
			a.webdavBusy = false
			if err != nil {
				a.webdavStatus = err.Error()
				a.showError(err)
				return
			}
			a.webdavStatus = "连接成功，目录可访问"
			a.showMessage("WebDAV 连接测试成功", false)
		}
	})
}

func (a *workspace) syncWebDAV() {
	if a.webdavBusy || a.busy || a.store == nil {
		return
	}
	cfg, ok := a.saveWebDAVDraft()
	if !ok {
		return
	}
	a.syncWebDAVWithConfig(cfg)
}

func (a *workspace) syncSavedWebDAV() {
	if a.webdavBusy || a.busy || a.store == nil {
		return
	}
	urlStr := strings.TrimSpace(a.settings.WebDAVURL)
	if urlStr == "" {
		return
	}
	var pw string
	if raw, err := mygo.Secrets.Get(webdavSecretKey); err == nil {
		pw = string(raw)
	}
	a.syncWebDAVWithConfig(notebook.WebDAVConfig{
		BaseURL:  urlStr,
		Username: strings.TrimSpace(a.settings.WebDAVUsername),
		Password: pw,
	})
}

func (a *workspace) syncWebDAVWithConfig(cfg notebook.WebDAVConfig) {
	if a.webdavBusy || a.busy || a.store == nil {
		return
	}
	a.webdavBusy = true
	a.webdavStatus = "正在与 WebDAV 双向同步…"
	a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
	a.showProgress("正在与 WebDAV 同步…")
	a.work(func() func() {
		a.drawingWrites.wait()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		res, err := a.store.SyncWebDAV(ctx, cfg)
		return func() {
			a.webdavBusy = false
			if err != nil {
				a.webdavStatus = err.Error()
				a.showError(err)
				return
			}
			next := a.settings
			next.WebDAVLastSyncUnix = res.SyncedAt
			a.saveSettings(next)
			if a.bookID != "" || len(res.Library.Books) > 0 {
				a.setLibrary(res.Library, a.bookID)
				if a.bookID != "" {
					a.loadDrawing(a.bookID)
				}
			}
			a.refreshStorageBytes()
			summary := fmt.Sprintf("同步完成（上传 %d 本/%d 个文件，拉取 %d 本/%d 个文件）",
				res.UploadedBooks, res.UploadedFiles, res.DownloadedBooks, res.DownloadedFiles)
			a.webdavStatus = summary
			a.showMessage(summary, false)
		}
	})
}
