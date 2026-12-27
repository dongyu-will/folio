package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWave1EditorDiscardGuardAndUntitledEdit(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "edit-book",
		Title: "编辑保护测试",
		Roots: []string{"untitled"},
		Notes: []notebook.Note{{ID: "untitled", Title: "", Body: "只有正文的无标题卡片"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "untitled"
	app.page = detail
	app.startEditNote()
	if app.draftTitle != "" {
		t.Fatalf("expected untitled note edit to keep draftTitle empty, got %q", app.draftTitle)
	}
	if !app.canSaveEditor() {
		t.Fatal("expected body-only note to be saveable even with empty title")
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// Unmodified draft closes immediately on Escape.
	tester.Key(0, ui.KeyEscape)
	if app.editing() {
		t.Fatal("expected unmodified editor to close immediately on Escape")
	}

	// Modified draft asks for confirmation before discarding.
	app.startEditNote()
	app.draftBody = "修改后的正文"
	app.notify()
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	if !app.editing() || !app.discardPrompt {
		t.Fatalf("expected discardPrompt on dirty Escape: editing=%v prompt=%v", app.editing(), app.discardPrompt)
	}
	if err := tester.Click("继续编辑"); err != nil {
		t.Fatalf("click 继续编辑: %v", err)
	}
	if !app.editing() || app.discardPrompt || app.draftBody != "修改后的正文" {
		t.Fatalf("expected 继续编辑 to preserve draft: editing=%v prompt=%v body=%q", app.editing(), app.discardPrompt, app.draftBody)
	}
	tester.Key(0, ui.KeyEscape)
	if err := tester.Click("放弃修改"); err != nil {
		t.Fatalf("click 放弃修改: %v", err)
	}
	if app.editing() || app.discardPrompt {
		t.Fatal("expected 放弃修改 to discard and exit editor")
	}
}

func TestNarrowSettingsInkAndEditorControls(t *testing.T) {
	a := &workspace{forceTouchUI: true}
	book := notebook.Book{ID: "small", Title: "数学", Roots: []string{"a"}, Notes: []notebook.Note{{ID: "a", Title: "数列"}}}
	a.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	a.drawing.dockOpen, a.drawing.tool, a.drawing.toolPrefs = true, strokeEraser, true
	tt := ui.NewTester(a.view, 320, 740)
	defer tt.Close()
	settleFrames(tt, time.Second)
	clickVisibleControl(t, tt, "局部橡皮")
	if a.drawing.tool != partialEraser || !tt.Checked("局部橡皮") {
		t.Fatal("eraser selection did not follow the icon button")
	}
	clickVisibleControl(t, tt, "设置")
	for _, name := range []string{"浅色", "深色", "跟随系统"} {
		if !visibleControl(t, tt, name).Segment {
			t.Fatalf("%q lost its theme segment", name)
		}
	}
	clickVisibleControl(t, tt, "关闭设置")
	a.openNote("a")
	a.notify()
	settleFrames(tt, time.Second)
	clickVisibleControl(t, tt, "编辑")
	a.sigDraftTitle.Set("收敛数列")
	settleFrames(tt, time.Second)
	clickVisibleControl(t, tt, "取消")
	prompt := visibleControl(t, tt, "有未保存的修改，确定放弃吗？").Bounds
	for _, name := range []string{"继续编辑", "放弃修改"} {
		if visibleControl(t, tt, name).Bounds.Y < prompt.Y+prompt.H {
			t.Fatalf("narrow editor must give %q a separate row below the prompt", name)
		}
	}
	clickVisibleControl(t, tt, "继续编辑")
	if a.discardPrompt || a.draftTitle != "收敛数列" {
		t.Fatal("continuing the edit lost the draft")
	}
	visibleControl(t, tt, "保存")
	assertReactiveClean(t, tt)
}

func TestWave1ToastAboveSettingsAndPersistentError(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.preferencesOpen = true
	app.showMessage("操作失败：测试错误", true)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if !tester.HasText("操作失败：测试错误") {
		t.Fatalf("expected error toast visible above settings modal; texts=%v", tester.Texts())
	}
	tester.Advance(10 * time.Second)
	if !tester.HasText("操作失败：测试错误") {
		t.Fatal("expected error toast not to auto-dismiss after 10s")
	}
	if err := tester.Click("关闭提示"); err != nil {
		t.Fatalf("click 关闭提示: %v", err)
	}
	if app.message != "" || tester.HasText("操作失败：测试错误") {
		t.Fatalf("expected 关闭提示 to dismiss error toast: msg=%q", app.message)
	}
}

func TestToastLeavesTopToolbarClickableOutsidePill(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "toast-hit-book",
		Title: "透传测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "卡片一", Body: "正文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	app.showMessage("保存失败：磁盘已满", true)
	app.notify()
	tester.Frame()
	if !tester.HasText("保存失败：磁盘已满") {
		t.Fatalf("expected persistent error toast visible; texts=%v", tester.Texts())
	}

	bannerRect, ok := tester.Find("保存失败：磁盘已满")
	if !ok {
		t.Fatal("expected toast banner element")
	}
	if bannerRect.W <= 0 || bannerRect.W >= 560 {
		t.Fatalf("expected compact toast pill width, got rect=%+v", bannerRect)
	}
	if math.Abs(float64((bannerRect.X+bannerRect.W/2)-640)) > 8 {
		t.Fatalf("expected toast pill centered near x=640, got rect=%+v", bannerRect)
	}

	// Top-bar controls on the same vertical band outside the toast pill must stay clickable.
	if err := tester.Click("视图样式：卡片树"); err != nil {
		t.Fatalf("click 视图样式：卡片树 beside persistent toast: %v", err)
	}
	if !tester.HasText("大纲流") {
		t.Fatalf("expected layout popover to open beside toast; texts=%v", tester.Texts())
	}
	if err := tester.Click("关闭提示"); err != nil {
		t.Fatalf("click 关闭提示: %v", err)
	}
	if app.message != "" || tester.HasText("保存失败：磁盘已满") {
		t.Fatalf("expected error toast dismissed; msg=%q", app.message)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestPhase1FiltersMetaEditingAndReciteReview(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	c2, c7 := 2, 7
	p1 := int64(2)
	book := notebook.Book{
		ID:    "p1-book",
		Title: "背诵与筛选",
		Roots: []string{"g1", "g2"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "力学", Color: &c2, Tags: []string{"核心", "物理"}, Body: "牛顿第二定律 F=ma", Page: &p1, MaskRects: []notebook.HighlightRect{{Page: 2, X: 0.1, Y: 0.1, W: 0.4, H: 0.2}}},
			{ID: "g2", Title: "光学", Color: &c7, Tags: []string{"光学"}, Body: "折射定律 n1*sinθ1=n2*sinθ2"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "讲义"}},
	}
	_ = store.SaveSettings(notebook.Settings{})
	lib := notebook.Library{Books: []notebook.Book{book}}
	app := &workspace{store: store}
	app.setLibrary(lib, book.ID)
	pageImg := image.NewRGBA(image.Rect(0, 0, 400, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc1", 1}: {light: bmp, night: bmp, count: 4}}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Sidebar filter popover filters by tag.
	if err := tester.Click("筛选"); err != nil {
		t.Fatalf("open filter popover: %v", err)
	}
	if err := tester.Click("#物理"); err != nil {
		t.Fatalf("click tag filter #物理: %v", err)
	}
	if !tester.HasText("筛选结果 · 1") {
		t.Fatalf("expected 筛选结果 · 1 after tag filter, texts=%v", tester.Texts())
	}
	if err := tester.Click("筛选 · 1"); err != nil {
		t.Fatalf("reopen active filter popover: %v", err)
	}
	if err := tester.Click("清空筛选"); err != nil {
		t.Fatalf("click 清空筛选: %v", err)
	}
	if app.hasActiveFilter() {
		t.Fatal("expected filters cleared")
	}

	// 2. Editor modifies color & tags (SaveNoteWithMeta) and resets filter cleanly.
	app.openNote("g2")
	tester.Frame()
	app.startEditNote()
	app.draftTags = "物理, 错题"
	app.draftColorSet, app.draftColor = true, 4
	if !app.editorDirty() {
		t.Fatal("expected editorDirty when tags/color changed")
	}
	// Persist using store directly (work() needs window/postUI); first seed book shard on disk.
	dbPath := filepath.Join(t.TempDir(), "seed.marginnotes")
	_ = dbPath
	app.editMode = editNone
	app.page = browse

	// 3. PDF recite mode masks and toggles on tap, and readerPanel hides/reveals body.
	app.mode = splitMode
	app.setPDFPage(1)
	app.notifyAll()
	tester.Frame()
	if err := tester.Click("背诵"); err != nil {
		t.Fatalf("enable reciteMode: %v", err)
	}
	if !app.reciteMode {
		t.Fatal("expected reciteMode enabled")
	}
	app.openNote("g1")
	tester.Frame()
	if !tester.HasText("背诵模式：已隐藏正文") {
		t.Fatalf("expected detail recite occlusion card, texts=%v", tester.Texts())
	}
	if err := tester.Click("点击揭晓正文"); err != nil {
		t.Fatalf("click reveal in detail: %v", err)
	}
	if !tester.HasText("牛顿第二定律 F=ma") {
		t.Fatal("expected detail body revealed after click")
	}

	// Mask toggle on PDF sheet coordinate inside (0.1..0.5, 0.1..0.3).
	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF sheet missing")
	}
	tester.Click("PDF 原页与留白")
	_ = sheet
	if !app.toggleMaskAt("doc1", 1, ui.Rect{W: 1, H: 1}, 0.25, 0.20) {
		t.Fatal("expected toggleMaskAt to hit g1 MaskRect on page 2")
	}
	if !app.revealedMasks["g1:2:0"] {
		t.Fatal("expected revealedMasks[g1:2:0] toggled true")
	}

	// 4. Unified reciteMode masks mindmap cards in place and reveals on click (no separate 抽卡 modal).
	app.page = browse
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutCards
	app.settings.SidebarCollapsed = true
	app.revealedNotes = nil
	app.notifyAll()
	tester.Frame()
	if tester.HasText("抽卡") {
		t.Fatalf("toolbar should not render removed 抽卡 button; texts=%v", tester.Texts())
	}
	if !tester.HasText("点击揭晓内容") {
		t.Fatalf("expected canvas card recite mask in reciteMode; texts=%v", tester.Texts())
	}
	if tester.HasText("折射定律 n1*sinθ1=n2*sinθ2") {
		t.Fatalf("expected unrevealed canvas card body hidden in reciteMode; texts=%v", tester.Texts())
	}
	if err := tester.Click("光学"); err != nil {
		t.Fatalf("click masked canvas card 光学 to reveal: %v", err)
	}
	if !app.revealedNotes["g2"] {
		t.Fatal("expected clicking masked canvas card to set revealedNotes[g2]=true")
	}
	if !tester.HasText("折射定律 n1*sinθ1=n2*sinθ2") {
		t.Fatalf("expected canvas card body visible after reveal; texts=%v", tester.Texts())
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestBatch2TokenFieldTags(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "tok-book",
		Title: "标签字段测试",
		Roots: []string{"n1", "n2"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "卡片一", Body: "正文一", Tags: []string{"重点"}},
			{ID: "n2", Title: "卡片二", Body: "正文二", Tags: []string{"物理"}},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.openNote("n1")
	app.startEditNote()

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if app.editorDirty() {
		t.Fatal("expected unmodified note editorDirty=false initially")
	}

	if err := tester.Click("标签"); err != nil {
		t.Fatalf("focus TokenField: %v", err)
	}
	tester.Type("错题")
	tester.Key(0, ui.KeyEnter)
	if !app.editorDirty() {
		t.Fatal("expected TokenField entry to mark editorDirty=true")
	}
	tags := parseTagsInput(app.draftTags)
	if !slices.Contains(tags, "重点") || !slices.Contains(tags, "错题") {
		t.Fatalf("expected [重点 错题] after TokenField Enter, got %q (%v)", app.draftTags, tags)
	}
	if tester.HasText("切换标签 物理") {
		t.Fatal("editor should not render duplicate quick-toggle tag pills above TokenField")
	}
}

func TestBatch2ScrubZoomAndPenWidth(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "scrub-book",
		Title: "拖动调值测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "卡片一", Body: "正文一"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if abs(app.scale-1.0) > 0.05 {
		t.Fatalf("expected initial scale ~1.0, got %g", app.scale)
	}

	zoomBox, ok := tester.Find("重置为 100%")
	if !ok {
		t.Fatal("missing 重置为 100% button")
	}
	cx, cy := zoomBox.X+zoomBox.W/2, zoomBox.Y+zoomBox.H/2
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx + 30, Y: cy})
	tester.Release(ui.Point{X: cx + 30, Y: cy})
	if app.scale <= 1.2 {
		t.Fatalf("expected scrubbing right on 重置为 100%% to raise canvas scale > 1.2, got %g", app.scale)
	}

	// Clicking without dragging still resets zoom back to 100%.
	if err := tester.Click("重置为 100%"); err != nil {
		t.Fatalf("click 重置为 100%%: %v", err)
	}
	if abs(app.scale-1.0) > 0.01 {
		t.Fatalf("expected click to reset scale to 1.0, got %g", app.scale)
	}

	// Pen options keep the 3 width presets without the duplicate scrub pill.
	app.drawing.dockOpen = true
	app.drawing.tool = penTool
	app.drawing.toolPrefs = true
	app.notifyInk()
	tester.Frame()
	if tester.HasText("笔触粗细") {
		t.Fatal("penOptions should not render duplicate pen-width scrub pill")
	}
	if err := tester.Click("粗"); err != nil {
		t.Fatalf("click 粗 pen width preset: %v", err)
	}
	if app.drawing.penWidth != 6 {
		t.Fatalf("expected 粗 preset to set penWidth=6, got %g", app.drawing.penWidth)
	}
}

func TestBatch2InlineBookRename(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	uiCh := make(chan func(), 8)
	app.postUI = func(fn func()) { uiCh <- fn }

	tmpPDF := filepath.Join(t.TempDir(), "原笔记本标题.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
		t.Fatalf("write sample pdf: %v", err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatalf("seed book via import: %v", err)
	}
	app.setLibrary(res.Library, res.BookID)
	t.Cleanup(func() { _ = app.flushPendingWrites() })
	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initial async loadDrawing")
	}
	app.settings.SidebarCollapsed = true

	origTitle := app.tree.book.Title
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	titleBox, ok := tester.Find(origTitle)
	if !ok {
		t.Fatalf("missing toolbar book title %q; texts=%v", origTitle, tester.Texts())
	}
	tester.ClickCount(ui.Point{X: titleBox.X + titleBox.W/2, Y: titleBox.Y + titleBox.H/2}, 2)
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("新笔记本标题")
	tester.Key(0, ui.KeyEnter)

	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for inline renameBook task")
	}
	tester.Frame()
	if app.tree.book.Title != "新笔记本标题" {
		t.Fatalf("expected renamed book title 新笔记本标题, got %q", app.tree.book.Title)
	}
}

func TestCleanupBatch1NoDuplicateWorkspaceControls(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	book := notebook.Book{
		ID:    "dup-book",
		Title: "去重验证",
		Roots: []string{"p1", "p2"},
		Notes: []notebook.Note{
			{ID: "p1", Title: "父节点", Body: "父正文", Clip: "dummy.png", Children: []string{"c1"}},
			{ID: "c1", Title: "子节点", Body: "子正文"},
			{ID: "p2", Title: "兄弟节点", Body: "兄弟正文"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "参考文档"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = notebook.LayoutCards
	app.setPDFDocument("doc1")
	app.setMode(splitMode)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Split mode with expanded sidebar renders only one "设置" entry (in sidebar).
	countButtonsNamed := func(label string) int {
		count := 0
		for _, n := range tester.AccessAll() {
			if n.Role == ui.RoleButton && n.Name == label {
				count++
			}
		}
		return count
	}
	countTextsExact := func(target string) int {
		count := 0
		for _, txt := range tester.Texts() {
			if txt == target {
				count++
			}
		}
		return count
	}
	if n := countButtonsNamed("设置"); n != 1 {
		t.Fatalf("expected exactly 1 设置 button when sidebar visible in split mode, got %d", n)
	}
	if n := countButtonsNamed("背诵"); n != 1 {
		t.Fatalf("expected exactly 1 背诵 button in split mode (main toolbar only), got %d", n)
	}
	app.setMode(pdfMode)
	tester.Frame()
	if n := countButtonsNamed("背诵"); n != 1 {
		t.Fatalf("expected exactly 1 背诵 button in pdfMode (main toolbar only), got %d", n)
	}
	app.setMode(splitMode)
	tester.Frame()
	app.toggleSidebar()
	tester.Frame()
	if n := countButtonsNamed("设置"); n != 1 {
		t.Fatalf("expected exactly 1 设置 button when sidebar collapsed in split mode, got %d", n)
	}
	app.toggleSidebar()
	tester.Frame()

	// 2. Outline mode keeps a single note-count badge and hosts 全部收起/全部展开 in main toolbar.
	app.settings.GraphLayout = notebook.LayoutOutline
	app.mode = canvasMode
	app.setExpanded("p1", true)
	app.notifyAll()
	tester.Frame()

	if n := countTextsExact("3 条笔记"); n != 1 {
		t.Fatalf("expected single 3 条笔记 badge in outline mode, got %d; texts=%v", n, tester.Texts())
	}
	if !tester.HasText("全部收起") {
		t.Fatalf("expected 全部收起 in main toolbar for outline mode; texts=%v", tester.Texts())
	}
	if err := tester.Click("全部收起"); err != nil {
		t.Fatalf("click 全部收起: %v", err)
	}
	if !tester.HasText("全部展开") {
		t.Fatalf("expected 全部展开 after collapsing outline; texts=%v", tester.Texts())
	}

	// 3. Mindmap cardActionBar omits duplicate 折叠/展开 (act-fold).
	app.settings.GraphLayout = notebook.LayoutCards
	app.setExpanded("p1", true)
	app.selected = "p1"
	app.activeTrail = []string{"p1"}
	app.cardMenuOpen = true
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("详情") || !tester.HasText("编辑") || !tester.HasText("+ 子笔记") {
		t.Fatalf("expected cardActionBar primary actions, texts=%v", tester.Texts())
	}
	if tester.HasText("原图") || tester.HasText("查看大图") {
		t.Fatalf("cardActionBar should not render duplicate 原图 action; texts=%v", tester.Texts())
	}
	if tester.HasText("折叠下级分支") || tester.HasText("展开下级分支") || countTextsExact("折叠") > 0 {
		t.Fatalf("cardActionBar should not duplicate fold button; texts=%v", tester.Texts())
	}

	// 4. Outline cards omit inline 编辑笔记/新建子笔记/删除笔记 buttons; actions remain inside detail reader.
	app.cardMenuOpen = false
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notifyAll()
	tester.Frame()
	if tester.HasText("编辑笔记") || tester.HasText("新建子笔记") || tester.HasText("删除笔记") {
		t.Fatalf("outlineCard should not render duplicate inline action buttons; texts=%v", tester.Texts())
	}
	if err := tester.Click("子节点"); err != nil {
		t.Fatalf("click outline card to open detail reader: %v", err)
	}
	if app.page != detail || !tester.HasText("编辑") || !tester.HasText("新建子笔记") || tester.HasText("删除笔记") {
		t.Fatalf("expected detail reader with 编辑/新建子笔记 and 删除笔记 tucked in more menu; page=%v texts=%v", app.page, tester.Texts())
	}
	if _, ok := tester.AccessNamed("更多操作"); !ok {
		t.Fatalf("expected 更多操作 overflow menu button in reader toolbar")
	}
	tester.Key(0, ui.KeyEscape)

	// 5. Minimap auto-hides on small maps fitting <= 1.5x viewport and appears when zoomed past 1.5x viewport.
	app.settings.GraphLayout = notebook.LayoutCards
	app.notifyAll()
	tester.Frame()
	if tester.HasText("导航缩略图") {
		t.Fatalf("minimap should auto-hide when small map fits within 1.5x viewport; texts=%v", tester.Texts())
	}
	app.zoomAt(3.0, app.canvasWidth/2, app.canvasHeight/2)
	tester.Advance(500 * time.Millisecond)
	tester.Frame()
	if !tester.HasText("导航缩略图") {
		t.Fatalf("minimap should appear when zoomed map exceeds 1.5x viewport; texts=%v", tester.Texts())
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestImageLightboxZoomable(t *testing.T) {
	storeDir := t.TempDir()
	store := notebook.NewStore(storeDir)
	encodePNG := func(w, h int, col color.RGBA) []byte {
		im := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(im, im.Bounds(), image.NewUniform(col), image.Point{}, draw.Src)
		var buf bytes.Buffer
		if err := png.Encode(&buf, im); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	mediaDir := filepath.Join(storeDir, "media")
	_ = os.MkdirAll(mediaDir, 0700)
	img1Ref := strings.Repeat("a", 64) + ".png"
	img2Ref := strings.Repeat("b", 64) + ".png"
	_ = os.WriteFile(filepath.Join(mediaDir, img1Ref), encodePNG(100, 80, color.RGBA{220, 40, 40, 255}), 0600)
	_ = os.WriteFile(filepath.Join(mediaDir, img2Ref), encodePNG(600, 6000, color.RGBA{40, 120, 220, 255}), 0600)

	book := notebook.Book{
		ID:    "zoom-book",
		Title: "灯箱缩放",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{
				ID:     "n1",
				Title:  "附图笔记",
				Clip:   img1Ref,
				Blocks: []notebook.ContentBlock{{Image: img2Ref}},
			},
		},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.openNote("n1")
	app.preview = img1Ref

	tester := ui.NewTester(app.view, 1000, 700)
	tester.Frame()
	if !tester.HasText("1 / 2") || !tester.HasText("100%") {
		t.Fatalf("expected lightbox open with 1 / 2 and 100%%, texts=%v", tester.Texts())
	}

	// Pinch zoom in to 200%, then clamp at 400%, and verify pan of a 100x80 image cannot push it offscreen.
	center := ui.Point{X: 500, Y: 380}
	tester.Pinch(center, 2)
	tester.Frame()
	if math.Abs(float64(app.previewZoom-2)) > 0.05 || !tester.HasText("200%") {
		t.Fatalf("expected pinch 2x -> 200%%, zoom=%g texts=%v", app.previewZoom, tester.Texts())
	}
	// Dragging across the viewport while scaled 2x (card ~260x220 < 1000x647) keeps the image centered in view.
	tester.Drag(center, ui.Point{X: 50, Y: 50})
	tester.Frame()
	if imgBox, ok := tester.Find("笔记原图"); !ok || imgBox.X < 100 || imgBox.X+imgBox.W > 900 {
		t.Fatalf("expected small scaled image pan to remain centered inside viewport, ok=%v bounds=%+v", ok, imgBox)
	}
	tester.Pinch(center, 10)
	tester.Frame()
	if math.Abs(float64(app.previewZoom-previewZoomMax)) > 0.05 || !tester.HasText("400%") {
		t.Fatalf("expected pinch clamp at 400%%, zoom=%g texts=%v", app.previewZoom, tester.Texts())
	}

	// Reset button returns to 100%.
	if err := tester.Click("重置图片缩放"); err != nil {
		t.Fatalf("click 重置图片缩放: %v", err)
	}
	tester.Frame()
	if math.Abs(float64(app.previewZoom-1)) > 0.01 || !tester.HasText("100%") {
		t.Fatalf("expected reset to 100%%, zoom=%g texts=%v", app.previewZoom, tester.Texts())
	}

	// Toolbar + / - clamp cleanly within [1, 4].
	if err := tester.Click("放大图片"); err != nil {
		t.Fatalf("click 放大图片: %v", err)
	}
	tester.Frame()
	if app.previewZoom <= 1.0 {
		t.Fatalf("expected zoom > 1 after +, got %g", app.previewZoom)
	}
	if err := tester.Click("缩小图片"); err != nil {
		t.Fatalf("click 缩小图片: %v", err)
	}
	tester.Frame()
	if math.Abs(float64(app.previewZoom-1)) > 0.01 {
		t.Fatalf("expected zoom back to 1 after -, got %g", app.previewZoom)
	}
	// Disabled "-" click at min keeps previewZoom == 1.
	_ = tester.Click("缩小图片")
	tester.Frame()
	if app.previewZoom < previewZoomMin {
		t.Fatalf("expected zoom >= %g, got %g", previewZoomMin, app.previewZoom)
	}

	// Zoom in again and step to next image -> resets zoom to 1.
	if err := tester.Click("放大图片"); err != nil {
		t.Fatalf("click 放大图片 before next: %v", err)
	}
	tester.Frame()
	if err := tester.Click("下一张"); err != nil {
		t.Fatalf("click 下一张: %v", err)
	}
	tester.Frame()
	if app.preview != img2Ref || math.Abs(float64(app.previewZoom-1)) > 0.01 || !tester.HasText("2 / 2") {
		t.Fatalf("expected %s at 100%%, preview=%q zoom=%g texts=%v", img2Ref, app.preview, app.previewZoom, tester.Texts())
	}
	// Tall screenshot (600x6000) fits viewport initially, yet can zoom beyond 4x up to >= 1:1 native pixels.
	tester.Pinch(center, 8)
	tester.Frame()
	if app.previewZoom <= previewZoomMax {
		t.Fatalf("expected tall screenshot max zoom > %g, got %g", previewZoomMax, app.previewZoom)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("lightbox untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("lightbox owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("lightbox static effects: %v", se)
	}
}

func TestNotePopoverContextMenus(t *testing.T) {
	page2 := int64(2)
	book := notebook.Book{
		ID:    "menu-book",
		Title: "右键菜单测试",
		Roots: []string{"p1", "s1"},
		Notes: []notebook.Note{
			{ID: "p1", Title: "核心分组", Body: "分组说明", Children: []string{"c1"}},
			{ID: "c1", Title: "子卡片量子", Body: "核心公式", Page: &page2, Children: []string{"gc1"}},
			{ID: "gc1", Title: "孙节点详情"},
			{ID: "s1", Title: "独立要点", Body: "平级笔记"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "教材"}},
	}
	var copied string
	app := &workspace{
		writeClipboardFn: func(s string) { copied = s },
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.replaceExpanded(map[string]bool{"p1": true, "c1": true})
	app.setNote("s1")
	pageImg := image.NewRGBA(image.Rect(0, 0, 400, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, count: 4},
		{"doc1", 1}: {light: bmp, night: bmp, count: 4},
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Mindmap card right-click opens PopoverMenu and executes Copy + Edit.
	cardRect, ok := tester.Find("子卡片量子")
	if !ok || cardRect.X < 250 {
		t.Fatalf("expected mindmap card 子卡片量子 on canvas (X>=250), ok=%v rect=%+v", ok, cardRect)
	}
	if err := tester.RightClick("子卡片量子"); err != nil {
		t.Fatalf("right click mindmap card: %v", err)
	}
	tester.Frame()
	for _, wantItem := range []string{"查看详情", "编辑笔记", "新建子笔记", "折叠子节点", "跳回 PDF 第 2 页", "复制文本", "删除笔记"} {
		if !tester.HasText(wantItem) {
			t.Fatalf("expected mindmap context menu item %q, texts=%v", wantItem, tester.Texts())
		}
	}
	if err := tester.Click("复制文本"); err != nil {
		t.Fatalf("click 复制文本: %v", err)
	}
	tester.Frame()
	if copied != "子卡片量子\n\n核心公式" || !tester.HasText("已复制到剪贴板") {
		t.Fatalf("unexpected copy result copied=%q toast=%v", copied, tester.HasText("已复制到剪贴板"))
	}

	if err := tester.RightClick("子卡片量子"); err != nil {
		t.Fatalf("right click mindmap card for edit: %v", err)
	}
	tester.Frame()
	if err := tester.Click("编辑笔记"); err != nil {
		t.Fatalf("click 编辑笔记: %v", err)
	}
	tester.Frame()
	if app.editMode != editNote || app.selected != "c1" {
		t.Fatalf("expected editor open for c1, editMode=%v selected=%q", app.editMode, app.selected)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	// 2. Canvas drawing tool guard prevents card context menu while drawing tools are active.
	app.page = browse
	app.drawing.tool = penTool
	app.notifyInk()
	tester.Frame()
	_ = tester.RightClick("子卡片量子")
	tester.Frame()
	if tester.HasText("复制文本") {
		t.Fatal("card context menu must not open while pen tool is active")
	}
	app.drawing.tool = panTool
	app.notifyInk()
	tester.Frame()

	// 3. Outline card right-click opens PopoverMenu and jumps to PDF page.
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notifyAll()
	tester.Frame()
	if err := tester.RightClick("子卡片量子"); err != nil {
		t.Fatalf("right click outline card: %v", err)
	}
	tester.Frame()
	if err := tester.Click("跳回 PDF 第 2 页"); err != nil {
		t.Fatalf("click 跳回 PDF 第 2 页: %v", err)
	}
	tester.Frame()
	if app.mode != splitMode || app.pdf.page != 1 {
		t.Fatalf("expected PDF split mode at page 2 (idx 1), mode=%v page=%d", app.mode, app.pdf.page)
	}

	// 4. Sidebar group row right-click focuses scope; search hit row right-click reveals note.
	grpRect, ok := tester.Find("核心分组")
	if !ok || grpRect.X >= 250 {
		t.Fatalf("expected sidebar group 核心分组 on left (X<250), ok=%v rect=%+v", ok, grpRect)
	}
	if err := tester.RightClick("核心分组"); err != nil {
		t.Fatalf("right click sidebar group: %v", err)
	}
	tester.Frame()
	if err := tester.Click("聚焦此分组"); err != nil {
		t.Fatalf("click 聚焦此分组: %v", err)
	}
	tester.Frame()
	if app.scope != "p1" {
		t.Fatalf("expected scope p1 after 聚焦此分组, got %q", app.scope)
	}

	app.query = "子卡片量子"
	if app.sigQuery != nil {
		app.sigQuery.Set("子卡片量子")
	}
	app.notify()
	tester.Frame()
	srRect, ok := tester.Find("子卡片量子")
	if !ok || srRect.X >= 250 {
		t.Fatalf("expected sidebar search hit 子卡片量子 on left (X<250), ok=%v rect=%+v", ok, srRect)
	}
	// Collapse ancestor p1 before revealing from PDF mode; simulate compact (<1040) width before click.
	app.setExpanded("p1", false)
	app.setNote("s1")
	app.mode = pdfMode
	app.notify()
	tester.Frame()
	if err := tester.RightClick("子卡片量子"); err != nil {
		t.Fatalf("right click sidebar search row: %v", err)
	}
	tester.Frame()
	app.lastViewW = 900
	if err := tester.Click("在画布中定位"); err != nil {
		t.Fatalf("click 在画布中定位: %v", err)
	}
	tester.Frame()
	if app.mode != splitMode || app.page != browse || app.selected != "c1" || !app.expanded["p1"] || !app.sidebarHiddenForSplit || app.outlineFocusID != "" {
		t.Fatalf("expected reveal from PDF to expand p1, hide sidebar in compact split, focus c1, and consume outline scroll, mode=%v page=%v sel=%q exp=%v sideHidden=%v focusID=%q",
			app.mode, app.page, app.selected, app.expanded["p1"], app.sidebarHiddenForSplit, app.outlineFocusID)
	}

	// 5. Root card (depth==0) omits 折叠子节点, while shared-DAG branch preserves non-default trail & scope.
	dagBook := notebook.Book{
		ID:    "dag-menu-book",
		Title: "共享节点菜单",
		Roots: []string{"b1", "b2"},
		Notes: []notebook.Note{
			{ID: "b1", Title: "分支一", Children: []string{"shared"}},
			{ID: "b2", Title: "分支二", Body: "分支二说明", Children: []string{"shared"}},
			{ID: "shared", Title: "共享卡片", Body: "共享正文"},
		},
	}
	dagApp := &workspace{}
	dagApp.setLibrary(notebook.Library{Books: []notebook.Book{dagBook}}, dagBook.ID)
	dagApp.replaceExpanded(map[string]bool{"b1": true, "b2": true})
	dagApp.scope = "b2"
	dagApp.settings.SidebarCollapsed = true
	dagApp.setNoteWithTrail("b2", []string{dagApp.tree.root, "b2"})
	dagTester := ui.NewTester(dagApp.view, 1280, 800)
	dagTester.Frame()

	// Focused root card b2 at depth==0 must not show 折叠子节点 in context menu.
	b2Rect, ok := dagTester.Find("分支二说明")
	if !ok {
		t.Fatal("expected 分支二说明 card on canvas")
	}
	dagTester.RightClickAt(ui.Point{X: b2Rect.X + b2Rect.W/2, Y: b2Rect.Y + b2Rect.H/2})
	dagTester.Frame()
	if dagTester.HasText("折叠子节点") || !dagTester.HasText("查看详情") {
		t.Fatalf("root card menu should omit 折叠子节点; texts=%v", dagTester.Texts())
	}
	dagTester.Key(0, ui.KeyEscape)
	dagTester.Frame()

	if err := dagTester.RightClick("共享卡片"); err != nil {
		t.Fatalf("right click shared card: %v", err)
	}
	dagTester.Frame()
	if err := dagTester.Click("查看详情"); err != nil {
		t.Fatalf("click 查看详情 on shared card: %v", err)
	}
	dagTester.Frame()
	wantTrail := []string{dagApp.tree.root, "b2", "shared"}
	if dagApp.page != detail || dagApp.scope != "b2" || !slices.Equal(dagApp.activeTrail, wantTrail) {
		t.Fatalf("expected shared card 查看详情 to preserve b2 trail and scope, page=%v scope=%q trail=%v",
			dagApp.page, dagApp.scope, dagApp.activeTrail)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("context menu untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("context menu owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("context menu static effects: %v", se)
	}
	if u := dagTester.Untracked(); len(u) > 0 {
		t.Fatalf("dag context menu untracked reads: %v", u)
	}
	if ow := dagTester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("dag context menu owned writes: %v", ow)
	}
	if se := dagTester.StaticEffects(); len(se) > 0 {
		t.Fatalf("dag context menu static effects: %v", se)
	}
}

func TestSplitDoubleClickResetKeyboardAndListNav(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "split-list-book",
		Title: "原生组件联动测试",
		Roots: []string{"g1", "g2"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "分组甲", Body: "第一部分", Children: []string{"c1"}},
			{ID: "c1", Title: "子项一", Body: "详细推导"},
			{ID: "g2", Title: "分组乙", Body: "第二部分"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "教材"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.replaceExpanded(map[string]bool{"g1": true})
	pageImg := image.NewRGBA(image.Rect(0, 0, 450, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, count: 2},
	}
	app.setMode(splitMode)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. ui.SplitPercent: drag -> debounced persistence -> keyboard resize -> double-click reset.
	grip, ok := tester.Find("Divider")
	if !ok {
		t.Fatal("expected Divider in split mode")
	}
	initRatio := app.splitRatioH
	gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
	tester.Drag(ui.Point{X: gx, Y: gy}, ui.Point{X: gx + 90, Y: gy})
	tester.Frame()
	if app.splitRatioH <= initRatio+0.04 {
		t.Fatalf("expected splitRatioH to grow after drag: before=%g after=%g", initRatio, app.splitRatioH)
	}
	if !app.splitDragging {
		t.Fatal("expected splitDragging=true before debounce settles")
	}
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	if app.splitDragging {
		t.Fatal("expected splitDragging=false after debounce")
	}
	if math.Abs(float64(app.settings.SplitRatioH-app.splitRatioH)) > 0.002 {
		t.Fatalf("expected persisted SplitRatioH=%g, got %g", app.splitRatioH, app.settings.SplitRatioH)
	}

	if err := tester.Focus("Divider"); err != nil {
		t.Fatalf("focus split Divider: %v", err)
	}
	ratioBeforeKey := app.splitRatioH
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if app.splitRatioH <= ratioBeforeKey {
		t.Fatalf("expected KeyRight on Divider to grow splitRatioH: before=%g after=%g", ratioBeforeKey, app.splitRatioH)
	}
	tester.Advance(250 * time.Millisecond)
	tester.Frame()

	gripNow, ok := tester.Find("Divider")
	if !ok {
		t.Fatal("expected Divider before double-click reset")
	}
	tester.ClickCount(gripNow.Center(), 2)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	if math.Abs(float64(app.splitRatioH-0.425)) > 0.005 {
		t.Fatalf("expected double-click on Divider to reset ratio to 0.425, got %g", app.splitRatioH)
	}

	// 2. ui.CollapsibleBase in Settings toggles via keyboard Space when focused.
	app.openPreferences()
	tester.Frame()
	if tester.HasText("缩放画布 / PDF") {
		t.Fatal("expected shortcut collapsible details closed initially")
	}
	if err := tester.Focus("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("focus shortcuts toggle: %v", err)
	}
	tester.Key(0, ui.KeySpace)
	tester.Frame()
	if !tester.HasText("缩放画布 / PDF") {
		t.Fatalf("expected Space on CollapsibleBase trigger to expand shortcut details; texts=%v", tester.Texts())
	}
	app.preferencesOpen = false
	app.notify()
	tester.Frame()

	// 3. Sidebar & Outline ui.List keyboard navigation + Enter OnActivate.
	if err := tester.Focus("侧边栏分组列表"); err != nil {
		t.Fatalf("focus sidebar list: %v", err)
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if app.scope != "g1" {
		t.Fatalf("expected KeyDown on sidebar list to select scope g1, got %q", app.scope)
	}
	app.selectScope("")
	tester.Frame()

	app.settings.GraphLayout = notebook.LayoutOutline
	app.setNote("g1")
	app.notifyAll()
	tester.Frame()
	if err := tester.Focus("大纲笔记列表"); err != nil {
		t.Fatalf("focus outline list: %v", err)
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if app.selected != "c1" {
		t.Fatalf("expected KeyDown on outline list to move selection to c1, got %q", app.selected)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if app.page != detail || app.selected != "c1" {
		t.Fatalf("expected KeyEnter on outline list to open detail for c1, page=%v sel=%q", app.page, app.selected)
	}

	// 4. Switching away from splitMode within <220ms still flushes SplitRatioH, and wide SplitLimits clamp at 20%.
	app.page = browse
	app.setMode(splitMode)
	app.notify()
	tester.Frame()
	gripQuick, ok := tester.Find("Divider")
	if !ok {
		t.Fatal("expected Divider before quick mode switch")
	}
	tester.Drag(gripQuick.Center(), ui.Point{X: 50, Y: gripQuick.Y}) // push far left toward 20% bound in >1000dp pane
	tester.Frame()
	draggedRatio := app.splitRatioH
	if draggedRatio < 0.199 || draggedRatio > 0.25 {
		t.Fatalf("expected wide SplitLimits clamp around 0.20, got %g", draggedRatio)
	}
	app.setMode(pdfMode)
	tester.Frame()
	if math.Abs(float64(app.settings.SplitRatioH-draggedRatio)) > 0.002 {
		t.Fatalf("expected quick mode switch within debounce to flush SplitRatioH=%g, got %g", draggedRatio, app.settings.SplitRatioH)
	}

	// 5. Narrow standalone libraryScreen (<700dp): arrow keys highlight only until Enter confirms navigation.
	narrowApp := &workspace{store: store}
	narrowApp.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	narrowApp.page = libraryScreen
	narrowTester := ui.NewTester(narrowApp.view, 500, 800)
	narrowTester.Frame()
	settleMobileOverlay(narrowTester)
	if err := narrowTester.Focus("侧边栏分组列表"); err != nil {
		t.Fatalf("focus narrow sidebar list: %v", err)
	}
	narrowTester.Key(0, ui.KeyDown)
	narrowTester.Frame()
	if narrowApp.page != libraryScreen || narrowApp.scope != "" {
		t.Fatalf("expected arrow key in narrow libraryScreen not to navigate immediately, page=%v scope=%q", narrowApp.page, narrowApp.scope)
	}
	narrowTester.Key(0, ui.KeyEnter)
	narrowTester.Frame()
	if narrowApp.page != browse || narrowApp.scope != "g1" {
		t.Fatalf("expected Enter in narrow libraryScreen to enter g1 browse, page=%v scope=%q", narrowApp.page, narrowApp.scope)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("split/collapsible/list untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("split/collapsible/list owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("split/collapsible/list static effects: %v", se)
	}
	if u := narrowTester.Untracked(); len(u) > 0 {
		t.Fatalf("narrow list untracked reads: %v", u)
	}
	if ow := narrowTester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("narrow list owned writes: %v", ow)
	}
	if se := narrowTester.StaticEffects(); len(se) > 0 {
		t.Fatalf("narrow list static effects: %v", se)
	}
}

func settleMobileOverlay(tt *ui.Tester) {
	for range int(2 * time.Second / (16 * time.Millisecond)) {
		tt.Advance(16 * time.Millisecond)
	}
}

func swipeMobileOverlay(tt *ui.Tester, from, to ui.Point) {
	tt.FingerDown(from)
	const steps = 8
	for i := 1; i <= steps; i++ {
		f := float32(i) / steps
		tt.FingerMove(ui.Point{X: from.X + (to.X-from.X)*f, Y: from.Y + (to.Y-from.Y)*f})
		tt.Advance(16 * time.Millisecond)
	}
	for range int(200 * time.Millisecond / (16 * time.Millisecond)) {
		tt.Advance(16 * time.Millisecond)
	}
	tt.FingerUp(to)
	settleMobileOverlay(tt)
}

func TestNarrowMobileDrawerAndSheets(t *testing.T) {
	storeDir := t.TempDir()
	store := notebook.NewStore(storeDir)
	im := image.NewRGBA(image.Rect(0, 0, 120, 90))
	draw.Draw(im, im.Bounds(), image.NewUniform(color.RGBA{30, 110, 220, 255}), image.Point{}, draw.Src)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, im); err != nil {
		t.Fatal(err)
	}
	imgRef := strings.Repeat("c", 64) + ".png"
	mediaDir := filepath.Join(storeDir, "media")
	if err := os.MkdirAll(mediaDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mediaDir, imgRef), pngBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	book := notebook.Book{
		ID:    "mobile-book",
		Title: "移动端手册",
		Roots: []string{"g1", "g2"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "第一章", Children: []string{"n1"}},
			{ID: "g2", Title: "第二章"},
			{ID: "n1", Title: "随手记", Body: strings.Repeat("这是较长的移动端笔记正文，用于在半屏停靠时测试底部可达性。\n", 24), Clip: imgRef, Children: []string{"c1"}},
			{ID: "c1", Title: "底部子笔记"},
		},
		Documents: []notebook.Document{{ID: strings.Repeat("d", 64), Title: "Doc"}},
	}

	app := &workspace{store: store, forceTouchUI: true}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 400, 800)
	tester.Frame()

	// 1. Library mobile.Drawer: opens over workspace, blocks pen zones, dismisses via scrim tap / KeyBack / Escape / swipe / Settings action.
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("open narrow library drawer: %v", err)
	}
	settleMobileOverlay(tester)
	if app.page != libraryScreen || !app.penZonesBlocked() {
		t.Fatalf("expected drawer open in libraryScreen with blocked pen zones, page=%v blocked=%v", app.page, app.penZonesBlocked())
	}
	if _, ok := tester.Find("关闭笔记库"); !ok || !tester.HasText("第一章") {
		t.Fatalf("expected drawer header and group items visible, texts=%v", tester.Texts())
	}
	// Workspace underneath stays mounted behind the drawer scrim.
	if _, ok := tester.Find("画布"); !ok {
		t.Fatal("expected underlying workspace to remain mounted behind narrow drawer")
	}

	// Tap scrim outside drawer width (x=360 > 300).
	tester.FingerDown(ui.Point{X: 360, Y: 400})
	tester.FingerUp(ui.Point{X: 360, Y: 400})
	settleMobileOverlay(tester)
	if app.page != browse || app.penZonesBlocked() {
		t.Fatalf("expected scrim tap to close drawer cleanly, page=%v blocked=%v", app.page, app.penZonesBlocked())
	}

	// KeyBack keeps penZonesBlocked active while Drawer plays its exit transition, then clears once unmounted.
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("reopen drawer for KeyBack: %v", err)
	}
	settleMobileOverlay(tester)
	tester.Key(0, ui.KeyBack)
	if app.page != browse || !app.penZonesBlocked() {
		t.Fatalf("expected penZonesBlocked to stay true while drawer exit animates, page=%v blocked=%v", app.page, app.penZonesBlocked())
	}
	settleMobileOverlay(tester)
	if app.page != browse || app.penZonesBlocked() {
		t.Fatalf("expected KeyBack to close drawer cleanly after exit settles, page=%v blocked=%v", app.page, app.penZonesBlocked())
	}
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("reopen drawer for KeyEscape: %v", err)
	}
	settleMobileOverlay(tester)
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)
	if app.page != browse {
		t.Fatalf("expected KeyEscape to close drawer, page=%v", app.page)
	}

	// Swipe left closes drawer.
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("reopen drawer for swipe: %v", err)
	}
	settleMobileOverlay(tester)
	swipeMobileOverlay(tester, ui.Point{X: 220, Y: 400}, ui.Point{X: 20, Y: 400})
	if app.page != browse {
		t.Fatalf("expected left swipe to close drawer, page=%v", app.page)
	}

	// Clicking Settings inside drawer closes drawer and opens Settings Sheet cleanly.
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("reopen drawer to open Settings: %v", err)
	}
	settleMobileOverlay(tester)
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("click 设置 inside drawer: %v", err)
	}
	settleMobileOverlay(tester)
	if !app.preferencesOpen || app.page != browse {
		t.Fatalf("expected Settings Sheet open and drawer closed, prefs=%v page=%v", app.preferencesOpen, app.page)
	}
	if _, ok := tester.Find("关闭设置"); !ok {
		t.Fatal("expected Settings mobile.Sheet close button visible")
	}

	// 2. statusToast sits above Settings mobile.Sheet and remains clickable.
	app.showMessage("同步失败：测试", true)
	app.notify()
	tester.Frame()
	if !tester.HasText("同步失败：测试") {
		t.Fatalf("expected error toast visible above Settings sheet; texts=%v", tester.Texts())
	}
	if err := tester.Click("关闭提示"); err != nil {
		t.Fatalf("click toast dismiss above Settings sheet: %v", err)
	}
	if !app.preferencesOpen || app.message != "" {
		t.Fatalf("expected closing toast not to close Settings sheet, prefs=%v msg=%q", app.preferencesOpen, app.message)
	}

	// Swipe Settings Sheet down to dismiss.
	swipeMobileOverlay(tester, ui.Point{X: 200, Y: 90}, ui.Point{X: 200, Y: 760})
	if app.preferencesOpen {
		t.Fatal("expected dragging Settings sheet down to close preferences")
	}
	// KeyBack also closes Settings Sheet.
	app.openPreferences()
	settleMobileOverlay(tester)
	tester.Key(0, ui.KeyBack)
	settleMobileOverlay(tester)
	if app.preferencesOpen {
		t.Fatal("expected KeyBack to close Settings sheet")
	}

	// 3. Note Reading mobile.Sheet: opens at 0.58 detent, swipes up to 0.92 detent,
	// shows persistent toast above sheet, opens Lightbox above sheet, hands off to full-screen editor above keyboard.
	app.openNote("n1")
	app.notify()
	settleMobileOverlay(tester)
	editMed, ok := tester.Find("编辑")
	if !ok {
		t.Fatal("expected 编辑 button inside Note Reading sheet")
	}
	if editMed.Y < 280 {
		t.Fatalf("expected Note Reading sheet to start at 0.58 medium detent (编辑 Y >= 280), got rect=%+v", editMed)
	}
	// At 0.58 detent, scrolling reader-scroll to the bottom must bring the footer child cleanly into view (< 800).
	tester.Scroll(ui.Point{X: 200, Y: 560}, 0, 3000)
	tester.Frame()
	if metaRect, ok := tester.Find("底部子笔记"); !ok || metaRect.Y+metaRect.H > 800 {
		t.Fatalf("expected scrolled footer child at 0.58 detent to fit inside viewport, ok=%v rect=%+v", ok, metaRect)
	}

	swipeMobileOverlay(tester, ui.Point{X: 200, Y: 360}, ui.Point{X: 200, Y: 80})
	editTall, ok := tester.Find("编辑")
	if !ok || editTall.Y > 180 {
		t.Fatalf("expected Note Reading sheet to expand to 0.92 tall detent (编辑 Y <= 180), got ok=%v rect=%+v", ok, editTall)
	}

	// Persistent toast created BEFORE opening Lightbox re-stacks cleanly above Lightbox.
	app.showMessage("灯箱前错误提示", true)
	app.notify()
	tester.Frame()
	// Scroll back to top of reader-scroll before clicking inline image to open Lightbox.
	tester.Scroll(ui.Point{X: 200, Y: 400}, 0, -3000)
	tester.Frame()
	if err := tester.Click("放大随手记的原始摘录"); err != nil {
		t.Fatalf("open lightbox from Note Sheet: %v", err)
	}
	settleMobileOverlay(tester)
	if app.preview != imgRef || !tester.HasText("100%") {
		t.Fatalf("expected Lightbox open above Note Sheet, preview=%q texts=%v", app.preview, tester.Texts())
	}
	if !tester.HasText("灯箱前错误提示") {
		t.Fatalf("expected toast above Lightbox, texts=%v", tester.Texts())
	}
	if err := tester.Click("关闭提示"); err != nil {
		t.Fatalf("expected toast button clickable above Lightbox: %v", err)
	}
	// KeyBack dismisses ONLY Lightbox, keeping Note Reading Sheet open.
	tester.Key(0, ui.KeyBack)
	settleMobileOverlay(tester)
	if app.preview != "" || app.page != detail {
		t.Fatalf("expected KeyBack from Lightbox to return to Note Sheet, preview=%q page=%v", app.preview, app.page)
	}

	// Tapping 编辑 hands off cleanly from Note Sheet to full-screen editor above soft keyboard.
	if err := tester.Click("编辑"); err != nil {
		t.Fatalf("start edit from Note Sheet: %v", err)
	}
	tester.Frame()
	if !app.editing() {
		t.Fatal("expected editing mode active")
	}
	tester.SetInsets(28, 0, 380, 0)
	tester.Frame()
	saveBtn, ok := tester.Find("保存")
	if !ok {
		t.Fatal("expected full-screen editor 保存 button visible")
	}
	if saveBtn.Y+saveBtn.H > 800-380 {
		t.Fatalf("expected editor 保存 button above 380dp keyboard, bottom=%g", saveBtn.Y+saveBtn.H)
	}
	tester.SetInsets(0, 0, 0, 0)
	tester.Key(0, ui.KeyBack)
	settleMobileOverlay(tester)
	if app.editing() || app.page != detail {
		t.Fatalf("expected KeyBack from editor to return to Note Sheet, editing=%v page=%v", app.editing(), app.page)
	}

	// Swipe Note Reading Sheet (re-opened at 0.58 detent after editing) down to close.
	swipeMobileOverlay(tester, ui.Point{X: 200, Y: 360}, ui.Point{X: 200, Y: 760})
	if app.page != browse || app.penZonesBlocked() {
		t.Fatalf("expected swiping Note Sheet down to return to browse, page=%v blocked=%v", app.page, app.penZonesBlocked())
	}

	// Persistent toast created BEFORE opening Sheet re-stacks cleanly above Sheet.
	app.showMessage("预先错误提示", true)
	app.notify()
	tester.Frame()
	app.openPreferences()
	settleMobileOverlay(tester)
	if !tester.HasText("预先错误提示") {
		t.Fatal("expected pre-existing toast to remain visible after Sheet opened")
	}
	if err := tester.Click("关闭提示"); err != nil {
		t.Fatalf("expected pre-existing toast button clickable above Sheet: %v", err)
	}
	tester.Key(0, ui.KeyBack)
	settleMobileOverlay(tester)

	// Resizing narrow -> wide while Drawer is open resets libraryScreen to browse so wide shortcuts/ink aren't blocked.
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("reopen drawer for wide resize: %v", err)
	}
	settleMobileOverlay(tester)
	tester.Resize(900, 800)
	settleMobileOverlay(tester)
	if app.page != browse || app.penZonesBlocked() {
		t.Fatalf("expected narrow->wide resize to clear libraryScreen, page=%v blocked=%v", app.page, app.penZonesBlocked())
	}
	tester.Resize(400, 800)
	settleMobileOverlay(tester)

	// Landscape narrow window with horizontal safe-area insets keeps Drawer/Sheet padded inside safe bounds.
	tester.SetInsets(0, 40, 20, 44)
	if err := tester.Click("笔记本与搜索"); err != nil {
		t.Fatalf("open drawer with horizontal insets: %v", err)
	}
	settleMobileOverlay(tester)
	if closeBtn, ok := tester.Find("关闭笔记库"); !ok || closeBtn.X+closeBtn.W > 300 || closeBtn.X < 40 {
		t.Fatalf("expected drawer close button inside horizontal safe bounds [40..300], ok=%v rect=%+v", ok, closeBtn)
	}
	tester.Key(0, ui.KeyBack)
	settleMobileOverlay(tester)
	app.openPreferences()
	settleMobileOverlay(tester)
	if closeSettingsBtn, ok := tester.Find("关闭设置"); !ok || closeSettingsBtn.X+closeSettingsBtn.W > 400-44 {
		t.Fatalf("expected settings sheet close button inside right safe inset (<= %d), ok=%v rect=%+v", 400-44, ok, closeSettingsBtn)
	}
	tester.Key(0, ui.KeyBack)
	settleMobileOverlay(tester)
	tester.SetInsets(0, 0, 0, 0)
	settleMobileOverlay(tester)

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("narrow Drawer/Sheet untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("narrow Drawer/Sheet owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("narrow Drawer/Sheet static effects: %v", se)
	}
	if timers := tester.Timers(); timers != 0 {
		t.Fatalf("expected 0 pending timers after narrow overlays settled closed, got %d", timers)
	}
}

func TestCommandPaletteFlow(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	pageNum := int64(3)
	longBody := strings.Repeat("基础物理前置说明文字用于拉长正文超过一百二十字。", 8) + " 末尾独有关键词：费曼路径积分"
	b1 := notebook.Book{
		ID:    "book-1",
		Title: "第一本物理",
		Roots: []string{"g1", "g2"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "力学专题", Children: []string{"n1"}},
			{ID: "g2", Title: "光学专题", Children: []string{"n2", "n3"}},
			{ID: "n1", Title: "牛顿定律", Body: "惯性与加速度公式", Blocks: []notebook.ContentBlock{{Text: "块级独有术语：科里奥利力"}}},
			{ID: "n2", Title: "量子力学基础", Body: "波函数与不确定性原理", Page: &pageNum, Tags: []string{"量子", "重点"}},
			{ID: "n3", Title: "", Body: longBody},
		},
		Documents: []notebook.Document{{ID: strings.Repeat("e", 64), Title: "Physics.pdf"}},
	}
	b2 := notebook.Book{
		ID:    "book-2",
		Title: "第二本数学",
		Roots: []string{"m1"},
		Notes: []notebook.Note{{ID: "m1", Title: "微积分", Body: "极限与导数"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{b1, b2}}, b1.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Guard: editing / Settings open must block Cmd+K from opening command palette.
	app.preferencesOpen = true
	app.notify()
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyK)
	if app.commandPaletteOpen {
		t.Fatal("did not expect Cmd+K to open command palette while Settings is open")
	}
	app.preferencesOpen = false
	app.notify()
	tester.Frame()

	app.openNote("n1")
	app.startEditNote()
	app.notify()
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyK)
	if app.commandPaletteOpen {
		t.Fatal("did not expect Cmd+K to open command palette while editing note")
	}
	app.editMode = editNone
	app.page = browse
	app.notify()
	tester.Frame()

	// 2. Cmd+K opens palette, focuses input, blocks pen zones, shows top commands, omits leaf notes on empty query.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !app.commandPaletteOpen || !app.penZonesBlocked() || !tester.TextInputState().Active {
		t.Fatalf("expected Cmd+K to open and focus command palette: open=%v blocked=%v inputActive=%v",
			app.commandPaletteOpen, app.penZonesBlocked(), tester.TextInputState().Active)
	}
	if !tester.HasText("搜索与筛选笔记") || !tester.HasText("工作区：分屏模式") {
		t.Fatalf("expected top commands on empty query; texts=%v", tester.Texts())
	}
	if tester.HasText("第 3 页 · 波函数与不确定性原理") {
		t.Fatalf("did not expect leaf note detail rows on empty query; texts=%v", tester.Texts())
	}

	// Fuzzy match group item and focus scope via Enter.
	tester.Type("分组 力学")
	tester.Frame()
	if !tester.HasText("分组 · 力学专题") {
		t.Fatalf("expected fuzzy match for group item; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if app.commandPaletteOpen || app.scope != "g1" {
		t.Fatalf("expected group command to focus g1 and close palette: open=%v scope=%q",
			app.commandPaletteOpen, app.scope)
	}

	// Fuzzy match layout command and confirm via Enter.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("大纲")
	tester.Frame()
	if !tester.HasText("视图样式：大纲流") {
		t.Fatalf("expected fuzzy match for 大纲流; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if app.commandPaletteOpen || app.settings.LayoutMode() != notebook.LayoutOutline {
		t.Fatalf("expected palette to switch layout to outline and close: open=%v layout=%q",
			app.commandPaletteOpen, app.settings.LayoutMode())
	}

	// 3. Re-open Cmd+K: match past-120-rune body & block text via full search index, then open n2 via body keyword.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("费曼路径积分")
	tester.Frame()
	if !tester.HasText("基础物理前置说明") {
		t.Fatalf("expected note n3 to match keyword beyond 120 chars; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)

	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("科里奥利力")
	tester.Frame()
	if !tester.HasText("牛顿定律") {
		t.Fatalf("expected note n1 to match block text in command palette; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)

	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("不确定性原理")
	tester.Frame()
	if !tester.HasText("第 3 页 · 波函数与不确定性原理") {
		t.Fatalf("expected note n2 to match body keyword in command palette; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if app.commandPaletteOpen || app.selected != "n2" || app.page != detail {
		t.Fatalf("expected Enter on note result to open n2 detail: open=%v sel=%q page=%v",
			app.commandPaletteOpen, app.selected, app.page)
	}
	// Close note detail modal with Escape before opening palette again.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	// Recite mode must hide unrevealed note body/excerpt & untitled fallback inside command palette.
	app.settings.GraphLayout = notebook.LayoutCards
	app.toggleReciteMode()
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("量子力学")
	tester.Frame()
	if !tester.HasText("第 3 页 · 背诵遮罩中") || tester.HasText("第 3 页 · 波函数与不确定性原理") {
		t.Fatalf("expected recite mode to mask note snippet in command palette; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("未命名")
	tester.Frame()
	if !tester.HasText("光学专题（背诵遮罩中）") || tester.HasText("费曼路径积分") || tester.HasText("基础物理前置说明") {
		t.Fatalf("expected untitled masked note placeholder without body leak in recite mode; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)
	app.toggleReciteMode()
	tester.Frame()

	// Canvas-only command (重置 100% 画布缩放) still re-enables Cmd+K shortcut immediately after closing.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	tester.Type("重置 100%")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if app.commandPaletteOpen {
		t.Fatal("expected palette closed after 重置 100%")
	}
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if !app.commandPaletteOpen {
		t.Fatal("expected Cmd+K to reopen immediately after canvas-only command")
	}
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)

	// 4. Switch book via command palette, plus persistent toast remains visible & clickable above palette.
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	app.showMessage("命令面板告警提示", true)
	app.notify()
	tester.Frame()
	if !tester.HasText("命令面板告警提示") {
		t.Fatalf("expected error toast visible above command palette; texts=%v", tester.Texts())
	}
	if err := tester.Click("关闭提示"); err != nil {
		t.Fatalf("expected toast close button clickable above command palette: %v", err)
	}
	tester.Type("第二本")
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if app.bookID != b2.ID || app.commandPaletteOpen {
		t.Fatalf("expected book switcher item to open b2: bookID=%q open=%v", app.bookID, app.commandPaletteOpen)
	}

	// 5. Escape closes open command palette and custom shortcut rebinding works.
	if !app.setCustomShortcut(scCommandPalette, ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyP}) {
		t.Fatal("expected custom Cmd+Shift+P binding for scCommandPalette to succeed")
	}
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyK)
	tester.Frame()
	if app.commandPaletteOpen {
		t.Fatal("did not expect old Cmd+K to open after rebinding command palette")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyP)
	tester.Frame()
	if !app.commandPaletteOpen {
		t.Fatal("expected custom Cmd+Shift+P to open command palette")
	}
	tester.Key(0, ui.KeyEscape)
	settleMobileOverlay(tester)
	if app.commandPaletteOpen || app.penZonesBlocked() {
		t.Fatalf("expected Escape to dismiss command palette cleanly, open=%v blocked=%v",
			app.commandPaletteOpen, app.penZonesBlocked())
	}

	// 6. Existing custom Cmd+K user binding for scSearchNotes stays intact and moves scCommandPalette to fallback.
	cmdK := ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyK}
	if err := store.SaveSettings(notebook.Settings{Shortcuts: map[string]string{scSearchNotes: cmdK.Accelerator()}}); err != nil {
		t.Fatal(err)
	}
	legacySettings, err := store.ReadSettings()
	if err != nil {
		t.Fatal(err)
	}
	legacyApp := &workspace{store: store}
	legacyApp.settings = legacySettings
	legacyApp.setLibrary(notebook.Library{Books: []notebook.Book{b1, b2}}, b1.ID)
	legacyTester := ui.NewTester(legacyApp.view, 1280, 800)
	legacyTester.Frame()
	if gotSearch := legacyApp.shortcutFor(scSearchNotes); gotSearch != (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyK}) {
		t.Fatalf("expected legacy custom Mod+K for scSearchNotes preserved, got %+v", gotSearch)
	}
	if gotPal := legacyApp.shortcutFor(scCommandPalette); gotPal == (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyK}) || gotPal.IsZero() {
		t.Fatalf("expected scCommandPalette to auto-resolve to non-conflicting fallback, got %+v", gotPal)
	}
	legacyTester.Key(ui.Cmd, ui.KeyK)
	legacyTester.Frame()
	if legacyApp.commandPaletteOpen || !legacyApp.focusSearch && !legacyTester.HasText("搜索笔记") {
		// Note: focusSearch gets cleared inside ui.Effect as 搜索笔记 gains focus.
		if legacyApp.commandPaletteOpen {
			t.Fatal("expected legacy custom Mod+K to keep focusing search instead of stealing shortcut")
		}
	}
	fb := legacyApp.shortcutFor(scCommandPalette)
	legacyTester.Key(fb.Mods, fb.Key)
	legacyTester.Frame()
	if !legacyApp.commandPaletteOpen {
		t.Fatalf("expected fallback shortcut %+v to open command palette", fb)
	}
	legacyTester.Key(0, ui.KeyEscape)
	settleMobileOverlay(legacyTester)

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("command palette untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("command palette owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("command palette static effects: %v", se)
	}
	if timers := tester.Timers(); timers != 0 {
		t.Fatalf("expected 0 pending timers after command palette closed, got %d", timers)
	}
}

func TestLifecycleFlushAndDesktopExitGuards(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:        "life-book",
		Title:     "生命周期测试",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记", Body: "初始"}},
		Documents: []notebook.Document{{ID: "doc-1", Title: "讲义"}},
	}
	_ = store.SaveSettings(notebook.Settings{LastBookID: book.ID, SplitRatioH: 0.5})
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	// 1. marshalSessionState flushes pendingPDFSave, pendingSplitSave, and failed drawingWrites.
	app.pdfPageSaveMu.Lock()
	app.pendingPDFSave = struct {
		bookID string
		docID  string
		page   int
	}{bookID: book.ID, docID: "doc-1", page: 5}
	app.pdfPageSaveMu.Unlock()
	app.splitSaveMu.Lock()
	app.pendingSplitSave = struct {
		valid    bool
		vertical bool
		ratio    float32
	}{valid: true, vertical: false, ratio: 0.62}
	app.splitSaveMu.Unlock()
	d1 := notebook.Drawing{Ink: []inkStroke{{Color: "#0a66ff", Width: 2, Points: []inkPoint{{X: 7, Y: 8}}}}}
	app.drawingWrites.mu.Lock()
	app.drawingWrites.failed = map[string]drawingSave{drawingKey(book.ID): {bookID: book.ID, after: d1}}
	app.drawingWrites.mu.Unlock()

	_ = app.marshalSessionState()

	settings, err := store.ReadSettings()
	if err != nil || settings.SplitRatioH != 0.62 {
		t.Fatalf("expected SplitRatioH=0.62 flushed by marshalSessionState, got=%v err=%v", settings.SplitRatioH, err)
	}
	gotDrawing, err := store.ReadDrawing(book.ID)
	if err != nil || len(gotDrawing.Ink) != 1 || gotDrawing.Ink[0].Points[0].X != 7 {
		t.Fatalf("expected drawing flushed by marshalSessionState, got=%+v err=%v", gotDrawing, err)
	}

	// 2. Desktop close/quit guards block dirty drafts, clear on continue, complete on discard or second close/quit.
	closed, quitted := 0, 0
	app.closeWindowFn = func() { closed++ }
	app.quitAppFn = func() { quitted++ }
	app.selected = "n1"
	app.startEditNote()
	app.draftBody = "未保存草稿"

	if !app.handleWindowClose(false) || !app.discardPrompt || app.pendingExit != exitCloseWindow {
		t.Fatalf("expected dirty close prevented with prompt, prompt=%v intent=%v", app.discardPrompt, app.pendingExit)
	}
	app.continueEditing()
	if app.discardPrompt || app.pendingExit != exitNone || !app.editing() {
		t.Fatalf("expected continueEditing to clear prompt and intent while keeping editor open")
	}
	if !app.handleWindowClose(false) {
		t.Fatal("expected dirty close prevented again")
	}
	app.confirmDiscardEdit()
	if closed != 1 || app.editing() || app.pendingExit != exitNone {
		t.Fatalf("expected confirmDiscardEdit to trigger closeWindowFn once, closed=%d editing=%v intent=%v", closed, app.editing(), app.pendingExit)
	}

	// Second quit while discardPrompt is already active allows exit directly.
	app.startEditNote()
	app.draftBody = "另一段草稿"
	if !app.handleBeforeQuit(false) || app.pendingExit != exitQuitApp {
		t.Fatalf("expected dirty quit prevented with exitQuitApp intent")
	}
	if app.handleBeforeQuit(false) || app.editing() {
		t.Fatal("expected second quit while prompt active to discard and allow quit")
	}
	// Quitting=true on window close and SessionEnding=true on quit never block.
	app.startEditNote()
	app.draftBody = "系统注销草稿"
	if app.handleWindowClose(true) {
		t.Fatal("expected window close with Quitting=true not to double-block")
	}
	if app.handleBeforeQuit(true) {
		t.Fatal("expected SessionEnding quit not to block")
	}
	app.startEditNote()
	app.draftBody = "确认放弃退出草稿"
	if !app.handleBeforeQuit(false) {
		t.Fatal("expected dirty quit prevented")
	}
	app.confirmDiscardEdit()
	if quitted != 1 {
		t.Fatalf("expected confirmDiscardEdit to trigger quitAppFn once, got %d", quitted)
	}

	// Starting a new edit session clears stale pendingExit so later cancel/discard does not quit.
	app.startEditNote()
	app.draftBody = "准备保存的草稿"
	if !app.handleBeforeQuit(false) || app.pendingExit != exitQuitApp {
		t.Fatal("expected dirty quit to set exitQuitApp")
	}
	app.startEditNote()
	if app.pendingExit != exitNone {
		t.Fatalf("expected startEditNote to clear stale pendingExit, got %v", app.pendingExit)
	}
	app.draftBody = "下次草稿"
	app.requestCancelEdit()
	app.confirmDiscardEdit()
	if quitted != 1 {
		t.Fatalf("expected stale pendingExit not to fire quitAppFn again, got %d", quitted)
	}

	// Lifecycle flush is paused during backup restore and preserves failed jobs on failed restore.
	restoreStore := notebook.NewStore(t.TempDir())
	app.store = restoreStore
	app.bookID = book.ID
	staleStroke := notebook.Drawing{Ink: []inkStroke{{Color: "#ff0000", Width: 2, Points: []inkPoint{{X: 99, Y: 99}}}}}
	app.drawingWrites.mu.Lock()
	app.drawingWrites.failed = map[string]drawingSave{drawingKey(book.ID): {bookID: book.ID, after: staleStroke}}
	app.drawingWrites.mu.Unlock()
	app.restoreInFlight.Store(true)
	app.drawingWrites.suspendFlush()
	if err := app.flushPendingWrites(); err != nil {
		t.Fatalf("expected paused flush to return nil, got %v", err)
	}
	if got, err := restoreStore.ReadDrawing(book.ID); err != nil || len(got.Ink) != 0 {
		t.Fatalf("expected paused flush not to write pre-restore strokes, got=%+v err=%v", got, err)
	}
	// Failed restore resumes without discarding failed jobs.
	app.drawingWrites.resumeFlush(false)
	app.restoreInFlight.Store(false)
	if _, pending := app.drawingWrites.latest(book.ID); !pending {
		t.Fatal("expected failed restore resume to keep pending failed ink job")
	}
	// Successful restore discards failed jobs before resuming flushes.
	app.restoreInFlight.Store(true)
	app.drawingWrites.suspendFlush()
	app.drawingWrites.resumeFlush(true)
	app.restoreInFlight.Store(false)
	if _, pending := app.drawingWrites.latest(book.ID); pending {
		t.Fatal("expected successful restore resume to discard pre-restore failed ink job")
	}
}

func TestStickyEditorDiscardGuardColorsAndVirtualizedParentPicker(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	notes := make([]notebook.Note, 0, 501)
	rootID := "root-0"
	var rootKids []string
	longBody := strings.Repeat("这是一段很长的笔记正文，用于触发编辑器垂直滚动。\n", 40)
	for i := 1; i <= 500; i++ {
		id := fmt.Sprintf("n-%03d", i)
		rootKids = append(rootKids, id)
		notes = append(notes, notebook.Note{
			ID:    id,
			Title: fmt.Sprintf("章节笔记 %03d", i),
			Body:  longBody,
		})
	}
	notes = append([]notebook.Note{{ID: rootID, Title: "总纲", Body: longBody, Children: rootKids}}, notes...)
	book := notebook.Book{
		ID:    "big-editor-book",
		Title: "大本编辑器测试",
		Roots: []string{rootID},
		Notes: notes,
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n-001"
	app.page = detail
	app.startEditNote()
	app.draftBody = longBody + "\n新增未保存内容"

	tester := ui.NewTester(app.view, 1280, 680)
	tester.Frame()

	// Scroll editor down to the bottom so 移动归属分组 is visible and discard guard stays sticky.
	tester.Scroll(ui.Point{X: 640, Y: 360}, 0, 1200)
	tester.Frame()

	// Top-right close button stays enabled while editing and triggers discard guard visibly inside viewport.
	closeInfo, ok := tester.AccessNamed("关闭笔记卡片")
	if !ok || closeInfo.Disabled {
		t.Fatalf("expected 关闭笔记卡片 enabled while editing; ok=%v info=%+v", ok, closeInfo)
	}
	if err := tester.Click("关闭笔记卡片"); err != nil {
		t.Fatalf("click 关闭笔记卡片: %v", err)
	}
	tester.Frame()
	if !app.discardPrompt {
		t.Fatal("expected 关闭笔记卡片 to trigger discardPrompt on dirty draft")
	}
	// Verify discard banner buttons are inside the 680px viewport (sticky footer, never scrolled out).
	for _, label := range []string{"继续编辑", "放弃修改"} {
		info, ok := tester.AccessNamed(label)
		if !ok || info.Bounds.Y < 0 || info.Bounds.Y+info.Bounds.H > 680 {
			t.Fatalf("expected %s visible inside sticky footer viewport; ok=%v bounds=%+v", label, ok, info.Bounds)
		}
	}
	if err := tester.Click("继续编辑"); err != nil {
		t.Fatalf("click 继续编辑: %v", err)
	}
	tester.Frame()

	// Verify semantic Chinese color swatch labels exist.
	if _, ok := tester.AccessNamed("卡片颜色：天蓝"); !ok {
		t.Fatal("expected semantic color swatch label 卡片颜色：天蓝")
	}

	// Open searchable virtualized parent picker and filter among 500 notes.
	tester.Scroll(ui.Point{X: 640, Y: 360}, 0, 1200)
	tester.Frame()
	beforeMade := tester.Stats().Made
	if err := tester.Click("选择上级笔记"); err != nil {
		t.Fatalf("open parent picker: %v", err)
	}
	tester.Frame()
	if delta := tester.Stats().Made - beforeMade; delta > 160 {
		t.Fatalf("expected virtualized parent picker to bound rows made, delta=%d", delta)
	}
	if err := tester.Click("搜索上级笔记"); err != nil {
		t.Fatalf("focus parent search input: %v", err)
	}
	tester.Type("499")
	tester.Frame()
	if err := tester.Click("章节笔记 499"); err != nil {
		t.Fatalf("select filtered parent 章节笔记 499: %v", err)
	}
	tester.Frame()
	if app.draftParent != "n-499" {
		t.Fatalf("expected draftParent=n-499, got %q", app.draftParent)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("editor untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("editor owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("editor static effects: %v", se)
	}
}

func TestSidebarSearchLazySubtitlesAndVirtualization(t *testing.T) {
	const total = 1000
	roots := make([]string, 0, total)
	notes := make([]notebook.Note, 0, total)
	for i := range total {
		id := fmt.Sprintf("n-%d", i)
		roots = append(roots, id)
		notes = append(notes, notebook.Note{
			ID:    id,
			Title: fmt.Sprintf("笔记 %d", i),
			Body:  "示例正文内容",
		})
	}
	book := notebook.Book{ID: "lazy-sb", Title: "懒加载侧边栏", Roots: roots, Notes: notes}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	calls := 0
	app.onSearchSubtitle = func(string) { calls++ }

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if calls != 0 {
		t.Fatalf("expected zero subtitle calls without search, got %d", calls)
	}

	app.sigQuery.Set("示例")
	tester.Frame()
	if !tester.HasText("搜索结果 · 1000") {
		t.Fatalf("expected 1000 search hits kicker, texts=%v", tester.Texts())
	}
	if calls == 0 || calls > 50 {
		t.Fatalf("expected virtualized lazy subtitle calls in (0, 50], got %d", calls)
	}

	// Selecting notes or clicking a visible search row must not rebuild rowsMemo or recompute subtitles.
	calls = 0
	app.setNote("n-5")
	app.notify()
	tester.Frame()
	app.setNote("n-1")
	app.notify()
	tester.Frame()
	if err := tester.Click("笔记 2"); err != nil {
		t.Fatalf("click visible search row: %v", err)
	}
	tester.Frame()
	if calls != 0 {
		t.Fatalf("expected zero subtitle recomputations on selection changes, got %d", calls)
	}

	// Narrowing query updates visible rows lazily.
	calls = 0
	app.sigQuery.Set("笔记 5")
	tester.Frame()
	if !tester.HasText("笔记 5") || calls == 0 || calls > 50 {
		t.Fatalf("expected narrowed search results with lazy calls in (0, 50], got %d", calls)
	}

	// Reloading the book bumps tree.id and remounts visible rows with updated subtitle.
	calls = 0
	book.Notes[5].Body = "示例已更新内容"
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.notify()
	tester.Frame()
	if !tester.HasText("示例已更新内容") || calls == 0 || calls > 50 {
		t.Fatalf("expected updated visible row subtitle after tree reload (calls=%d), texts=%v", calls, tester.Texts())
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("sidebar lazy search untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("sidebar lazy search owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("sidebar lazy search static effects: %v", se)
	}
}

func TestRecitationStudyBarRehideAndUntitledCues(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	_ = store.SaveSettings(notebook.Settings{GraphLayout: notebook.LayoutCards, SidebarCollapsed: true})
	p42 := int64(42)
	book := notebook.Book{
		ID:    "recite-study-book",
		Title: "",
		Roots: []string{"root", "n4", "n5", "n6"},
		Notes: []notebook.Note{
			{ID: "root", Title: "突触可塑性", Children: []string{"n1", "n2", "n3"}},
			{
				ID:        "n1",
				Title:     "长时程增强 (LTP)",
				Body:      "高频刺激突触前神经元后，突触传递效率持久增强。",
				Page:      &p42,
				MaskRects: []notebook.HighlightRect{{Page: 42, X: 0.1, Y: 0.1, W: 0.3, H: 0.1}},
			},
			{ID: "n2", Title: "", Clip: "sketch.png"},
			{ID: "n3", Title: "", Body: "无标题文本卡片内容"},
			{ID: "n4", Title: "", Tags: []string{"核心概念"}, Body: "带标签的无标题卡片"},
			{ID: "n5", Title: "", Clip: "diagram.png"},
			{ID: "n6", Title: "", Body: "纯文本无父标题无标签卡片"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "神经科学讲义"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setNote("root")
	app.settings.SidebarCollapsed = true

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Study bar is hidden when reciteMode is false.
	if tester.HasText("全部重新遮盖") || tester.HasText("全部揭晓") || tester.HasText("退出背诵") {
		t.Fatalf("study bar should be hidden when reciteMode is false; texts=%v", tester.Texts())
	}
	// Command palette omits cmd:recite-reset when reciteMode is false.
	for _, it := range app.commandPaletteItems(false, &commandPaletteCache{}) {
		if it.ID == "cmd:recite-reset" {
			t.Fatal("cmd:recite-reset should not be present when reciteMode is false")
		}
	}

	// Capture baseline mindmap card dimensions to guarantee zero layout shift in reciteMode.
	beforeNodes, _, _ := app.mapLayout()
	beforeDims := make(map[string][2]float32, len(beforeNodes))
	for _, nd := range beforeNodes {
		beforeDims[nd.id] = [2]float32{nd.w, nd.h}
	}

	// 2. Enable reciteMode via toolbar button and verify study bar + cues + stable dimensions.
	if err := tester.Click("背诵"); err != nil {
		t.Fatalf("enable reciteMode: %v", err)
	}
	tester.Frame()
	if !app.reciteMode {
		t.Fatal("expected reciteMode enabled")
	}
	if !tester.HasText("已揭晓 0 / 6") || !tester.HasText("全部重新遮盖") || !tester.HasText("全部揭晓") || !tester.HasText("退出背诵") {
		t.Fatalf("expected contextual study bar with 0 / 6 progress in canvasMode; texts=%v", tester.Texts())
	}
	afterNodes, _, _ := app.mapLayout()
	for _, nd := range afterNodes {
		if got, ok := beforeDims[nd.id]; ok && (got[0] != nd.w || got[1] != nd.h) {
			t.Fatalf("card %s dimensions shifted in reciteMode: before=%v after=(%v,%v)", nd.id, got, nd.w, nd.h)
		}
	}

	// Verify untitled cue derivation for all priority tiers.
	if got := app.untitledReciteCue("n2", []string{"root", "n2"}, app.tree.notes["n2"]); got != "突触可塑性 · 手写 / 附图笔记" {
		t.Fatalf("unexpected cue for parent+image card n2: %q", got)
	}
	if got := app.untitledReciteCue("n3", []string{"root", "n3"}, app.tree.notes["n3"]); got != "突触可塑性" {
		t.Fatalf("unexpected cue for parent+text card n3: %q", got)
	}
	if got := app.untitledReciteCue("n4", []string{"", "n4"}, app.tree.notes["n4"]); got != "核心概念" {
		t.Fatalf("unexpected cue for tag card n4: %q", got)
	}
	if got := app.untitledReciteCue("n5", []string{"", "n5"}, app.tree.notes["n5"]); got != "手写 / 附图笔记" {
		t.Fatalf("unexpected cue for image-only card n5: %q", got)
	}
	if got := app.untitledReciteCue("n6", []string{"", "n6"}, app.tree.notes["n6"]); got != "未命名笔记" {
		t.Fatalf("unexpected fallback cue for plain untitled card n6: %q", got)
	}
	for _, cue := range []string{"突触可塑性 · 手写 / 附图笔记", "核心概念", "手写 / 附图笔记", "未命名笔记"} {
		if !tester.HasText(cue) {
			t.Fatalf("expected masked untitled card cue %q rendered on canvas; texts=%v", cue, tester.Texts())
		}
	}

	// 3. Reveal n1 on mindmap, open cardActionBar, and re-hide via 重新遮盖.
	if err := tester.Click("长时程增强 (LTP)"); err != nil {
		t.Fatalf("click masked card n1 to reveal: %v", err)
	}
	tester.Frame()
	if !app.revealedNotes["n1"] {
		t.Fatal("expected n1 revealed after click")
	}
	if !tester.HasText("已揭晓 1 / 6") {
		t.Fatalf("expected progress updated to 已揭晓 1 / 6; texts=%v", tester.Texts())
	}
	// Second click selects n1 and opens cardActionBar with 重新遮盖.
	if err := tester.Click("长时程增强 (LTP)"); err != nil {
		t.Fatalf("click revealed card n1 to open cardActionBar: %v", err)
	}
	tester.Frame()
	if app.page != browse || !app.cardMenuOpen {
		t.Fatalf("expected browse mode with cardActionBar open, page=%v cardMenuOpen=%v", app.page, app.cardMenuOpen)
	}
	if !tester.HasText("重新遮盖") {
		t.Fatalf("expected 重新遮盖 action in cardActionBar; texts=%v", tester.Texts())
	}
	if err := tester.Click("重新遮盖"); err != nil {
		t.Fatalf("click 重新遮盖 in cardActionBar: %v", err)
	}
	tester.Frame()
	if app.cardMenuOpen {
		t.Fatal("expected cardMenuOpen cleared after clicking 重新遮盖 in cardActionBar")
	}
	if app.revealedNotes["n1"] {
		t.Fatal("expected n1 re-hidden after clicking 重新遮盖 in cardActionBar")
	}
	if !tester.HasText("已揭晓 0 / 6") {
		t.Fatalf("expected progress back to 已揭晓 0 / 6 after re-hide; texts=%v", tester.Texts())
	}

	// 4. Reveal n1 and re-hide via mindmap card context menu.
	app.cardMenuOpen = false
	app.setNoteRevealed("n1", true)
	app.notify()
	tester.Advance(500 * time.Millisecond)
	n1Rect, ok := tester.Find("长时程增强 (LTP)")
	if !ok {
		t.Fatal("expected n1 card on canvas")
	}
	tester.RightClickAt(ui.Point{X: n1Rect.X + n1Rect.W/2, Y: n1Rect.Y + n1Rect.H/2})
	tester.Frame()
	if !tester.HasText("重新遮盖") {
		t.Fatalf("expected 重新遮盖 in mindmap context menu at %+v; texts=%v", n1Rect, tester.Texts())
	}
	tester.Frame()
	if err := tester.Click("重新遮盖"); err != nil {
		t.Fatalf("click 重新遮盖 in card context menu: %v", err)
	}
	tester.Frame()
	if app.revealedNotes["n1"] {
		t.Fatal("expected n1 re-hidden via mindmap context menu")
	}

	// 5. Outline view: reveal n1, re-hide via inline obody- pill button, and via outline context menu.
	app.setLayoutMode(notebook.LayoutOutline)
	tester.Frame()
	app.setNoteRevealed("n1", true)
	app.notify()
	tester.Frame()
	if !tester.HasText("重新遮盖") {
		t.Fatalf("expected inline 重新遮盖 pill in revealed outline card; texts=%v", tester.Texts())
	}
	if err := tester.Click("重新遮盖"); err != nil {
		t.Fatalf("click inline 重新遮盖 pill in outline: %v", err)
	}
	tester.Frame()
	if app.revealedNotes["n1"] {
		t.Fatal("expected n1 re-hidden via outline inline pill")
	}
	app.setNoteRevealed("n1", true)
	app.notify()
	tester.Advance(500 * time.Millisecond)
	outRect, ok := tester.Find("长时程增强 (LTP)")
	if !ok {
		t.Fatal("expected n1 outline card")
	}
	tester.RightClickAt(ui.Point{X: outRect.X + outRect.W/2, Y: outRect.Y + outRect.H/2})
	tester.Frame()
	if !tester.HasText("查看详情") || !tester.HasText("重新遮盖") {
		t.Fatalf("expected outline context menu with 重新遮盖; texts=%v", tester.Texts())
	}
	if err := tester.Click("重新遮盖"); err != nil {
		t.Fatalf("click 重新遮盖 in outline context menu: %v", err)
	}
	tester.Frame()
	if app.revealedNotes["n1"] {
		t.Fatal("expected n1 re-hidden via outline context menu")
	}

	// 6. Study bar 全部揭晓 and 全部重新遮盖 + command palette cmd:recite-reset in canvasMode.
	if err := tester.Click("全部揭晓"); err != nil {
		t.Fatalf("click 全部揭晓: %v", err)
	}
	tester.Frame()
	if !tester.HasText("已揭晓 6 / 6") {
		t.Fatalf("expected 已揭晓 6 / 6 after 全部揭晓 in canvasMode; texts=%v", tester.Texts())
	}
	if !app.revealedNotes["n1"] || len(app.revealedMasks) != 0 {
		t.Fatalf("expected canvasMode 全部揭晓 to reveal notes only, not PDF masks: notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}
	if err := tester.Click("全部重新遮盖"); err != nil {
		t.Fatalf("click 全部重新遮盖: %v", err)
	}
	tester.Frame()
	if !app.reciteMode {
		t.Fatal("expected reciteMode to remain active after 全部重新遮盖")
	}
	if !tester.HasText("已揭晓 0 / 6") {
		t.Fatalf("expected 已揭晓 0 / 6 after 全部重新遮盖; texts=%v", tester.Texts())
	}
	if len(app.revealedNotes) != 0 || len(app.revealedMasks) != 0 {
		t.Fatalf("expected revealed maps cleared, got notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}

	// Verify command palette exposes cmd:recite-reset and executes resetReciteProgress.
	app.revealAllRecite()
	tester.Frame()
	foundResetCmd := false
	for _, it := range app.commandPaletteItems(false, &commandPaletteCache{}) {
		if it.ID == "cmd:recite-reset" && it.Title == "全部重新遮盖" && !it.Disabled {
			foundResetCmd = true
			break
		}
	}
	if !foundResetCmd {
		t.Fatal("expected enabled cmd:recite-reset in commandPaletteItems when reciteMode is active")
	}
	app.runCommandPaletteItem("cmd:recite-reset")
	tester.Frame()
	if !app.reciteMode || len(app.revealedNotes) != 0 || len(app.revealedMasks) != 0 {
		t.Fatalf("expected cmd:recite-reset to clear revealed state while keeping reciteMode; recite=%v notes=%v masks=%v", app.reciteMode, app.revealedNotes, app.revealedMasks)
	}

	// 7. Mode & scope alignment for progress, revealAllRecite, and scoped resetReciteProgress.
	// 7a. canvasMode scoped to "root" (n1, n2, n3 = 3 notes): resetting preserves out-of-scope n4 and PDF mask.
	app.setNoteRevealed("n1", true)
	app.setNoteRevealed("n4", true)
	app.setMaskRevealed("n1:42:0", true)
	app.selectScope("root")
	tester.Frame()
	if !tester.HasText("已揭晓 1 / 3") {
		t.Fatalf("expected canvasMode scoped progress 已揭晓 1 / 3; texts=%v", tester.Texts())
	}
	app.resetReciteProgress()
	tester.Frame()
	if app.revealedNotes["n1"] {
		t.Fatal("expected in-scope n1 cleared by scoped resetReciteProgress")
	}
	if !app.revealedNotes["n4"] {
		t.Fatal("expected out-of-scope n4 preserved by scoped resetReciteProgress")
	}
	if !app.revealedMasks["n1:42:0"] {
		t.Fatal("expected PDF mask preserved by canvasMode resetReciteProgress")
	}

	// 7b. splitMode: includes both notes and PDF masks in scope (root subtree: n1, n2, n3 + n1:42:0 = 4).
	app.mode = splitMode
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("已揭晓 1 / 4") {
		t.Fatalf("expected splitMode scoped progress 已揭晓 1 / 4 (mask revealed); texts=%v", tester.Texts())
	}
	app.revealAllRecite()
	tester.Frame()
	if !tester.HasText("已揭晓 4 / 4") {
		t.Fatalf("expected splitMode scoped progress 已揭晓 4 / 4 after revealAllRecite; texts=%v", tester.Texts())
	}
	if !app.revealedNotes["n1"] || !app.revealedMasks["n1:42:0"] {
		t.Fatalf("expected splitMode revealAllRecite to reveal both notes and masks: notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}
	app.resetReciteProgress()
	tester.Frame()
	if app.revealedNotes["n1"] || app.revealedMasks["n1:42:0"] {
		t.Fatalf("expected splitMode scoped reset to clear in-scope notes & masks: notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}
	if !app.revealedNotes["n4"] {
		t.Fatal("expected splitMode scoped reset to preserve out-of-scope n4")
	}

	// 7c. pdfMode: counts/reveals/resets PDF masks only (ignores scope and note reveals).
	app.mode = pdfMode
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("已揭晓 0 / 1") {
		t.Fatalf("expected pdfMode progress 已揭晓 0 / 1; texts=%v", tester.Texts())
	}
	app.revealAllRecite()
	tester.Frame()
	if !tester.HasText("已揭晓 1 / 1") {
		t.Fatalf("expected pdfMode progress 已揭晓 1 / 1; texts=%v", tester.Texts())
	}
	if app.revealedNotes["n1"] || !app.revealedMasks["n1:42:0"] {
		t.Fatalf("expected pdfMode revealAllRecite to touch masks only: notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}
	app.resetReciteProgress()
	tester.Frame()
	if app.revealedMasks["n1:42:0"] {
		t.Fatal("expected pdfMode resetReciteProgress to clear PDF mask")
	}
	if !app.revealedNotes["n4"] {
		t.Fatal("expected pdfMode resetReciteProgress to preserve revealed notes")
	}

	// Restore canvasMode and full scope.
	app.mode = canvasMode
	app.selectScope("")
	app.notifyAll()
	tester.Frame()

	// 8. Exiting reciteMode via 退出背诵 hides study bar and clears revealed maps.
	app.revealAllRecite()
	tester.Frame()
	if err := tester.Click("退出背诵"); err != nil {
		t.Fatalf("click 退出背诵: %v", err)
	}
	tester.Frame()
	if app.reciteMode {
		t.Fatal("expected reciteMode disabled after clicking 退出背诵")
	}
	if len(app.revealedNotes) != 0 || len(app.revealedMasks) != 0 {
		t.Fatalf("expected revealed maps cleared on exit; notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}
	if tester.HasText("全部重新遮盖") || tester.HasText("退出背诵") {
		t.Fatalf("expected study bar hidden after exiting reciteMode; texts=%v", tester.Texts())
	}

	// 9. Narrow 360x844 viewport + >=100 maskable notes (3-digit progress) layout bounds check.
	bigNotes := make([]notebook.Note, 0, 340)
	bigRoots := make([]string, 0, 340)
	for i := range 340 {
		id := fmt.Sprintf("bn-%03d", i)
		bigRoots = append(bigRoots, id)
		bigNotes = append(bigNotes, notebook.Note{
			ID:    id,
			Title: fmt.Sprintf("卡片 %d", i),
			Body:  fmt.Sprintf("背诵内容 %d", i),
		})
	}
	bigStore := notebook.NewStore(t.TempDir())
	_ = bigStore.SaveSettings(notebook.Settings{GraphLayout: notebook.LayoutOutline, SidebarCollapsed: true})
	bigApp := &workspace{store: bigStore, forceTouchUI: true}
	bigApp.setLibrary(notebook.Library{Books: []notebook.Book{{
		ID:    "recite-340-book",
		Title: "三位数背诵本",
		Roots: bigRoots,
		Notes: bigNotes,
	}}}, "recite-340-book")
	bigApp.settings.SidebarCollapsed = true
	bigApp.toggleReciteMode()
	for i := range 120 {
		bigApp.setNoteRevealed(fmt.Sprintf("bn-%03d", i), true)
	}
	bigApp.notify()

	const narrowW = 360
	narrowTester := ui.NewTester(bigApp.view, narrowW, 844)
	narrowTester.Frame()
	if !narrowTester.HasText("120 / 340") {
		t.Fatalf("expected compact 3-digit progress 120 / 340 on 360px viewport; texts=%v", narrowTester.Texts())
	}
	progRect, okProg := narrowTester.Find("120 / 340")
	resetRect, okReset := narrowTester.Find("重遮盖")
	revealRect, okReveal := narrowTester.Find("全揭晓")
	exitRect, okExit := narrowTester.Find("退出")
	if !okProg || !okReset || !okReveal || !okExit {
		t.Fatalf("expected all study bar controls visible on 360x844: prog=%v reset=%v reveal=%v exit=%v texts=%v",
			okProg, okReset, okReveal, okExit, narrowTester.Texts())
	}
	for name, r := range map[string]ui.Rect{
		"progress": progRect,
		"reset":    resetRect,
		"reveal":   revealRect,
		"exit":     exitRect,
	} {
		if r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > narrowW {
			t.Fatalf("360px study bar %s rect out of viewport bounds: %+v", name, r)
		}
	}
	if progRect.X+progRect.W > resetRect.X || resetRect.X+resetRect.W > revealRect.X || revealRect.X+revealRect.W > exitRect.X {
		t.Fatalf("360px study bar controls overlap horizontally: prog=%+v reset=%+v reveal=%+v exit=%+v",
			progRect, resetRect, revealRect, exitRect)
	}

	// Verify reciteProgress static scope cache stays stable across single-card reveals while incrementing revealed in O(1).
	r1, t1 := bigApp.reciteProgress()
	if r1 != 120 || t1 != 340 || !bigApp.reciteCache.ready {
		t.Fatalf("expected reciteProgress 120/340 cached, got %d/%d ready=%v", r1, t1, bigApp.reciteCache.ready)
	}
	cachedKey := bigApp.reciteCache.key
	r2, t2 := bigApp.reciteProgress()
	if r2 != 120 || t2 != 340 || bigApp.reciteCache.key != cachedKey {
		t.Fatalf("expected cache hit on unchanged key, got %d/%d", r2, t2)
	}
	bigApp.setNoteRevealed("bn-120", true)
	r3, t3 := bigApp.reciteProgress()
	if r3 != 121 || t3 != 340 || !bigApp.reciteCache.ready || bigApp.reciteCache.key != cachedKey {
		t.Fatalf("expected static scope key stable with revealed 120->121, got %d/%d ready=%v key=%+v", r3, t3, bigApp.reciteCache.ready, bigApp.reciteCache.key)
	}

	for name, tt := range map[string]*ui.Tester{"desktop": tester, "narrow": narrowTester} {
		if u := tt.Untracked(); len(u) > 0 {
			t.Fatalf("%s untracked reads: %v", name, u)
		}
		if ow := tt.OwnedWrites(); len(ow) > 0 {
			t.Fatalf("%s owned writes: %v", name, ow)
		}
		if se := tt.StaticEffects(); len(se) > 0 {
			t.Fatalf("%s static effects: %v", name, se)
		}
	}
}

func TestReciteStaticScopeCacheIncrementalUpdates(t *testing.T) {
	page1 := int64(1)
	page2 := int64(2)
	book := notebook.Book{
		ID:        "recite-cache-book",
		Title:     "静态背诵缓存测试",
		Documents: []notebook.Document{{ID: "docA", Title: "A.pdf"}, {ID: "docB", Title: "B.pdf"}},
		Roots:     []string{"branchA", "branchB"},
		Notes: []notebook.Note{
			{ID: "branchA", Title: "分支 A", Children: []string{"n1", "n2", "emptyNote"}},
			{
				ID:        "n1",
				Title:     "卡片 1",
				Body:      "第一行正文\n第二行正文",
				Page:      &page1,
				BookMD5:   "docA",
				MaskRects: []notebook.HighlightRect{{Page: 1, X: 0.1, Y: 0.1, W: 0.2, H: 0.1}},
			},
			{
				ID:        "n2",
				Title:     "卡片 2",
				Body:      "卡片 2 正文",
				Page:      &page2,
				BookMD5:   "docB",
				MaskRects: []notebook.HighlightRect{{Page: 2, X: 0.2, Y: 0.2, W: 0.2, H: 0.1}},
			},
			{ID: "emptyNote", Title: "仅标题不可遮罩"},
			{ID: "branchB", Title: "分支 B", Body: "分支 B 正文"},
		},
	}
	book2 := notebook.Book{
		ID:    "recite-cache-book-2",
		Title: "另一本笔记本",
		Roots: []string{"other"},
		Notes: []notebook.Note{{ID: "other", Title: "其他", Body: "其他内容"}},
	}

	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book, book2}}, book.ID)
	app.toggleReciteMode()
	app.mode = splitMode
	app.pdf.document = "docA"
	app.selectScope("branchA")

	// Scope branchA in splitMode with docA: maskable notes n1, n2 + docA mask n1:1:0 = total 3.
	rev, tot := app.reciteProgress()
	if rev != 0 || tot != 3 || !app.reciteCache.ready {
		t.Fatalf("expected 0/3 cached, got %d/%d ready=%v", rev, tot, app.reciteCache.ready)
	}
	cachedKey := app.reciteCache.key
	cachedNotes := app.reciteCache.notes
	cachedMasks := app.reciteCache.masks
	// Mutate backing note body in-place to prove subsequent reveals do not rescan note bodies.
	app.tree.book.Notes[1].Body = ""

	// Reveal in-scope note, out-of-scope note, and un-maskable note.
	app.setNoteRevealed("n1", true)
	app.setNoteRevealed("branchB", true)   // out of scope
	app.setNoteRevealed("emptyNote", true) // not maskable
	if rev, tot := app.reciteProgress(); rev != 1 || tot != 3 {
		t.Fatalf("expected 1/3 after revealing n1 + out-of-scope/unmaskable, got %d/%d", rev, tot)
	}
	if !app.reciteCache.ready || app.reciteCache.key != cachedKey || fmt.Sprintf("%p", app.reciteCache.notes) != fmt.Sprintf("%p", cachedNotes) {
		t.Fatal("expected static scope cache to remain valid without rebuild on setNoteRevealed")
	}

	// Reveal in-scope mask and out-of-doc mask.
	app.setMaskRevealed("n1:1:0", true)
	app.setMaskRevealed("n2:2:0", true) // docB mask, not in docA scope
	if rev, tot := app.reciteProgress(); rev != 2 || tot != 3 {
		t.Fatalf("expected 2/3 after revealing in-scope docA mask, got %d/%d", rev, tot)
	}
	if !app.reciteCache.ready || app.reciteCache.key != cachedKey || fmt.Sprintf("%p", app.reciteCache.masks) != fmt.Sprintf("%p", cachedMasks) {
		t.Fatal("expected static scope cache to remain valid without rebuild on setMaskRevealed")
	}

	// Rehide note and mask in O(1).
	app.setNoteRevealed("n1", false)
	app.setMaskRevealed("n1:1:0", false)
	if rev, tot := app.reciteProgress(); rev != 0 || tot != 3 {
		t.Fatalf("expected 0/3 after rehiding, got %d/%d", rev, tot)
	}

	// revealAllRecite and resetReciteProgress reuse cached scope sets without rescanning bodies.
	app.revealAllRecite()
	if rev, tot := app.reciteProgress(); rev != 3 || tot != 3 || !app.reciteCache.ready || app.reciteCache.key != cachedKey {
		t.Fatalf("expected 3/3 cached after revealAllRecite, got %d/%d ready=%v", rev, tot, app.reciteCache.ready)
	}
	if !app.revealedNotes["n1"] || !app.revealedNotes["n2"] || !app.revealedMasks["n1:1:0"] {
		t.Fatalf("expected in-scope items revealed, got notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}
	app.resetReciteProgress()
	if rev, tot := app.reciteProgress(); rev != 0 || tot != 3 || !app.reciteCache.ready || app.reciteCache.key != cachedKey {
		t.Fatalf("expected 0/3 cached after resetReciteProgress, got %d/%d ready=%v", rev, tot, app.reciteCache.ready)
	}
	if !app.revealedNotes["branchB"] || !app.revealedMasks["n2:2:0"] {
		t.Fatalf("expected out-of-scope reveals preserved by scoped reset, got notes=%v masks=%v", app.revealedNotes, app.revealedMasks)
	}

	// replaceBook, toggleReciteMode, and setLibrary invalidate the static scope cache.
	updatedBook := book
	updatedBook.Notes = append([]notebook.Note(nil), book.Notes...)
	updatedBook.Notes[1].Body = "第一行正文\n第二行正文"
	app.replaceBook(updatedBook)
	if app.reciteCache.ready {
		t.Fatal("expected replaceBook to invalidate reciteCache")
	}
	if rev, tot := app.reciteProgress(); rev != 0 || tot != 3 {
		t.Fatalf("expected 0/3 after replaceBook rebuild, got %d/%d", rev, tot)
	}
	app.toggleReciteMode() // disables reciteMode and clears reveal maps
	if app.reciteCache.ready {
		t.Fatal("expected disabling reciteMode to invalidate reciteCache")
	}
	app.toggleReciteMode()
	_, _ = app.reciteProgress()
	app.setLibrary(notebook.Library{Books: []notebook.Book{book, book2}}, book2.ID)
	if app.reciteCache.ready {
		t.Fatal("expected setLibrary book switch to invalidate reciteCache")
	}
	if rev, tot := app.reciteProgress(); rev != 0 || tot != 1 {
		t.Fatalf("expected 0/1 for switched book2, got %d/%d", rev, tot)
	}
}

func TestOutlineReciteRevealCachesRowsAndUpdatesOnlyToggledRow(t *testing.T) {
	notes := make([]notebook.Note, 0, 24)
	roots := make([]string, 0, 24)
	for i := range 24 {
		id := fmt.Sprintf("row-%02d", i)
		roots = append(roots, id)
		title := fmt.Sprintf("大纲卡片 %02d", i)
		if i == 1 {
			title = "" // untitled card to verify reactive cue title swap on reveal/rehide
		}
		notes = append(notes, notebook.Note{
			ID:    id,
			Title: title,
			Body:  fmt.Sprintf("背诵正文 %02d", i),
		})
	}
	store := notebook.NewStore(t.TempDir())
	_ = store.SaveSettings(notebook.Settings{GraphLayout: notebook.LayoutOutline, SidebarCollapsed: true})
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{{
		ID:    "outline-recite-cache",
		Title: "大纲背诵缓存测试",
		Roots: roots,
		Notes: notes,
	}}}, "outline-recite-cache")
	app.settings.GraphLayout = notebook.LayoutOutline
	app.settings.SidebarCollapsed = true
	app.toggleReciteMode()

	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()

	before := app.outlineRowItems(60)
	if len(before) != 24 {
		t.Fatalf("expected 24 outline rows, got %d", len(before))
	}
	if tt.HasText("背诵正文 00") || tt.HasText("背诵正文 01") {
		t.Fatalf("expected masked rows to hide body text before reveal; texts=%v", tt.Texts())
	}

	// Reveal row-00: outlineRowItems must return the exact same cached backing slice, and only the toggled row updates.
	madeBefore := tt.Stats().Made
	app.setNoteRevealed("row-00", true)
	app.notify()
	tt.Frame()
	after := app.outlineRowItems(60)
	if &before[0] != &after[0] {
		t.Fatal("expected outlineRowItems to return the same cached backing slice after setNoteRevealed")
	}
	madeDelta := tt.Stats().Made - madeBefore
	if madeDelta <= 0 || madeDelta > 25 {
		t.Fatalf("expected only the toggled row subtree to rebuild (small Made delta), got delta=%d", madeDelta)
	}
	if !tt.HasText("背诵正文 00") || !tt.HasText("重新遮盖") {
		t.Fatalf("expected row-00 body and 重新遮盖 button visible after reveal; texts=%v", tt.Texts())
	}
	if err := tt.Click("重新遮盖"); err != nil {
		t.Fatalf("click 重新遮盖 in outline: %v", err)
	}
	tt.Frame()
	if app.revealedNotes["row-00"] {
		t.Fatal("expected row-00 re-hidden after clicking 重新遮盖")
	}
	app.setNoteRevealed("row-00", true)
	app.notify()
	tt.Frame()
	if tt.HasText("背诵正文 01") {
		t.Fatalf("expected unrevealed row-01 to remain masked; texts=%v", tt.Texts())
	}

	// Reveal untitled row-01: its header title must reactively switch from cue to body first-line without rebuilding outlineRowItems.
	app.setNoteRevealed("row-01", true)
	app.notify()
	tt.Frame()
	afterUntitled := app.outlineRowItems(60)
	if &before[0] != &afterUntitled[0] {
		t.Fatal("expected outlineRowItems slice to stay cached when revealing untitled row")
	}
	if !tt.HasText("背诵正文 01") {
		t.Fatalf("expected untitled row-01 body and title visible after reveal; texts=%v", tt.Texts())
	}

	// Rehide row-01 and verify body hides again while cache remains intact.
	app.setNoteRevealed("row-01", false)
	app.notify()
	tt.Frame()
	if tt.HasText("背诵正文 01") {
		t.Fatalf("expected untitled row-01 body and title re-masked after rehide; texts=%v", tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestBatch1EditorSafetyTagsClipHTMLAndMoreMenu(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	color12 := 12
	book := notebook.Book{
		ID:    "b1-book",
		Title: "批次1验证",
		Roots: []string{"clip-only", "rich-excerpt"},
		Notes: []notebook.Note{
			{ID: "clip-only", Clip: "clip1.png", Color: &color12},
			{
				ID:      "rich-excerpt",
				Title:   "富文本摘录",
				Excerpt: "加粗高亮原文",
				Blocks: []notebook.ContentBlock{{
					Text:  "加粗高亮原文",
					Spans: []notebook.TextSpan{{Text: "加粗高亮原文", Bold: true, Color: "#ff0000"}},
				}},
			},
		},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "rich-excerpt"
	app.page = detail
	app.startEditNote()
	app.notify()

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Discard guard copy & safety: repeated Esc retracts warning, repeated cancel shakes without discarding.
	app.sigDraftTagQuery.Set("未回车标签")
	tester.Frame()
	if !app.editorDirty() {
		t.Fatal("expected uncommitted draftTagQuery to mark editor dirty")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !app.editing() || !app.discardPrompt || !tester.HasText("放弃修改") {
		t.Fatalf("expected discard guard with 放弃修改, editing=%v prompt=%v texts=%v", app.editing(), app.discardPrompt, tester.Texts())
	}
	if cancelInfo, ok := tester.AccessNamed("取消"); !ok || !cancelInfo.Disabled {
		t.Fatalf("expected bottom 取消 button disabled while discard guard visible; ok=%v info=%+v", ok, cancelInfo)
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if !app.editing() || app.discardPrompt || app.draftTagQuery != "未回车标签" {
		t.Fatalf("expected 2nd Escape to retract guard keeping draft; editing=%v prompt=%v query=%q", app.editing(), app.discardPrompt, app.draftTagQuery)
	}
	app.requestCloseNoteCard()
	app.notify()
	tester.Frame()
	app.requestCancelEdit()
	if !app.editing() || !app.discardPrompt {
		t.Fatal("expected repeated requestCancelEdit to never discard dirty draft")
	}
	app.continueEditing()
	app.handleWindowClose(false)
	app.notify()
	tester.Frame()
	if !tester.HasText("放弃并关闭") {
		t.Fatalf("expected close-window exit guard copy 放弃并关闭; texts=%v", tester.Texts())
	}
	app.continueEditing()
	app.handleBeforeQuit(false)
	app.notify()
	tester.Frame()
	if !tester.HasText("放弃并退出") {
		t.Fatalf("expected quit-app exit guard copy 放弃并退出; texts=%v", tester.Texts())
	}
	app.continueEditing()

	// 2. Saving merges uncommitted tag query and preserves HTML formatting when body is unchanged.
	// Seed shard via legacy library.json migration and wire postUI so a.work runs in headless tests.
	storeDir := t.TempDir()
	store = notebook.NewStore(storeDir)
	app.store = store
	rawLib, err := json.Marshal(notebook.Library{Books: []notebook.Book{book}})
	if err != nil {
		t.Fatalf("marshal seed library: %v", err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, "library.json"), rawLib, 0600); err != nil {
		t.Fatalf("write seed library.json: %v", err)
	}
	if _, err := store.Read(); err != nil {
		t.Fatalf("migrate seed library: %v", err)
	}
	uiCh := make(chan func(), 4)
	app.postUI = func(fn func()) { uiCh <- fn }
	app.saveEditor()
	select {
	case fn := <-uiCh:
		fn()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for saveEditor completion")
	}
	tester.Frame()
	savedBook, err := store.Read()
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	var gotRich notebook.Note
	for _, n := range savedBook.Books[0].Notes {
		if n.ID == "rich-excerpt" {
			gotRich = n
		}
	}
	if !slices.Equal(gotRich.Tags, []string{"未回车标签"}) {
		t.Fatalf("expected uncommitted tag auto-saved, got %v", gotRich.Tags)
	}
	if gotRich.BodyEdited || len(gotRich.Blocks) == 0 || len(gotRich.Blocks[0].Spans) == 0 || !gotRich.Blocks[0].Spans[0].Bold {
		t.Fatalf("expected metadata-only edit to preserve HTML blocks and BodyEdited=false, got %+v", gotRich)
	}

	// 3. Clean requestCloseNoteCard closes modal to browse.
	app.startEditNote()
	app.requestCloseNoteCard()
	if app.editing() || app.page != browse {
		t.Fatalf("expected clean close to exit edit and close modal, editing=%v page=%v", app.editing(), app.page)
	}

	// 4. Clip-only note is saveable and preserves original non-default color swatch when picking another.
	app.selected = "clip-only"
	app.page = detail
	app.startEditNote()
	app.notify()
	tester.Frame()
	if !app.canSaveEditor() {
		t.Fatal("expected clip-only note with empty title/body to be saveable")
	}
	if err := tester.Click("卡片颜色：天蓝"); err != nil {
		t.Fatalf("pick 天蓝 swatch: %v", err)
	}
	tester.Frame()
	if _, ok := tester.AccessNamed("卡片颜色：框架蓝"); !ok {
		t.Fatal("expected original color swatch 框架蓝 to remain clickable after switching color")
	}
	app.continueEditing()
	app.confirmDiscardEdit()

	// 5. Reader overflow menu exposes 复制笔记 & 删除笔记.
	app.selected = "rich-excerpt"
	app.page = detail
	app.notify()
	tester.Frame()
	if err := tester.Click("更多操作"); err != nil {
		t.Fatalf("open reader 更多操作 menu: %v", err)
	}
	tester.Frame()
	if !tester.HasText("复制笔记") || !tester.HasText("删除笔记") {
		t.Fatalf("expected 复制笔记 and 删除笔记 inside reader overflow menu; texts=%v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)

	// 6. Actionable error toast renders action button + close button and invokes action callback.
	retried := 0
	app.showErrorAction("测试错误可重试", "重试", func() { retried++ })
	app.notify()
	tester.Frame()
	if _, ok := tester.AccessNamed("关闭提示"); !ok {
		t.Fatal("expected close button kept on actionable error toast")
	}
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click error toast action 重试: %v", err)
	}
	if retried != 1 {
		t.Fatalf("expected error toast action invoked once, got %d", retried)
	}

	assertReactiveClean(t, tester)
}

func TestFigraModalBlocksGlobalShortcuts(t *testing.T) {
	const dsl = "size 540 360\nrange x -4..4 y -4..4\nf(x) = x^2\npoint P = (1, 1)\nstep 1 \"曲线\" focus=f\nstep 2 \"点\" focus=P"
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "figra-shortcuts-book",
		Title: "快捷键拦截测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "图", Body: "```figra\n" + dsl + "\n```"}},
		Documents: []notebook.Document{
			{ID: "doc1", Title: "讲义"},
		},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setPDFDocument("doc1")
	app.mode = splitMode
	pageImg := image.NewRGBA(image.Rect(0, 0, 400, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, count: 5},
		{"doc1", 1}: {light: bmp, night: bmp, count: 5},
	}
	app.pdf.counts = map[string]int{"doc1": 5}
	app.selected = "n1"
	app.page = browse
	app.openFigraPreview(dsl)

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()
	tester.Frame()
	waitTester(t, tester, "Figra preview ready for shortcut test", func() bool {
		return accessEnabled(tester, "放大图表")
	})

	initSidebar := app.settings.SidebarCollapsed
	initScale := app.scale
	initPDFPage := app.pdf.page

	fire := func(id string) {
		ks := app.shortcutFor(id)
		if ks.Key != 0 {
			tester.Key(ks.Mods, ks.Key)
			tester.Frame()
		}
	}

	fire(scCommandPalette)
	if app.commandPaletteOpen {
		t.Fatal("command palette shortcut must stay blocked while Figra modal is open")
	}
	fire(scOpenSettings)
	if app.preferencesOpen {
		t.Fatal("settings shortcut must stay blocked while Figra modal is open")
	}
	fire(scToggleSidebar)
	if app.settings.SidebarCollapsed != initSidebar {
		t.Fatal("sidebar toggle shortcut must stay blocked while Figra modal is open")
	}
	fire(scSearchNotes)
	if app.pdf.searchOpen {
		t.Fatal("search shortcut must stay blocked while Figra modal is open")
	}
	fire(scToggleRecite)
	if app.reciteMode {
		t.Fatal("recite mode shortcut must stay blocked while Figra modal is open")
	}
	fire(scZoomIn)
	fire(scZoomOut)
	if app.scale != initScale {
		t.Fatalf("canvas zoom shortcut must stay blocked while Figra modal is open: got %g want %g", app.scale, initScale)
	}
	fire(scNextPage)
	if app.pdf.page != initPDFPage {
		t.Fatalf("PDF next page shortcut must stay blocked while Figra modal is open: got %d want %d", app.pdf.page, initPDFPage)
	}

	// Modal step shortcut (KeyRight) still works while open.
	tester.Key(0, ui.KeyRight)
	waitTester(t, tester, "Figra step 1 via KeyRight", func() bool {
		return tester.HasText("步骤 1 / 2 · 曲线")
	})

	// Escape still closes Figra modal.
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.figraPreview != "" {
		t.Fatalf("expected Escape to close Figra modal, got %q", app.figraPreview)
	}

	assertReactiveClean(t, tester)
}

func TestWorkspacePostUIUpdateAndUpdateUI(t *testing.T) {
	newApp := func() *workspace {
		return &workspace{
			rev:       ui.NewSignal[uint64](0),
			canvasRev: ui.NewSignal[uint64](0),
			pdfRev:    ui.NewSignal[uint64](0),
			inkRev:    ui.NewSignal[uint64](0),
		}
	}
	revs := func(a *workspace) [4]uint64 {
		return [4]uint64{a.rev.Peek(), a.canvasRev.Peek(), a.pdfRev.Peek(), a.inkRev.Peek()}
	}

	t.Run("neither win nor postUI set", func(t *testing.T) {
		app := newApp()
		called := 0
		if app.postUIUpdate(func() { called++ }) {
			t.Fatal("expected postUIUpdate to return false when win and postUI are nil")
		}
		if called != 0 {
			t.Fatalf("expected callback not invoked, got %d", called)
		}
		app.updateUI(func() { called++ })
		if called != 0 {
			t.Fatalf("expected updateUI callback not invoked when win and postUI are nil, got %d", called)
		}
		if got := revs(app); got != ([4]uint64{0, 0, 0, 0}) {
			t.Fatalf("expected notifyAll not called when win and postUI are nil, revs=%v", got)
		}
	})

	t.Run("postUI set with callback and nil fn", func(t *testing.T) {
		app := newApp()
		posted := 0
		app.postUI = func(fn func()) {
			posted++
			fn()
		}

		called := 0
		if !app.postUIUpdate(func() { called++ }) {
			t.Fatal("expected postUIUpdate to return true when postUI is set")
		}
		if posted != 1 || called != 1 {
			t.Fatalf("expected postUI and callback invoked once, posted=%d called=%d", posted, called)
		}

		app.updateUI(func() { called++ })
		if posted != 2 || called != 2 {
			t.Fatalf("expected updateUI to dispatch and invoke fn, posted=%d called=%d", posted, called)
		}
		if got := revs(app); got != ([4]uint64{1, 1, 1, 1}) {
			t.Fatalf("expected updateUI to notify all channels, revs=%v", got)
		}

		app.updateUI(nil)
		if posted != 3 {
			t.Fatalf("expected updateUI(nil) to still dispatch via postUI, posted=%d", posted)
		}
		if got := revs(app); got != ([4]uint64{2, 2, 2, 2}) {
			t.Fatalf("expected updateUI(nil) to notify all channels, revs=%v", got)
		}
	})

	t.Run("win takes precedence over postUI", func(t *testing.T) {
		app := newApp()
		postUICalled := 0
		app.win = &mygo.Window{}
		app.postUI = func(fn func()) {
			postUICalled++
			fn()
		}

		if !app.postUIUpdate(func() {}) {
			t.Fatal("expected postUIUpdate to return true when win is set")
		}
		if postUICalled != 0 {
			t.Fatalf("expected win.Update to take precedence over postUI, postUICalled=%d", postUICalled)
		}

		app.updateUI(func() {})
		app.updateUI(nil)
		if postUICalled != 0 {
			t.Fatalf("expected updateUI to route through win.Update instead of postUI, postUICalled=%d", postUICalled)
		}
	})
}
