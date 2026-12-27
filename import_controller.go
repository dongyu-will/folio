package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dongyu-will/folio/internal/androidopen"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
)

type queuedImport struct {
	path    string
	cleanup bool
}

type pendingAndroidDownload struct {
	Path  string
	Error string
}

const (
	importingNotebookMessage    = "正在导入笔记本…"
	importingAttachmentsMessage = "正在加载笔记附件…"
)

func cleanupQueuedImports(items []queuedImport) {
	for _, item := range items {
		if item.cleanup {
			_ = os.Remove(item.path)
			_ = os.Remove(filepath.Dir(item.path))
		} else {
			cleanupAndroidPickedFiles(item.path)
		}
	}
}

func (a *workspace) cancelImport() {
	a.importMu.Lock()
	cancel := a.importCancel
	a.importCanceled = true
	dropped := a.importPaths
	a.importPaths = nil
	a.importBatchActive = false
	a.importBatchTotal = 0
	a.importMu.Unlock()
	cleanupQueuedImports(dropped)
	if cancel != nil {
		cancel()
	}
	if runtime.GOOS == "android" {
		go func() {
			ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
			defer stop()
			_ = mygo.Native(androidopen.PluginID).Call(ctx, "cancelImport", nil, nil)
		}()
	}
	a.clearWorkProgress()
	a.showProgress("正在取消导入…")
}

func (a *workspace) enqueueImport(paths ...string) {
	a.importMu.Lock()
	added := 0
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		clean := filepath.Clean(p)
		if clean == a.importingPath {
			continue
		}
		dup := false
		for _, it := range a.importPaths {
			if filepath.Clean(it.path) == clean {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		a.importPaths = append(a.importPaths, queuedImport{path: p})
		added++
	}
	if added > 0 {
		a.importCanceled = false
		if !a.importBatchActive {
			queued := len(a.importPaths)
			if queued > 1 {
				a.importBatchActive = true
				a.importBatchTotal = queued
				a.importBatchDone = 0
				a.importBatchFailed = 0
				a.importBatchBooks = 0
				a.importBatchFirstErr = nil
			}
		} else {
			a.importBatchTotal += added
		}
	}
	hasUI := a.win != nil || a.postUI != nil
	a.importMu.Unlock()
	if hasUI {
		a.updateUI(func() { a.flushImports() })
	}
}

func (a *workspace) notifyDownloadsReady() {
	a.importMu.Lock()
	a.downloadsPending = true
	hasUI := a.win != nil || a.postUI != nil
	a.importMu.Unlock()
	if hasUI {
		a.updateUI(func() { a.flushImports() })
	}
}

func (a *workspace) popImport() (queuedImport, bool) {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if len(a.importPaths) == 0 {
		return queuedImport{}, false
	}
	item := a.importPaths[0]
	a.importPaths = a.importPaths[1:]
	return item, true
}

func (a *workspace) takeNextImport() (queuedImport, bool) {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if len(a.importPaths) == 0 {
		return queuedImport{}, false
	}
	item := a.importPaths[0]
	a.importPaths = a.importPaths[1:]
	a.importingPath = filepath.Clean(item.path)
	return item, true
}

func (a *workspace) popImportPath() (string, bool) {
	item, ok := a.popImport()
	return item.path, ok
}

func (a *workspace) takeDownloadsPending() bool {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if !a.downloadsPending {
		return false
	}
	a.downloadsPending = false
	return true
}

func (a *workspace) startDownloadPoll() bool {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if !a.downloadsPending || a.downloadsPolling {
		return false
	}
	a.downloadsPending = false
	a.downloadsPolling = true
	return true
}

// work serializes imports, exports, deletes, and saves while the UI stays on MyGo's UI thread.
func (a *workspace) work(task func() func()) {
	if a.busy || !a.hasUI() {
		return
	}
	a.busy = true
	go func() {
		finish := task()
		a.updateUI(func() {
			a.busy = false
			a.clearWorkProgress()
			finish()
			if a.preferencesOpen {
				a.refreshStorageBytes()
			}
			a.flushImports()
		})
	}()
}

func (a *workspace) applyImport(r notebook.ImportResult) {
	if a.bookID == r.BookID {
		trail := slices.Clone(a.currentTrail())
		a.setLibrary(r.Library, r.BookID)
		a.setNoteWithTrail(a.selected, trail)
		if a.pdf.document == "" && len(a.tree.book.Documents) > 0 {
			a.resetPDF(a.tree.book.Documents)
		}
	} else {
		a.setLibrary(r.Library, r.BookID)
	}
	a.showImportResult(r)
}

func (a *workspace) showImportResult(r notebook.ImportResult) {
	var targetTitle string
	var isPDF bool
	for _, b := range r.Library.Books {
		if b.ID == r.BookID {
			targetTitle = b.Title
			isPDF = strings.HasPrefix(b.ID, "pdf-") && len(b.Notes) == 0 && len(b.Documents) > 0
			break
		}
	}
	switch {
	case r.Added > 1:
		a.showMessage(fmt.Sprintf("已导入 %d 本笔记本", r.Added), false)
	case r.Added == 1:
		switch {
		case isPDF && targetTitle != "":
			a.showMessage("已导入 PDF「"+targetTitle+"」", false)
		case targetTitle != "":
			a.showMessage("已导入「"+targetTitle+"」", false)
		default:
			a.showMessage("已导入笔记本", false)
		}
	case r.Updated > 0:
		if targetTitle != "" {
			a.showMessage("已更新「"+targetTitle+"」", false)
		} else {
			a.showMessage("已更新本地笔记本", false)
		}
	default:
		a.showMessage("该笔记本已在库中，已为你打开", false)
	}
}

func (a *workspace) importPath(path string) func() {
	canMove := isAndroidPickedCacheFile(runtime.GOOS, path, androidCacheDirs())
	return a.importPathWithOptions(path, canMove)
}

func formatImportProgress(p notebook.ImportProgress) string {
	var prefix string
	switch p.Stage {
	case notebook.ImportStageExtractDB:
		prefix = "正在读取笔记数据库…"
	case notebook.ImportStageLoadAttachments:
		return importingAttachmentsMessage
	case notebook.ImportStageImportPDF:
		if p.Count > 1 && p.Index > 0 {
			prefix = fmt.Sprintf("正在导入 PDF (%d/%d)…", p.Index, p.Count)
		} else {
			prefix = "正在导入 PDF…"
		}
	default:
		return importingNotebookMessage
	}
	if p.Done <= 0 {
		return prefix
	}
	if p.Total > 0 {
		done := min(p.Done, p.Total)
		return fmt.Sprintf("%s %s / %s", prefix, notebook.FormatByteSize(done), notebook.FormatByteSize(p.Total))
	}
	return fmt.Sprintf("%s %s", prefix, notebook.FormatByteSize(p.Done))
}

func (a *workspace) onAndroidImportProgress(raw []byte) {
	if !a.hasUI() {
		return
	}
	var payload struct {
		Copied int64 `json:"copied"`
		Total  int64 `json:"total"`
		Done   bool  `json:"done"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return
	}
	if payload.Done {
		a.updateUI(func() {
			if !a.busy && strings.HasPrefix(a.message, "正在接收文件") {
				a.clearPendingMessage()
			}
		})
		return
	}
	var msg string
	switch {
	case payload.Total > 0:
		copied := min(max(int64(0), payload.Copied), payload.Total)
		msg = fmt.Sprintf("正在接收文件… %s / %s", notebook.FormatByteSize(copied), notebook.FormatByteSize(payload.Total))
	case payload.Copied > 0:
		msg = fmt.Sprintf("正在接收文件… %s", notebook.FormatByteSize(payload.Copied))
	default:
		msg = "正在接收文件…"
	}
	a.updateUI(func() {
		if !a.busy {
			a.showProgress(msg)
		}
	})
}

func (a *workspace) importPathWithOptions(path string, canMove bool) func() {
	var before librarySnapshot
	previewed := false
	previewCb := func(preview notebook.ImportResult) {
		a.updateUI(func() {
			if !previewed {
				before = a.snapshotLibrary()
				previewed = true
			}
			a.setLibrary(preview.Library, preview.BookID)
			a.showProgressAction(importingAttachmentsMessage, "取消", a.cancelImport)
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.importMu.Lock()
	a.importCancel = cancel
	canceledAlready := a.importCanceled
	a.importMu.Unlock()
	if canceledAlready {
		cancel()
	}
	var result notebook.ImportResult
	var err error
	if a.importFileFn != nil {
		result, err = a.importFileFn(path, previewCb)
	} else if a.store != nil {
		var progMu sync.Mutex
		var lastReport time.Time
		var lastStage notebook.ImportStage
		var hasReported bool
		result, err = a.store.ImportWithOptions(path, notebook.ImportOptions{
			Ctx:           ctx,
			Preview:       previewCb,
			CanMoveSource: canMove,
			OnProgress: func(p notebook.ImportProgress) {
				progMu.Lock()
				now := time.Now()
				stageChanged := !hasReported || p.Stage != lastStage
				if !stageChanged && now.Sub(lastReport) < 120*time.Millisecond && (p.Total <= 0 || p.Done < p.Total) {
					progMu.Unlock()
					return
				}
				hasReported = true
				lastStage = p.Stage
				lastReport = now
				progMu.Unlock()
				msg := formatImportProgress(p)
				bar := fractionProgressBar(int64(p.Done), int64(p.Total))
				a.setWorkProgress(bar)
				a.updateUI(func() {
					a.showProgressAction(msg, "取消", a.cancelImport)
				})
			},
		})
	}
	cancel()
	var dropped []queuedImport
	a.importMu.Lock()
	a.importCancel = nil
	importCanceled := errors.Is(err, context.Canceled)
	cancelRequested := a.importCanceled || importCanceled
	batchActive := a.importBatchActive
	moreQueued := len(a.importPaths) > 0
	if cancelRequested {
		dropped = a.importPaths
		a.importPaths = nil
		a.importBatchActive = false
		a.importBatchTotal = 0
		a.importBatchDone = 0
		a.importBatchFailed = 0
		a.importBatchBooks = 0
		a.importBatchFirstErr = nil
		a.importCanceled = false
		batchActive = false
	} else if batchActive {
		if err != nil {
			a.importBatchFailed++
			if a.importBatchFirstErr == nil {
				a.importBatchFirstErr = err
			}
		} else {
			a.importBatchDone++
			a.importBatchBooks += result.Added + result.Updated
		}
	}
	doneCount := a.importBatchDone
	failedCount := a.importBatchFailed
	booksCount := a.importBatchBooks
	firstErr := a.importBatchFirstErr
	if batchActive && !moreQueued {
		a.importBatchActive = false
		a.importBatchTotal = 0
		a.importBatchDone = 0
		a.importBatchFailed = 0
		a.importBatchBooks = 0
		a.importBatchFirstErr = nil
	}
	a.importMu.Unlock()
	cleanupQueuedImports(dropped)

	return func() {
		if importCanceled {
			if previewed {
				a.restoreImportPreviewSnapshot(before)
			}
			a.showMessage("已取消导入", false)
			return
		}
		if err != nil {
			if previewed {
				a.restoreImportPreviewSnapshot(before)
			}
			if batchActive && !moreQueued {
				a.showBatchSummary(doneCount, failedCount, booksCount, firstErr)
			} else if !batchActive {
				if errors.Is(err, notebook.ErrBackupArchiveInImport) {
					if !canMove {
						backupPath := path
						a.showErrorAction("检测到这是 Folio 整库备份文件，是否直接恢复整库？", "立即恢复", func() {
							a.restoreBackupFromPath(backupPath)
						})
					} else {
						a.showErrorAction("这是 Folio 整库备份文件，请前往设置使用「从备份恢复」", "前往备份设置", a.openPreferencesAtStorage)
					}
				} else {
					a.showError(err)
				}
			}
			return
		}
		if previewed {
			a.replaceImportPreview(result.Library, result.BookID)
			a.showImportResult(result)
		} else {
			a.applyImport(result)
		}
		if batchActive && !moreQueued {
			a.showBatchSummary(doneCount, failedCount, booksCount, firstErr)
		}
	}
}

func (a *workspace) showBatchSummary(done, failed, books int, firstErr error) {
	switch {
	case failed > 0 && done > 0:
		msg := fmt.Sprintf("批量导入完成：成功 %d 个，失败 %d 个", done, failed)
		if firstErr != nil {
			msg += "（" + friendlyError(firstErr) + "）"
		}
		a.showMessage(msg, true)
	case failed > 0:
		if firstErr != nil {
			a.showError(firstErr)
		} else {
			a.showMessage("批量导入失败", true)
		}
	case books > 0:
		a.showMessage(fmt.Sprintf("已导入 %d 个文件（新增或更新 %d 本笔记本）", done, books), false)
	default:
		a.showMessage(fmt.Sprintf("已检查 %d 个文件，相关笔记本均已在库中", done), false)
	}
}

func (a *workspace) restoreImportPreviewSnapshot(snap librarySnapshot) {
	preferred := a.bookChoice
	a.books = snap.books
	a.loadedBooks = snap.loadedBooks
	a.invalidateSearch()
	if snap.active != nil {
		a.setActiveBook(*snap.active)
	} else {
		a.clearActiveBook()
	}
	if preferred != "" && preferred != snap.bookID && slices.ContainsFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == preferred }) {
		a.selectBook(preferred)
	}
	a.reconcileAfterPreview()
}

func (a *workspace) replaceImportPreview(library notebook.Library, fallback string) {
	preferred := a.bookChoice
	if !slices.ContainsFunc(library.Books, func(book notebook.Book) bool { return book.ID == preferred }) {
		preferred = fallback
	}
	a.setLibrary(library, preferred)
	a.reconcileAfterPreview()
}

func (a *workspace) reconcileAfterPreview() {
	if _, ok := a.tree.notes[a.scope]; !ok {
		a.scope = ""
	}
	if _, ok := a.tree.notes[a.selected]; !ok {
		a.cardMenuOpen = false
		a.setNote(a.firstNote())
	} else if !a.tree.validTrail(a.activeTrail, a.selected) {
		a.activeTrail = a.tree.trail(a.selected)
	}
	if a.pdf.document == "" && len(a.tree.book.Documents) > 0 {
		a.resetPDF(a.tree.book.Documents)
	}
}

// androidCacheDirs returns the app's Android cache directory roots.
// MyGo's Android host sets both XDG_CACHE_HOME and TMPDIR to Context.cacheDir.
func androidCacheDirs() []string {
	var dirs []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) {
			return
		}
		cleaned := filepath.Clean(dir)
		if filepath.Dir(cleaned) == cleaned || cleaned == "/tmp" {
			return
		}
		if !slices.Contains(dirs, cleaned) {
			dirs = append(dirs, cleaned)
		}
	}
	if dir, err := os.UserCacheDir(); err == nil {
		add(dir)
	}
	add(os.TempDir())
	return dirs
}

func relPathStrictlyWithinDir(root, target string) (string, bool) {
	if root == "" || target == "" {
		return "", false
	}
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(target)
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return "", false
	}
	if strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func isPathStrictlyWithinDir(root, target string) bool {
	if root == "" || target == "" || !filepath.IsAbs(root) || !filepath.IsAbs(target) {
		return false
	}
	cleanRoot := filepath.Clean(root)
	if filepath.Dir(cleanRoot) == cleanRoot {
		return false
	}
	_, ok := relPathStrictlyWithinDir(cleanRoot, target)
	return ok
}

func pruneEmptyParentDirs(root, dir string) {
	for isPathStrictlyWithinDir(root, dir) {
		if os.Remove(dir) != nil {
			break
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
}

// isAndroidPickedCacheFile reports whether filePath is strictly inside one of
// Android's MyGo picker temporary cache directories (<cacheDir>/picked/...).
// On non-Android platforms it always returns false so user files are never matched.
func isAndroidPickedCacheFile(goos, filePath string, cacheDirs []string) bool {
	if goos != "android" || strings.TrimSpace(filePath) == "" || !filepath.IsAbs(filePath) {
		return false
	}
	cleanPath := filepath.Clean(filePath)
	for _, cacheDir := range cacheDirs {
		if strings.TrimSpace(cacheDir) == "" || !filepath.IsAbs(cacheDir) {
			continue
		}
		cleanCache := filepath.Clean(cacheDir)
		if filepath.Dir(cleanCache) == cleanCache {
			continue
		}
		pickedDir := filepath.Join(cleanCache, "picked")
		if isPathStrictlyWithinDir(pickedDir, cleanPath) {
			return true
		}
	}
	return false
}

// cleanupAndroidPickedFile deletes filePath (and any now-empty per-pick subdirectory)
// only on Android and only when the resolved regular file lives strictly inside
// <cacheDir>/picked/. It never removes symlinks, directories, or <cacheDir>/picked itself.
func cleanupAndroidPickedFile(goos, filePath string, cacheDirs []string) bool {
	if goos != "android" || strings.TrimSpace(filePath) == "" || !filepath.IsAbs(filePath) {
		return false
	}
	cleanPath := filepath.Clean(filePath)
	info, err := os.Lstat(cleanPath)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	parentDir, err := filepath.EvalSymlinks(filepath.Dir(cleanPath))
	if err != nil {
		return false
	}
	realTarget := filepath.Join(parentDir, filepath.Base(cleanPath))

	var matchedPickedRoot string
	for _, cacheDir := range cacheDirs {
		if strings.TrimSpace(cacheDir) == "" || !filepath.IsAbs(cacheDir) {
			continue
		}
		cleanCache := filepath.Clean(cacheDir)
		if filepath.Dir(cleanCache) == cleanCache {
			continue
		}
		pickedDir := filepath.Join(cleanCache, "picked")
		realPickedDir, err := filepath.EvalSymlinks(pickedDir)
		if err != nil {
			continue
		}
		if isPathStrictlyWithinDir(realPickedDir, realTarget) {
			matchedPickedRoot = realPickedDir
			break
		}
	}
	if matchedPickedRoot == "" {
		return false
	}
	if err := os.Remove(realTarget); err != nil {
		return false
	}
	pruneEmptyParentDirs(matchedPickedRoot, parentDir)
	return true
}

func cleanupAndroidPickedFiles(paths ...string) {
	if runtime.GOOS != "android" || len(paths) == 0 {
		return
	}
	cacheDirs := androidCacheDirs()
	for _, p := range paths {
		cleanupAndroidPickedFile(runtime.GOOS, p, cacheDirs)
	}
}

func cleanupStaleAndroidPicked(cacheDirs []string, maxAge time.Duration) {
	cutoff := time.Now().Add(-maxAge)
	for _, cacheDir := range cacheDirs {
		if strings.TrimSpace(cacheDir) == "" || !filepath.IsAbs(cacheDir) {
			continue
		}
		pickedDir := filepath.Join(filepath.Clean(cacheDir), "picked")
		realPicked, err := filepath.EvalSymlinks(pickedDir)
		if err != nil {
			continue
		}
		_ = filepath.WalkDir(realPicked, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || p == realPicked {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil || info.ModTime().After(cutoff) {
				return nil
			}
			if os.Remove(p) == nil {
				pruneEmptyParentDirs(realPicked, filepath.Dir(p))
			}
			return nil
		})
	}
}

func (a *workspace) chooseImport() {
	win := a.window()
	openFn := a.openImportDialogFn
	if openFn == nil {
		openFn = mygo.Dialog.Open
	}
	a.work(func() func() {
		filters := []mygo.FileFilter{{Name: "MarginNote / PDF", Extensions: []string{"marginpkg", "marginnotes", "pdf"}}}
		if runtime.GOOS == "android" {
			// Android's document providers usually give MarginNote files a generic MIME type.
			filters = nil
		}
		paths, err := openFn(mygo.OpenDialogOptions{
			Parent: win, Title: "导入笔记或 PDF",
			Filters: filters, Multiple: true,
		})
		if err != nil {
			return func() { a.showError(err) }
		}
		if len(paths) == 0 {
			return a.clearPendingMessage
		}
		first := paths[0]
		if len(paths) > 1 {
			cleanFirst := filepath.Clean(first)
			a.importMu.Lock()
			a.importCanceled = false
			a.importBatchActive = true
			a.importBatchTotal = len(paths)
			a.importBatchDone = 0
			a.importBatchFailed = 0
			a.importBatchBooks = 0
			a.importBatchFirstErr = nil
			a.importingPath = cleanFirst
			for _, p := range paths[1:] {
				if strings.TrimSpace(p) == "" {
					continue
				}
				cp := filepath.Clean(p)
				if cp == cleanFirst {
					continue
				}
				dup := false
				for _, it := range a.importPaths {
					if filepath.Clean(it.path) == cp {
						dup = true
						break
					}
				}
				if !dup {
					a.importPaths = append(a.importPaths, queuedImport{path: p})
				}
			}
			a.importBatchTotal = 1 + len(a.importPaths)
			a.importMu.Unlock()
			defer func() {
				a.importMu.Lock()
				if a.importingPath == cleanFirst {
					a.importingPath = ""
				}
				a.importMu.Unlock()
			}()
		}
		defer cleanupAndroidPickedFiles(first)
		a.updateUI(func() {
			a.preferencesOpen = false
			a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
			a.showProgressAction(importingNotebookMessage, "取消", a.cancelImport)
		})
		return a.importPath(first)
	})
}

func takeAndroidDownload(ctx context.Context) (*pendingAndroidDownload, error) {
	var opened *pendingAndroidDownload
	err := mygo.Native(androidopen.PluginID).Call(ctx, "take", nil, &opened)
	return opened, err
}

func (a *workspace) flushImports() {
	if !a.hasUI() || a.busy {
		return
	}
	if a.editing() {
		a.importMu.Lock()
		pending := len(a.importPaths)
		a.importMu.Unlock()
		if pending > 0 && a.message == "" {
			a.showMessage("正在编辑笔记，请先保存或关闭后再导入", false)
		}
		return
	}
	if item, ok := a.takeNextImport(); ok {
		a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
		a.showProgressAction(importingNotebookMessage, "取消", a.cancelImport)
		cleanPath := filepath.Clean(item.path)
		a.work(func() func() {
			defer func() {
				a.importMu.Lock()
				if a.importingPath == cleanPath {
					a.importingPath = ""
				}
				a.importMu.Unlock()
				cleanupQueuedImports([]queuedImport{item})
			}()
			return a.importPathWithOptions(item.path, item.cleanup || isAndroidPickedCacheFile(runtime.GOOS, item.path, androidCacheDirs()))
		})
		return
	}
	takeFn := a.takeDownloadFn
	if takeFn == nil {
		if runtime.GOOS != "android" {
			return
		}
		takeFn = takeAndroidDownload
	}
	if !a.startDownloadPoll() {
		return
	}
	// Poll Android's pending-open queue off the UI thread without setting
	// a.busy = true unless a non-empty file path is actually returned.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		opened, err := takeFn(ctx)
		cancel()

		if err == nil && (opened == nil || (opened.Path == "" && opened.Error == "")) {
			a.importMu.Lock()
			a.downloadsPolling = false
			more := a.downloadsPending
			a.importMu.Unlock()
			if more {
				a.updateUI(func() { a.flushImports() })
			}
			return
		}

		a.importMu.Lock()
		a.downloadsPolling = false
		if opened != nil {
			a.downloadsPending = true
			if err == nil && opened.Error == "" && opened.Path != "" {
				a.importPaths = append(a.importPaths, queuedImport{path: opened.Path, cleanup: true})
			}
		}
		a.importMu.Unlock()

		a.updateUI(func() {
			if err != nil {
				a.showError(err)
			} else if opened != nil && opened.Error != "" {
				a.showError(errors.New(opened.Error))
			}
			a.flushImports()
		})
	}()
}
