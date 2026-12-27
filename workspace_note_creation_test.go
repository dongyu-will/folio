package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func seedTestStoreWithBook(t *testing.T, book notebook.Book) *notebook.Store {
	t.Helper()
	dir := t.TempDir()
	rawLib, err := json.Marshal(notebook.Library{Books: []notebook.Book{book}})
	if err != nil {
		t.Fatalf("marshal seed library: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "library.json"), rawLib, 0o600); err != nil {
		t.Fatalf("write seed library.json: %v", err)
	}
	store := notebook.NewStore(dir)
	if _, err := store.Read(); err != nil {
		t.Fatalf("migrate seed library: %v", err)
	}
	return store
}

func runSaveEditorAndWait(t *testing.T, app *workspace, tester *ui.Tester) {
	t.Helper()
	prevPost := app.postUI
	uiCh := make(chan func(), 4)
	app.postUI = func(fn func()) { uiCh <- fn }
	defer func() { app.postUI = prevPost }()
	app.saveEditor()
	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for saveEditor completion")
	}
	tester.Frame()
}

func TestZeroNoteStandalonePDFNoteCreation(t *testing.T) {
	emptyPDFBook := notebook.Book{
		ID:        "standalone-pdf",
		Title:     "深度学习论文精读",
		Documents: []notebook.Document{{ID: "doc-1", Title: "Attention.pdf"}},
	}
	store := seedTestStoreWithBook(t, emptyPDFBook)

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{emptyPDFBook}}, emptyPDFBook.ID)
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutCards

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Canvas empty state & toolbar CTA are visible and enabled.
	if !tester.HasText("还没有笔记") || !tester.HasText("新建笔记") {
		t.Fatalf("expected Canvas empty-state CTA and toolbar 新建笔记; texts=%v", tester.Texts())
	}

	// Open creation modal from Canvas empty-state button.
	emptyBtn, ok := tester.AccessNamed("新建笔记")
	if !ok || emptyBtn.Disabled {
		t.Fatalf("expected enabled 新建笔记 button; ok=%v info=%+v", ok, emptyBtn)
	}
	if err := tester.Click("新建笔记"); err != nil {
		t.Fatalf("click 新建笔记: %v", err)
	}
	tester.Frame()

	if app.editMode != editNewChild || app.page != detail {
		t.Fatalf("expected editor open in creation mode; editMode=%v page=%v", app.editMode, app.page)
	}
	if app.draftParent != "" {
		t.Fatalf("expected empty draftParent for zero-note book, got %q", app.draftParent)
	}
	if !tester.HasText("顶层（无上级）") {
		t.Fatalf("expected parent picker defaulting to 顶层（无上级）; texts=%v", tester.Texts())
	}

	// Canceling creation with no selected note must return cleanly to browse (not an empty reader modal).
	app.requestCancelEdit()
	app.notify()
	tester.Frame()
	if app.editing() || app.page != browse {
		t.Fatalf("expected cancel on zero-note book to return to browse; editing=%v page=%v", app.editing(), app.page)
	}

	// 2. Switch to Outline empty state, open creation modal, and save first root note.
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("还没有笔记") || !tester.HasText("新建笔记") {
		t.Fatalf("expected Outline empty-state CTA; texts=%v", tester.Texts())
	}

	app.startNewNote("")
	tester.Frame()
	app.draftTitle = "第一条核心笔记"
	app.draftBody = "Transformer 完全基于注意力机制。"
	app.syncSignals()
	runSaveEditorAndWait(t, app, tester)

	if app.editing() {
		t.Fatal("expected editor to close after saving first note")
	}
	if app.selected == "" {
		t.Fatal("expected newly created note to be selected")
	}
	if !slices.Contains(app.currentTrail(), app.selected) {
		t.Fatalf("expected valid trail containing %q, got %v", app.selected, app.currentTrail())
	}

	// Verify persistence in Store with empty ParentID and in book.Roots.
	lib, err := store.Read()
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if len(lib.Books) != 1 || len(lib.Books[0].Notes) != 1 {
		t.Fatalf("expected 1 persisted note, got %+v", lib.Books)
	}
	saved := lib.Books[0].Notes[0]
	if saved.ParentID != "" {
		t.Fatalf("expected root note with empty ParentID, got %q", saved.ParentID)
	}
	if !slices.Contains(lib.Books[0].Roots, saved.ID) {
		t.Fatalf("expected %q in book.Roots=%v", saved.ID, lib.Books[0].Roots)
	}

	// Close detail modal and verify note renders on Outline and Canvas without empty-state card.
	app.page = browse
	app.notify()
	tester.Frame()
	if tester.HasText("还没有笔记") || !tester.HasText("第一条核心笔记") {
		t.Fatalf("expected saved note rendered in Outline and empty state hidden; texts=%v", tester.Texts())
	}

	app.settings.GraphLayout = notebook.LayoutCards
	app.notifyAll()
	tester.Frame()
	if tester.HasText("还没有笔记") || !tester.HasText("第一条核心笔记") {
		t.Fatalf("expected saved note rendered on Canvas and empty state hidden; texts=%v", tester.Texts())
	}

	assertReactiveClean(t, tester)
}

func TestPopulatedNotebookRootCreationAndParentSwitching(t *testing.T) {
	book := notebook.Book{
		ID:    "populated-book",
		Title: "架构演进",
		Roots: []string{"r1", "r2"},
		Notes: []notebook.Note{
			{ID: "r1", Title: "顶层专题 R1", Children: []string{"c1"}},
			{ID: "c1", Title: "子笔记 C1", ParentID: "r1"},
			{ID: "r2", Title: "顶层专题 R2"},
		},
	}
	store := seedTestStoreWithBook(t, book)

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setNote("c1")
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutCards
	menu := app.buildMacAppMenu()

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Cmd+N in populated notebook opens root creation modal (draftParent == ""), even with c1 selected.
	tester.Key(ui.Cmd, ui.KeyN)
	tester.Frame()
	if app.editMode != editNewChild || app.draftParent != "" {
		t.Fatalf("expected Cmd+N to open root creation modal; editMode=%v draftParent=%q", app.editMode, app.draftParent)
	}
	if heading, _, parentTitle := app.editorHeading(); heading != "新建笔记" || parentTitle != "" {
		t.Fatalf("expected heading 新建笔记 with empty parentTitle, got (%q, %q)", heading, parentTitle)
	}

	// Save root note directly in one step.
	app.draftTitle = "一键新建顶层笔记"
	app.draftBody = "无需事后移动分组"
	app.syncSignals()
	runSaveEditorAndWait(t, app, tester)

	rootNewID := app.selected
	lib, err := store.Read()
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if !slices.Contains(lib.Books[0].Roots, rootNewID) {
		t.Fatalf("expected %q in Roots=%v", rootNewID, lib.Books[0].Roots)
	}
	if got := app.tree.notes[rootNewID].ParentID; got != "" {
		t.Fatalf("expected root note ParentID=\"\", got %q", got)
	}
	if !slices.Equal(app.currentTrail(), []string{app.tree.root, rootNewID}) {
		t.Fatalf("expected root trail [%q, %q], got %v", app.tree.root, rootNewID, app.currentTrail())
	}

	// 2. Scoped creation defaults draftParent to a.scope.
	app.page = browse
	app.selectScope("r1")
	tester.Frame()

	app.runCommandPaletteItem("cmd:new-note")
	tester.Frame()
	if app.editMode != editNewChild || app.draftParent != "r1" {
		t.Fatalf("expected scoped cmd:new-note to default draftParent=r1; editMode=%v draftParent=%q", app.editMode, app.draftParent)
	}
	if heading, _, parentTitle := app.editorHeading(); heading != "新建子笔记" || parentTitle != "顶层专题 R1" {
		t.Fatalf("expected scoped heading 新建子笔记 / 顶层专题 R1, got (%q, %q)", heading, parentTitle)
	}
	app.requestCancelEdit()
	app.page = browse
	app.selectScope("")
	tester.Frame()

	// 3. File menu item creates a root note when unscoped.
	if menu.newNote == nil {
		t.Fatal("expected File menu newNote item")
	}
	menu.newNote.Click(menu.newNote, nil)
	tester.Frame()
	if app.editMode != editNewChild || app.draftParent != "" {
		t.Fatalf("expected File menu 新建笔记 to open root creation; editMode=%v draftParent=%q", app.editMode, app.draftParent)
	}
	app.requestCancelEdit()
	app.page = browse
	tester.Frame()

	// 4. Child creation via cmd:new-child-note defaults to selected note, then switching to 顶层（无上级） saves as root!
	app.setNote("r1")
	app.notify()
	tester.Frame()

	cache := &commandPaletteCache{}
	items := app.commandPaletteItems(false, cache)
	hasNewNote, hasNewChild := false, false
	for _, it := range items {
		switch it.ID {
		case "cmd:new-note":
			hasNewNote = true
		case "cmd:new-child-note":
			hasNewChild = true
		}
	}
	if !hasNewNote || !hasNewChild {
		t.Fatalf("expected both cmd:new-note and cmd:new-child-note in palette; got new=%v child=%v", hasNewNote, hasNewChild)
	}

	app.runCommandPaletteItem("cmd:new-child-note")
	tester.Frame()
	if app.editMode != editNewChild || app.draftParent != "r1" {
		t.Fatalf("expected cmd:new-child-note to default draftParent=r1; got %q", app.draftParent)
	}
	if !tester.HasText("新建子笔记") {
		t.Fatalf("expected modal heading 新建子笔记; texts=%v", tester.Texts())
	}

	// Open parent picker in creation mode and switch to 顶层（无上级）.
	tester.Scroll(ui.Point{X: 640, Y: 400}, 0, 1200)
	tester.Frame()
	if err := tester.Click("选择上级笔记"); err != nil {
		t.Fatalf("open parent picker in creation mode: %v", err)
	}
	tester.Frame()
	if err := tester.Click("顶层（无上级）"); err != nil {
		t.Fatalf("select 顶层（无上级） in parent picker: %v", err)
	}
	tester.Frame()
	if app.draftParent != "" {
		t.Fatalf("expected draftParent switched to empty string, got %q", app.draftParent)
	}
	if heading, _, _ := app.editorHeading(); heading != "新建笔记" {
		t.Fatalf("expected modal heading updated to 新建笔记 after switching to root, got %q", heading)
	}

	app.draftTitle = "从子笔记切换为顶层"
	app.draftBody = "切换归属后保存为顶层节点"
	app.syncSignals()
	runSaveEditorAndWait(t, app, tester)

	switchedRootID := app.selected
	lib, err = store.Read()
	if err != nil {
		t.Fatalf("read store after switch: %v", err)
	}
	if !slices.Contains(lib.Books[0].Roots, switchedRootID) {
		t.Fatalf("expected switched note %q in Roots=%v", switchedRootID, lib.Books[0].Roots)
	}

	// 5. Creation mode parent picker switching from root ("") to an existing note ("c1") saves under "c1".
	app.page = browse
	app.notify()
	tester.Frame()
	app.startAddNote()
	tester.Frame()
	tester.Scroll(ui.Point{X: 640, Y: 400}, 0, 1200)
	tester.Frame()
	if err := tester.Click("选择上级笔记"); err != nil {
		t.Fatalf("open parent picker for root->child switch: %v", err)
	}
	tester.Frame()
	if err := tester.Click("子笔记 C1"); err != nil {
		t.Fatalf("select 子笔记 C1 in creation parent picker: %v", err)
	}
	tester.Frame()
	if app.draftParent != "c1" {
		t.Fatalf("expected draftParent=c1, got %q", app.draftParent)
	}
	app.draftTitle = "挂到 C1 下"
	app.draftBody = "验证新建时可任意选择上级"
	app.syncSignals()
	runSaveEditorAndWait(t, app, tester)

	childNewID := app.selected
	if got := app.tree.notes[childNewID].ParentID; got != "c1" {
		t.Fatalf("expected ParentID=c1, got %q", got)
	}

	assertReactiveClean(t, tester)
}

func TestNoteCreationGuardsAndResponsiveToolbar(t *testing.T) {
	// 1. No notebook open: startAddNote is a no-op and palette omits cmd:new-note.
	emptyApp := &workspace{store: notebook.NewStore(t.TempDir())}
	emptyApp.startAddNote()
	if emptyApp.editing() || emptyApp.page == detail {
		t.Fatalf("expected startAddNote to no-op when no notebook is open; editMode=%v page=%v", emptyApp.editMode, emptyApp.page)
	}
	for _, it := range emptyApp.commandPaletteItems(false, &commandPaletteCache{}) {
		if it.ID == "cmd:new-note" || it.ID == "cmd:new-child-note" {
			t.Fatalf("unexpected note creation command %q when no notebook is open", it.ID)
		}
	}

	// 2. Open notebook: busy & editing disable toolbar button and guard startAddNote.
	book := notebook.Book{
		ID:        "resp-book",
		Title:     "响应式测试",
		Documents: []notebook.Document{{ID: "d1", Title: "Paper.pdf"}},
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "节点一"}},
	}

	cases := []struct {
		name  string
		w, h  float32
		touch bool
		dark  bool
	}{
		{name: "desktop-light", w: 1280, h: 800},
		{name: "desktop-dark", w: 1280, h: 800, dark: true},
		{name: "tight-tablet", w: 720, h: 600, touch: true},
		{name: "mobile-portrait", w: 390, h: 844, touch: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &workspace{
				store:        seedTestStoreWithBook(t, book),
				forceTouchUI: tc.touch,
			}
			if tc.dark {
				app.settings.Appearance = "dark"
			} else {
				app.settings.Appearance = "light"
			}
			app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
			app.mode = splitMode

			tester := ui.NewTester(app.view, tc.w, tc.h)
			tester.Frame()

			btn, ok := tester.AccessNamed("新建笔记")
			if !ok {
				t.Fatalf("expected 新建笔记 toolbar button on %s", tc.name)
			}
			if btn.Disabled {
				t.Fatalf("expected 新建笔记 toolbar button enabled when idle on %s", tc.name)
			}
			if btn.Bounds.X < 0 || btn.Bounds.X+btn.Bounds.W > tc.w+1 || btn.Bounds.Y < 0 || btn.Bounds.Y+btn.Bounds.H > tc.h+1 {
				t.Fatalf("新建笔记 button out of bounds on %s: bounds=%+v viewport=(%.0f,%.0f)", tc.name, btn.Bounds, tc.w, tc.h)
			}

			// Busy state disables creation button and guards startAddNote.
			app.busy = true
			app.notify()
			tester.Frame()
			btnBusy, ok := tester.AccessNamed("新建笔记")
			if !ok || !btnBusy.Disabled {
				t.Fatalf("expected 新建笔记 disabled while busy; ok=%v info=%+v", ok, btnBusy)
			}
			app.startAddNote()
			if app.editing() {
				t.Fatal("expected startAddNote to no-op while busy")
			}

			// Restore idle, click toolbar button, and confirm creation modal opens.
			app.busy = false
			app.notify()
			tester.Frame()
			if err := tester.Click("新建笔记"); err != nil {
				t.Fatalf("click 新建笔记 on %s: %v", tc.name, err)
			}
			tester.Frame()
			if !app.editing() || app.draftParent != "" {
				t.Fatalf("expected root creation modal open on %s; editing=%v draftParent=%q", tc.name, app.editing(), app.draftParent)
			}

			assertReactiveClean(t, tester)
		})
	}
}

func TestSingleRootLiftedMarginNoteTopLevelCreationPreservesRoot(t *testing.T) {
	book := notebook.Book{
		ID:    "mn-single-root",
		Title: "操作系统原理",
		Roots: []string{"root-card"},
		Notes: []notebook.Note{
			{ID: "root-card", Title: "操作系统原理", Children: []string{"b1", "b2"}},
			{ID: "b1", Title: "进程调度", ParentID: "root-card", Children: []string{"b1-1"}},
			{ID: "b1-1", Title: "时间片轮转", ParentID: "b1"},
			{ID: "b2", Title: "虚拟内存", ParentID: "root-card"},
		},
	}
	store := seedTestStoreWithBook(t, book)

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutCards

	if app.tree.root != "root-card" {
		t.Fatalf("precondition: expected single-root lifting with tree.root=root-card, got %q", app.tree.root)
	}
	origTopBranches := slices.Clone(app.tree.kids[app.tree.root])
	if !slices.Equal(origTopBranches, []string{"b1", "b2"}) {
		t.Fatalf("precondition: expected top branches [b1 b2], got %v", origTopBranches)
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// Create a new top-level note (draftParent == "").
	app.startAddNote()
	tester.Frame()
	if app.editMode != editNewChild || app.draftParent != "" {
		t.Fatalf("expected top-level creation mode with empty draftParent; editMode=%v draftParent=%q", app.editMode, app.draftParent)
	}
	app.draftTitle = "文件系统"
	app.draftBody = "新的一级分支"
	app.syncSignals()
	runSaveEditorAndWait(t, app, tester)

	newID := app.selected
	if newID == "" {
		t.Fatal("expected newly created note to be selected")
	}
	if app.message != "已新建笔记" {
		t.Fatalf("expected toast 已新建笔记 for top-level creation, got %q", app.message)
	}

	// Single-root lifting must remain intact, and original top-level branches must not collapse.
	if app.tree.root != "root-card" {
		t.Fatalf("expected tree.root to remain root-card, got %q", app.tree.root)
	}
	wantTopBranches := []string{"b1", "b2", newID}
	if !slices.Equal(app.tree.kids[app.tree.root], wantTopBranches) {
		t.Fatalf("expected top-level branches %v, got %v", wantTopBranches, app.tree.kids[app.tree.root])
	}
	if got := app.tree.parent[newID]; got != "root-card" {
		t.Fatalf("expected new note parent=root-card in tree, got %q", got)
	}
	if !slices.Equal(app.currentTrail(), []string{"root-card", newID}) {
		t.Fatalf("expected trail [root-card %s], got %v", newID, app.currentTrail())
	}

	// Verify store persistence keeps single root in book.Roots.
	lib, err := store.Read()
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if !slices.Equal(lib.Books[0].Roots, []string{"root-card"}) {
		t.Fatalf("expected book.Roots to remain [root-card], got %v", lib.Books[0].Roots)
	}
	var saved *notebook.Note
	for i := range lib.Books[0].Notes {
		if lib.Books[0].Notes[i].ID == newID {
			saved = &lib.Books[0].Notes[i]
			break
		}
	}
	if saved == nil || saved.ParentID != "root-card" {
		t.Fatalf("expected persisted note with ParentID=root-card, got %+v", saved)
	}

	assertReactiveClean(t, tester)
}

func TestNoteCreationBlockedByPreviewFigraAndPreferences(t *testing.T) {
	book := notebook.Book{
		ID:    "guard-book",
		Title: "守卫测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "笔记一"}},
	}
	app := &workspace{store: seedTestStoreWithBook(t, book)}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	menu := app.buildMacAppMenu()

	cases := []struct {
		name  string
		enter func()
		leave func()
	}{
		{
			name:  "image-preview",
			enter: func() { app.preview = "img.png"; app.notify() },
			leave: func() { app.preview = ""; app.notify() },
		},
		{
			name:  "figra-preview",
			enter: func() { app.figraPreview = "plot(sin(x))"; app.notify() },
			leave: func() { app.figraPreview = ""; app.notify() },
		},
		{
			name:  "preferences-open",
			enter: func() { app.preferencesOpen = true; app.notify() },
			leave: func() { app.preferencesOpen = false; app.notify() },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.enter()
			defer tc.leave()

			if !menu.newNote.Disabled {
				t.Fatalf("expected appMenu.newNote disabled during %s", tc.name)
			}

			app.startNewNote("")
			if app.editing() || app.page == detail {
				t.Fatalf("expected startNewNote to no-op during %s; editMode=%v page=%v", tc.name, app.editMode, app.page)
			}
			app.startAddNote()
			if app.editing() || app.page == detail {
				t.Fatalf("expected startAddNote to no-op during %s; editMode=%v page=%v", tc.name, app.editMode, app.page)
			}
			app.startAddChild()
			if app.editing() || app.page == detail {
				t.Fatalf("expected startAddChild to no-op during %s; editMode=%v page=%v", tc.name, app.editMode, app.page)
			}
			menu.newNote.Click(menu.newNote, nil)
			if app.editing() || app.page == detail {
				t.Fatalf("expected appMenu.newNote Click to no-op during %s; editMode=%v page=%v", tc.name, app.editMode, app.page)
			}
		})
	}

	// After leaving all overlays, menu item re-enables and startAddNote works.
	if menu.newNote.Disabled {
		t.Fatal("expected appMenu.newNote re-enabled after overlays close")
	}
	app.startAddNote()
	if !app.editing() {
		t.Fatal("expected startAddNote to open editor after overlays close")
	}
}

func TestCancelNewNoteRestoresOriginPage(t *testing.T) {
	book := notebook.Book{
		ID:    "cancel-return-book",
		Title: "取消返回测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "已有笔记"}},
	}
	app := &workspace{store: seedTestStoreWithBook(t, book)}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setNote("n1")
	app.page = browse

	// 1. Clean cancel from browse with an existing selection must return to browse (not pop up n1 detail).
	app.startAddNote()
	if app.editMode != editNewChild || app.page != detail {
		t.Fatalf("expected editor open; editMode=%v page=%v", app.editMode, app.page)
	}
	app.requestCancelEdit()
	if app.editing() || app.page != browse {
		t.Fatalf("expected clean cancel from browse to return to browse; editing=%v page=%v", app.editing(), app.page)
	}

	// 2. Dirty discard from browse with an existing selection must also return to browse.
	app.startAddNote()
	app.draftTitle = "未保存的草稿"
	app.requestCancelEdit()
	if !app.discardPrompt || !app.editing() {
		t.Fatalf("expected discard prompt for dirty draft; discardPrompt=%v editing=%v", app.discardPrompt, app.editing())
	}
	app.confirmDiscardEdit()
	if app.editing() || app.page != browse {
		t.Fatalf("expected dirty discard from browse to return to browse; editing=%v page=%v", app.editing(), app.page)
	}

	// 3. Starting child creation from detail and canceling returns to detail.
	app.page = detail
	app.startAddChild()
	if app.editMode != editNewChild || app.page != detail {
		t.Fatalf("expected child creation open from detail; editMode=%v page=%v", app.editMode, app.page)
	}
	app.requestCancelEdit()
	if app.editing() || app.page != detail {
		t.Fatalf("expected clean cancel from detail to stay on detail; editing=%v page=%v", app.editing(), app.page)
	}

	app.startAddChild()
	app.draftBody = "未保存的子笔记"
	app.requestCancelEdit()
	app.confirmDiscardEdit()
	if app.editing() || app.page != detail {
		t.Fatalf("expected dirty discard from detail to stay on detail; editing=%v page=%v", app.editing(), app.page)
	}
}
