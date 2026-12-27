package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func newBackupTestWorkspace(t *testing.T, dir string) (*workspace, func(label string)) {
	t.Helper()
	store := notebook.NewStore(dir)
	uiQueue := make(chan func(), 32)
	app := &workspace{
		store: store,
		postUI: func(fn func()) {
			uiQueue <- fn
		},
	}
	t.Cleanup(func() { _ = app.flushPendingWrites() })
	drainUntilIdle := func(label string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case fn := <-uiQueue:
				fn()
				if !app.busy {
					// Drain any remaining queued UI updates already posted.
					for {
						select {
						case extra := <-uiQueue:
							extra()
						default:
							return
						}
					}
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %s (busy=%v)", label, app.busy)
			}
		}
	}
	return app, drainUntilIdle
}

func seedStoreWithBook(t *testing.T, store *notebook.Store, title string) (notebook.Library, string, string) {
	t.Helper()
	pdfPath := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7\n% "+title+"\n%%EOF\n"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err := store.Import(pdfPath)
	if err != nil {
		t.Fatal(err)
	}
	if title != "" {
		if _, err := store.RenameBook(res.BookID, title); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := store.Read()
	if err != nil {
		t.Fatal(err)
	}
	var docID string
	for _, b := range lib.Books {
		if b.ID == res.BookID && len(b.Documents) > 0 {
			docID = b.Documents[0].ID
			break
		}
	}
	return lib, res.BookID, docID
}

func copyFileTo(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExportBackupRetriesFailedInkWriteBeforeArchiving(t *testing.T) {
	dir := t.TempDir()
	app, drainUntilIdle := newBackupTestWorkspace(t, dir)
	lib, bookID, _ := seedStoreWithBook(t, app.store, "手写笔记")
	app.setLibrary(lib, bookID)

	// Force an ink write failure so the stroke stays in drawingWrites.failed.
	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	wantDrawing := notebook.Drawing{
		Ink: []inkStroke{{Points: []inkPoint{{X: 12, Y: 34}, {X: 56, Y: 78}}}},
	}
	app.drawingWrites.enqueue(app.store, drawingSave{bookID: bookID, after: wantDrawing}, func(error) {})
	app.drawingWrites.wait()

	// Unblock drawings directory before exportBackup so flushBackgroundWrites can retry and persist it.
	if err := os.Remove(drawingsDir); err != nil {
		t.Fatal(err)
	}

	exportedZip := filepath.Join(t.TempDir(), "exported.zip")
	saveCalled := false
	app.saveBackupDialogFn = func(srcPath, suggestedName string) (string, error) {
		saveCalled = true
		if !strings.HasPrefix(suggestedName, "folio-backup-") || !strings.HasSuffix(suggestedName, ".zip") {
			t.Errorf("unexpected suggested backup name: %q", suggestedName)
		}
		copyFileTo(t, srcPath, exportedZip)
		return exportedZip, nil
	}

	app.exportBackup()
	drainUntilIdle("exportBackup with retried ink")

	if !saveCalled {
		t.Fatal("expected saveBackupDialogFn to be called")
	}
	if app.messageError {
		t.Fatalf("expected successful export, got error message: %q", app.message)
	}
	if app.message != "已导出整库备份压缩包" {
		t.Fatalf("unexpected success message: %q", app.message)
	}

	// Restore the exported ZIP into a fresh store and confirm the retried ink stroke is present.
	verifyStore := notebook.NewStore(t.TempDir())
	if _, _, err := verifyStore.RestoreBackupZIP(exportedZip); err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	gotDrawing, err := verifyStore.ReadDrawing(bookID)
	if err != nil {
		t.Fatalf("ReadDrawing failed: %v", err)
	}
	if len(gotDrawing.Ink) != 1 || len(gotDrawing.Ink[0].Points) != 2 || gotDrawing.Ink[0].Points[0].X != 12 {
		t.Fatalf("expected exported backup to contain retried ink stroke, got %+v", gotDrawing)
	}
}

func TestExportBackupAbortsOnPersistentInkFlushFailure(t *testing.T) {
	dir := t.TempDir()
	customTmp := t.TempDir()
	t.Setenv("TMPDIR", customTmp)
	app, drainUntilIdle := newBackupTestWorkspace(t, dir)
	lib, bookID, _ := seedStoreWithBook(t, app.store, "手写失败")
	app.setLibrary(lib, bookID)

	// Keep drawings path blocked so flushBackgroundWrites fails on retry.
	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	wantDrawing := notebook.Drawing{
		Ink: []inkStroke{{Points: []inkPoint{{X: 9, Y: 9}}}},
	}
	app.drawingWrites.enqueue(app.store, drawingSave{bookID: bookID, after: wantDrawing}, func(error) {})
	app.drawingWrites.wait()

	saveCalled := false
	app.saveBackupDialogFn = func(srcPath, suggestedName string) (string, error) {
		saveCalled = true
		return "", nil
	}

	app.exportBackup()
	drainUntilIdle("exportBackup with persistent ink failure")

	if saveCalled {
		t.Fatal("expected exportBackup to abort before SaveCopy when flushBackgroundWrites fails")
	}
	if !app.messageError || app.message == "" {
		t.Fatalf("expected error message displayed to user, got err=%v msg=%q", app.messageError, app.message)
	}
	entries, err := os.ReadDir(customTmp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "folio-backup-") {
			t.Fatalf("expected no temp backup zip created on flush error, found %s", entry.Name())
		}
	}
}

func TestExportBackupFlushesDebouncedPDFPageSave(t *testing.T) {
	dir := t.TempDir()
	app, drainUntilIdle := newBackupTestWorkspace(t, dir)
	lib, bookID, docID := seedStoreWithBook(t, app.store, "PDF阅读进度")
	app.setLibrary(lib, bookID)

	// Stage a debounced PDF page save with a long timer so it has not flushed yet.
	const targetPage = 7
	app.pdfPageSaveMu.Lock()
	app.pendingPDFSave.bookID = bookID
	app.pendingPDFSave.docID = docID
	app.pendingPDFSave.page = targetPage
	app.pdfPageSaveTimer = time.AfterFunc(time.Hour, app.flushPendingPDFPageSave)
	app.pdfPageSaveMu.Unlock()
	t.Cleanup(func() {
		app.pdfPageSaveMu.Lock()
		if app.pdfPageSaveTimer != nil {
			app.pdfPageSaveTimer.Stop()
		}
		app.pdfPageSaveMu.Unlock()
	})

	// Confirm the on-disk library does not have page 7 yet before exportBackup runs.
	beforeLib, err := app.store.Read()
	if err != nil {
		t.Fatal(err)
	}
	if beforeLib.Books[0].Documents[0].LastPage == targetPage {
		t.Fatalf("expected LastPage != %d before flush", targetPage)
	}

	exportedZip := filepath.Join(t.TempDir(), "pdf-page-backup.zip")
	app.saveBackupDialogFn = func(srcPath, suggestedName string) (string, error) {
		copyFileTo(t, srcPath, exportedZip)
		return exportedZip, nil
	}

	app.exportBackup()
	drainUntilIdle("exportBackup with debounced PDF page")

	if app.messageError {
		t.Fatalf("expected successful export, got error: %q", app.message)
	}

	verifyStore := notebook.NewStore(t.TempDir())
	restoredLib, _, err := verifyStore.RestoreBackupZIP(exportedZip)
	if err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	if len(restoredLib.Books) != 1 || len(restoredLib.Books[0].Documents) != 1 {
		t.Fatalf("unexpected restored books: %+v", restoredLib.Books)
	}
	if got := restoredLib.Books[0].Documents[0].LastPage; got != targetPage {
		t.Fatalf("restored LastPage = %d, want %d", got, targetPage)
	}
}

func TestExportBackupFlushesUIOnMainThreadAndBackgroundWithoutNotify(t *testing.T) {
	dir := t.TempDir()
	app, drainUntilIdle := newBackupTestWorkspace(t, dir)
	app.rev = ui.NewSignal(uint64(0))
	lib, bookID, docID := seedStoreWithBook(t, app.store, "主线程刷盘验证")
	app.setLibrary(lib, bookID)

	// 1. Stage a pending split-ratio save (UI-side settings write + notify).
	const wantSplitRatio float32 = 0.62
	app.splitSaveMu.Lock()
	app.pendingSplitSave.valid = true
	app.pendingSplitSave.vertical = false
	app.pendingSplitSave.ratio = wantSplitRatio
	app.splitSaveMu.Unlock()

	// 2. Stage a debounced PDF page save with a long timer.
	const wantPage = 7
	app.pdfPageSaveMu.Lock()
	app.pendingPDFSave.bookID = bookID
	app.pendingPDFSave.docID = docID
	app.pendingPDFSave.page = wantPage
	app.pdfPageSaveTimer = time.AfterFunc(time.Hour, app.flushPendingPDFPageSave)
	app.pdfPageSaveMu.Unlock()
	t.Cleanup(func() {
		app.pdfPageSaveMu.Lock()
		if app.pdfPageSaveTimer != nil {
			app.pdfPageSaveTimer.Stop()
		}
		app.pdfPageSaveMu.Unlock()
	})

	// 3. Stage a failed ink write so flushBackgroundWrites must retry it in the background goroutine.
	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	wantDrawing := notebook.Drawing{
		Ink: []inkStroke{{Points: []inkPoint{{X: 21, Y: 43}, {X: 65, Y: 87}}}},
	}
	app.drawingWrites.enqueue(app.store, drawingSave{bookID: bookID, after: wantDrawing}, func(error) {})
	app.drawingWrites.wait()
	if err := os.Remove(drawingsDir); err != nil {
		t.Fatal(err)
	}

	reachedSave := make(chan struct{})
	allowSave := make(chan struct{})
	exportedZip := filepath.Join(t.TempDir(), "all-flushed-backup.zip")
	app.saveBackupDialogFn = func(srcPath, suggestedName string) (string, error) {
		close(reachedSave)
		<-allowSave
		copyFileTo(t, srcPath, exportedZip)
		return exportedZip, nil
	}

	app.exportBackup()

	// UI-side flushes must have completed synchronously on the main thread before draining uiQueue.
	app.splitSaveMu.Lock()
	splitStillPending := app.pendingSplitSave.valid
	app.splitSaveMu.Unlock()
	if splitStillPending {
		t.Fatal("expected pendingSplitSave to be flushed on the UI thread before background work")
	}
	if app.settings.SplitRatioH != wantSplitRatio {
		t.Fatalf("settings.SplitRatioH = %v, want %v", app.settings.SplitRatioH, wantSplitRatio)
	}
	app.pdfPageSaveMu.Lock()
	pdfStillPending := app.pendingPDFSave.bookID != ""
	app.pdfPageSaveMu.Unlock()
	if pdfStillPending {
		t.Fatal("expected pendingPDFSave to be flushed on the UI thread before background work")
	}
	revAfterStart := app.rev.Peek()

	// Wait until background flushBackgroundWrites + ExportBackupZIP have finished.
	select {
	case <-reachedSave:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for exportBackup background phase to reach SaveCopy")
	}

	// Background goroutine must not have called notify() or mutated UI state off-thread.
	if gotRev := app.rev.Peek(); gotRev != revAfterStart {
		t.Fatalf("rev changed off main thread during exportBackup background phase: got %d, want %d", gotRev, revAfterStart)
	}
	if app.settings.SplitRatioH != wantSplitRatio {
		t.Fatalf("unexpected settings mutation during background phase: got %v, want %v", app.settings.SplitRatioH, wantSplitRatio)
	}

	close(allowSave)
	drainUntilIdle("exportBackup all pending writes flushed")

	if app.messageError {
		t.Fatalf("expected successful export, got error: %q", app.message)
	}

	verifyStore := notebook.NewStore(t.TempDir())
	restoredLib, restoredSettings, err := verifyStore.RestoreBackupZIP(exportedZip)
	if err != nil {
		t.Fatalf("RestoreBackupZIP failed: %v", err)
	}
	if restoredSettings.SplitRatioH != wantSplitRatio {
		t.Fatalf("restored SplitRatioH = %v, want %v", restoredSettings.SplitRatioH, wantSplitRatio)
	}
	if len(restoredLib.Books) != 1 || len(restoredLib.Books[0].Documents) != 1 {
		t.Fatalf("unexpected restored books: %+v", restoredLib.Books)
	}
	if got := restoredLib.Books[0].Documents[0].LastPage; got != wantPage {
		t.Fatalf("restored LastPage = %d, want %d", got, wantPage)
	}
	gotDrawing, err := verifyStore.ReadDrawing(bookID)
	if err != nil {
		t.Fatalf("ReadDrawing failed: %v", err)
	}
	if len(gotDrawing.Ink) != 1 || len(gotDrawing.Ink[0].Points) != 2 || gotDrawing.Ink[0].Points[0].X != 21 {
		t.Fatalf("expected exported backup to contain retried ink stroke, got %+v", gotDrawing)
	}
}

func TestFlushBackgroundWritesDoesNotTouchUIOrNotify(t *testing.T) {
	dir := t.TempDir()
	app, _ := newBackupTestWorkspace(t, dir)
	app.rev = ui.NewSignal(uint64(0))
	lib, bookID, docID := seedStoreWithBook(t, app.store, "后台刷盘隔离")
	app.setLibrary(lib, bookID)
	revBefore := app.rev.Peek()

	// Stage pending UI writes and verify flushBackgroundWrites does not touch them or notify().
	app.splitSaveMu.Lock()
	app.pendingSplitSave.valid = true
	app.pendingSplitSave.vertical = false
	app.pendingSplitSave.ratio = 0.71
	app.splitSaveMu.Unlock()

	app.pdfPageSaveMu.Lock()
	app.pendingPDFSave.bookID = bookID
	app.pendingPDFSave.docID = docID
	app.pendingPDFSave.page = 9
	app.pdfPageSaveMu.Unlock()

	drawingsDir := filepath.Join(dir, "drawings")
	if err := os.WriteFile(drawingsDir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	wantDrawing := notebook.Drawing{
		Ink: []inkStroke{{Points: []inkPoint{{X: 3, Y: 4}, {X: 5, Y: 6}}}},
	}
	app.drawingWrites.enqueue(app.store, drawingSave{bookID: bookID, after: wantDrawing}, func(error) {})
	app.drawingWrites.wait()
	if err := os.Remove(drawingsDir); err != nil {
		t.Fatal(err)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- app.flushBackgroundWrites()
	}()
	// Concurrently read UI-owned fields on the main goroutine so -race catches any off-thread UI access.
	_ = app.settings.SplitRatioH
	_ = app.rev.Peek()

	if err := <-errCh; err != nil {
		t.Fatalf("flushBackgroundWrites failed: %v", err)
	}
	if gotRev := app.rev.Peek(); gotRev != revBefore {
		t.Fatalf("flushBackgroundWrites must not call notify(): rev=%d want %d", gotRev, revBefore)
	}
	app.splitSaveMu.Lock()
	splitStillPending := app.pendingSplitSave.valid
	app.splitSaveMu.Unlock()
	if !splitStillPending || app.settings.SplitRatioH == 0.71 {
		t.Fatalf("flushBackgroundWrites must not flush pendingSplitSave or mutate settings (pending=%v ratio=%v)", splitStillPending, app.settings.SplitRatioH)
	}
	app.pdfPageSaveMu.Lock()
	pdfPage := app.pendingPDFSave.page
	app.pdfPageSaveMu.Unlock()
	if pdfPage != 9 {
		t.Fatalf("flushBackgroundWrites must not flush pendingPDFSave (page=%d)", pdfPage)
	}
	gotDrawing, err := app.store.ReadDrawing(bookID)
	if err != nil {
		t.Fatalf("ReadDrawing failed: %v", err)
	}
	if len(gotDrawing.Ink) != 1 || len(gotDrawing.Ink[0].Points) != 2 || gotDrawing.Ink[0].Points[0].X != 3 {
		t.Fatalf("expected flushBackgroundWrites to persist ink stroke, got %+v", gotDrawing)
	}
}

func TestExportBackupDialogErrorAndCancel(t *testing.T) {
	t.Run("save dialog error shows error message", func(t *testing.T) {
		dir := t.TempDir()
		app, drainUntilIdle := newBackupTestWorkspace(t, dir)
		lib, bookID, _ := seedStoreWithBook(t, app.store, "导出报错")
		app.setLibrary(lib, bookID)

		app.saveBackupDialogFn = func(srcPath, suggestedName string) (string, error) {
			return "", errors.New("dialog write denied")
		}

		app.exportBackup()
		drainUntilIdle("exportBackup save dialog error")

		if !app.messageError || app.message == "" {
			t.Fatalf("expected error message on SaveCopy failure, got err=%v msg=%q", app.messageError, app.message)
		}
	})

	t.Run("save dialog cancel clears pending message without error", func(t *testing.T) {
		dir := t.TempDir()
		app, drainUntilIdle := newBackupTestWorkspace(t, dir)
		lib, bookID, _ := seedStoreWithBook(t, app.store, "导出取消")
		app.setLibrary(lib, bookID)

		app.saveBackupDialogFn = func(srcPath, suggestedName string) (string, error) {
			return "", nil
		}

		app.exportBackup()
		drainUntilIdle("exportBackup save dialog cancel")

		if app.messageError || app.messagePending || app.message != "" {
			t.Fatalf("expected clean state on cancel, got err=%v pending=%v msg=%q", app.messageError, app.messagePending, app.message)
		}
	})
}

func TestRestoreBackupSuccessErrorAndCancel(t *testing.T) {
	// Prepare a valid backup ZIP containing one book.
	srcStore := notebook.NewStore(t.TempDir())
	_, _, _ = seedStoreWithBook(t, srcStore, "备份中的笔记本")
	validZip := filepath.Join(t.TempDir(), "valid-backup.zip")
	f, err := os.Create(validZip)
	if err != nil {
		t.Fatal(err)
	}
	if err := srcStore.ExportBackupZIP(f); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	t.Run("open dialog cancel leaves library unchanged", func(t *testing.T) {
		app, drainUntilIdle := newBackupTestWorkspace(t, t.TempDir())
		lib, bookID, _ := seedStoreWithBook(t, app.store, "当前笔记本")
		app.setLibrary(lib, bookID)

		msgCalled := false
		app.openBackupDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
			return nil, nil
		}
		app.messageBackupDialogFn = func(mygo.MessageOptions) (mygo.MessageResult, error) {
			msgCalled = true
			return mygo.MessageResult{Button: 1}, nil
		}

		app.restoreBackup()
		drainUntilIdle("restoreBackup open cancel")

		if msgCalled {
			t.Fatal("expected confirmation dialog skipped when open dialog is canceled")
		}
		if app.messageError || len(app.books) != 1 || app.books[0].Title != "当前笔记本" {
			t.Fatalf("unexpected state after open cancel: err=%v books=%+v", app.messageError, app.books)
		}
	})

	t.Run("open dialog error surfaces error", func(t *testing.T) {
		app, drainUntilIdle := newBackupTestWorkspace(t, t.TempDir())
		app.openBackupDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
			return nil, errors.New("picker failed")
		}

		app.restoreBackup()
		drainUntilIdle("restoreBackup open error")

		if !app.messageError || app.message == "" {
			t.Fatalf("expected error message, got err=%v msg=%q", app.messageError, app.message)
		}
	})

	t.Run("confirmation cancel aborts restore", func(t *testing.T) {
		app, drainUntilIdle := newBackupTestWorkspace(t, t.TempDir())
		lib, bookID, _ := seedStoreWithBook(t, app.store, "当前笔记本")
		app.setLibrary(lib, bookID)

		app.openBackupDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
			return []string{validZip}, nil
		}
		app.messageBackupDialogFn = func(opts mygo.MessageOptions) (mygo.MessageResult, error) {
			return mygo.MessageResult{Button: 0}, nil
		}

		app.restoreBackup()
		drainUntilIdle("restoreBackup confirm cancel")

		if app.messageError || len(app.books) != 1 || app.books[0].Title != "当前笔记本" {
			t.Fatalf("expected library preserved on confirm cancel, err=%v books=%+v", app.messageError, app.books)
		}
	})

	t.Run("confirmation dialog error surfaces error", func(t *testing.T) {
		app, drainUntilIdle := newBackupTestWorkspace(t, t.TempDir())
		app.openBackupDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
			return []string{validZip}, nil
		}
		app.messageBackupDialogFn = func(opts mygo.MessageOptions) (mygo.MessageResult, error) {
			return mygo.MessageResult{}, errors.New("dialog failed")
		}

		app.restoreBackup()
		drainUntilIdle("restoreBackup confirm error")

		if !app.messageError || app.message == "" {
			t.Fatalf("expected error message on confirm dialog error, got err=%v msg=%q", app.messageError, app.message)
		}
	})

	t.Run("invalid archive surfaces inspect error", func(t *testing.T) {
		app, drainUntilIdle := newBackupTestWorkspace(t, t.TempDir())
		badZip := filepath.Join(t.TempDir(), "not-a-zip.zip")
		if err := os.WriteFile(badZip, []byte("not a zip"), 0600); err != nil {
			t.Fatal(err)
		}
		app.openBackupDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
			return []string{badZip}, nil
		}

		app.restoreBackup()
		drainUntilIdle("restoreBackup invalid zip")

		if !app.messageError || app.message == "" {
			t.Fatalf("expected error message on invalid zip, got err=%v msg=%q", app.messageError, app.message)
		}
	})

	t.Run("confirmed restore replaces library and clears pending saves", func(t *testing.T) {
		app, drainUntilIdle := newBackupTestWorkspace(t, t.TempDir())
		lib, bookID, _ := seedStoreWithBook(t, app.store, "旧笔记本")
		app.setLibrary(lib, bookID)

		app.openBackupDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
			return []string{validZip}, nil
		}
		app.messageBackupDialogFn = func(opts mygo.MessageOptions) (mygo.MessageResult, error) {
			if opts.Title != "恢复整库备份" {
				t.Errorf("unexpected confirm title: %q", opts.Title)
			}
			return mygo.MessageResult{Button: 1}, nil
		}

		app.restoreBackup()
		drainUntilIdle("restoreBackup success")

		if app.messageError {
			t.Fatalf("expected restore success, got error: %q", app.message)
		}
		if len(app.books) != 1 || app.books[0].Title != "备份中的笔记本" {
			t.Fatalf("expected restored book, got %+v", app.books)
		}
		if app.message != "已从备份恢复 1 本笔记本" {
			t.Fatalf("unexpected restore success message: %q", app.message)
		}
	})
}
