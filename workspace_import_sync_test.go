package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestStartupFlushImportsDoesNotFlickerBusyWhenEmpty(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	uiCh := make(chan func(), 16)
	app.postUI = func(fn func()) { uiCh <- fn }

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	app.takeDownloadFn = func(ctx context.Context) (*pendingAndroidDownload, error) {
		close(started)
		<-release
		defer close(done)
		return nil, nil
	}

	app.notifyDownloadsReady()
	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for initial flushImports UI callback")
	}
	<-started
	if app.busy {
		t.Fatal("empty startup download poll must not set busy=true while polling")
	}
	close(release)
	<-done

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		app.importMu.Lock()
		polling := app.downloadsPolling
		app.importMu.Unlock()
		if !polling {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if app.busy {
		t.Fatal("empty startup download poll must leave busy=false after completion")
	}
	select {
	case <-uiCh:
		t.Fatal("empty download poll should not trigger an extra UI redraw")
	default:
	}

	// When "take" returns an actual file path, import runs under busy=true and cleans up the temp file.
	tmpDir, err := os.MkdirTemp(t.TempDir(), "margin-open-")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile := filepath.Join(tmpDir, "bad.txt")
	if err := os.WriteFile(tmpFile, []byte("not-a-notebook"), 0o600); err != nil {
		t.Fatal(err)
	}
	takeDone := make(chan struct{})
	takeCount := 0
	app.takeDownloadFn = func(ctx context.Context) (*pendingAndroidDownload, error) {
		takeCount++
		if takeCount == 1 {
			return &pendingAndroidDownload{Path: tmpFile}, nil
		}
		if takeCount == 2 {
			defer close(takeDone)
		}
		return nil, nil
	}

	app.notifyDownloadsReady()
	sawBusy := false
	finishDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(finishDeadline) {
		select {
		case fn := <-uiCh:
			fn()
			if app.busy {
				sawBusy = true
			}
		case <-time.After(5 * time.Millisecond):
			app.importMu.Lock()
			polling := app.downloadsPolling
			pending := app.downloadsPending
			app.importMu.Unlock()
			if sawBusy && !app.busy && !polling && !pending {
				goto imported
			}
		}
	}
imported:
	select {
	case <-takeDone:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for follow-up download queue drain")
	}
	if !sawBusy {
		t.Fatal("expected real file import from Android download queue to set busy=true")
	}
	if app.busy {
		t.Fatal("expected busy to clear after file import completes")
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatalf("expected Android staged temp file to be cleaned up, stat err=%v", err)
	}
}

func TestImportLiveStatusBannerDuringAndAfterImport(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	uiCh := make(chan func(), 16)
	app.postUI = func(fn func()) { uiCh <- fn }

	drainNextUI := func(label string) {
		t.Helper()
		select {
		case fn := <-uiCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for UI callback: %s", label)
		}
	}

	book := notebook.Book{
		ID:    "imported-book",
		Title: "示例笔记集",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "第一章", Body: "导入内容"}},
	}
	lib := notebook.Library{Books: []notebook.Book{book}}

	// 1. Queued import shows persistent non-error "正在导入笔记本…" while busy,
	// does not expire prematurely during long imports, and updates cleanly on finish.
	started := make(chan struct{})
	release := make(chan struct{})
	app.importFileFn = func(path string, _ func(notebook.ImportResult)) (notebook.ImportResult, error) {
		close(started)
		<-release
		return notebook.ImportResult{Library: lib, BookID: book.ID, Added: 1}, nil
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	app.enqueueImport("/synthetic/sample.marginpkg")
	drainNextUI("flush queued import")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for queued import to start")
	}

	tester.Frame()
	if !app.busy || !app.messagePending || app.messageError || app.message != importingNotebookMessage {
		t.Fatalf("expected pending non-error import status while busy: busy=%v pending=%v err=%v msg=%q",
			app.busy, app.messagePending, app.messageError, app.message)
	}
	if !tester.HasText(importingNotebookMessage) {
		t.Fatalf("expected status banner %q while importing; texts=%v", importingNotebookMessage, tester.Texts())
	}

	// Simulate an import running longer than the 5s normal toast duration: banner must remain visible.
	tester.Advance(10 * time.Second)
	if !tester.HasText(importingNotebookMessage) {
		t.Fatalf("expected pending import banner to stay visible past 5s; texts=%v", tester.Texts())
	}

	close(release)
	drainNextUI("finish queued import")
	tester.Frame()
	if app.busy || app.messagePending || app.messageError || !strings.HasPrefix(app.message, "已导入") {
		t.Fatalf("expected completed import banner: busy=%v pending=%v err=%v msg=%q",
			app.busy, app.messagePending, app.messageError, app.message)
	}
	drainNextUI("async loadDrawing after import")
	if tester.HasText(importingNotebookMessage) || !tester.HasText("已导入「示例笔记集」") {
		t.Fatalf("expected progress banner replaced with completion banner; texts=%v", tester.Texts())
	}

	// Completed toast expires cleanly once messageUntil has passed.
	app.messageUntil = time.Now().Add(-time.Second)
	app.notify()
	tester.Frame()
	if tester.HasText("已导入「示例笔记集」") {
		t.Fatalf("expected completed import banner to auto-dismiss after timeout; texts=%v", tester.Texts())
	}

	// 2. Canceling the in-app file picker does not leave a progress banner behind.
	app.openImportDialogFn = func(opts mygo.OpenDialogOptions) ([]string, error) {
		return nil, nil
	}
	app.chooseImport()
	drainNextUI("cancel chooseImport")
	tester.Frame()
	if app.busy || app.messagePending || tester.HasText(importingNotebookMessage) {
		t.Fatalf("canceled file picker must not show import progress: busy=%v pending=%v msg=%q",
			app.busy, app.messagePending, app.message)
	}

	// 3. In-app file picker import shows "正在导入笔记本…" while importing and replaces it with error on failure.
	pickStarted := make(chan struct{})
	pickRelease := make(chan struct{})
	app.openImportDialogFn = func(opts mygo.OpenDialogOptions) ([]string, error) {
		return []string{"/synthetic/corrupt.marginpkg"}, nil
	}
	app.importFileFn = func(path string, _ func(notebook.ImportResult)) (notebook.ImportResult, error) {
		close(pickStarted)
		<-pickRelease
		return notebook.ImportResult{}, errors.New("无法解析笔记包")
	}

	app.chooseImport()
	select {
	case <-pickStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for chooseImport import to start")
	}
	drainNextUI("show chooseImport progress")
	tester.Frame()
	if !app.busy || !app.messagePending || app.messageError || !tester.HasText(importingNotebookMessage) {
		t.Fatalf("expected %q during chooseImport: busy=%v pending=%v err=%v texts=%v",
			importingNotebookMessage, app.busy, app.messagePending, app.messageError, tester.Texts())
	}

	close(pickRelease)
	drainNextUI("finish chooseImport with error")
	tester.Frame()
	if app.busy || app.messagePending || !app.messageError {
		t.Fatalf("expected error state after failed chooseImport: busy=%v pending=%v err=%v msg=%q",
			app.busy, app.messagePending, app.messageError, app.message)
	}
	if tester.HasText(importingNotebookMessage) || !tester.HasText("无法解析笔记包") {
		t.Fatalf("expected error message to replace progress banner; texts=%v", tester.Texts())
	}
}

func TestImportShowsReadableCardsBeforeAttachments(t *testing.T) {
	oldBook := notebook.Book{ID: "old", Title: "已有笔记", Roots: []string{"old-note"},
		Notes: []notebook.Note{{ID: "old-note", Title: "原有卡片", Body: "原有正文"}}}
	textBook := notebook.Book{ID: "incoming", Title: "新笔记", Roots: []string{"first", "second", "media"},
		Notes: []notebook.Note{
			{ID: "first", Title: "第一张卡片", Body: "第一段正文"},
			{ID: "second", Title: "第二张卡片", Body: "第二段正文"},
			{ID: "media", PendingMedia: true},
		}}
	completeBook := textBook
	completeBook.Notes = slices.Clone(textBook.Notes)
	completeBook.Notes[1].Clip = "attachment.png"
	completeBook.Notes[2] = notebook.Note{ID: "media", Clip: "attachment.png"}
	completeBook.Documents = []notebook.Document{{ID: "source-pdf"}}

	for _, fail := range []bool{false, true} {
		name := "finish"
		if fail {
			name = "attachment failure"
		}
		t.Run(name, func(t *testing.T) {
			app := &workspace{store: notebook.NewStore(t.TempDir())}
			app.settings.SidebarCollapsed = true
			app.setLibrary(notebook.Library{Books: []notebook.Book{oldBook}}, oldBook.ID)
			uiCh := make(chan func(), 3)
			app.postUI = func(fn func()) { uiCh <- fn }
			nextUI := func() {
				t.Helper()
				select {
				case fn := <-uiCh:
					fn()
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for import update")
				}
			}
			release := make(chan struct{}, 1)
			defer close(release)
			app.importFileFn = func(_ string, publish func(notebook.ImportResult)) (notebook.ImportResult, error) {
				publish(notebook.ImportResult{BookID: textBook.ID, Library: notebook.Library{Books: []notebook.Book{oldBook, textBook}}})
				<-release
				if fail {
					return notebook.ImportResult{}, errors.New("无法保存笔记附件")
				}
				return notebook.ImportResult{BookID: completeBook.ID, Added: 1,
					Library: notebook.Library{Books: []notebook.Book{oldBook, completeBook}}}, nil
			}

			app.enqueueImport("/synthetic/new.marginpkg")
			nextUI()
			nextUI()
			tester := ui.NewTester(app.view, 1280, 800)
			tester.Frame()
			if !app.busy || !tester.HasText(importingAttachmentsMessage) || !tester.HasText("第二段正文") {
				t.Fatalf("expected readable card while importing attachments; texts=%v", tester.Texts())
			}
			if !slices.Contains(app.visibleKids(app.tree.root), "media") {
				t.Fatal("a card containing only media disappeared from the preview")
			}
			if err := tester.Click("第二张卡片"); err != nil {
				t.Fatal(err)
			}
			if err := tester.Click("详情"); err != nil {
				t.Fatal(err)
			}
			if app.page != detail || app.selected != "second" {
				t.Fatalf("could not open card detail before attachment import: page=%v selected=%q", app.page, app.selected)
			}

			release <- struct{}{}
			for app.busy {
				nextUI()
			}
			tester.Frame()
			if fail {
				if app.bookID != oldBook.ID || len(app.books) != 1 || !tester.HasText("无法保存笔记附件") {
					t.Fatalf("failed import did not restore the original library: book=%q message=%q", app.bookID, app.message)
				}
			} else if app.page != detail || app.selected != "second" || app.tree.notes["second"].Clip != "attachment.png" ||
				app.pdf.document != "source-pdf" || app.busy || app.messagePending {
				t.Fatalf("finished import did not update attachments in place: book=%q selected=%q page=%v", app.bookID, app.selected, app.page)
			}
		})
	}
}

func TestAndroidPickedCacheCleanupSafety(t *testing.T) {
	androidCache := "/data/user/0/app.mgnote/cache"
	cacheDirs := []string{androidCache}

	predicateCases := []struct {
		name      string
		goos      string
		path      string
		cacheDirs []string
		want      bool
	}{
		{
			name:      "android picked nanotime subdir file",
			goos:      "android",
			path:      "/data/user/0/app.mgnote/cache/picked/123456789/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      true,
		},
		{
			name:      "android picked direct file",
			goos:      "android",
			path:      "/data/user/0/app.mgnote/cache/picked/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      true,
		},
		{
			name:      "desktop darwin never matches even inside picked path",
			goos:      "darwin",
			path:      "/data/user/0/app.mgnote/cache/picked/123456789/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "desktop linux never matches",
			goos:      "linux",
			path:      "/data/user/0/app.mgnote/cache/picked/123456789/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "desktop windows never matches",
			goos:      "windows",
			path:      "/data/user/0/app.mgnote/cache/picked/123456789/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "picked directory itself is rejected",
			goos:      "android",
			path:      "/data/user/0/app.mgnote/cache/picked",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "parent traversal out of picked is rejected",
			goos:      "android",
			path:      "/data/user/0/app.mgnote/cache/picked/../updates/release.apk",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "prefix collision picked2 is rejected",
			goos:      "android",
			path:      "/data/user/0/app.mgnote/cache/picked2/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "sibling cache directory is rejected",
			goos:      "android",
			path:      "/data/user/0/app.mgnote/cache/updates/release.apk",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "user downloads storage is rejected",
			goos:      "android",
			path:      "/sdcard/Download/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "relative path is rejected",
			goos:      "android",
			path:      "picked/123456789/sample.marginpkg",
			cacheDirs: cacheDirs,
			want:      false,
		},
		{
			name:      "filesystem root cache dir is rejected",
			goos:      "android",
			path:      "/picked/sample.marginpkg",
			cacheDirs: []string{"/"},
			want:      false,
		},
	}

	for _, tc := range predicateCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isAndroidPickedCacheFile(tc.goos, tc.path, tc.cacheDirs); got != tc.want {
				t.Fatalf("isAndroidPickedCacheFile(%q, %q, %v) = %v, want %v", tc.goos, tc.path, tc.cacheDirs, got, tc.want)
			}
		})
	}

	// Real filesystem safety checks using temp directories.
	root := t.TempDir()
	cacheDir := filepath.Join(root, "cache")
	pickedRoot := filepath.Join(cacheDir, "picked")
	pickedSub := filepath.Join(pickedRoot, "987654321")
	updatesDir := filepath.Join(cacheDir, "updates")
	userDir := filepath.Join(root, "user-docs")
	for _, dir := range []string{pickedSub, updatesDir, userDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	pickedFile := filepath.Join(pickedSub, "book.marginpkg")
	directFile := filepath.Join(pickedRoot, "direct.marginpkg")
	updateFile := filepath.Join(updatesDir, "keep.apk")
	userFile := filepath.Join(userDir, "important.marginpkg")
	for _, p := range []string{pickedFile, directFile, updateFile, userFile} {
		if err := os.WriteFile(p, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Desktop GOOS must never delete anything.
	if cleanupAndroidPickedFile("darwin", pickedFile, []string{cacheDir}) {
		t.Fatal("desktop GOOS must never delete pickedFile")
	}
	if _, err := os.Stat(pickedFile); err != nil {
		t.Fatalf("pickedFile should still exist after desktop call: %v", err)
	}

	// Files outside <cacheDir>/picked/ must never be deleted even when GOOS=android.
	if cleanupAndroidPickedFile("android", updateFile, []string{cacheDir}) {
		t.Fatal("file in sibling updates dir must not be deleted")
	}
	if cleanupAndroidPickedFile("android", userFile, []string{cacheDir}) {
		t.Fatal("arbitrary user file must not be deleted")
	}
	if _, err := os.Stat(updateFile); err != nil {
		t.Fatalf("updateFile should remain intact: %v", err)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("userFile should remain intact: %v", err)
	}

	// Symlink escapes inside <cacheDir>/picked/ must never delete external targets.
	symlinkFile := filepath.Join(pickedSub, "link.marginpkg")
	if err := os.Symlink(userFile, symlinkFile); err != nil {
		t.Fatal(err)
	}
	if cleanupAndroidPickedFile("android", symlinkFile, []string{cacheDir}) {
		t.Fatal("symlink file inside picked dir must not be deleted")
	}
	_ = os.Remove(symlinkFile)

	symlinkDir := filepath.Join(pickedRoot, "escape-dir")
	if err := os.Symlink(userDir, symlinkDir); err != nil {
		t.Fatal(err)
	}
	if cleanupAndroidPickedFile("android", filepath.Join(symlinkDir, "important.marginpkg"), []string{cacheDir}) {
		t.Fatal("file accessed via symlinked subdir escaping picked must not be deleted")
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("userFile must remain intact after symlink escape attempt: %v", err)
	}
	_ = os.Remove(symlinkDir)

	// Valid Android picked files inside <cacheDir>/picked/<nanotime>/ and <cacheDir>/picked/ are deleted cleanly,
	// while <cacheDir>/picked itself is preserved.
	if !cleanupAndroidPickedFile("android", pickedFile, []string{cacheDir}) {
		t.Fatal("expected valid Android picked file in subdir to be cleaned up")
	}
	if _, err := os.Stat(pickedFile); !os.IsNotExist(err) {
		t.Fatalf("expected pickedFile removed, stat err=%v", err)
	}
	if _, err := os.Stat(pickedSub); !os.IsNotExist(err) {
		t.Fatalf("expected empty per-pick subdir removed, stat err=%v", err)
	}
	if _, err := os.Stat(pickedRoot); err != nil {
		t.Fatalf("picked root dir itself must be preserved: %v", err)
	}

	if !cleanupAndroidPickedFile("android", directFile, []string{cacheDir}) {
		t.Fatal("expected direct Android picked file to be cleaned up")
	}
	if _, err := os.Stat(directFile); !os.IsNotExist(err) {
		t.Fatalf("expected directFile removed, stat err=%v", err)
	}
	if _, err := os.Stat(pickedRoot); err != nil {
		t.Fatalf("picked root dir must still exist after direct file cleanup: %v", err)
	}
}

func TestAndroidOpenPluginManifestIncludesMarginNoteShareMIME(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("internal", "androidopen", "mygo-plugin.json"))
	if err != nil {
		t.Fatalf("read mygo-plugin.json: %v", err)
	}
	var cfg struct {
		Mobile struct {
			Android struct {
				Application []string `json:"application"`
			} `json:"android"`
		} `json:"mobile"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal mygo-plugin.json: %v", err)
	}
	if len(cfg.Mobile.Android.Application) == 0 {
		t.Fatal("expected Android application manifest fragment")
	}

	type xmlAttr struct {
		Name string `xml:"name,attr"`
		MIME string `xml:"mimeType,attr"`
	}
	type intentFilter struct {
		Actions []xmlAttr `xml:"action"`
		Data    []xmlAttr `xml:"data"`
	}
	type activityAlias struct {
		Filters []intentFilter `xml:"intent-filter"`
	}

	// Wrap with android namespace so encoding/xml validates every element cleanly.
	wrapped := `<manifest xmlns:android="http://schemas.android.com/apk/res/android">` +
		strings.Join(cfg.Mobile.Android.Application, "\n") + `</manifest>`
	var manifest struct {
		Aliases []activityAlias `xml:"activity-alias"`
	}
	if err := xml.Unmarshal([]byte(wrapped), &manifest); err != nil {
		t.Fatalf("invalid Android manifest XML in mygo-plugin.json: %v", err)
	}

	const wantMIME = "application/vnd.marginnote.package"
	var viewHasMIME, sendHasMIME bool
	for _, alias := range manifest.Aliases {
		for _, f := range alias.Filters {
			hasView, hasSend, hasSendMultiple, hasMIME := false, false, false, false
			for _, a := range f.Actions {
				switch a.Name {
				case "android.intent.action.VIEW":
					hasView = true
				case "android.intent.action.SEND":
					hasSend = true
				case "android.intent.action.SEND_MULTIPLE":
					hasSendMultiple = true
				}
			}
			for _, d := range f.Data {
				if d.MIME == wantMIME {
					hasMIME = true
				}
			}
			if hasView && hasMIME {
				viewHasMIME = true
			}
			if hasSend && hasSendMultiple && hasMIME {
				sendHasMIME = true
			}
		}
	}
	if !viewHasMIME || !sendHasMIME {
		t.Fatalf("expected %q in both VIEW and SEND/SEND_MULTIPLE filters: view=%v send=%v",
			wantMIME, viewHasMIME, sendHasMIME)
	}
}

func TestImportProgressFormattingAndAndroidReceiveBanner(t *testing.T) {
	if got := formatImportProgress(notebook.ImportProgress{Stage: notebook.ImportStageExtractDB, Done: 256 << 20, Total: 1 << 30}); got != "正在读取笔记数据库… 256.0 MB / 1.0 GB" {
		t.Fatalf("unexpected extract progress: %q", got)
	}
	if got := formatImportProgress(notebook.ImportProgress{Stage: notebook.ImportStageLoadAttachments}); got != importingAttachmentsMessage {
		t.Fatalf("unexpected attachments progress: %q", got)
	}
	if got := formatImportProgress(notebook.ImportProgress{Stage: notebook.ImportStageImportPDF, Done: 600 << 20, Total: 900 << 20, Index: 1, Count: 1}); got != "正在导入 PDF… 600.0 MB / 900.0 MB" {
		t.Fatalf("unexpected single PDF progress: %q", got)
	}
	if got := formatImportProgress(notebook.ImportProgress{Stage: notebook.ImportStageImportPDF, Done: 300 << 20, Total: 600 << 20, Index: 2, Count: 3}); got != "正在导入 PDF (2/3)… 300.0 MB / 600.0 MB" {
		t.Fatalf("unexpected multi PDF progress: %q", got)
	}

	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.postUI = func(fn func()) { fn() }

	app.onAndroidImportProgress([]byte(`{"copied":536870912,"total":1073741824}`))
	if !app.messagePending || app.message != "正在接收文件… 512.0 MB / 1.0 GB" {
		t.Fatalf("unexpected Android receive banner: pending=%v msg=%q", app.messagePending, app.message)
	}
	app.onAndroidImportProgress([]byte(`{"done":true}`))
	if app.messagePending || app.message != "" {
		t.Fatalf("expected done event to clear pending receive banner: pending=%v msg=%q", app.messagePending, app.message)
	}
}

func TestWave3ImportQueueCancelAndEditingGuard(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	uiCh := make(chan func(), 32)
	app.postUI = func(fn func()) { uiCh <- fn }
	drain := func(label string) {
		t.Helper()
		select {
		case fn := <-uiCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
		}
	}

	// 1. Editing guard keeps dropped files queued and shows non-disruptive toast.
	book := notebook.Book{
		ID:    "b1",
		Title: "当前笔记本",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "标题", Body: "正文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	t.Cleanup(func() { _ = app.flushPendingWrites() })
	drain("initial async loadDrawing")
	app.startEditNote()
	app.enqueueImport("/tmp/pending-1.marginnotes", "/tmp/pending-2.marginnotes")
	drain("editing drop guard")
	if !strings.Contains(app.message, "正在编辑笔记") {
		t.Fatalf("expected editing guard toast, got %q", app.message)
	}
	app.importMu.Lock()
	qLen := len(app.importPaths)
	app.importMu.Unlock()
	if qLen != 2 {
		t.Fatalf("expected queued files preserved during editing, got %d", qLen)
	}
	// 2. Batch summary across 2 imported files + cancellation.
	var mu sync.Mutex
	calls := 0
	app.importFileFn = func(path string, _ func(notebook.ImportResult)) (notebook.ImportResult, error) {
		mu.Lock()
		calls++
		id := fmt.Sprintf("b-batch-%d", calls)
		n := calls
		mu.Unlock()
		return notebook.ImportResult{
			Library: notebook.Library{Books: []notebook.Book{{ID: id, Title: "批导" + fmt.Sprint(n), Roots: []string{"x"}, Notes: []notebook.Note{{ID: "x", Title: "X"}}}}},
			BookID:  id,
			Added:   1,
		}, nil
	}
	app.requestCancelEdit()
	for app.busy || !strings.Contains(app.message, "已导入 2 个文件") {
		drain("finish batch import")
	}
	if !strings.Contains(app.message, "已导入 2 个文件") || app.messageError {
		t.Fatalf("expected batch summary toast, got err=%v msg=%q", app.messageError, app.message)
	}

	// 3. Cancel active import cleanly (including preview rollback on context.Canceled).
	beforeBookID := app.bookID
	beforeBooks := slices.Clone(app.books)
	beforeBooksCount := len(beforeBooks)
	started := make(chan struct{})
	release := make(chan struct{})
	app.importFileFn = func(path string, preview func(notebook.ImportResult)) (notebook.ImportResult, error) {
		if preview != nil {
			preview(notebook.ImportResult{
				Library: notebook.Library{Books: append(slices.Clone(beforeBooks), notebook.Book{
					ID:    "preview-cancel",
					Title: "预览取消",
					Roots: []string{"pn1"},
					Notes: []notebook.Note{{ID: "pn1", Title: "预览"}},
				})},
				BookID: "preview-cancel",
			})
		}
		close(started)
		<-release
		return notebook.ImportResult{}, context.Canceled
	}
	app.enqueueImport("/tmp/cancel.marginnotes")
	for !app.busy {
		drain("start cancelable import")
	}
	<-started
	drain("apply preview before cancel")
	app.cancelImport()
	close(release)
	for app.busy || app.message != "已取消导入" {
		drain("finish canceled import")
	}
	if app.message != "已取消导入" || app.messageError {
		t.Fatalf("expected 已取消导入 non-error toast, got err=%v msg=%q", app.messageError, app.message)
	}
	if app.bookID != beforeBookID || len(app.books) != beforeBooksCount {
		t.Fatalf("expected preview rolled back to bookID=%q (len=%d), got bookID=%q (len=%d)", beforeBookID, beforeBooksCount, app.bookID, len(app.books))
	}

	// 4. Late cancel right before store returns committed result (err == nil) must apply committed result and clear queued batch items.
	lateStarted := make(chan struct{})
	lateRelease := make(chan struct{})
	lateCalls := 0
	committedBook := notebook.Book{
		ID:    "b-late-committed",
		Title: "已落盘笔记本",
		Roots: []string{"ln1"},
		Notes: []notebook.Note{{ID: "ln1", Title: "已保存节点"}},
	}
	app.importFileFn = func(path string, _ func(notebook.ImportResult)) (notebook.ImportResult, error) {
		mu.Lock()
		lateCalls++
		mu.Unlock()
		close(lateStarted)
		<-lateRelease
		return notebook.ImportResult{
			Library: notebook.Library{Books: []notebook.Book{committedBook}},
			BookID:  committedBook.ID,
			Added:   1,
		}, nil
	}
	app.enqueueImport("/tmp/late-committed-1.marginnotes", "/tmp/late-queued-2.marginnotes")
	for !app.busy {
		drain("start late-cancel batch import")
	}
	<-lateStarted
	app.cancelImport()
	close(lateRelease)
	for app.busy {
		drain("finish late-cancel committed import")
	}
	if app.bookID != committedBook.ID || len(app.books) != 1 || app.books[0].ID != committedBook.ID {
		t.Fatalf("expected committed book %q applied to UI on late cancel, got bookID=%q books=%d", committedBook.ID, app.bookID, len(app.books))
	}
	if app.message == "已取消导入" || app.messageError || !strings.Contains(app.message, "已导入") {
		t.Fatalf("expected committed import toast instead of cancel message, got err=%v msg=%q", app.messageError, app.message)
	}
	app.importMu.Lock()
	remainingQueued := len(app.importPaths)
	app.importMu.Unlock()
	if remainingQueued != 0 {
		t.Fatalf("expected remaining queued batch items cleared on late cancel, got %d", remainingQueued)
	}
	mu.Lock()
	gotLateCalls := lateCalls
	mu.Unlock()
	if gotLateCalls != 1 {
		t.Fatalf("expected second queued item dropped after cancelImport, got %d importFileFn calls", gotLateCalls)
	}
}

func TestMyGoUpgradeLifecycleMemorySessionAndBars(t *testing.T) {
	// 1. barStyleForAppearance maps Folio appearances to complementary system bar icon styles.
	if got := barStyleForAppearance("light"); got != mygo.BarStyleDark {
		t.Fatalf("light appearance bar style = %q, want %q", got, mygo.BarStyleDark)
	}
	if got := barStyleForAppearance("dark"); got != mygo.BarStyleLight {
		t.Fatalf("dark appearance bar style = %q, want %q", got, mygo.BarStyleLight)
	}
	if got := barStyleForAppearance("system"); got != mygo.BarStyleAuto {
		t.Fatalf("system appearance bar style = %q, want %q", got, mygo.BarStyleAuto)
	}

	// 2. releaseMemoryCaches drops PDF/thumb/media/ink caches silently without a toast.
	b1 := notebook.Book{
		ID:        "book-1",
		Title:     "第一本",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "概论"}},
		Documents: []notebook.Document{{ID: "doc-a", Title: "Doc A"}},
	}
	b2 := notebook.Book{
		ID:    "book-2",
		Title: "第二本",
		Roots: []string{"b2n1"},
		Notes: []notebook.Note{
			{ID: "b2n1", Title: "章节", Children: []string{"b2n2"}},
			{ID: "b2n2", Title: "定理", Body: "微积分基本定理"},
		},
		Documents: []notebook.Document{
			{ID: "doc-1", Title: "讲义一"},
			{ID: "doc-2", Title: "讲义二"},
		},
	}
	lib := notebook.Library{Books: []notebook.Book{b1, b2}}

	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(lib, b2.ID)
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc-2", 3}: {count: 10}}
	app.pdf.thumbs = map[pageRef]renderedPDFPage{{"doc-2", 3}: {count: 10}}
	app.media.thumbnails.put(mediaThumbnailKey{"x.png", 256}, ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 10, 10))), thumbnailBudget)
	app.mediaDims = map[string]image.Point{"x.png": {X: 10, Y: 10}}
	app.drawing.canvas.liveMarkers = ui.NewCanvas(8, 8)
	app.releaseMemoryCaches()
	if app.pdf.cache != nil || app.pdf.thumbs != nil || app.media.thumbnails.bytes != 0 || len(app.media.thumbnails.entries) != 0 || app.drawing.canvas.liveMarkers != nil {
		t.Fatal("expected releaseMemoryCaches to clear cached PDF, thumbnail, and drawing buffers")
	}
	if got := app.mediaDims["x.png"]; got != image.Pt(10, 10) {
		t.Fatalf("expected releaseMemoryCaches to retain lightweight mediaDims, got %+v", got)
	}
	if app.message != "" {
		t.Fatalf("expected silent memory eviction, got toast %q", app.message)
	}

	// 3. Session state save & restore across kills restores book, scope, trail, PDF page, mode, and query.
	app.scope = "b2n1"
	app.setNoteWithTrail("b2n2", []string{"b2n1", "b2n2"})
	app.setPDFDocument("doc-2")
	app.setPDFPage(4)
	app.setMode(splitMode)
	app.query = "微积分"
	saved := app.marshalSessionState()
	if len(saved) == 0 {
		t.Fatal("expected non-empty marshaled session state")
	}

	restored := &workspace{store: notebook.NewStore(t.TempDir())}
	restored.setLibrary(lib, b1.ID)
	restored.restoreSessionState([]byte("{bad json"))
	if restored.bookID != b1.ID {
		t.Fatalf("corrupt session state should be ignored safely, bookID=%q", restored.bookID)
	}
	restored.restoreSessionState(saved)
	if restored.bookID != b2.ID || restored.scope != "b2n1" || restored.selected != "b2n2" ||
		!slices.Equal(restored.activeTrail, []string{"b2n1", "b2n2"}) ||
		restored.pdf.document != "doc-2" || restored.pdf.page != 4 ||
		restored.mode != splitMode || restored.query != "微积分" {
		t.Fatalf("restored session mismatch: book=%q scope=%q sel=%q trail=%v doc=%q page=%d mode=%v query=%q",
			restored.bookID, restored.scope, restored.selected, restored.activeTrail,
			restored.pdf.document, restored.pdf.page, restored.mode, restored.query)
	}
}

func TestLoadDrawingSalvagesCorruptJournalAndUnlocksEdits(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	book := notebook.Book{ID: "salvage-book", Title: "手写测试", Roots: []string{"n1"}, Notes: []notebook.Note{{ID: "n1", Title: "卡"}}}
	d1 := notebook.Drawing{Ink: []inkStroke{{Color: "#1e2530", Width: 2, Points: []inkPoint{{X: 1, Y: 2}}}}}
	if err := store.SaveDrawingChange(book.ID, notebook.Drawing{}, d1); err != nil {
		t.Fatal(err)
	}
	// Inject a gapped corrupt journal entry.
	drawingsDir := filepath.Join(dir, "drawings")
	entries, err := os.ReadDir(drawingsDir)
	if err != nil {
		t.Fatal(err)
	}
	var jDir string
	for _, e := range entries {
		if e.IsDir() && strings.HasSuffix(e.Name(), ".journal") {
			jDir = filepath.Join(drawingsDir, e.Name())
		}
	}
	if jDir == "" {
		t.Fatal("expected drawing journal directory")
	}
	if err := os.WriteFile(filepath.Join(jDir, "00000000000000000003.json"), []byte("{bad"), 0600); err != nil {
		t.Fatal(err)
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	if app.drawing.loadErr != nil {
		t.Fatalf("expected loadErr cleared after salvage, got %v", app.drawing.loadErr)
	}
	if len(app.drawing.data.Ink) != 1 {
		t.Fatalf("expected 1 salvaged stroke, got %d", len(app.drawing.data.Ink))
	}
	if app.message == "" || app.messageError {
		t.Fatalf("expected non-error recovery toast, got msg=%q err=%v", app.message, app.messageError)
	}
	d2 := notebook.Drawing{Ink: append(slices.Clone(app.drawing.data.Ink), inkStroke{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 3, Y: 4}}})}
	if !app.saveDrawing(d2) {
		t.Fatal("expected saveDrawing unlocked after salvage")
	}
}

func TestApplyRestoredLibraryResetsInkAndReloadsSameBookOrTopic(t *testing.T) {
	for _, tc := range []struct {
		name       string
		oldBookID  string
		restoredID string
	}{
		{name: "same-book-id", oldBookID: "book-1", restoredID: "book-1"},
		{name: "same-topic-key", oldBookID: "old-src/topic-1", restoredID: "new-src/topic-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := notebook.NewStore(t.TempDir())
			oldBook := notebook.Book{
				ID:        tc.oldBookID,
				Title:     "旧书",
				Roots:     []string{"n1"},
				Notes:     []notebook.Note{{ID: "n1", Title: "旧"}},
				Documents: []notebook.Document{{ID: "doc-old", Title: "Old"}},
			}
			restoredBook := notebook.Book{
				ID:        tc.restoredID,
				Title:     "恢复书",
				Roots:     []string{"n1"},
				Notes:     []notebook.Note{{ID: "n1", Title: "新"}},
				Documents: []notebook.Document{{ID: "doc-new", Title: "New"}},
			}
			restoredDrawing := notebook.Drawing{Ink: []inkStroke{{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 9, Y: 9}}}}}
			if err := store.SaveDrawing(tc.restoredID, restoredDrawing); err != nil {
				t.Fatal(err)
			}

			app := &workspace{store: store}
			app.setLibrary(notebook.Library{Books: []notebook.Book{oldBook}}, oldBook.ID)
			app.pdf.page = 7

			// Simulate a failed pre-restore write sitting in drawingWrites.failed.
			stale := notebook.Drawing{Ink: []inkStroke{{Color: "#ff0000", Width: 2, Points: []inkPoint{{X: 1, Y: 1}}}}}
			app.drawingWrites.mu.Lock()
			app.drawingWrites.failed = map[string]drawingSave{
				drawingKey(tc.oldBookID): {bookID: tc.oldBookID, after: stale},
			}
			app.drawingWrites.mu.Unlock()

			app.applyRestoredLibrary(notebook.Library{Books: []notebook.Book{restoredBook}}, notebook.Settings{LastBookID: tc.restoredID})

			if _, pending := app.drawingWrites.latest(tc.restoredID); pending {
				t.Fatal("expected pre-restore failed ink job cleared")
			}
			if len(app.drawing.data.Ink) != 1 || app.drawing.data.Ink[0].Points[0].X != 9 {
				t.Fatalf("expected restored drawing loaded, got %+v", app.drawing.data)
			}
			if app.pdf.document != "doc-new" || app.pdf.page != 0 {
				t.Fatalf("expected PDF state reloaded for restored book, got doc=%q page=%d", app.pdf.document, app.pdf.page)
			}
		})
	}
}
func TestMultiDBPreviewRollbackRestoresOriginalLibrary(t *testing.T) {
	origBook := notebook.Book{
		ID:    "orig-book",
		Title: "原始笔记本",
		Roots: []string{"n0"},
		Notes: []notebook.Note{{ID: "n0", Title: "原始节点"}},
	}
	preview1Book := notebook.Book{
		ID:    "preview-db-1",
		Title: "预览数据库一",
		Roots: []string{"p1"},
		Notes: []notebook.Note{{ID: "p1", Title: "预览一"}},
	}
	preview2Book := notebook.Book{
		ID:    "preview-db-2",
		Title: "预览数据库二",
		Roots: []string{"p2"},
		Notes: []notebook.Note{{ID: "p2", Title: "预览二"}},
	}

	for _, tc := range []struct {
		name      string
		importErr error
	}{
		{name: "cancel after second preview", importErr: context.Canceled},
		{name: "error after second preview", importErr: errors.New("无法解析笔记包")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := &workspace{store: notebook.NewStore(t.TempDir())}
			uiCh := make(chan func(), 16)
			app.postUI = func(fn func()) { uiCh <- fn }
			t.Cleanup(func() { _ = app.flushPendingWrites() })
			drainUI := func() {
				for {
					select {
					case fn := <-uiCh:
						fn()
					default:
						return
					}
				}
			}
			app.setLibrary(notebook.Library{Books: []notebook.Book{origBook}}, origBook.ID)

			app.importFileFn = func(path string, preview func(notebook.ImportResult)) (notebook.ImportResult, error) {
				preview(notebook.ImportResult{
					Library: notebook.Library{Books: []notebook.Book{origBook, preview1Book}},
					BookID:  preview1Book.ID,
				})
				drainUI()
				preview(notebook.ImportResult{
					Library: notebook.Library{Books: []notebook.Book{origBook, preview1Book, preview2Book}},
					BookID:  preview2Book.ID,
				})
				drainUI()
				return notebook.ImportResult{}, tc.importErr
			}

			finish := app.importPathWithOptions("/synthetic/multi.marginpkg", false)
			drainUI()
			finish()
			drainUI()

			if app.bookID != origBook.ID {
				t.Fatalf("expected bookID restored to %q, got %q", origBook.ID, app.bookID)
			}
			if len(app.books) != 1 || app.books[0].ID != origBook.ID {
				t.Fatalf("expected original library restored, got %+v", app.books)
			}
		})
	}
}

func TestCancelImportCleansUpQueuedStagedFiles(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.postUI = func(fn func()) { fn() }

	stagedDir := filepath.Join(t.TempDir(), "margin-open-1")
	if err := os.MkdirAll(stagedDir, 0700); err != nil {
		t.Fatal(err)
	}
	stagedFile := filepath.Join(stagedDir, "queued.marginpkg")
	if err := os.WriteFile(stagedFile, []byte("staged"), 0600); err != nil {
		t.Fatal(err)
	}

	keepDir := t.TempDir()
	userFile := filepath.Join(keepDir, "user.marginpkg")
	if err := os.WriteFile(userFile, []byte("user"), 0600); err != nil {
		t.Fatal(err)
	}

	canceled := false
	app.importMu.Lock()
	app.importCancel = func() { canceled = true }
	app.importPaths = []queuedImport{
		{path: stagedFile, cleanup: true},
		{path: userFile, cleanup: false},
	}
	app.importMu.Unlock()

	app.cancelImport()

	if !canceled {
		t.Fatal("expected cancelImport to invoke active importCancel")
	}
	if _, err := os.Stat(stagedFile); !os.IsNotExist(err) {
		t.Fatalf("expected queued cleanup=true staged file removed, stat err=%v", err)
	}
	if _, err := os.Stat(stagedDir); !os.IsNotExist(err) {
		t.Fatalf("expected empty parent directory of staged file removed, stat err=%v", err)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("expected non-cleanup user file preserved, err=%v", err)
	}
}

func TestFriendlyErrorMapsArchiveLimitErrors(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{
			raw:  "无法导入 PDF secret.pdf：压缩包内的单个文件体积超出安全上限，已取消导入",
			want: "压缩包内的单个文件体积超出安全上限，已取消导入",
		},
		{
			raw:  "无法导入 PDF secret.pdf：压缩包解压后的总大小超出安全上限，已取消导入",
			want: "压缩包解压后的总大小超出安全上限，已取消导入",
		},
		{
			raw:  "无法导入 PDF secret.pdf：压缩包文件大小声明异常或已损坏，已取消导入",
			want: "压缩包文件大小声明异常或已损坏，请重新导出后再试",
		},
	}
	for _, tc := range cases {
		got := friendlyError(errors.New(tc.raw))
		if got != tc.want {
			t.Fatalf("friendlyError(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		if strings.Contains(got, "secret.pdf") {
			t.Fatalf("friendlyError leaked filename: %q", got)
		}
	}
}

func TestBatch4BackupArchiveDetectionAndBatchQueue(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	seedBook := notebook.Book{ID: "bk1", Title: "初始", Roots: []string{"n1"}, Notes: []notebook.Note{{ID: "n1", Title: "节点"}}}
	seedData, err := json.Marshal(notebook.Library{Books: []notebook.Book{seedBook}})
	if err != nil {
		t.Fatal(err)
	}
	seedDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(seedDir, "library.json"), seedData, 0o600); err != nil {
		t.Fatal(err)
	}
	seedStore := notebook.NewStore(seedDir)
	if _, err := seedStore.Read(); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(t.TempDir(), "folio-backup.zip")
	bf, err := os.Create(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedStore.ExportBackupZIP(bf); err != nil {
		_ = bf.Close()
		t.Fatalf("export backup zip: %v", err)
	}
	if err := bf.Close(); err != nil {
		t.Fatal(err)
	}

	// 1. Passing a Folio backup ZIP to store.Import returns ErrBackupArchiveInImport.
	if _, err := store.Import(backupPath); !errors.Is(err, notebook.ErrBackupArchiveInImport) {
		t.Fatalf("expected ErrBackupArchiveInImport, got %v", err)
	}
	if got := friendlyError(notebook.ErrBackupArchiveInImport); !strings.Contains(got, "从备份恢复") {
		t.Fatalf("unexpected friendlyError for backup archive: %q", got)
	}

	// 2. importPathWithOptions surfaces action toast ("立即恢复" on desktop / "前往备份设置" on picked cache).
	app := &workspace{store: store}
	uiCh := make(chan func(), 16)
	app.postUI = func(fn func()) { uiCh <- fn }
	drain := func() {
		for {
			select {
			case fn := <-uiCh:
				fn()
			default:
				return
			}
		}
	}
	app.importPathWithOptions(backupPath, false)()
	if !app.messageError || app.toastActionLabel != "立即恢复" {
		t.Fatalf("expected desktop backup detection toast with 立即恢复: err=%v msg=%q action=%q", app.messageError, app.message, app.toastActionLabel)
	}
	app.editMode = editNote
	app.restoreBackupFromPath(backupPath)
	if app.busy || !app.messageError || !strings.Contains(app.message, "请先保存或关闭") {
		t.Fatalf("expected restoreBackupFromPath blocked while editing: busy=%v err=%v msg=%q", app.busy, app.messageError, app.message)
	}
	app.editMode = editNone
	app.importPathWithOptions(backupPath, true)()
	if !app.messageError || app.toastActionLabel != "前往备份设置" {
		t.Fatalf("expected temp-file backup detection toast with 前往备份设置: err=%v msg=%q action=%q", app.messageError, app.message, app.toastActionLabel)
	}

	// 3. 2-file chooseImport() initializes unified batch queue covering both files.
	f1 := filepath.Join(t.TempDir(), "a.marginpkg")
	f2 := filepath.Join(t.TempDir(), "b.marginpkg")
	app.openImportDialogFn = func(mygo.OpenDialogOptions) ([]string, error) {
		return []string{f1, f2}, nil
	}
	var seen []string
	var mu sync.Mutex
	app.importFileFn = func(path string, _ func(notebook.ImportResult)) (notebook.ImportResult, error) {
		mu.Lock()
		seen = append(seen, filepath.Base(path))
		mu.Unlock()
		return notebook.ImportResult{Added: 1}, nil
	}
	app.chooseImport()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		drain()
		mu.Lock()
		n := len(seen)
		mu.Unlock()
		if n == 2 && !app.busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	drain()
	if len(seen) != 2 || seen[0] != "a.marginpkg" || seen[1] != "b.marginpkg" {
		t.Fatalf("expected both picked files imported sequentially, got %v", seen)
	}
	if !strings.Contains(app.message, "已导入 2 个文件") {
		t.Fatalf("expected unified batch summary toast for 2-file pick, got %q", app.message)
	}
}
