package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func seedRenameTestBook(t *testing.T, store *notebook.Store, filename string) (notebook.Library, string) {
	t.Helper()
	tmpPDF := filepath.Join(t.TempDir(), filename)
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n% "+filename+"\n%%EOF\n"), 0600); err != nil {
		t.Fatalf("write sample pdf %s: %v", filename, err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatalf("import sample pdf %s: %v", filename, err)
	}
	return res.Library, res.BookID
}

func drainSingleUITask(t *testing.T, uiCh <-chan func(), label string) {
	t.Helper()
	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func assertNoReactiveViolations(t *testing.T, tester *ui.Tester, ctx string) {
	t.Helper()
	if got := tester.Untracked(); len(got) > 0 {
		t.Fatalf("%s: unexpected untracked signal reads: %v", ctx, got)
	}
	if got := tester.OwnedWrites(); len(got) > 0 {
		t.Fatalf("%s: unexpected owned signal writes: %v", ctx, got)
	}
	if got := tester.StaticEffects(); len(got) > 0 {
		t.Fatalf("%s: unexpected static effects: %v", ctx, got)
	}
}

func TestBookSettingsInlineRenameAndValidation(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	uiCh := make(chan func(), 8)
	app.postUI = func(fn func()) { uiCh <- fn }
	t.Cleanup(func() { _ = app.flushPendingWrites() })

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()

	// Empty workspace keeps 笔记本管理 and 笔记本名称 hidden.
	app.openPreferences()
	tester.Frame()
	if tester.HasText("笔记本管理") || tester.HasText("笔记本名称") {
		t.Fatalf("empty workspace should hide 笔记本管理 and 笔记本名称; texts=%v", tester.Texts())
	}
	app.preferencesOpen = false

	// Seed two notebooks so we can test renaming and resync on book switch.
	_, book1ID := seedRenameTestBook(t, store, "线性代数.pdf")
	lib, book2ID := seedRenameTestBook(t, store, "概率论.pdf")
	app.setLibrary(lib, book1ID)
	drainSingleUITask(t, uiCh, "initial loadDrawing")
	app.openPreferencesAtBook()
	tester.Frame()

	if !tester.HasText("笔记本管理") || !tester.HasText("笔记本名称") || !tester.HasText("保存") {
		t.Fatalf("expected 笔记本管理 rename controls in settings; texts=%v", tester.Texts())
	}
	if app.settingsBookHandled != app.settingsBookReq || app.settingsBookReq == 0 {
		t.Fatalf("expected settingsBookReq to be handled: req=%d handled=%d", app.settingsBookReq, app.settingsBookHandled)
	}

	// Unchanged title: clicking 保存 should not trigger renameBook.
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click unchanged 保存: %v", err)
	}
	select {
	case <-uiCh:
		t.Fatal("unchanged title must not trigger renameBook")
	default:
	}

	// Whitespace-only title: 保存 stays disabled and submit does not trigger renameBook.
	if err := tester.Click("笔记本名称"); err != nil {
		t.Fatalf("focus 笔记本名称 input: %v", err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("   ")
	tester.Frame()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click disabled 保存: %v", err)
	}
	tester.Key(0, ui.KeyEnter)
	select {
	case <-uiCh:
		t.Fatal("whitespace-only title must not trigger renameBook")
	default:
	}

	// Valid new title via 保存 button persists and shows toast.
	if err := tester.Click("笔记本名称"); err != nil {
		t.Fatalf("focus 笔记本名称 input for rename: %v", err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("  高等数学笔记  ")
	tester.Frame()
	if err := tester.Click("保存"); err != nil {
		t.Fatalf("click 保存: %v", err)
	}
	drainSingleUITask(t, uiCh, "settings renameBook")
	tester.Frame()

	if app.tree.book.Title != "高等数学笔记" {
		t.Fatalf("expected book title 高等数学笔记, got %q", app.tree.book.Title)
	}
	if app.message != "已重命名笔记本" || app.messageError {
		t.Fatalf("expected success toast 已重命名笔记本, got msg=%q err=%v", app.message, app.messageError)
	}
	loaded, err := store.Read()
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	var persisted string
	for _, b := range loaded.Books {
		if b.ID == book1ID {
			persisted = b.Title
		}
	}
	if persisted != "高等数学笔记" {
		t.Fatalf("expected persisted title 高等数学笔记, got %q", persisted)
	}

	// Switching books via setLibrary resyncs the input signal to the newly selected book.
	app.setLibrary(loaded, book2ID)
	drainSingleUITask(t, uiCh, "switch book loadDrawing")
	app.notify()
	tester.Frame()
	if !tester.HasText("概率论") {
		t.Fatalf("expected resynced title 概率论 after switching books; texts=%v", tester.Texts())
	}

	// Renaming via Enter submit on the input also works.
	if err := tester.Click("笔记本名称"); err != nil {
		t.Fatalf("focus 笔记本名称 for second book: %v", err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("概率与数理统计")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	drainSingleUITask(t, uiCh, "settings Enter renameBook")
	tester.Frame()
	if app.tree.book.Title != "概率与数理统计" {
		t.Fatalf("expected second book title 概率与数理统计, got %q", app.tree.book.Title)
	}

	assertNoReactiveViolations(t, tester, "TestBookSettingsInlineRenameAndValidation")
}

func TestToolbarTitleOmitsSettingsPencilButtonAndPreservesScopedHeading(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	book := notebook.Book{
		ID:    "toolbar-book",
		Title: "高等数学笔记",
		Roots: []string{"ch1"},
		Notes: []notebook.Note{
			{ID: "ch1", Title: "第一章", Children: []string{"n1"}},
			{ID: "n1", Title: "极限定义"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = canvasMode

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()
	tester.Frame()

	// Unscoped toolbar shows the book title EditableText without a redundant settings pencil button.
	if !tester.HasText("高等数学笔记") {
		t.Fatalf("expected book title 高等数学笔记 in toolbar; texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("重命名笔记本"); ok {
		t.Fatal("toolbar should not render a separate 重命名笔记本 button next to EditableText")
	}

	// Scoping canvas to a branch still switches toolbar title to the static branch heading.
	app.selectScope("ch1")
	app.notify()
	tester.Frame()
	if !tester.HasText("第一章") {
		t.Fatalf("expected scoped branch heading 第一章 in toolbar; texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("重命名笔记本"); ok {
		t.Fatal("scoped canvas view should not render 重命名笔记本 button")
	}

	assertNoReactiveViolations(t, tester, "TestToolbarTitleOmitsSettingsPencilButtonAndPreservesScopedHeading")
}

func TestOpenPreferencesAtBookBlockedInEditingAndPreviewStates(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*workspace)
	}{
		{
			name:  "editing",
			setup: func(a *workspace) { a.editMode = editNote },
		},
		{
			name:  "image-preview",
			setup: func(a *workspace) { a.preview = "img-1" },
		},
		{
			name:  "figra-preview",
			setup: func(a *workspace) { a.figraPreview = "figra-1" },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &workspace{store: notebook.NewStore(t.TempDir())}
			book := notebook.Book{
				ID:    "guard-book",
				Title: "高等数学笔记",
				Roots: []string{"n1"},
				Notes: []notebook.Note{{ID: "n1", Title: "第一章"}},
			}
			app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
			tc.setup(app)

			app.openPreferencesAtBook()
			if app.preferencesOpen {
				t.Fatalf("%s: openPreferencesAtBook must not open Settings", tc.name)
			}
			if app.settingsBookReq != 0 {
				t.Fatalf("%s: openPreferencesAtBook must not increment settingsBookReq, got %d", tc.name, app.settingsBookReq)
			}
		})
	}
}

func TestBookRenameResponsiveAndThemeMatrix(t *testing.T) {
	cases := []struct {
		name       string
		w, h       float32
		touch      bool
		appearance string
	}{
		{name: "desktop-light", w: 1280, h: 800, touch: false, appearance: "light"},
		{name: "desktop-dark", w: 1280, h: 800, touch: false, appearance: "dark"},
		{name: "mobile-360-light", w: 360, h: 844, touch: true, appearance: "light"},
		{name: "mobile-390-dark", w: 390, h: 844, touch: true, appearance: "dark"},
		{name: "landscape-568-touch", w: 568, h: 320, touch: true, appearance: "light"},
		{name: "landscape-640-touch", w: 640, h: 360, touch: true, appearance: "dark"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &workspace{
				store:        notebook.NewStore(t.TempDir()),
				forceTouchUI: tc.touch,
			}
			app.settings.Appearance = tc.appearance
			book := notebook.Book{
				ID:    "resp-book",
				Title: "高等数学与线性代数综合笔记",
				Roots: []string{"n1"},
				Notes: []notebook.Note{{ID: "n1", Title: "第一章"}},
			}
			app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

			tester := ui.NewTester(app.view, tc.w, tc.h)
			defer tester.Close()

			app.openPreferencesAtBook()
			tester.Frame()

			for _, label := range []string{"笔记本名称", "保存"} {
				box, ok := tester.Find(label)
				if !ok {
					t.Fatalf("%s: missing %q in settings; texts=%v", tc.name, label, tester.Texts())
				}
				if box.W <= 0 || box.H <= 0 {
					t.Fatalf("%s: %q has non-positive size %+v", tc.name, label, box)
				}
				if box.X < 0 || box.X+box.W > tc.w+1 {
					t.Fatalf("%s: %q overflows viewport width %.0f: %+v", tc.name, label, tc.w, box)
				}
			}
			assertNoReactiveViolations(t, tester, tc.name)
		})
	}
}
