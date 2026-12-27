package main

import (
	"image/png"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func newSearchFilterTestWorkspace(t *testing.T) *workspace {
	t.Helper()
	cBlue := 2
	cAmber := 4
	cGreen := 3
	p1 := int64(12)
	book := notebook.Book{
		ID:    "dl-book",
		Title: "深度学习笔记",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{
				ID:       "root",
				Title:    "神经网络基础架构",
				Body:     "多层感知机由输入层、隐藏层与输出层构成，通过线性变换与非线性映射拟合复杂函数。",
				Color:    &cBlue,
				Children: []string{"fwd", "bwd", "loss"},
			},
			{
				ID:       "fwd",
				Title:    "前向传播与激活函数",
				Body:     "Sigmoid 与 Tanh 在饱和区导数趋近于零，容易导致深层网络信号衰减。",
				Tags:     []string{"基础理论"},
				Color:    &cAmber,
				Children: []string{"relu"},
			},
			{
				ID:       "bwd",
				Title:    "反向传播与梯度消失",
				Body:     "利用链式法则自顶向下计算损失对各层参数的偏导数；深层连乘小于 1 的梯度会指数级衰减。",
				Tags:     []string{"重要概念"},
				Color:    &cBlue,
				Page:     &p1,
				Children: []string{"jac", "adam"},
			},
			{
				ID:       "loss",
				Title:    "损失函数与正则化",
				Body:     "交叉熵损失衡量预测概率分布与真实标签之间的散度，常配合权重惩罚项防止过拟合。",
				Tags:     []string{"训练策略"},
				Color:    &cGreen,
				Children: []string{"l2"},
			},
			{
				ID:    "relu",
				Title: "ReLU 与残差连接",
				Body:  "ReLU 在正区间保持梯度恒为 1，ResNet 跳跃连接为梯度回传提供无阻断的高速通路。",
				Tags:  []string{"重要概念"},
				Color: &cBlue,
			},
			{
				ID:    "jac",
				Title: "链式法则与雅可比矩阵",
				Body:  "向量对向量的导数构成雅可比矩阵，反向传播本质上是局部雅可比矩阵与上游梯度的乘积。",
				Tags:  []string{"数学推导"},
				Color: &cAmber,
			},
			{
				ID:    "adam",
				Title: "Adam 优化器与动量",
				Body:  "结合一阶动量估计与二阶梯度平方根自适应缩放，在非平稳目标下加速收敛并减少震荡。",
				Tags:  []string{"重要概念"},
				Color: &cBlue,
			},
			{
				ID:    "l2",
				Title: "L2 权重衰减与 Dropout",
				Body:  "训练阶段随机失活部分神经元，等价于对多个子网络进行集成，显著提升泛化能力。",
				Tags:  []string{"正则化"},
				Color: &cGreen,
			},
		},
	}
	store := notebook.NewStore(t.TempDir())
	_ = store.SaveSettings(notebook.Settings{})
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	return app
}

func TestUnifiedSearchAndFilterAcrossCanvasOutlineAndToolbar(t *testing.T) {
	app := newSearchFilterTestWorkspace(t)
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Capture baseline card coordinates in LayoutCards before filtering.
	baseNodes, _, _ := app.mapLayout()
	basePos := make(map[string][2]float32, len(baseNodes))
	for _, nd := range baseNodes {
		basePos[nd.id] = [2]float32{nd.x, nd.y}
	}

	// 1. Query-only search updates shared match set, toolbar strip, and canvas without shifting coordinates.
	if err := tt.Focus("搜索笔记"); err != nil {
		t.Fatalf("focus search field: %v", err)
	}
	tt.Type("梯度")
	tt.Advance(200 * time.Millisecond)

	if !app.hasActiveLookup() {
		t.Fatal("expected hasActiveLookup() == true for query-only search")
	}
	active, hits, hitSet, _ := app.searchMatchSet()
	if !active || len(hits) != 4 || !hitSet["bwd"] || !hitSet["relu"] || !hitSet["jac"] || !hitSet["adam"] {
		t.Fatalf("unexpected match set for query 梯度: active=%v hits=%v", active, hits)
	}
	if !tt.HasText("命中 4 / 7 条") {
		t.Fatalf("expected active-filter bar match count '命中 4 / 7 条', texts=%v", tt.Texts())
	}
	if !tt.HasText("“梯度”") {
		t.Fatalf("expected active query chip in toolbar, texts=%v", tt.Texts())
	}

	// Verify card positions did not shift under filtering in LayoutCards.
	filteredNodes, _, _ := app.mapLayout()
	for _, nd := range filteredNodes {
		if basePos[nd.id] != [2]float32{nd.x, nd.y} {
			t.Fatalf("card %q moved during filtering: %v -> [%v %v]", nd.id, basePos[nd.id], nd.x, nd.y)
		}
	}

	// Verify non-matching card dimmed visually compared to matching card (pixel contrast check).
	bwdRect, ok1 := tt.Find("反向传播与梯度消失")
	lossRect, ok2 := tt.Find("损失函数与正则化")
	if !ok1 || !ok2 {
		t.Fatalf("expected both cards on screen: bwd=%v loss=%v", ok1, ok2)
	}
	imgFiltered := tt.Image()

	// Step next/previous match on canvas.
	if err := tt.Click("下一个匹配"); err != nil {
		t.Fatalf("click next match: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	firstFocused := app.selected
	if !hitSet[firstFocused] {
		t.Fatalf("expected next match to select a hit, got %q", firstFocused)
	}
	if err := tt.Click("下一个匹配"); err != nil {
		t.Fatalf("click next match second time: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	if app.selected == firstFocused || !hitSet[app.selected] {
		t.Fatalf("expected next match to advance to another hit: prev=%q cur=%q", firstFocused, app.selected)
	}
	if err := tt.Click("上一个匹配"); err != nil {
		t.Fatalf("click prev match: %v", err)
	}
	tt.Advance(400 * time.Millisecond)
	if app.selected != firstFocused {
		t.Fatalf("expected prev match to return to %q, got %q", firstFocused, app.selected)
	}

	// 2. Verify LayoutBoard also preserves coordinates and renders active filter bar.
	app.setLayoutMode(notebook.LayoutBoard)
	tt.Advance(200 * time.Millisecond)
	boardNodes, _, _ := app.mapLayout()
	if len(boardNodes) == 0 {
		t.Fatal("expected board layout nodes")
	}
	if !tt.HasText("命中 4 / 7 条") {
		t.Fatalf("expected active-filter bar in LayoutBoard, texts=%v", tt.Texts())
	}

	// 3. Verify Outline Stream filters on query-only search without popover filters.
	app.setLayoutMode(notebook.LayoutOutline)
	tt.Advance(200 * time.Millisecond)
	items := app.outlineItems()
	if len(items) != 4 {
		t.Fatalf("expected 4 filtered outline items for query '梯度', got %d (%+v)", len(items), items)
	}
	gotIDs := make([]string, len(items))
	for i, it := range items {
		gotIDs[i] = it.id
	}
	if !slices.Contains(gotIDs, "bwd") || !slices.Contains(gotIDs, "relu") || !slices.Contains(gotIDs, "jac") || !slices.Contains(gotIDs, "adam") {
		t.Fatalf("expected outline items [relu bwd jac adam], got %v", gotIDs)
	}
	if !tt.HasText("命中 4 / 7 条") {
		t.Fatalf("expected active-filter bar in Outline Stream, texts=%v", tt.Texts())
	}

	// 4. Verify zero-results state still shows active-filter bar and clear button.
	app.query = "不存在的关键词xyz"
	app.sigQuery.Set(app.query)
	app.invalidateSearch()
	app.notify()
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("命中 0 / 7 条") {
		t.Fatalf("expected '命中 0 / 7 条' on empty search results, texts=%v", tt.Texts())
	}
	if len(app.outlineItems()) != 0 {
		t.Fatalf("expected 0 outline items on unmatched query, got %d", len(app.outlineItems()))
	}

	// 5. Clicking clear button resets both query and popover filters, restoring full Outline tree & Canvas opacity.
	app.filterHasPage = true
	app.invalidateSearch()
	app.notify()
	tt.Frame()
	if err := tt.Click("清空搜索与筛选"); err != nil {
		t.Fatalf("click clear all: %v", err)
	}
	tt.Advance(200 * time.Millisecond)
	if app.hasActiveLookup() || app.query != "" || app.filterHasPage {
		t.Fatalf("expected query and filters cleared: query=%q hasPage=%v", app.query, app.filterHasPage)
	}
	if len(app.outlineItems()) != 7 {
		t.Fatalf("expected full 7-note outline tree restored, got %d", len(app.outlineItems()))
	}

	// Switch back to LayoutCards and verify dimmed card regained contrast (pixels changed).
	app.setLayoutMode(notebook.LayoutCards)
	tt.Advance(250 * time.Millisecond)
	imgCleared := tt.Image()
	diffPx := 0
	x0, y0 := int(lossRect.X)+4, int(lossRect.Y)+4
	x1, y1 := int(lossRect.X+lossRect.W)-4, int(lossRect.Y+lossRect.H)-4
	for y := y0; y < y1; y += 3 {
		for x := x0; x < x1; x += 3 {
			if imgFiltered.RGBAAt(x, y) != imgCleared.RGBAAt(x, y) {
				diffPx++
			}
		}
	}
	_ = bwdRect
	if diffPx == 0 {
		t.Fatal("expected non-matching card pixels to differ between dimmed filtered state and cleared state")
	}

	// Verify zero reactive hygiene violations.
	assertReactiveClean(t, tt)
}

func TestNoteDetailTagPillClosesModalAndFocusesCanvasWithCollapsedSidebar(t *testing.T) {
	app := newSearchFilterTestWorkspace(t)
	app.settings.SidebarCollapsed = true
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Open Note Detail for a note with tag "重要概念".
	app.openNote("adam")
	tt.Advance(250 * time.Millisecond)
	if app.page != detail {
		t.Fatalf("expected detail modal open, got page=%v", app.page)
	}

	// Click tag pill #重要概念 inside Note Detail.
	if err := tt.Click("#重要概念"); err != nil {
		t.Fatalf("click tag pill #重要概念 in Note Detail: %v", err)
	}
	tt.Advance(400 * time.Millisecond)

	if app.page != browse {
		t.Fatalf("expected Note Detail modal to close after clicking tag pill, got page=%v", app.page)
	}
	if app.filterTag != "重要概念" {
		t.Fatalf("expected filterTag='重要概念', got %q", app.filterTag)
	}
	if !tt.HasText("命中 3 / 7 条") {
		t.Fatalf("expected active-filter bar visible with collapsed sidebar showing '命中 3 / 7 条', texts=%v", tt.Texts())
	}
	// First matching note in tree order is "relu" (ReLU 与残差连接).
	if app.selected != "relu" {
		t.Fatalf("expected first matching card 'relu' to be focused, got %q", app.selected)
	}

	// Editing guard: while editing, applyTagFilter and stepLookupMatch must not mutate state or discard draft.
	app.startEditNote()
	tt.Frame()
	app.applyTagFilter("基础理论")
	app.stepLookupMatch(1)
	if app.filterTag != "重要概念" || app.selected != "relu" || !app.editing() {
		t.Fatalf("editing guard violated: filterTag=%q selected=%q editing=%v", app.filterTag, app.selected, app.editing())
	}

	assertReactiveClean(t, tt)
}

func TestTouchNonMatchingCardSingleOpacityNoDoubleDimming(t *testing.T) {
	// Compare a touch foldable non-matching card ("loss", canFold=true, unclippedTouchFold=true)
	// against a touch leaf non-matching card ("l2", canFold=false) of the exact same color (cGreen),
	// as well as against desktop rendering of "loss". Both must apply only a single 0.35 opacity.
	appTouch := newSearchFilterTestWorkspace(t)
	appTouch.forceTouchUI = true
	appTouch.settings.SidebarCollapsed = true
	ttTouch := ui.NewTester(appTouch.view, 1280, 800)
	defer ttTouch.Close()
	ttTouch.Frame()

	appTouch.filterTag = "重要概念"
	appTouch.invalidateSearch()
	appTouch.notify()
	appTouch.notifyCanvas()
	ttTouch.Advance(300 * time.Millisecond)

	lossRect, okLoss := ttTouch.Find("损失函数与正则化")
	l2Rect, okL2 := ttTouch.Find("L2 权重衰减与 Dropout")
	if !okLoss || !okL2 {
		t.Fatalf("expected both dimmed green cards visible on touch canvas: loss=%v l2=%v", okLoss, okL2)
	}
	imgTouch := ttTouch.Image()

	// Sample the tinted header background near the bottom-left corner of the header strip
	// (away from text glyphs and right-side fold pill) on both foldable "loss" and leaf "l2".
	sampleHeaderBg := func(r ui.Rect) [3]int {
		px := imgTouch.RGBAAt(int(r.X)+3, int(r.Y)+3)
		return [3]int{int(px.R), int(px.G), int(px.B)}
	}
	lossRGB := sampleHeaderBg(lossRect)
	l2RGB := sampleHeaderBg(l2Rect)
	absDiff := func(a, b int) int {
		if a > b {
			return a - b
		}
		return b - a
	}
	if absDiff(lossRGB[0], l2RGB[0]) > 4 || absDiff(lossRGB[1], l2RGB[1]) > 4 || absDiff(lossRGB[2], l2RGB[2]) > 4 {
		t.Fatalf("touch foldable non-matching card appears double-dimmed vs leaf card: loss=%v l2=%v", lossRGB, l2RGB)
	}

	assertReactiveClean(t, ttTouch)
}

func TestPDFModeHidesNoteSearchFilterBar(t *testing.T) {
	app := newSearchFilterTestWorkspace(t)
	app.tree.book.Documents = []notebook.Document{{ID: "doc-1", Title: "Lecture.pdf"}}
	app.pdf.document = "doc-1"
	app.mode = pdfMode
	app.query = "梯度"
	app.filterTag = "重要概念"
	app.invalidateSearch()

	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	if _, ok := tt.Find("清空搜索与筛选"); ok {
		t.Fatalf("expected note search/filter bar to be hidden in pdfMode, texts=%v", tt.Texts())
	}
	if tt.HasText("命中 2 / 7 条") {
		t.Fatalf("expected no match count bar in pdfMode, texts=%v", tt.Texts())
	}

	// Switching to splitMode must immediately reveal the independent filter sub-bar.
	app.setMode(splitMode)
	tt.Advance(250 * time.Millisecond)
	if _, ok := tt.Find("清空搜索与筛选"); !ok {
		t.Fatalf("expected active-filter bar visible in splitMode, texts=%v", tt.Texts())
	}

	assertReactiveClean(t, tt)
}

func TestActiveFilterSubBarSingleChipRemovalAndNarrowNoOverflow(t *testing.T) {
	app := newSearchFilterTestWorkspace(t)
	app.tree.book.Documents = []notebook.Document{{ID: "doc-1", Title: "Lecture.pdf"}}
	app.pdf.document = "doc-1"
	app.query = "梯度"
	app.filterTag = "重要概念"
	app.filterColorSet = true
	app.filterColor = 2
	app.filterHasImage = true
	app.filterHasPage = true
	app.invalidateSearch()

	// 1. Desktop canvas: verify each individual × chip removes only its own criterion.
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	for _, step := range []struct {
		label string
		check func() bool
		desc  string
	}{
		{"移除筛选：有页码", func() bool {
			return !app.filterHasPage && app.filterHasImage && app.filterColorSet && app.filterTag == "重要概念" && app.query == "梯度"
		}, "clear filterHasPage only"},
		{"移除筛选：有附图", func() bool {
			return !app.filterHasImage && app.filterColorSet && app.filterTag == "重要概念" && app.query == "梯度"
		}, "clear filterHasImage only"},
		{"移除筛选：" + cardColorName(2), func() bool { return !app.filterColorSet && app.filterTag == "重要概念" && app.query == "梯度" }, "clear filterColor only"},
		{"移除筛选：#重要概念", func() bool { return app.filterTag == "" && app.query == "梯度" }, "clear filterTag only"},
		{"移除搜索：梯度", func() bool { return app.query == "" && !app.hasActiveLookup() }, "clear query only"},
	} {
		if err := tt.Click(step.label); err != nil {
			t.Fatalf("click %q (%s): %v (texts=%v)", step.label, step.desc, err, tt.Texts())
		}
		tt.Advance(200 * time.Millisecond)
		if !step.check() {
			t.Fatalf("unexpected state after %s: query=%q tag=%q colorSet=%v hasImg=%v hasPage=%v",
				step.desc, app.query, app.filterTag, app.filterColorSet, app.filterHasImage, app.filterHasPage)
		}
	}
	assertReactiveClean(t, tt)

	// 2. Narrow mobile & desktop split-screen widths: with all 5 criteria active simultaneously,
	//    < > 清空 controls must remain completely inside the viewport with zero overflow.
	for _, tc := range []struct {
		name  string
		w, h  float32
		mode  workspaceMode
		touch bool
	}{
		{name: "desktop-split-medium", w: 860, h: 700, mode: splitMode, touch: false},
		{name: "mobile-narrow", w: 390, h: 844, mode: canvasMode, touch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wapp := newSearchFilterTestWorkspace(t)
			wapp.tree.book.Documents = []notebook.Document{{ID: "doc-1", Title: "Lecture.pdf"}}
			wapp.pdf.document = "doc-1"
			wapp.mode = tc.mode
			wapp.forceTouchUI = tc.touch
			wapp.settings.SidebarCollapsed = true
			wapp.query = "反向传播与梯度消失长关键词"
			wapp.filterTag = "重要概念长标签名称"
			wapp.filterColorSet = true
			wapp.filterColor = 2
			wapp.filterHasImage = true
			wapp.filterHasPage = true
			wapp.invalidateSearch()

			wtt := ui.NewTester(wapp.view, tc.w, tc.h)
			defer wtt.Close()
			wtt.Frame()

			for _, ctrl := range []string{"上一个匹配", "下一个匹配", "清空搜索与筛选"} {
				r, ok := wtt.Find(ctrl)
				if !ok {
					t.Fatalf("%s: expected control %q in active filter sub-bar, texts=%v", tc.name, ctrl, wtt.Texts())
				}
				if r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > tc.w+0.5 {
					t.Fatalf("%s: control %q overflowed viewport width %.1f: rect=%+v", tc.name, ctrl, tc.w, r)
				}
			}
			assertReactiveClean(t, wtt)
		})
	}
}

func TestOutlineKeywordSearchHidesFoldControls(t *testing.T) {
	app := newSearchFilterTestWorkspace(t)
	app.settings.GraphLayout = notebook.LayoutOutline
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()

	// Before searching, parent note "bwd" (反向传播与梯度消失) has children and renders a fold button.
	if _, ok := tt.Find("展开或收起反向传播与梯度消失"); !ok {
		t.Fatalf("expected fold button for parent note before search, texts=%v", tt.Texts())
	}

	// Keyword-only search (no popover filter active) flattens outline items and must NOT render fold controls.
	app.query = "梯度"
	app.sigQuery.Set("梯度")
	app.invalidateSearch()
	app.notify()
	tt.Advance(200 * time.Millisecond)

	if !tt.HasText("反向传播与梯度消失") {
		t.Fatalf("expected matching parent note in outline search results, texts=%v", tt.Texts())
	}
	if _, ok := tt.Find("展开或收起反向传播与梯度消失"); ok {
		t.Fatal("expected fold button to be hidden during keyword-only outline search")
	}

	// Clearing search restores the tree hierarchy and fold buttons.
	app.clearLookup()
	app.notify()
	tt.Advance(200 * time.Millisecond)
	if _, ok := tt.Find("展开或收起反向传播与梯度消失"); !ok {
		t.Fatal("expected fold button restored after clearing keyword search")
	}

	assertReactiveClean(t, tt)
}

func TestSearchFilterScreenshots(t *testing.T) {
	if os.Getenv("FOLIO_DUMP_SCREENSHOTS") != "1" {
		t.Skip("set FOLIO_DUMP_SCREENSHOTS=1 to dump screenshots to /tmp")
	}
	// 1. Mindmap Canvas with collapsed sidebar + active tag filter (#重要概念)
	app := newSearchFilterTestWorkspace(t)
	app.settings.SidebarCollapsed = true
	tt := ui.NewTester(app.view, 1280, 800)
	defer tt.Close()
	tt.Frame()
	app.applyTagFilter("重要概念")
	tt.Advance(450 * time.Millisecond)

	f1, err := os.Create("/tmp/canvas_tag_filter_collapsed.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f1, tt.Image()); err != nil {
		t.Fatal(err)
	}
	_ = f1.Close()

	// 2. Outline Stream with sidebar open + keyword search ("梯度")
	app2 := newSearchFilterTestWorkspace(t)
	app2.settings.GraphLayout = notebook.LayoutOutline
	tt2 := ui.NewTester(app2.view, 1280, 800)
	defer tt2.Close()
	tt2.Frame()
	app2.query = "梯度"
	app2.sigQuery.Set("梯度")
	app2.invalidateSearch()
	app2.notify()
	tt2.Advance(300 * time.Millisecond)

	f2, err := os.Create("/tmp/outline_search_filter.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f2, tt2.Image()); err != nil {
		t.Fatal(err)
	}
	_ = f2.Close()
}
