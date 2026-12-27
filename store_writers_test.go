package main

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func seedPDFBook(t *testing.T, store *notebook.Store, names ...string) notebook.Book {
	t.Helper()
	var book notebook.Book
	for i, name := range names {
		tmpPDF := filepath.Join(t.TempDir(), name+".pdf")
		content := "%PDF-1.7\n% " + name + "\n%%EOF\n"
		if err := os.WriteFile(tmpPDF, []byte(content), 0600); err != nil {
			t.Fatalf("write pdf %s: %v", name, err)
		}
		res, err := store.Import(tmpPDF)
		if err != nil {
			t.Fatalf("import pdf %s: %v", name, err)
		}
		if i == 0 {
			book = res.Library.Books[0]
		} else {
			for _, b := range res.Library.Books {
				if b.ID == res.BookID && len(b.Documents) > 0 {
					book.Documents = append(book.Documents, b.Documents[0])
				}
			}
		}
	}
	return book
}

func drainPendingUI(ch chan func()) {
	for {
		select {
		case fn := <-ch:
			fn()
		default:
			return
		}
	}
}

func waitUIEvent(t *testing.T, ch chan func(), label string) {
	t.Helper()
	select {
	case fn := <-ch:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for UI event: %s", label)
	}
}

func TestSettingsWriterCoalescesRecoversAndResets(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	w := &settingsWriter{}

	settingsPath := filepath.Join(dir, "settings.json")
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	errCh := make(chan error, 4)
	w.enqueue(store, settingsSave{
		rev:      1,
		settings: notebook.Settings{Appearance: "dark", Shortcuts: map[string]string{"a": "cmd+a"}},
		report:   func(err error) { errCh <- err },
	})
	w.wait()
	select {
	case <-errCh:
	default:
		t.Fatal("expected disk error reported by settingsWriter")
	}

	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := w.flush(store); err != nil {
		t.Fatalf("flush after disk recovery failed: %v", err)
	}
	got, err := store.ReadSettings()
	if err != nil || got.Appearance != "dark" || got.Shortcuts["a"] != "cmd+a" {
		t.Fatalf("expected flushed settings, got %+v err=%v", got, err)
	}
	if !w.isSaved(1) {
		t.Fatal("expected rev 1 marked as saved after flush")
	}

	// Verify reset clears failed job so it does not replay on flush.
	if err := os.Remove(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.enqueue(store, settingsSave{
		rev:      2,
		settings: notebook.Settings{Appearance: "light"},
	})
	w.wait()
	w.reset()
	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := w.flush(store); err != nil {
		t.Fatalf("flush after reset failed: %v", err)
	}
	got, err = store.ReadSettings()
	if err != nil || got.Appearance != "" {
		t.Fatalf("expected no stale settings written after reset, got %+v err=%v", got, err)
	}
}

func TestPDFPageWriterCoalescesAndFlushesFailed(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	book := seedPDFBook(t, store, "doc1")
	docID := book.Documents[0].ID

	w := &pdfPageWriter{}
	for page := 2; page <= 12; page++ {
		w.enqueue(store, pdfPageSave{bookID: book.ID, docID: docID, page: page}, func(job pdfPageSave, err error) {
			t.Errorf("unexpected error saving %+v: %v", job, err)
		})
	}
	if err := w.flush(store); err != nil {
		t.Fatalf("flush pdfPageWriter: %v", err)
	}
	reloaded, err := store.Book(book.ID)
	if err != nil || len(reloaded.Documents) == 0 || reloaded.Documents[0].LastPage != 12 {
		t.Fatalf("expected coalesced LastPage=12, got %+v err=%v", reloaded.Documents, err)
	}
}

func TestFlushOnCloseQuitSessionAndBackupExport(t *testing.T) {
	cases := []struct {
		name  string
		flush func(t *testing.T, app *workspace, uiCh chan func()) (exportedZip string)
	}{
		{
			name: "handleWindowClose",
			flush: func(t *testing.T, app *workspace, _ chan func()) string {
				if app.handleWindowClose(false) {
					t.Fatal("expected handleWindowClose to allow close when not editing")
				}
				return ""
			},
		},
		{
			name: "handleBeforeQuit",
			flush: func(t *testing.T, app *workspace, _ chan func()) string {
				if app.handleBeforeQuit(false) {
					t.Fatal("expected handleBeforeQuit to allow quit when not editing")
				}
				return ""
			},
		},
		{
			name: "marshalSessionState",
			flush: func(t *testing.T, app *workspace, _ chan func()) string {
				if raw := app.marshalSessionState(); len(raw) == 0 {
					t.Fatal("expected non-empty session state")
				}
				return ""
			},
		},
		{
			name: "exportBackup",
			flush: func(t *testing.T, app *workspace, uiCh chan func()) string {
				outPath := filepath.Join(t.TempDir(), "exported.zip")
				app.saveBackupDialogFn = func(tmpPath, _ string) (string, error) {
					src, err := os.Open(tmpPath)
					if err != nil {
						return "", err
					}
					defer src.Close()
					dst, err := os.Create(outPath)
					if err != nil {
						return "", err
					}
					_, copyErr := io.Copy(dst, src)
					closeErr := dst.Close()
					if copyErr != nil {
						return "", copyErr
					}
					return outPath, closeErr
				}
				app.exportBackup()
				for app.busy {
					waitUIEvent(t, uiCh, "exportBackup progress/completion")
				}
				if app.messageError {
					t.Fatalf("exportBackup failed: %q", app.message)
				}
				return outPath
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store := notebook.NewStore(dir)
			book := seedPDFBook(t, store, "reader")
			docID := book.Documents[0].ID

			uiCh := make(chan func(), 32)
			app := &workspace{store: store}
			app.postUI = func(fn func()) { uiCh <- fn }
			t.Cleanup(func() { _ = app.flushPendingWrites() })

			app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
			waitUIEvent(t, uiCh, "initial loadDrawing")
			app.settingsWrites.wait()

			// Queue a debounced PDF page save (600ms timer, not yet written to disk),
			// a settings change, and a drawing stroke.
			app.setPDFPage(8) // 0-based 8 -> 1-based LastPage 9
			beforeBook, err := store.Book(book.ID)
			if err != nil {
				t.Fatal(err)
			}
			if beforeBook.Documents[0].LastPage == 9 {
				t.Fatal("expected debounced PDF page save to still be pending before flush")
			}

			// Stage a failed settings save and failed drawing save (simulating queued/unflushed writes
			// that would be lost if flush did not drain/retry the background writers).
			nextSettings := app.settings
			nextSettings.SidebarCollapsed = true
			nextSettings.SplitRatioH = 0.62
			app.settingsRev++
			app.settings = nextSettings
			app.settingsWrites.mu.Lock()
			app.settingsWrites.failed = &settingsSave{rev: app.settingsRev, settings: cloneSettings(nextSettings)}
			app.settingsWrites.mu.Unlock()

			stroke := notebook.Drawing{Ink: []inkStroke{{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 10, Y: 20}}}}}
			app.drawing.data = stroke
			app.drawingWrites.mu.Lock()
			app.drawingWrites.failed = map[string]drawingSave{
				drawingKey(book.ID): {bookID: book.ID, after: stroke},
			}
			app.drawingWrites.mu.Unlock()

			// Execute the flush trigger under test.
			exportedZip := tc.flush(t, app, uiCh)

			// Verify all three persisted durably to disk.
			reopened := notebook.NewStore(dir)
			gotSettings, err := reopened.ReadSettings()
			if err != nil || !gotSettings.SidebarCollapsed || gotSettings.SplitRatioH != 0.62 {
				t.Fatalf("expected settings flushed to disk, got %+v err=%v", gotSettings, err)
			}
			gotBook, err := reopened.Book(book.ID)
			if err != nil || len(gotBook.Documents) == 0 || gotBook.Documents[0].ID != docID || gotBook.Documents[0].LastPage != 9 {
				t.Fatalf("expected PDF LastPage=9 flushed to disk, got %+v err=%v", gotBook.Documents, err)
			}
			gotDrawing, err := reopened.ReadDrawing(book.ID)
			if err != nil || len(gotDrawing.Ink) != 1 || gotDrawing.Ink[0].Points[0].X != 10 {
				t.Fatalf("expected drawing stroke flushed to disk, got %+v err=%v", gotDrawing, err)
			}

			// For exportBackup, also verify the exported ZIP itself contains the flushed data.
			if exportedZip != "" {
				verifyStore := notebook.NewStore(t.TempDir())
				lib, restoredSettings, err := verifyStore.RestoreBackupZIP(exportedZip)
				if err != nil {
					t.Fatalf("restore exported backup: %v", err)
				}
				if !restoredSettings.SidebarCollapsed || restoredSettings.SplitRatioH != 0.62 {
					t.Fatalf("exported backup missing flushed settings: %+v", restoredSettings)
				}
				if len(lib.Books) != 1 || len(lib.Books[0].Documents) != 1 || lib.Books[0].Documents[0].LastPage != 9 {
					t.Fatalf("exported backup missing flushed PDF page: %+v", lib.Books)
				}
				restoredDrawing, err := verifyStore.ReadDrawing(book.ID)
				if err != nil || len(restoredDrawing.Ink) != 1 {
					t.Fatalf("exported backup missing flushed drawing: %+v err=%v", restoredDrawing, err)
				}
			}
		})
	}
}

func TestAsyncDrawingLoadCancelsStaleBlocksEditsAndDeliversRecovery(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)

	bookA := notebook.Book{ID: "book-a", Title: "笔记本 A", Roots: []string{"na"}, Notes: []notebook.Note{{ID: "na", Title: "A"}}}
	bookB := notebook.Book{ID: "book-b", Title: "笔记本 B", Roots: []string{"nb"}, Notes: []notebook.Note{{ID: "nb", Title: "B"}}}
	lib := notebook.Library{Books: []notebook.Book{bookA, bookB}}

	// Seed book A with 2 strokes.
	drawA := notebook.Drawing{Ink: []inkStroke{
		{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 1, Y: 1}}},
		{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 2, Y: 2}}},
	}}
	if err := store.SaveDrawing(bookA.ID, drawA); err != nil {
		t.Fatal(err)
	}

	// Seed book B with 1 valid stroke + a corrupt journal entry so ReadDrawingWithRecovery triggers recovery notice.
	drawB := notebook.Drawing{Ink: []inkStroke{{Color: "#df343b", Width: 3, Points: []inkPoint{{X: 9, Y: 9}}}}}
	if err := store.SaveDrawing(bookB.ID, drawB); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(dir, "drawings"))
	if err != nil {
		t.Fatal(err)
	}
	var journalDir string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			// Find bookB's drawing file by checking content.
			raw, _ := os.ReadFile(filepath.Join(dir, "drawings", e.Name()))
			if strings.Contains(string(raw), "#df343b") {
				journalDir = filepath.Join(dir, "drawings", strings.TrimSuffix(e.Name(), ".json")+".journal")
				break
			}
		}
	}
	if journalDir == "" {
		t.Fatal("could not locate bookB drawing file")
	}
	if err := os.MkdirAll(journalDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(journalDir, "00000000000000000999.json"), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}

	uiCh := make(chan func(), 16)
	app := &workspace{store: store}
	app.postUI = func(fn func()) { uiCh <- fn }
	t.Cleanup(func() { _ = app.flushPendingWrites() })

	// Switch to A, then immediately switch to B before A's loadDrawing UI callback runs.
	app.setLibrary(lib, bookA.ID)
	if !app.drawing.loading {
		t.Fatal("expected drawing.loading=true immediately after switching to bookA")
	}
	// Ink commits and pointer press must be blocked while loading.
	if app.commitDrawing(notebook.Drawing{Ink: []inkStroke{{Points: []inkPoint{{X: 99}}}}}) {
		t.Fatal("expected commitDrawing blocked while drawing.loading is true")
	}
	app.drawing.tool = penTool
	if app.inkInput(ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Pointer: ui.PointerMouse}, time.Now(), "", inkPoint{X: 5, Y: 5}, 1, true) {
		t.Fatal("expected inkInput blocked while drawing.loading is true")
	}

	app.setLibrary(lib, bookB.ID)
	if !app.drawing.loading {
		t.Fatal("expected drawing.loading=true immediately after switching to bookB")
	}

	// Drain both completions (A and B may arrive in any order).
	waitUIEvent(t, uiCh, "first loadDrawing completion")
	waitUIEvent(t, uiCh, "second loadDrawing completion")
	drainPendingUI(uiCh)

	if app.drawing.loading {
		t.Fatal("expected drawing.loading=false after bookB load completes")
	}
	if app.bookID != bookB.ID {
		t.Fatalf("expected active book %q, got %q", bookB.ID, app.bookID)
	}
	if len(app.drawing.data.Ink) != 1 || app.drawing.data.Ink[0].Color != "#df343b" {
		t.Fatalf("expected bookB's salvaged stroke (stale A must be discarded), got %+v", app.drawing.data.Ink)
	}
	if app.message == "" || app.messageError || !strings.Contains(app.message, "恢复") {
		t.Fatalf("expected non-error recovery toast for bookB, got err=%v msg=%q", app.messageError, app.message)
	}

	// After loading completes, ink commits must succeed again.
	nextB := notebook.Drawing{Ink: append(app.drawing.data.Ink, inkStroke{Color: "#149b79", Width: 2, Points: []inkPoint{{X: 12, Y: 12}}})}
	if !app.commitDrawing(nextB) {
		t.Fatal("expected commitDrawing to succeed after drawing finishes loading")
	}
	if err := app.flushPendingWrites(); err != nil {
		t.Fatalf("flushPendingWrites: %v", err)
	}
}

func TestAsyncSaveSettingsRevertsOnFailureWithoutClobberingNewerEdit(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	uiCh := make(chan func(), 16)
	app := &workspace{store: store}
	app.postUI = func(fn func()) { uiCh <- fn }
	t.Cleanup(func() { _ = app.flushPendingWrites() })

	// 1. Block settings.json so async SaveSettings fails and reverts.
	settingsPath := filepath.Join(dir, "settings.json")
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}

	next1 := app.settings
	next1.PenTapToSelect = true
	if !app.saveSettings(next1) {
		t.Fatal("expected async saveSettings to apply optimistically and return true")
	}
	if !app.settings.PenTapToSelect {
		t.Fatal("expected PenTapToSelect applied immediately on UI thread")
	}

	// Wait for background write to fail and run its UI rollback callback.
	app.settingsWrites.wait()
	waitUIEvent(t, uiCh, "async saveSettings rollback")

	if app.settings.PenTapToSelect {
		t.Fatal("expected PenTapToSelect reverted to false after async SaveSettings failure")
	}
	if !app.messageError {
		t.Fatalf("expected error toast after async SaveSettings failure, msg=%q err=%v", app.message, app.messageError)
	}

	// Flush on close must NOT write the reverted failed setting.
	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := app.flushPendingWrites(); err != nil {
		t.Fatalf("flushPendingWrites after rollback: %v", err)
	}
	persisted, err := store.ReadSettings()
	if err != nil || persisted.PenTapToSelect {
		t.Fatalf("expected reverted setting not persisted on flush, got %+v err=%v", persisted, err)
	}

	// 2. Newer edit supersedes an older failed write: older failure must NOT clobber newer edit.
	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	app.dismissMessage()

	edit1 := app.settings
	edit1.SidebarCollapsed = true
	app.saveSettings(edit1)
	app.settingsWrites.wait() // edit1 failed and queued its rollback callback onto uiCh

	// Before edit1's rollback callback runs on UI thread, unblock disk and apply edit2.
	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatal(err)
	}
	edit2 := app.settings
	edit2.PDFNight = true
	app.saveSettings(edit2)
	app.settingsWrites.wait()

	// Now drain edit1's stale rollback callback.
	drainPendingUI(uiCh)

	if !app.settings.SidebarCollapsed || !app.settings.PDFNight {
		t.Fatalf("stale failure clobbered newer settings: %+v", app.settings)
	}
	if app.messageError {
		t.Fatalf("stale failure should not show error toast over newer edit: msg=%q", app.message)
	}
	saved, err := store.ReadSettings()
	if err != nil || !saved.SidebarCollapsed || !saved.PDFNight {
		t.Fatalf("expected newer settings persisted, got %+v err=%v", saved, err)
	}
}

func TestRestoreBackupDiscardsQueuedSettingsPDFPageAndDrawingWrites(t *testing.T) {
	// 1. Create a clean backup ZIP with known settings, PDF page=2, and 1 restored stroke.
	srcDir := t.TempDir()
	srcStore := notebook.NewStore(srcDir)
	restoredBook := seedPDFBook(t, srcStore, "restored-doc")
	docID := restoredBook.Documents[0].ID
	if err := srcStore.SaveDocumentPage(restoredBook.ID, docID, 2); err != nil {
		t.Fatal(err)
	}
	if err := srcStore.SaveSettings(notebook.Settings{
		Appearance:       "light",
		SidebarCollapsed: false,
		LastBookID:       restoredBook.ID,
	}); err != nil {
		t.Fatal(err)
	}
	restoredStroke := notebook.Drawing{Ink: []inkStroke{{Color: "#149b79", Width: 2, Points: []inkPoint{{X: 7, Y: 7}}}}}
	if err := srcStore.SaveDrawing(restoredBook.ID, restoredStroke); err != nil {
		t.Fatal(err)
	}

	backupPath := filepath.Join(t.TempDir(), "backup.zip")
	f, err := os.Create(backupPath)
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

	// 2. Set up target workspace with pre-restore state and pending/failed writes across all 3 writers.
	dstDir := t.TempDir()
	dstStore := notebook.NewStore(dstDir)
	uiCh := make(chan func(), 32)
	app := &workspace{
		store: dstStore,
		messageBackupDialogFn: func(mygo.MessageOptions) (mygo.MessageResult, error) {
			return mygo.MessageResult{Button: 1}, nil
		},
	}
	app.postUI = func(fn func()) { uiCh <- fn }
	t.Cleanup(func() { _ = app.flushPendingWrites() })

	// Seed pre-restore debounced PDF page save, pending split save, and failed jobs in all 3 writers.
	app.setLibrary(notebook.Library{Books: []notebook.Book{restoredBook}}, restoredBook.ID)
	waitUIEvent(t, uiCh, "initial loadDrawing")
	app.settingsWrites.wait()

	app.setPDFPage(19) // 1-based 20, debounced 600ms timer
	app.splitSaveMu.Lock()
	app.pendingSplitSave = struct {
		valid    bool
		vertical bool
		ratio    float32
	}{valid: true, vertical: false, ratio: 0.77}
	app.splitSaveMu.Unlock()

	app.settingsWrites.mu.Lock()
	app.settingsWrites.failed = &settingsSave{
		rev:      99,
		settings: notebook.Settings{Appearance: "dark", SidebarCollapsed: true, SplitRatioH: 0.77},
	}
	app.settingsWrites.mu.Unlock()

	app.pdfPageWrites.mu.Lock()
	app.pdfPageWrites.failed = map[pdfPageKey]pdfPageSave{
		{bookID: restoredBook.ID, docID: docID}: {bookID: restoredBook.ID, docID: docID, page: 42},
	}
	app.pdfPageWrites.mu.Unlock()

	staleStroke := notebook.Drawing{Ink: []inkStroke{{Color: "#ff0000", Width: 5, Points: []inkPoint{{X: 99, Y: 99}}}}}
	app.drawingWrites.mu.Lock()
	app.drawingWrites.failed = map[string]drawingSave{
		drawingKey(restoredBook.ID): {bookID: restoredBook.ID, after: staleStroke},
	}
	app.drawingWrites.mu.Unlock()

	// 3. Run restoreBackupFromPath and drain UI callbacks.
	app.restoreBackupFromPath(backupPath)
	for app.busy {
		waitUIEvent(t, uiCh, "restoreBackupFromPath")
	}
	if app.messageError {
		t.Fatalf("restoreBackupFromPath failed: %q", app.message)
	}
	// Wait for post-restore async loadDrawing to settle.
	for app.drawing.loading {
		waitUIEvent(t, uiCh, "post-restore loadDrawing")
	}

	// 4. Flush pending writes (simulating app close right after restore) and verify zero pre-restore leakage.
	if err := app.flushPendingWrites(); err != nil {
		t.Fatalf("flushPendingWrites after restore: %v", err)
	}

	reopened := notebook.NewStore(dstDir)
	gotSettings, err := reopened.ReadSettings()
	if err != nil || gotSettings.Appearance != "light" || gotSettings.SidebarCollapsed || gotSettings.SplitRatioH != 0 {
		t.Fatalf("pre-restore settings leaked after restore: %+v err=%v", gotSettings, err)
	}
	gotBook, err := reopened.Book(restoredBook.ID)
	if err != nil || len(gotBook.Documents) != 1 || gotBook.Documents[0].LastPage != 2 {
		t.Fatalf("pre-restore PDF page leaked after restore: %+v err=%v", gotBook.Documents, err)
	}
	gotDrawing, err := reopened.ReadDrawing(restoredBook.ID)
	if err != nil || len(gotDrawing.Ink) != 1 || gotDrawing.Ink[0].Color != "#149b79" {
		t.Fatalf("pre-restore drawing leaked after restore: %+v err=%v", gotDrawing, err)
	}
}

func TestRestoreBackupRejectsStaleTimerAndPausedEnqueue(t *testing.T) {
	// 1. Create backup with Appearance="light" and PDF LastPage=2.
	srcDir := t.TempDir()
	srcStore := notebook.NewStore(srcDir)
	restoredBook := seedPDFBook(t, srcStore, "epoch-doc")
	docID := restoredBook.Documents[0].ID
	if err := srcStore.SaveDocumentPage(restoredBook.ID, docID, 2); err != nil {
		t.Fatal(err)
	}
	if err := srcStore.SaveSettings(notebook.Settings{
		Appearance: "light",
		LastBookID: restoredBook.ID,
	}); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "epoch-backup.zip")
	f, err := os.Create(backupPath)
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

	// 2. Initialize target workspace and capture pre-restore epochs + arm 600ms debounce timer.
	dstDir := t.TempDir()
	dstStore := notebook.NewStore(dstDir)
	uiCh := make(chan func(), 32)
	app := &workspace{
		store: dstStore,
		messageBackupDialogFn: func(mygo.MessageOptions) (mygo.MessageResult, error) {
			return mygo.MessageResult{Button: 1}, nil
		},
	}
	app.postUI = func(fn func()) { uiCh <- fn }
	t.Cleanup(func() { _ = app.flushPendingWrites() })

	app.setLibrary(notebook.Library{Books: []notebook.Book{restoredBook}}, restoredBook.ID)
	waitUIEvent(t, uiCh, "initial loadDrawing")
	app.settingsWrites.wait()

	prePDFEpoch := app.pdfPageWrites.currentEpoch()
	preSettingsEpoch := app.settingsWrites.currentEpoch()
	app.setPDFPage(29) // 1-based page 30, armed on 600ms debounce timer

	// Verify enqueue is blocked while flushPaused is true.
	app.settingsWrites.suspendFlush()
	app.pdfPageWrites.suspendFlush()
	if ok := app.settingsWrites.enqueue(dstStore, settingsSave{
		rev:      500,
		epoch:    preSettingsEpoch,
		settings: notebook.Settings{Appearance: "dark"},
	}); ok {
		t.Fatal("expected settingsWriter.enqueue rejected while flushPaused=true")
	}
	if ok := app.pdfPageWrites.enqueue(dstStore, pdfPageSave{
		bookID: restoredBook.ID,
		docID:  docID,
		page:   30,
		epoch:  prePDFEpoch,
	}, nil); ok {
		t.Fatal("expected pdfPageWriter.enqueue rejected while flushPaused=true")
	}
	app.settingsWrites.resumeFlush(false)
	app.pdfPageWrites.resumeFlush(false)

	// 3. Restore backup while the 600ms timer is armed.
	app.restoreBackupFromPath(backupPath)
	for app.busy {
		waitUIEvent(t, uiCh, "restoreBackupFromPath")
	}
	if app.messageError {
		t.Fatalf("restoreBackupFromPath failed: %q", app.message)
	}
	for app.drawing.loading {
		waitUIEvent(t, uiCh, "post-restore loadDrawing")
	}

	// 4. Simulate delayed pre-restore timer/task callbacks waking up AFTER restore completes.
	app.enqueuePendingPDFPageSaveForEpoch(prePDFEpoch)
	if ok := app.pdfPageWrites.enqueue(dstStore, pdfPageSave{
		bookID: restoredBook.ID,
		docID:  docID,
		page:   30,
		epoch:  prePDFEpoch,
	}, nil); ok {
		t.Fatal("expected stale-epoch pdfPageWriter.enqueue rejected after restore")
	}
	if ok := app.settingsWrites.enqueue(dstStore, settingsSave{
		rev:      501,
		epoch:    preSettingsEpoch,
		settings: notebook.Settings{Appearance: "dark", SidebarCollapsed: true},
	}); ok {
		t.Fatal("expected stale-epoch settingsWriter.enqueue rejected after restore")
	}

	app.pdfPageSaveMu.Lock()
	timer, pending := app.pdfPageSaveTimer, app.pendingPDFSave
	app.pdfPageSaveMu.Unlock()
	if timer != nil || pending.bookID != "" {
		t.Fatal("pre-restore timer or pending page survived the swap")
	}
	if err := app.flushPendingWrites(); err != nil {
		t.Fatalf("flushPendingWrites: %v", err)
	}

	reopened := notebook.NewStore(dstDir)
	gotSettings, err := reopened.ReadSettings()
	if err != nil || gotSettings.Appearance != "light" || gotSettings.SidebarCollapsed {
		t.Fatalf("stale pre-restore settings overwrote restored store: %+v err=%v", gotSettings, err)
	}
	gotBook, err := reopened.Book(restoredBook.ID)
	if err != nil || len(gotBook.Documents) != 1 || gotBook.Documents[0].LastPage != 2 {
		t.Fatalf("stale pre-restore PDF page overwrote restored store: %+v err=%v", gotBook.Documents, err)
	}
}

func TestSettingsWriterFlushSerializesWithConcurrentEnqueue(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var calls atomic.Int32
	firstRetryStarted := make(chan struct{})
	releaseFirstRetry := make(chan struct{})

	w := &settingsWriter{
		saveFn: func(s *notebook.Store, cfg notebook.Settings) error {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)

			n := calls.Add(1)
			if n == 1 {
				// First attempt fails and lands in w.failed.
				return errors.New("injected disk error")
			}
			if n == 2 {
				// Second attempt is flush()'s retry; hold it while a newer enqueue arrives.
				close(firstRetryStarted)
				<-releaseFirstRetry
			}
			return s.SaveSettings(cfg)
		},
	}

	w.enqueue(store, settingsSave{
		rev:      1,
		settings: notebook.Settings{Appearance: "old"},
	})
	w.wait()

	var wg sync.WaitGroup
	wg.Add(1)
	var flushErr error
	go func() {
		defer wg.Done()
		flushErr = w.flush(store)
	}()

	<-firstRetryStarted
	// Enqueue a newer setting while flush()'s retry is actively running.
	w.enqueue(store, settingsSave{
		rev:      2,
		settings: notebook.Settings{Appearance: "new"},
	})
	close(releaseFirstRetry)

	wg.Wait()
	if flushErr != nil {
		t.Fatalf("flush returned unexpected error: %v", flushErr)
	}
	w.wait()

	if maxInFlight.Load() > 1 {
		t.Fatalf("expected strictly serialized settings writes, max concurrent=%d", maxInFlight.Load())
	}
	got, err := store.ReadSettings()
	if err != nil || got.Appearance != "new" {
		t.Fatalf("expected newest settings on disk after concurrent flush+enqueue, got %+v err=%v", got, err)
	}
}

func TestPDFPageWriterFlushSerializesWithConcurrentEnqueue(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	book := seedPDFBook(t, store, "serial-doc")
	docID := book.Documents[0].ID

	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var calls atomic.Int32
	firstRetryStarted := make(chan struct{})
	releaseFirstRetry := make(chan struct{})

	w := &pdfPageWriter{
		saveFn: func(s *notebook.Store, bookID, docID string, page int) error {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer inFlight.Add(-1)

			n := calls.Add(1)
			if n == 1 {
				return errors.New("injected pdf page error")
			}
			if n == 2 {
				close(firstRetryStarted)
				<-releaseFirstRetry
			}
			return s.SaveDocumentPage(bookID, docID, page)
		},
	}

	w.enqueue(store, pdfPageSave{bookID: book.ID, docID: docID, page: 3}, nil)
	w.wait()

	var wg sync.WaitGroup
	wg.Add(1)
	var flushErr error
	go func() {
		defer wg.Done()
		flushErr = w.flush(store)
	}()

	<-firstRetryStarted
	w.enqueue(store, pdfPageSave{bookID: book.ID, docID: docID, page: 17}, nil)
	close(releaseFirstRetry)

	wg.Wait()
	if flushErr != nil {
		t.Fatalf("flush returned unexpected error: %v", flushErr)
	}
	w.wait()

	if maxInFlight.Load() > 1 {
		t.Fatalf("expected strictly serialized pdfPage writes, max concurrent=%d", maxInFlight.Load())
	}
	reloaded, err := store.Book(book.ID)
	if err != nil || len(reloaded.Documents) != 1 || reloaded.Documents[0].LastPage != 17 {
		t.Fatalf("expected newest LastPage=17 on disk, got %+v err=%v", reloaded.Documents, err)
	}
}

func TestAsyncSettingsConsecutiveFailuresRollbackToPersistedState(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	initial := notebook.Settings{Appearance: "light", SidebarCollapsed: false, PDFNight: false}
	if err := store.SaveSettings(initial); err != nil {
		t.Fatal(err)
	}

	uiCh := make(chan func(), 32)
	app := &workspace{store: store, settings: cloneSettings(initial)}
	app.postUI = func(fn func()) { uiCh <- fn }
	t.Cleanup(func() { _ = app.flushPendingWrites() })

	// Block disk writes so both edit1 and edit2 fail.
	settingsPath := filepath.Join(dir, "settings.json")
	if err := os.Remove(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Edit 1 fails (never persisted).
	edit1 := app.settings
	edit1.SidebarCollapsed = true
	app.saveSettings(edit1)
	app.settingsWrites.wait()

	// Edit 2 also fails before edit1's rollback callback drains.
	edit2 := app.settings
	edit2.PDFNight = true
	app.saveSettings(edit2)
	app.settingsWrites.wait()

	// Drain both callbacks: UI must roll back to persisted baseline (initial), NOT unpersisted edit1!
	drainPendingUI(uiCh)

	if app.settings.SidebarCollapsed || app.settings.PDFNight || app.settings.Appearance != "light" {
		t.Fatalf("expected rollback to persisted initial settings, got %+v", app.settings)
	}
	if !app.messageError {
		t.Fatal("expected error toast after consecutive failed settings saves")
	}

	// Now unblock disk, persist S1 successfully, then fail S2 and S3 -> must roll back to S1.
	if err := os.RemoveAll(settingsPath); err != nil {
		t.Fatal(err)
	}
	app.messageError = false
	s1 := app.settings
	s1.Appearance = "dark"
	app.saveSettings(s1)
	app.settingsWrites.wait()
	drainPendingUI(uiCh)

	if err := os.Remove(settingsPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(settingsPath, "lock"), 0o755); err != nil {
		t.Fatal(err)
	}
	s2 := app.settings
	s2.SidebarCollapsed = true
	app.saveSettings(s2)
	app.settingsWrites.wait()

	s3 := app.settings
	s3.PDFNight = true
	app.saveSettings(s3)
	app.settingsWrites.wait()

	drainPendingUI(uiCh)
	if app.settings.Appearance != "dark" || app.settings.SidebarCollapsed || app.settings.PDFNight {
		t.Fatalf("expected rollback to last persisted state S1 (Appearance=dark), got %+v", app.settings)
	}
}

func TestSettingsWriterRollbackWhileFlushRetries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		retryErr error
	}{
		{"successful retry", nil},
		{"failed retry", errors.New("retry failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := notebook.NewStore(t.TempDir())
			q := make(chan func(), 8)
			app := &workspace{store: store, postUI: func(f func()) { q <- f }}
			started, release := make(chan struct{}), make(chan struct{})
			attempts := 0
			app.settingsWrites.saveFn = func(s *notebook.Store, next notebook.Settings) error {
				attempts++
				if attempts == 1 {
					return errors.New("first attempt failed")
				}
				close(started)
				<-release
				if tc.retryErr != nil {
					return tc.retryErr
				}
				return s.SaveSettings(next)
			}
			app.saveSettings(notebook.Settings{PenTapToSelect: true})
			app.settingsWrites.wait()
			result := make(chan error, 1)
			go func() { result <- app.flushBackgroundWrites() }()
			<-started
			waitUIEvent(t, q, "first failure during retry")
			if !app.settings.PenTapToSelect || app.messageError {
				t.Error("rolled back before retry completed")
			}
			close(release)
			if err := <-result; !errors.Is(err, tc.retryErr) {
				t.Fatalf("flush error: %v", err)
			}
			app.settingsWrites.wait()
			drainPendingUI(q)
			saved, err := store.ReadSettings()
			if err != nil {
				t.Fatal(err)
			}
			if app.settings.PenTapToSelect != (tc.retryErr == nil) || saved.PenTapToSelect != app.settings.PenTapToSelect || app.messageError != (tc.retryErr != nil) {
				t.Fatalf("retry result UI=%v disk=%v error=%v", app.settings.PenTapToSelect, saved.PenTapToSelect, app.messageError)
			}
		})
	}
}

func TestRestoreBackupHoldsWritesUntilUIAdoptsSettings(t *testing.T) {
	src := notebook.NewStore(t.TempDir())
	if err := src.SaveSettings(notebook.Settings{Appearance: "light"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(src.ExportBackupZIP(f), f.Close()); err != nil {
		t.Fatal(err)
	}

	dst := notebook.NewStore(t.TempDir())
	q := make(chan func(), 8)
	app := &workspace{
		store: dst, busy: true, settings: notebook.Settings{Appearance: "dark"},
		postUI:                func(f func()) { q <- f },
		messageBackupDialogFn: func(mygo.MessageOptions) (mygo.MessageResult, error) { return mygo.MessageResult{Button: 1}, nil },
	}
	app.recordUpdateCheckUnix(999)
	finish := app.confirmAndRestoreBackup(path, 0, nil)
	if !app.restoreInFlight.Load() {
		t.Fatal("writers resumed before the UI callback")
	}
	drainPendingUI(q)
	app.busy = false
	finish()
	if app.restoreInFlight.Load() || app.messageError {
		t.Fatalf("restore did not complete: %s", app.message)
	}
	if err := app.flushPendingWrites(); err != nil {
		t.Fatal(err)
	}
	saved, err := dst.ReadSettings()
	if err != nil || saved.Appearance != "light" || app.settings.Appearance != saved.Appearance {
		t.Fatalf("restored settings overwritten: disk=%v UI=%v err=%v", saved.Appearance, app.settings.Appearance, err)
	}
}

func TestRestoreBackupFailureKeepsPendingPageAndSplit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "incomplete.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	idx, err := zw.Create("index.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(idx, `{"version":1,"books":[{"id":"b","file":"missing.json"}]}`); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(zw.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}

	app, drain := newBackupTestWorkspace(t, t.TempDir())
	book := seedPDFBook(t, app.store, "original")
	confirmed := false
	app.messageBackupDialogFn = func(mygo.MessageOptions) (mygo.MessageResult, error) {
		confirmed = true
		return mygo.MessageResult{Button: 1}, nil
	}
	app.pendingPDFSave = pdfPageSave{bookID: book.ID, docID: book.Documents[0].ID, page: 23, epoch: app.pdfPageWrites.currentEpoch()}
	app.pdfPageSaveTimer = time.AfterFunc(time.Hour, app.enqueuePendingPDFPageSave)
	app.pendingSplitSave.valid = true
	app.pendingSplitSave.ratio = 0.72
	app.restoreBackupFromPath(path)
	drain("failed restore")
	if !confirmed || !app.messageError || app.restoreInFlight.Load() {
		t.Fatalf("expected failure after confirmation: %s", app.message)
	}
	if err := app.flushPendingWrites(); err != nil {
		t.Fatal(err)
	}
	after, err := app.store.Book(book.ID)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := app.store.ReadSettings()
	if err != nil || after.Documents[0].LastPage != 23 || settings.SplitRatioH != 0.72 {
		t.Fatalf("original page=%d split=%v err=%v", after.Documents[0].LastPage, settings.SplitRatioH, err)
	}
}
