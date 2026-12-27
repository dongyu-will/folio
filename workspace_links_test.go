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

func newLinksTestWorkspace(t *testing.T) (*workspace, *notebook.Store, chan func()) {
	t.Helper()
	storeDir := t.TempDir()
	store := notebook.NewStore(storeDir)
	p42 := int64(42)
	book := notebook.Book{
		ID:    "calc-book",
		Title: "微积分基础",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "微积分基础", Children: []string{"a", "b", "c", "d"}},
			{ID: "a", Title: "夹逼准则", Body: "若 g(x) <= f(x) <= h(x) 且同极限", Page: &p42},
			{ID: "b", Title: "单调有界准则", Body: "单调有界数列必有极限"},
			{ID: "c", Title: "重要极限 lim(sin x/x)", Body: "几何推导与等价无穷小"},
			{ID: "d", Title: "孤立笔记", Body: "没有任何关联"},
		},
	}
	rawLib, err := json.Marshal(notebook.Library{Books: []notebook.Book{book}})
	if err != nil {
		t.Fatalf("marshal seed library: %v", err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "library.json"), rawLib, 0o600); err != nil {
		t.Fatalf("write seed library.json: %v", err)
	}
	lib, err := store.Read()
	if err != nil {
		t.Fatalf("seed store.Read: %v", err)
	}
	uiQueue := make(chan func(), 32)
	app := &workspace{
		store: store,
		postUI: func(fn func()) {
			uiQueue <- fn
		},
	}
	app.setLibrary(lib, book.ID)
	return app, store, uiQueue
}

func drainLinksUIQueue(t *testing.T, q chan func(), tt *ui.Tester) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	select {
	case fn := <-q:
		fn()
	case <-deadline:
		t.Fatal("timed out waiting for async UI callback")
	}
	for {
		select {
		case fn := <-q:
			fn()
		default:
			if tt != nil {
				settleFrames(tt, 300*time.Millisecond)
			}
			return
		}
	}
}

func TestNoteTreeBacklinksAndTotalLinkCount(t *testing.T) {
	book := notebook.Book{
		ID:    "tree-links",
		Title: "图谱测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"a", "b", "c", "d"}},
			{ID: "a", Title: "A", Links: []string{"b", "c", "a", "missing", "b"}},
			{ID: "b", Title: "B", Links: []string{"a"}},
			{ID: "c", Title: "C"},
			{ID: "d", Title: "D"},
		},
	}
	tree := buildTree(book)

	if got := tree.outgoingLinks("a"); !slices.Equal(got, []string{"b", "c"}) {
		t.Fatalf("unexpected outgoingLinks(a): %v", got)
	}
	if got := tree.incomingLinks("a"); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("unexpected incomingLinks(a): %v", got)
	}
	if got := tree.incomingLinks("b"); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("unexpected incomingLinks(b): %v", got)
	}
	if got := tree.incomingLinks("c"); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("unexpected incomingLinks(c): %v", got)
	}
	// Mutual link A<->B is counted once, plus A->C = 2 unique linked notes for A.
	if got := tree.totalLinkCount("a"); got != 2 {
		t.Fatalf("totalLinkCount(a) = %d, want 2", got)
	}
	if got := tree.totalLinkCount("b"); got != 1 {
		t.Fatalf("totalLinkCount(b) = %d, want 1", got)
	}
	if got := tree.totalLinkCount("c"); got != 1 {
		t.Fatalf("totalLinkCount(c) = %d, want 1", got)
	}
	if got := tree.totalLinkCount("d"); got != 0 {
		t.Fatalf("totalLinkCount(d) = %d, want 0", got)
	}
}

func TestReaderInlineLinksBacklinksAndPersistence(t *testing.T) {
	app, store, uiQueue := newLinksTestWorkspace(t)
	app.openNote("a")
	app.notify()

	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	settleFrames(tt, 400*time.Millisecond)

	// Open inline link picker popover from detail reader.
	clickVisibleControl(t, tt, "添加关联")
	settleFrames(tt, 300*time.Millisecond)
	if !tt.HasText("单调有界准则") {
		t.Fatalf("expected link picker popover to list candidate notes; texts=%v", tt.Texts())
	}

	// Click candidate "单调有界准则" to add link a -> b.
	if err := tt.Click("单调有界准则"); err != nil {
		t.Fatalf("click link candidate: %v", err)
	}
	drainLinksUIQueue(t, uiQueue, tt)

	if !tt.HasText("关联笔记 · 1") {
		t.Fatalf("expected outgoing count header '关联笔记 · 1'; texts=%v", tt.Texts())
	}
	visibleControl(t, tt, "跳转到关联笔记 单调有界准则")

	// Verify persistence on disk.
	persisted, err := store.Book(app.bookID)
	if err != nil {
		t.Fatalf("load book from store: %v", err)
	}
	var noteA notebook.Note
	for _, n := range persisted.Notes {
		if n.ID == "a" {
			noteA = n
			break
		}
	}
	if !slices.Equal(noteA.Links, []string{"b"}) {
		t.Fatalf("expected persisted a.Links=[b], got %v", noteA.Links)
	}

	// Close popover by clicking outside or jump directly to target note B via link chip.
	// Dismiss popover first so the jump chip is unobstructed.
	tt.Key(0, ui.KeyEscape)
	settleFrames(tt, 250*time.Millisecond)

	clickVisibleControl(t, tt, "跳转到关联笔记 单调有界准则")
	settleFrames(tt, 300*time.Millisecond)
	if app.selected != "b" {
		t.Fatalf("expected navigation to note b, got %q", app.selected)
	}
	if !tt.HasText("被引用 · 1") {
		t.Fatalf("expected target note b to show '被引用 · 1'; texts=%v", tt.Texts())
	}
	// Click backlink chip on note B to jump back to note A.
	clickVisibleControl(t, tt, "跳转到引用笔记 夹逼准则")
	settleFrames(tt, 300*time.Millisecond)
	if app.selected != "a" {
		t.Fatalf("expected backlink navigation back to note a, got %q", app.selected)
	}

	// Quick unlink via × button on note A.
	clickVisibleControl(t, tt, "取消关联 单调有界准则")
	drainLinksUIQueue(t, uiQueue, tt)
	if got := app.tree.outgoingLinks("a"); len(got) != 0 {
		t.Fatalf("expected a outgoing links to be empty after unlink, got %v", got)
	}
	if got := app.tree.incomingLinks("b"); len(got) != 0 {
		t.Fatalf("expected b backlinks to be empty after unlink, got %v", got)
	}

	assertReactiveClean(t, tt)
}

func TestEditorLinksDirtyGuardAndSave(t *testing.T) {
	app, store, uiQueue := newLinksTestWorkspace(t)
	app.openNote("a")
	app.startEditNote()

	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	settleFrames(tt, 400*time.Millisecond)

	if app.editorDirty() {
		t.Fatal("expected clean editor before modifying links")
	}

	// Add link in editNote mode.
	clickVisibleControl(t, tt, "添加关联")
	settleFrames(tt, 300*time.Millisecond)
	if err := tt.Click("重要极限 lim(sin x/x)"); err != nil {
		t.Fatalf("select link in editor popover: %v", err)
	}
	settleFrames(tt, 250*time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	settleFrames(tt, 250*time.Millisecond)

	if !app.editorDirty() {
		t.Fatal("expected adding a link in editor to mark form dirty")
	}

	// Cancel should trigger discard guard.
	clickVisibleControl(t, tt, "取消")
	settleFrames(tt, 300*time.Millisecond)
	if !app.discardPrompt || !tt.HasText("有未保存的修改，确定放弃吗？") {
		t.Fatalf("expected discard guard prompt on dirty link edit; discardPrompt=%v", app.discardPrompt)
	}
	clickVisibleControl(t, tt, "继续编辑")
	settleFrames(tt, 250*time.Millisecond)

	// Save should persist the link to disk.
	clickVisibleControl(t, tt, "保存")
	drainLinksUIQueue(t, uiQueue, tt)
	if app.editing() {
		t.Fatal("expected editor to exit after save")
	}
	if got := app.tree.outgoingLinks("a"); !slices.Equal(got, []string{"c"}) {
		t.Fatalf("expected a outgoing links=[c] after editor save, got %v", got)
	}

	// Also verify editNewChild persists links.
	app.startAddChild()
	app.sigDraftTitle.Set("泰勒展开")
	app.sigDraftBody.Set("高阶无穷小展开")
	settleFrames(tt, 300*time.Millisecond)
	clickVisibleControl(t, tt, "添加关联")
	settleFrames(tt, 300*time.Millisecond)
	if err := tt.Click("单调有界准则"); err != nil {
		t.Fatalf("select link in new child popover: %v", err)
	}
	settleFrames(tt, 250*time.Millisecond)
	tt.Key(0, ui.KeyEscape)
	settleFrames(tt, 250*time.Millisecond)

	if !app.editorDirty() {
		t.Fatal("expected new child editor with link to be dirty")
	}
	clickVisibleControl(t, tt, "保存")
	drainLinksUIQueue(t, uiQueue, tt)

	newID := app.selected
	if got := app.tree.outgoingLinks(newID); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("expected new child %q outgoing links=[b], got %v", newID, got)
	}
	if !slices.Contains(app.tree.incomingLinks("b"), newID) {
		t.Fatalf("expected target note b to include new child %q in backlinks: %v", newID, app.tree.incomingLinks("b"))
	}
	persisted, err := store.Book(app.bookID)
	if err != nil {
		t.Fatalf("reload book: %v", err)
	}
	var found bool
	for _, n := range persisted.Notes {
		if n.ID == newID {
			found = true
			if !slices.Equal(n.Links, []string{"b"}) {
				t.Fatalf("expected persisted new child links=[b], got %v", n.Links)
			}
		}
	}
	if !found {
		t.Fatalf("new child %q not found in persisted book", newID)
	}
	assertReactiveClean(t, tt)
}

func TestMindmapAndOutlineLinkBadgesAndResponsiveMatrix(t *testing.T) {
	app, store, _ := newLinksTestWorkspace(t)
	if _, err := store.AddNoteLink(app.bookID, "a", "b"); err != nil {
		t.Fatalf("seed link a->b: %v", err)
	}
	book, err := store.AddNoteLink(app.bookID, "a", "c")
	if err != nil {
		t.Fatalf("seed link a->c: %v", err)
	}
	app.replaceBook(book)
	app.notify()

	// 1. Desktop mindmap shows link badges on linked cards (a has 2, b has 1, c has 1) and omits on unlinked card d.
	tt := ui.NewTester(app.view, 1280, 800)
	settleFrames(tt, 400*time.Millisecond)
	if !tt.HasText("2") || !tt.HasText("1") {
		t.Fatalf("expected mindmap cards to render link badge counts 2 and 1; texts=%v", tt.Texts())
	}
	assertReactiveClean(t, tt)

	// 2. Switch to outline mode and verify outline row link badges.
	app.settings.GraphLayout = "outline"
	app.notify()
	settleFrames(tt, 400*time.Millisecond)
	if !tt.HasText("2") || !tt.HasText("1") {
		t.Fatalf("expected outline rows to render link badge counts 2 and 1; texts=%v", tt.Texts())
	}
	assertReactiveClean(t, tt)
	tt.Close()

	// 3. Narrow portrait mobile + dark theme + short landscape reader modal checks.
	viewports := []struct {
		name  string
		w, h  float32
		touch bool
		theme string
	}{
		{name: "mobile-portrait-light", w: 360, h: 844, touch: true, theme: "light"},
		{name: "mobile-landscape-dark", w: 568, h: 320, touch: true, theme: "dark"},
	}
	for _, vp := range viewports {
		t.Run(vp.name, func(t *testing.T) {
			vapp, vstore, _ := newLinksTestWorkspace(t)
			if _, err := vstore.AddNoteLink(vapp.bookID, "a", "b"); err != nil {
				t.Fatalf("seed link a->b: %v", err)
			}
			vbook, err := vstore.AddNoteLink(vapp.bookID, "a", "c")
			if err != nil {
				t.Fatalf("seed link a->c: %v", err)
			}
			vapp.replaceBook(vbook)
			vapp.forceTouchUI = vp.touch
			vapp.settings.Appearance = vp.theme
			vapp.settings.GraphLayout = "outline"
			vapp.openNote("a")
			vapp.notify()

			vtt := ui.NewTester(vapp.view, vp.w, vp.h)
			defer vtt.Close()
			settleMobileOverlay(vtt)
			if !vtt.HasText("关联笔记 · 2") {
				t.Fatalf("%s: expected reader to show '关联笔记 · 2'", vp.name)
			}
			if vp.h < 400 {
				vtt.Scroll(ui.Point{X: vp.w / 2, Y: vp.h * 0.75}, 0, 160)
				settleFrames(vtt, 300*time.Millisecond)
			}
			btn := visibleControl(t, vtt, "添加关联")
			if btn.Bounds.X < 0 || btn.Bounds.X+btn.Bounds.W > vp.w+1 {
				t.Fatalf("%s: '添加关联' button overflowed viewport width %.0f: %+v", vp.name, vp.w, btn.Bounds)
			}
			clickVisibleControl(t, vtt, "添加关联")
			assertReactiveClean(t, vtt)
		})
	}
}
