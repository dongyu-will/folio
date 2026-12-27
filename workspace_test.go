package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestSharedDAGNodeKeepsClickedBranchTrail(t *testing.T) {
	book := notebook.Book{
		ID:    "digest/topic",
		Title: "拓扑测试",
		Roots: []string{"b1", "b2"},
		Notes: []notebook.Note{
			{ID: "b1", Title: "分支一", Children: []string{"shared"}},
			{ID: "b2", Title: "分支二", Children: []string{"shared"}},
			{ID: "shared", Title: "共享节点", Body: "共享内容", Children: []string{"leaf"}},
			{ID: "leaf", Title: "叶子节点", Body: "叶子内容"},
		},
	}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	// Default DFS parent of "shared" is "b1".
	if got := app.tree.trail("shared"); !slices.Equal(got, []string{"", "b1", "shared"}) {
		t.Fatalf("unexpected default trail: %v", got)
	}

	// Clicking "shared" under branch 2 in the mindmap must keep branch 2 active.
	branch2Trail := []string{"", "b2", "shared"}
	app.selectGraphNode("shared", branch2Trail)
	if got := app.currentTrail(); !slices.Equal(got, branch2Trail) {
		t.Fatalf("expected active trail %v, got %v", branch2Trail, got)
	}
	if app.scope != "" {
		t.Fatalf("selecting graph node must not overwrite scope, got %q", app.scope)
	}

	nodes, picked := app.mapNodes(600)
	if !slices.Equal(mapNodeTrail(nodes, picked), branch2Trail) {
		t.Fatalf("mindmap jumped branches: picked trail=%v", mapNodeTrail(nodes, picked))
	}

	// Opening child "leaf" from reader extends the branch-2 trail.
	app.openChildNote("leaf")
	wantLeaf := []string{"", "b2", "shared", "leaf"}
	if got := app.currentTrail(); !slices.Equal(got, wantLeaf) {
		t.Fatalf("expected extended trail %v, got %v", wantLeaf, got)
	}
}

func TestSearchNotesCachingAndBlocksText(t *testing.T) {
	book := notebook.Book{
		ID:    "digest/t",
		Title: "高数",
		Roots: []string{"n1", "n2"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "级数收敛", Body: "比值审敛法"},
			{ID: "n2", Title: "泰勒展开", Blocks: []notebook.ContentBlock{{Text: "拉格朗日余项"}}},
		},
	}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	app.query = "拉格朗日"
	hits1 := app.searchNotes()
	if !slices.Equal(hits1, []string{"n2"}) {
		t.Fatalf("expected block text match [n2], got %v", hits1)
	}
	if !app.cachedQueryReady {
		t.Fatal("expected search cache to be populated")
	}
	// Cached call should return identical result slice without recomputation.
	hits2 := app.searchNotes()
	if !slices.Equal(hits2, hits1) {
		t.Fatalf("cached search mismatch: %v vs %v", hits2, hits1)
	}

	// Changing query invalidates and recomputes.
	app.query = "收敛"
	hits3 := app.searchNotes()
	if !slices.Equal(hits3, []string{"n1"}) {
		t.Fatalf("expected [n1], got %v", hits3)
	}
}

func TestApplyImportFeedbackMessages(t *testing.T) {
	book := notebook.Book{ID: "d/t", Title: "Book", Roots: []string{"n1"}, Notes: []notebook.Note{{ID: "n1", Title: "N1"}}}
	lib := notebook.Library{Books: []notebook.Book{book}}
	app := &workspace{}

	app.applyImport(notebook.ImportResult{Library: lib, BookID: book.ID, Added: 1})
	if app.message != "已导入「Book」" || app.messageError {
		t.Fatalf("unexpected added message: %q (err=%v)", app.message, app.messageError)
	}

	app.applyImport(notebook.ImportResult{Library: lib, BookID: book.ID, Updated: 1})
	if app.message != "已更新「Book」" || app.messageError {
		t.Fatalf("unexpected updated message: %q (err=%v)", app.message, app.messageError)
	}

	app.applyImport(notebook.ImportResult{Library: lib, BookID: book.ID})
	if app.message != "该笔记本已在库中，已为你打开" || app.messageError {
		t.Fatalf("unexpected duplicate message: %q (err=%v)", app.message, app.messageError)
	}
}

func TestImportQueueThreadSafety(t *testing.T) {
	app := &workspace{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				app.enqueueImport("/tmp/a.marginpkg")
				app.notifyDownloadsReady()
				_, _ = app.popImportPath()
				_ = app.takeDownloadsPending()
			}
		})
	}
	wg.Wait()
}

func TestBlocksCoverBodyAndSanitizeExportName(t *testing.T) {
	n := notebook.Note{
		Body:   "第一段 第二段",
		Blocks: []notebook.ContentBlock{{Text: "第一段"}, {Text: "第二段"}},
	}
	if !n.BlocksCoverBody(n.Body) {
		t.Fatal("expected blocks to cover unedited body")
	}
	n.BodyEdited = true
	if n.BlocksCoverBody(n.Body) {
		t.Fatal("edited note must not defer to original blocks")
	}
	if got := notebook.SanitizeName("高数/级数:总结*?"); got != "高数_级数_总结__" {
		t.Fatalf("unexpected sanitized filename: %q", got)
	}
	if got := notebook.SanitizeName("   "); got != "Folio" {
		t.Fatalf("expected fallback name Folio, got %q", got)
	}
}

func TestResolveImportArgsAndEnqueueDedup(t *testing.T) {
	wd := filepath.Join(t.TempDir(), "work")
	pdfAbs := filepath.Join(wd, "sub", "lecture notes.pdf")
	pdfSlash := filepath.ToSlash(pdfAbs)
	if !strings.HasPrefix(pdfSlash, "/") {
		pdfSlash = "/" + pdfSlash
	}
	pdfFileURL := "file://" + strings.ReplaceAll(pdfSlash, " ", "%20")

	args := []string{
		"",
		"   ",
		"-psn_0_1234",
		"--verbose",
		"./notes/deck.marginpkg",
		pdfFileURL,
	}
	want := []string{
		filepath.Clean(filepath.Join(wd, "notes", "deck.marginpkg")),
		filepath.Clean(pdfAbs),
	}
	if runtime.GOOS == "windows" {
		args = append(args, "file://server/share/remote.pdf")
		want = append(want, `\\server\share\remote.pdf`)
	}
	got := resolveImportArgs(args, wd)
	if !slices.Equal(got, want) {
		t.Fatalf("resolveImportArgs mismatch:\n got=%v\nwant=%v", got, want)
	}

	// Regular registered files go through mygo.App.OnOpenFiles; directories and
	// unregistered paths still go through enqueueManualImportArgs without duplication.
	bundleDir := filepath.Join(wd, "unpacked.marginpkg")
	regularPDF := filepath.Join(wd, "handled.pdf")
	_ = os.MkdirAll(bundleDir, 0o700)
	_ = os.WriteFile(regularPDF, []byte("%PDF-1.4\n"), 0o600)
	app := &workspace{}
	enqueueManualImportArgs(app, []string{bundleDir, regularPDF}, wd)
	if len(app.importPaths) != 1 || app.importPaths[0].path != filepath.Clean(bundleDir) {
		t.Fatalf("expected only bundle directory in manual queue, got %+v", app.importPaths)
	}
	_, _ = app.popImportPath()

	// Exact trailing spaces must be preserved for filesystem open while Clean dedup still works.
	trailingSpacePath := filepath.Join(wd, "notes", "deck.pdf ")
	app.enqueueImport(trailingSpacePath)
	app.enqueueImport(filepath.Join(wd, "notes", ".", "deck.pdf "))
	if len(app.importPaths) != 1 || app.importPaths[0].path != trailingSpacePath {
		t.Fatalf("expected raw path %q preserved once, got %+v", trailingSpacePath, app.importPaths)
	}

	dupPath := filepath.Join(wd, "notes", "deck.marginpkg")
	uncleanPath := filepath.Join(wd, "notes", ".", "deck.marginpkg")
	app.enqueueImport(dupPath)
	app.enqueueImport(uncleanPath)
	if len(app.importPaths) != 2 {
		t.Fatalf("expected queued path deduplication to keep 2 distinct items, got %d (%v)", len(app.importPaths), app.importPaths)
	}
	_, _ = app.popImportPath() // drain trailingSpacePath

	item, ok := app.takeNextImport()
	if !ok || item.path != dupPath {
		t.Fatalf("expected takeNextImport to return %q, got %+v (ok=%v)", dupPath, item, ok)
	}
	// While in-flight, duplicate path must be skipped.
	app.enqueueImport(uncleanPath)
	if len(app.importPaths) != 0 {
		t.Fatalf("expected in-flight path %q to be deduplicated, got queued=%v", app.importingPath, app.importPaths)
	}

	// Clearing importingPath allows re-enqueueing later.
	app.importMu.Lock()
	app.importingPath = ""
	app.importMu.Unlock()
	app.enqueueImport(dupPath)
	if len(app.importPaths) != 1 {
		t.Fatalf("expected re-enqueue after completion to succeed, got %d items", len(app.importPaths))
	}
}

func TestNoteCopyText(t *testing.T) {
	if got := noteCopyText(notebook.Note{Title: "标题", Body: "正文内容"}); got != "标题\n\n正文内容" {
		t.Fatalf("unexpected title+body copy: %q", got)
	}
	if got := noteCopyText(notebook.Note{Body: "只有正文"}); got != "只有正文" {
		t.Fatalf("unexpected body-only copy: %q", got)
	}
	if got := noteCopyText(notebook.Note{Title: "只有标题"}); got != "只有标题" {
		t.Fatalf("unexpected title-only copy: %q", got)
	}
	if got := noteCopyText(notebook.Note{Title: "重复内容", Body: "重复内容"}); got != "重复内容" {
		t.Fatalf("unexpected deduplicated copy: %q", got)
	}
	if got := noteCopyText(notebook.Note{Clip: "a.png"}); got != "" {
		t.Fatalf("expected empty copy for image-only untitled note, got %q", got)
	}
	if got := noteCopyText(notebook.Note{
		Title: "块正文",
		Blocks: []notebook.ContentBlock{
			{Text: "第一段"},
			{Spans: []notebook.TextSpan{{Text: "第二段"}}},
		},
	}); got != "块正文\n\n第一段\n\n第二段" {
		t.Fatalf("unexpected block text copy: %q", got)
	}
}

func TestAppMenuSyncAndTaskProgressBar(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	bookNoDocs := notebook.Book{
		ID:    "no-docs",
		Title: "纯笔记",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "笔记一"}},
	}
	bookWithDocs := notebook.Book{
		ID:        "with-docs",
		Title:     "带文档",
		Roots:     []string{"n2"},
		Notes:     []notebook.Note{{ID: "n2", Title: "笔记二"}},
		Documents: []notebook.Document{{ID: "doc1", Title: "讲义"}},
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{bookNoDocs, bookWithDocs}}, bookNoDocs.ID)
	refs := app.buildMacAppMenu()

	// File menu must keep RoleClose for standard Cmd+W window closing on macOS.
	hasClose := false
	for _, top := range refs.menu.Items() {
		if top.Label == "文件" {
			for _, sub := range top.Submenu {
				if sub.Role == mygo.RoleClose {
					hasClose = true
					break
				}
			}
		}
	}
	if !hasClose {
		t.Fatal("expected RoleClose in 文件 menu")
	}

	// No customizable Folio menu items should hardcode accelerators (let ShortcutRecorder stay conflict-free).
	for _, it := range []*mygo.MenuItem{
		refs.checkUpdate, refs.prefs, refs.commandPalette, refs.importItem, refs.exportMD, refs.exportBackup, refs.restoreBackup,
		refs.modeCanvas, refs.modeSplit, refs.modePDF, refs.sidebar, refs.recite,
	} {
		if it.Accelerator != "" {
			t.Fatalf("customizable menu item %q must not hardcode accelerator %q", it.Label, it.Accelerator)
		}
		if it.Icon == nil {
			t.Fatalf("missing native menu icon for %q", it.Label)
		}
		if strings.TrimSpace(it.ToolTip) == "" {
			t.Fatalf("missing tooltip for menu item %q", it.Label)
		}
	}

	// Initial state: bookNoDocs has notes, no docs, sidebar visible, canvas mode.
	if !refs.importItem.IsEnabled() || !refs.exportMD.IsEnabled() || !refs.exportBackup.IsEnabled() || !refs.restoreBackup.IsEnabled() {
		t.Fatal("expected import/export/restore menu items enabled")
	}
	if !refs.modeCanvas.IsEnabled() || !refs.modeCanvas.IsChecked() || refs.modeSplit.IsEnabled() || refs.modePDF.IsEnabled() {
		t.Fatalf("unexpected initial mode menu states: canvas=(%v,%v) split=(%v,%v) pdf=(%v,%v)",
			refs.modeCanvas.IsEnabled(), refs.modeCanvas.IsChecked(),
			refs.modeSplit.IsEnabled(), refs.modeSplit.IsChecked(),
			refs.modePDF.IsEnabled(), refs.modePDF.IsChecked())
	}
	if !refs.sidebar.IsChecked() || refs.recite.IsChecked() {
		t.Fatalf("unexpected sidebar/recite checks: sidebar=%v recite=%v", refs.sidebar.IsChecked(), refs.recite.IsChecked())
	}

	// Switch to bookWithDocs + switch modes + toggle sidebar & recite.
	app.setLibrary(notebook.Library{Books: []notebook.Book{bookNoDocs, bookWithDocs}}, bookWithDocs.ID)
	app.notify()
	if !refs.modeSplit.IsEnabled() || !refs.modePDF.IsEnabled() {
		t.Fatal("expected split/PDF modes enabled")
	}

	app.setMode(splitMode)
	if !refs.modeSplit.IsChecked() || refs.modeCanvas.IsChecked() {
		t.Fatal("expected modeSplit checked in splitMode")
	}
	app.setMode(pdfMode)
	if !refs.modePDF.IsChecked() || refs.modeSplit.IsChecked() {
		t.Fatal("expected modePDF checked in pdfMode")
	}

	app.settings.SidebarCollapsed = true
	app.reciteMode = true
	app.notify()
	if refs.sidebar.IsChecked() || !refs.recite.IsChecked() {
		t.Fatalf("expected sidebar unchecked and recite checked, got sidebar=%v recite=%v", refs.sidebar.IsChecked(), refs.recite.IsChecked())
	}

	if app.commandPaletteOpen {
		t.Fatal("did not expect commandPaletteOpen initially")
	}
	refs.commandPalette.Click(refs.commandPalette, nil)
	if !app.commandPaletteOpen {
		t.Fatal("expected clicking 命令面板 menu item to open command palette")
	}
	app.commandPaletteOpen = false
	// Editing and busy guard states.
	app.editMode = editNote
	app.notify()
	if refs.prefs.IsEnabled() || refs.commandPalette.IsEnabled() || refs.modeCanvas.IsEnabled() || refs.importItem.IsEnabled() {
		t.Fatal("expected menu items disabled while editing")
	}
	app.editMode = editNone
	app.busy = true
	app.notify()
	if refs.importItem.IsEnabled() || refs.exportMD.IsEnabled() || !refs.prefs.IsEnabled() {
		t.Fatalf("expected busy to disable import/export while keeping prefs enabled")
	}
	app.busy = false
	app.notify()

	// Active image or Figra preview disables Settings and Check for Updates in the menu bar.
	app.preview = "preview.png"
	app.notify()
	if refs.prefs.IsEnabled() || refs.checkUpdate.IsEnabled() {
		t.Fatalf("expected prefs and checkUpdate disabled during image preview: prefs=%v checkUpdate=%v",
			refs.prefs.IsEnabled(), refs.checkUpdate.IsEnabled())
	}
	refs.prefs.Click(refs.prefs, nil)
	refs.checkUpdate.Click(refs.checkUpdate, nil)
	if app.preferencesOpen {
		t.Fatal("expected menu clicks during image preview not to open Settings")
	}
	app.preview = ""
	app.notify()
	if !refs.prefs.IsEnabled() || !refs.checkUpdate.IsEnabled() {
		t.Fatalf("expected prefs and checkUpdate re-enabled after closing image preview: prefs=%v checkUpdate=%v",
			refs.prefs.IsEnabled(), refs.checkUpdate.IsEnabled())
	}

	app.figraPreview = "figra-spec"
	app.notify()
	if refs.prefs.IsEnabled() || refs.checkUpdate.IsEnabled() {
		t.Fatalf("expected prefs and checkUpdate disabled during Figra preview: prefs=%v checkUpdate=%v",
			refs.prefs.IsEnabled(), refs.checkUpdate.IsEnabled())
	}
	refs.prefs.Click(refs.prefs, nil)
	refs.checkUpdate.Click(refs.checkUpdate, nil)
	if app.preferencesOpen {
		t.Fatal("expected menu clicks during Figra preview not to open Settings")
	}
	app.figraPreview = ""
	app.notify()
	if !refs.prefs.IsEnabled() || !refs.checkUpdate.IsEnabled() {
		t.Fatalf("expected prefs and checkUpdate re-enabled after closing Figra preview: prefs=%v checkUpdate=%v",
			refs.prefs.IsEnabled(), refs.checkUpdate.IsEnabled())
	}

	// Taskbar / Dock progress coordinator: priority, deduplication, and cleanup.
	var emitted []mygo.ProgressBar
	app.taskProgress.setFn = func(p mygo.ProgressBar) {
		emitted = append(emitted, p)
	}
	app.setUpdateProgress(mygo.ProgressBar{State: mygo.ProgressNormal, Value: 0.3})
	app.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
	app.setWorkProgress(fractionProgressBar(5, 10))
	app.setWorkProgress(fractionProgressBar(5, 10)) // duplicate should be skipped
	app.clearWorkProgress()                         // falls back to update bar (0.3)
	app.clearUpdateProgress()                       // clears bar to ProgressNone

	wantBars := []mygo.ProgressBar{
		{State: mygo.ProgressNormal, Value: 0.3},
		{State: mygo.ProgressIndeterminate},
		{State: mygo.ProgressNormal, Value: 0.5},
		{State: mygo.ProgressNormal, Value: 0.3},
		{State: mygo.ProgressNone, Value: 0},
	}
	if !slices.Equal(emitted, wantBars) {
		t.Fatalf("task progress mismatch:\n got=%+v\nwant=%+v", emitted, wantBars)
	}
}

func TestSearchResultSubtitleVariants(t *testing.T) {
	longPrefix := strings.Repeat("甲", 20)
	longBody := longPrefix + "关键公式Alpha" + strings.Repeat("乙", 30)
	veryLongPreview := strings.Repeat("预", 50)
	unicodeBody := strings.Repeat("İ", 30) + "target" + strings.Repeat("尾", 25)

	book := notebook.Book{
		ID:    "sub/test",
		Title: "摘要测试本",
		Roots: []string{"root", "preview", "empty-filter-root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "父章节", Children: []string{"multi", "long", "title-hit", "unicode", "filter-child"}},
			{ID: "multi", Title: "多词标题", Body: "Prefix Alpha Beta Suffix"},
			{ID: "long", Title: "长正文", Body: longBody},
			{ID: "title-hit", Title: "标签与标题命中词", Body: "这里没有查询关键词"},
			{ID: "unicode", Title: "大小写折叠", Body: unicodeBody},
			{ID: "filter-child", Title: "筛选子节点", Body: "子节点正文"},
			{ID: "preview", Title: "同名内容", Body: "同名内容", Excerpt: veryLongPreview},
			{ID: "empty-filter-root", Title: "空查询根", Body: "同名根外正文预览"},
		},
	}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	if got := app.searchResultSubtitle("multi", "BETA alpha"); got != "Prefix Alpha Beta Suffix" {
		t.Fatalf("multi-word match mismatch: %q", got)
	}
	longGot := app.searchResultSubtitle("long", "alpha")
	if !strings.HasPrefix(longGot, "…") || !strings.HasSuffix(longGot, "…") || !strings.Contains(longGot, "关键公式Alpha") {
		t.Fatalf("expected windowed long-body snippet with ellipses, got %q", longGot)
	}
	if got := app.searchResultSubtitle("title-hit", "标题命中词"); got != "父章节" {
		t.Fatalf("expected parent-title fallback, got %q", got)
	}
	previewGot := app.searchResultSubtitle("preview", "不存在的词")
	if !strings.HasSuffix(previewGot, "…") || len([]rune(previewGot)) != 41 {
		t.Fatalf("expected 40-rune preview + ellipsis skipping body==title, got %q (runes=%d)", previewGot, len([]rune(previewGot)))
	}
	if got := app.searchResultSubtitle("filter-child", ""); got != "父章节" {
		t.Fatalf("expected empty-query filter mode parent fallback, got %q", got)
	}
	if got := app.searchResultSubtitle("empty-filter-root", ""); got != "同名根外正文预览" {
		t.Fatalf("expected empty-query filter mode body preview fallback, got %q", got)
	}
	uniGot := app.searchResultSubtitle("unicode", "target")
	if !strings.Contains(uniGot, "target") || !strings.HasPrefix(uniGot, "…") {
		t.Fatalf("expected safe unicode case-fold windowing, got %q", uniGot)
	}
}

func TestWorkspaceReplaceBook(t *testing.T) {
	b1 := notebook.Book{
		ID:    "h1/t1",
		Title: "高数",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "旧标题", Body: "旧正文"}},
	}
	b2 := notebook.Book{
		ID:    "h2/t2",
		Title: "线代",
		Roots: []string{"m1"},
		Notes: []notebook.Note{{ID: "m1", Title: "矩阵", Body: "行列式"}},
	}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{b1, b2}}, b1.ID)

	app.query = "旧标题"
	if hits := app.searchNotes(); !slices.Equal(hits, []string{"n1"}) || !app.cachedQueryReady {
		t.Fatalf("expected initial cached hit [n1], got %v (ready=%v)", hits, app.cachedQueryReady)
	}

	// Replacing active book updates a.books, invalidates search, and rebuilds a.tree.
	b1Updated := b1
	b1Updated.Title = "高等数学"
	b1Updated.Notes = []notebook.Note{{ID: "n1", Title: "新标题", Body: "新正文"}}
	app.replaceBook(b1Updated)

	if app.cachedQueryReady {
		t.Fatal("expected replaceBook to invalidate search cache")
	}
	if app.books[0].Title != "高等数学" || app.tree.book.Title != "高等数学" || app.tree.notes["n1"].Title != "新标题" {
		t.Fatalf("replaceBook did not update active book/tree: books[0]=%+v tree=%+v", app.books[0], app.tree.book)
	}
	if app.books[1].ID != b2.ID || app.books[1].Title != b2.Title {
		t.Fatalf("replaceBook unexpectedly modified unrelated book: %+v", app.books[1])
	}

	// Replacing a non-active book updates a.books without clobbering the active a.tree.
	b2Updated := b2
	b2Updated.Title = "线性代数"
	app.replaceBook(b2Updated)
	if app.books[1].Title != "线性代数" {
		t.Fatalf("expected non-active book updated in a.books, got %+v", app.books[1])
	}
	if app.bookID != b1.ID || app.tree.book.ID != b1.ID || app.tree.book.Title != "高等数学" {
		t.Fatalf("replacing non-active book clobbered active tree: bookID=%q tree=%+v", app.bookID, app.tree.book)
	}
}

func TestLazyBookSwitchViaUIAndSessionRestore(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	b1 := notebook.Book{
		ID:        "h1/t1",
		Title:     "高数",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "微积分", Body: "导数"}},
		Documents: []notebook.Document{{ID: "doc-1", Title: "高数讲义"}},
	}
	b2 := notebook.Book{
		ID:        "h2/t2",
		Title:     "线代",
		Roots:     []string{"m1", "m2"},
		Notes:     []notebook.Note{{ID: "m1", Title: "矩阵", Body: "行列式"}, {ID: "m2", Title: "特征值", Body: "对角化"}},
		Documents: []notebook.Document{{ID: "doc-2", Title: "线代讲义"}},
	}
	legacyBytes, err := json.Marshal(notebook.Library{Books: []notebook.Book{b1, b2}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "library.json"), legacyBytes, 0600); err != nil {
		t.Fatal(err)
	}

	startup, err := store.ReadStartup(b1.ID)
	if err != nil {
		t.Fatalf("ReadStartup failed: %v", err)
	}
	app := &workspace{store: store}
	app.setStartupLibrary(startup)
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if len(app.books) != 2 || app.books[0].NoteCount != 1 || app.books[1].NoteCount != 2 {
		t.Fatalf("unexpected catalog summaries: %+v", app.books)
	}
	if app.bookID != b1.ID || app.tree.book.ID != b1.ID || app.pdf.document != "doc-1" {
		t.Fatalf("unexpected initial active book: bookID=%q tree=%q pdfDoc=%q", app.bookID, app.tree.book.ID, app.pdf.document)
	}

	// 1. Switch to b2 via sigBookChoice (sidebar switcher).
	app.sigBookChoice.Set(b2.ID)
	tt.Frame()
	if app.bookID != b2.ID || app.tree.book.ID != b2.ID || len(app.tree.book.Notes) != 2 || app.tree.notes["m1"].ID != "m1" || app.tree.notes["m2"].ID != "m2" || app.pdf.document != "doc-2" {
		t.Fatalf("sigBookChoice switch failed: bookID=%q tree=%q notes=%d pdfDoc=%q", app.bookID, app.tree.book.ID, len(app.tree.book.Notes), app.pdf.document)
	}
	if st, err := store.ReadSettings(); err != nil || st.LastBookID != b2.ID {
		t.Fatalf("expected LastBookID=%q after sigBookChoice, got %q (err=%v)", b2.ID, st.LastBookID, err)
	}

	// 2. Switch back to b1 via command palette.
	app.runCommandPaletteItem("book:" + b1.ID)
	tt.Frame()
	if app.bookID != b1.ID || app.tree.book.ID != b1.ID || len(app.tree.book.Notes) != 1 || app.tree.notes["n1"].ID != "n1" || app.pdf.document != "doc-1" {
		t.Fatalf("command palette switch failed: bookID=%q tree=%q notes=%d pdfDoc=%q", app.bookID, app.tree.book.ID, len(app.tree.book.Notes), app.pdf.document)
	}
	if st, err := store.ReadSettings(); err != nil || st.LastBookID != b1.ID {
		t.Fatalf("expected LastBookID=%q after command palette switch, got %q (err=%v)", b1.ID, st.LastBookID, err)
	}

	// 3. Switch to b2 via restoreSessionState.
	rawState, err := json.Marshal(savedWorkspaceState{BookID: b2.ID, Selected: "m2"})
	if err != nil {
		t.Fatal(err)
	}
	app.restoreSessionState(rawState)
	tt.Frame()
	if app.bookID != b2.ID || app.tree.book.ID != b2.ID || app.selected != "m2" || app.pdf.document != "doc-2" {
		t.Fatalf("restoreSessionState switch failed: bookID=%q tree=%q selected=%q pdfDoc=%q", app.bookID, app.tree.book.ID, app.selected, app.pdf.document)
	}
	if st, err := store.ReadSettings(); err != nil || st.LastBookID != b2.ID {
		t.Fatalf("expected LastBookID=%q after restoreSessionState, got %q (err=%v)", b2.ID, st.LastBookID, err)
	}
}

func TestAsyncBookSwitchGenerationTokenSingleErrorAndReadingState(t *testing.T) {
	dir := t.TempDir()
	store := notebook.NewStore(dir)
	b1 := notebook.Book{
		ID:        "h1/t1",
		Title:     "高数",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "极限", Body: "定义"}},
		Documents: []notebook.Document{{ID: "doc-1", Title: "高数讲义", LastPage: 1}},
	}
	b2 := notebook.Book{
		ID:        "h2/t2",
		Title:     "线代",
		Roots:     []string{"m1"},
		Notes:     []notebook.Note{{ID: "m1", Title: "矩阵", Body: "行列式"}},
		Documents: []notebook.Document{{ID: "doc-2", Title: "线代讲义", LastPage: 1}},
	}
	b3 := notebook.Book{
		ID:        "h3/t3",
		Title:     "概率",
		Roots:     []string{"p1"},
		Notes:     []notebook.Note{{ID: "p1", Title: "随机变量", Body: "分布"}},
		Documents: []notebook.Document{{ID: "doc-3", Title: "概率讲义", LastPage: 1}},
	}
	legacyBytes, err := json.Marshal(notebook.Library{Books: []notebook.Book{b1, b2, b3}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "library.json"), legacyBytes, 0600); err != nil {
		t.Fatal(err)
	}
	// Migrate legacy library.json and persist PDF reading positions in reading_state.json sidecar (#54).
	if _, err := store.ReadStartup(b1.ID); err != nil {
		t.Fatalf("initial ReadStartup failed: %v", err)
	}
	if err := store.SaveDocumentPage(b1.ID, "doc-1", 7); err != nil {
		t.Fatalf("SaveDocumentPage(b1) failed: %v", err)
	}
	if err := store.SaveDocumentPage(b2.ID, "doc-2", 15); err != nil {
		t.Fatalf("SaveDocumentPage(b2) failed: %v", err)
	}

	// 1. Cold startup via ReadStartup preserves #54 reading_state.json page.
	startup, err := store.ReadStartup(b1.ID)
	if err != nil {
		t.Fatalf("ReadStartup failed: %v", err)
	}
	uiCh := make(chan func(), 8)
	drainUI := func() {
		t.Helper()
		select {
		case fn := <-uiCh:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for async postUI callback")
		}
	}
	app := &workspace{
		store:  store,
		postUI: func(fn func()) { uiCh <- fn },
	}
	// Keep drawing loads on the in-memory path so each queued callback below
	// belongs to a book switch, even when disk-backed ink loads are async.
	app.drawingWrites.waiting = make(map[string]drawingSave)
	for _, b := range startup.Books {
		app.drawingWrites.waiting[drawingKey(b.ID)] = drawingSave{bookID: b.ID}
	}
	app.setStartupLibrary(startup)
	t.Cleanup(func() {
		if err := app.flushPendingWrites(); err != nil {
			t.Error(err)
		}
	})
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if app.pdf.page != 6 {
		t.Fatalf("cold startup lost #54 reading_state page: got 0-based %d, want 6 (page 7)", app.pdf.page)
	}
	// setLibrary with a backing store must not retain full library in loadedBooks.
	app.setLibrary(notebook.Library{Books: []notebook.Book{b1, b2, b3}}, b1.ID)
	if app.loadedBooks != nil {
		t.Fatalf("expected loadedBooks to be nil when store != nil, got %d entries", len(app.loadedBooks))
	}
	// Re-apply startup library so active book has overlaid sidecar page 7.
	app.setStartupLibrary(startup)
	tt.Frame()

	// 2. Async switch to b2 preserves b2's sidecar page 15 and flushes pending page 9 for b1.
	app.pdfPageSaveMu.Lock()
	app.pendingPDFSave.bookID = b1.ID
	app.pendingPDFSave.docID = "doc-1"
	app.pendingPDFSave.page = 9
	app.pdfPageSaveMu.Unlock()

	app.sigBookChoice.Set(b2.ID)
	tt.Frame()
	drainUI()
	tt.Frame()
	if app.bookID != b2.ID || app.pdf.document != "doc-2" || app.pdf.page != 14 {
		t.Fatalf("async switch to b2 failed or lost #54 page: bookID=%q doc=%q page=%d", app.bookID, app.pdf.document, app.pdf.page)
	}

	// Switch back to b1 and verify flushed page 9 is restored from reading_state.json.
	app.sigBookChoice.Set(b1.ID)
	tt.Frame()
	drainUI()
	tt.Frame()
	if app.bookID != b1.ID || app.pdf.document != "doc-1" || app.pdf.page != 8 {
		t.Fatalf("async switch back to b1 lost flushed #54 page: bookID=%q doc=%q page=%d", app.bookID, app.pdf.document, app.pdf.page)
	}

	// 3. Out-of-order async completions drop stale callback via generation token.
	releaseB2 := make(chan struct{})
	b2Started := make(chan struct{})
	app.loadBookFn = func(id string) (notebook.Book, error) {
		if id == b2.ID {
			close(b2Started)
			<-releaseB2
		}
		return store.Book(id)
	}
	app.sigBookChoice.Set(b2.ID)
	tt.Frame()
	<-b2Started
	app.sigBookChoice.Set(b3.ID)
	tt.Frame()
	// b3 finishes first.
	drainUI()
	tt.Frame()
	if app.bookID != b3.ID {
		t.Fatalf("expected b3 active after newer switch completed, got %q", app.bookID)
	}
	// Now release stale b2 load and drain its callback: b3 must remain active!
	close(releaseB2)
	drainUI()
	tt.Frame()
	if app.bookID != b3.ID || app.bookChoice != b3.ID {
		t.Fatalf("stale b2 callback overwrote active book: bookID=%q bookChoice=%q", app.bookID, app.bookChoice)
	}

	// 4. Failed async load triggers loadBookFn and error toast exactly ONCE (no duplicate ui.Watch).
	var errCalls atomic.Int32
	app.loadBookFn = func(id string) (notebook.Book, error) {
		errCalls.Add(1)
		return notebook.Book{}, errors.New("simulated shard read error")
	}
	beforeToastGen := app.toastGen
	app.sigBookChoice.Set(b2.ID)
	tt.Frame()
	drainUI()
	tt.Frame()
	if errCalls.Load() != 1 {
		t.Fatalf("expected loadBookFn to be called exactly once (no duplicate ui.Watch), got %d", errCalls.Load())
	}
	if !app.messageError || app.toastGen != beforeToastGen+1 {
		t.Fatalf("expected single friendly error toast, messageError=%v toastGen=%d (before=%d) msg=%q", app.messageError, app.toastGen, beforeToastGen, app.message)
	}
	if app.bookID != b3.ID || app.bookChoice != b3.ID || app.sigBookChoice.Get() != b3.ID {
		t.Fatalf("failed switch should revert bookChoice to active book %q: bookID=%q bookChoice=%q sig=%q", b3.ID, app.bookID, app.bookChoice, app.sigBookChoice.Get())
	}
	// Ensure no second postUI callback was queued.
	select {
	case fn := <-uiCh:
		fn()
		t.Fatal("unexpected duplicate postUI callback after single failed book switch")
	case <-time.After(50 * time.Millisecond):
	}
}

func TestCommittedBookWriteAppliesDespiteIndexWarning(t *testing.T) {
	book := notebook.Book{ID: "a", Title: "A"}
	app := &workspace{}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	book.Notes = []notebook.Note{{ID: "new", Title: "New"}}
	if app.acceptBookWrite(book, os.ErrPermission) || len(app.tree.book.Notes) != 0 {
		t.Fatal("uncommitted write changed the active book")
	}
	warning := errors.Join(notebook.ErrIndexAfterCommit, os.ErrPermission)
	if !app.acceptBookWrite(book, warning) || len(app.tree.book.Notes) != 1 || app.books[0].NoteCount != 1 {
		t.Fatal("committed write was rejected")
	}
	if !app.messageError || app.message != notebook.ErrIndexAfterCommit.Error() {
		t.Fatalf("expected non-retry warning, got %q", app.message)
	}
}
