package main

import (
	"bytes"
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestWorkbenchCanvasGesturesAndSettings(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{ID: "book", Title: "微积分", Roots: []string{"note"},
		Notes: []notebook.Note{{ID: "note", Title: "收敛性", Body: "级数的收敛条件"}}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	click := func(s string) {
		t.Helper()
		if err := tester.Click(s); err != nil {
			t.Fatal(err)
		}
	}
	click("折叠侧边栏")
	if settings, err := app.store.ReadSettings(); err != nil || !settings.SidebarCollapsed {
		t.Fatalf("collapsed state was not saved: %+v, %v", settings, err)
	}
	click("设置")
	click("深色")
	if app.settings.Appearance != "dark" || !tester.HasText("笔记本管理") {
		t.Fatalf("settings did not render or apply: %+v", app.settings)
	}
	tester.Key(0, ui.KeyEscape)
	if app.preferencesOpen {
		t.Fatal("Escape did not close settings")
	}
	origin := app.panX
	tester.Press(ui.Point{X: 150, Y: 210}, 0)
	tester.MoveTo(ui.Point{X: 230, Y: 255})
	tester.Release(ui.Point{X: 230, Y: 255})
	if app.panX < origin+75 {
		t.Fatalf("canvas did not pan: %g -> %g", origin, app.panX)
	}
	scale := app.scale
	tester.Pinch(ui.Point{X: 250, Y: 300}, 1.25)
	if app.scale < scale*1.20 {
		t.Fatal("canvas did not zoom")
	}
	if err := tester.Click("收敛性"); err != nil || app.page != browse || !app.cardMenuOpen {
		t.Fatalf("first click on canvas node should open action bar: %v (page %v menu %v)", err, app.page, app.cardMenuOpen)
	}
	if err := tester.Click("收敛性"); err != nil || app.page != detail {
		t.Fatalf("double-click on canvas node did not open detail: %v (page %v)", err, app.page)
	}
	tester.Key(0, ui.KeyEscape)

	tester.UsePointer(ui.PointerPen, .18)
	tester.Press(ui.Point{X: 210, Y: 240}, 0)
	tester.UsePointer(ui.PointerPen, .75)
	tester.MoveTo(ui.Point{X: 230, Y: 244})
	tester.MoveTo(ui.Point{X: 250, Y: 239})
	tester.MoveTo(ui.Point{X: 275, Y: 243})
	tester.Advance(500 * time.Millisecond)
	if len(app.drawing.gesture.regularized) != 2 {
		t.Fatal("holding a near-straight stroke did not preview a line")
	}
	tester.Release(ui.Point{X: 275, Y: 243})
	data, err := app.store.ReadDrawing(book.ID)
	if err != nil || len(data.Ink) != 1 || len(data.Ink[0].Points) != 2 || data.Ink[0].Points[0].Pressure == 0 {
		t.Fatalf("vector stroke was not saved: %+v, %v", data, err)
	}
	tester.UsePointer(ui.PointerMouse, 0)
	click("撤销手写")
	if len(app.drawing.data.Ink) != 0 {
		t.Fatal("undo did not remove the stroke")
	}
	click("重做手写")
	if len(app.drawing.data.Ink) != 1 {
		t.Fatal("redo did not restore the stroke")
	}
}

func TestGraphLayoutModesAndMultiBranchExpansion(t *testing.T) {
	page14 := int64(14)
	colorBlue := 2
	colorHeader := 12
	colorRed := 7
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "book-layouts",
		Title: "高等数学解题方法",
		Roots: []string{"g1", "g2"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "函数与导数", Color: &colorHeader, Style: 1, Children: []string{"n1", "n2"}},
			{ID: "g2", Title: "圆锥曲线", Color: &colorHeader, Style: 1, Children: []string{"n3"}},
			{ID: "n1", Title: "隐零点代换法", Body: "设而不求，将超越项代换为代数项\n第二步利用单调性消参", Color: &colorBlue, Style: 1, Page: &page14},
			{ID: "n2", Title: "极值点偏移", Body: "构造对称差函数证明单调性", Color: &colorRed, Style: 1},
			{ID: "n3", Title: "定比点差法", Body: "利用中点与斜率积消去参数", Color: &colorBlue, Style: 1},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	// Default layout is Rich Card Tree ("cards") and opens fully expanded (like MarginNote) with zero overlap.
	if app.settings.LayoutMode() != notebook.LayoutCards {
		t.Fatalf("expected default layout cards, got %q", app.settings.LayoutMode())
	}
	nodes, _, _ := app.mapLayout()
	seenIDs := map[string]bool{}
	for i, aNode := range nodes {
		seenIDs[aNode.id] = true
		for j := i + 1; j < len(nodes); j++ {
			bNode := nodes[j]
			overlapX := aNode.x < bNode.x+bNode.w && bNode.x < aNode.x+aNode.w
			overlapY := (aNode.y-aNode.h/2) < (bNode.y+bNode.h/2) && (bNode.y-bNode.h/2) < (aNode.y+aNode.h/2)
			if overlapX && overlapY {
				t.Fatalf("nodes %q and %q overlap in cards layout: %+v vs %+v", aNode.id, bNode.id, aNode, bNode)
			}
		}
	}
	if !seenIDs["n1"] || !seenIDs["n3"] {
		t.Fatalf("default full-tree expansion should keep both n1 and n3 visible: %+v", seenIDs)
	}

	// Collapsing and re-expanding an individual branch toggles only that branch.
	app.toggleBranch("g2")
	nodesAfterFold, _, _ := app.mapLayout()
	for _, n := range nodesAfterFold {
		if n.id == "n3" {
			t.Fatal("collapsing g2 should hide n3")
		}
	}
	app.toggleBranch("g2")

	// Switch across all 4 layout modes via Settings UI and verify non-intrusive card selection & persistence.
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	click := func(s string) {
		t.Helper()
		if err := tester.Click(s); err != nil {
			t.Fatal(err)
		}
	}

	// Single-clicking an unselected card selects it in-place and shows the floating action bar without opening modal.
	if !tester.HasText("利用中点与斜率积消去参数") {
		t.Fatal("cards layout should render full card body text inline")
	}
	click("定比点差法")
	if app.page != browse || !app.cardMenuOpen || app.selected != "n3" {
		t.Fatalf("first click on canvas card should select in-place with action bar: page=%v menu=%v sel=%q", app.page, app.cardMenuOpen, app.selected)
	}
	if !tester.HasText("详情") || !tester.HasText("+ 子笔记") {
		t.Fatal("floating card action bar did not render expected actions")
	}
	click("详情")
	if app.page != detail {
		t.Fatalf("clicking 详情 in floating bar did not open detail view: page=%v", app.page)
	}
	tester.Key(0, ui.KeyEscape)

	click("全部笔记")
	click("视图样式：卡片树")
	click("专题框架")
	if app.settings.LayoutMode() != notebook.LayoutBoard {
		t.Fatalf("expected board layout, got %q", app.settings.LayoutMode())
	}
	if _, sections, _ := app.mapLayout(); len(sections) != 2 {
		t.Fatalf("expected 2 board framework sections, got %d", len(sections))
	}
	click("定比点差法")
	if _, sections, _ := app.mapLayout(); len(sections) != 2 {
		t.Fatalf("clicking a card in board layout must not drop sibling sections, got %d", len(sections))
	}

	click("视图样式：专题框架")
	click("大纲流")
	if app.settings.LayoutMode() != notebook.LayoutOutline {
		t.Fatalf("expected outline layout, got %q", app.settings.LayoutMode())
	}
	if !tester.HasText("设而不求，将超越项代换为代数项") {
		t.Fatal("outline stream did not render inline note preview")
	}
	click("隐零点代换法")
	if app.page != detail {
		t.Fatalf("clicking outline card did not open detail view: page=%v", app.page)
	}
	tester.Key(0, ui.KeyEscape)

	click("视图样式：大纲流")
	if tester.HasText("精简树") {
		t.Fatal("layout switcher should no longer offer removed 精简树 option")
	}
	click("专题框架")
	saved, err := app.store.ReadSettings()
	if err != nil || saved.GraphLayout != notebook.LayoutBoard {
		t.Fatalf("graph layout did not persist: %+v, %v", saved, err)
	}
}

func TestTwoDimensionalMultiColumnAndZoomControls(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "book-2d",
		Title: "方法论",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "总框架", Children: []string{"b1"}},
			{ID: "b1", Title: "重点专题", Children: []string{"c1", "c2", "c3", "c4"}},
			{ID: "c1", Title: "卡片一", Body: "第一条内容"},
			{ID: "c2", Title: "卡片二", Body: "第二条内容"},
			{ID: "c3", Title: "卡片三", Body: "第三条内容"},
			{ID: "c4", Title: "卡片四", Body: "第四条内容"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	// Cards mode packs 4 leaf siblings into a 2D multi-column group (multiple distinct X columns, zero overlap).
	nodes, groups, _ := app.mapLayout()
	xs := map[int]bool{}
	for _, n := range nodes {
		if n.inGroup {
			xs[int(n.x)] = true
		}
	}
	if len(groups) != 1 || len(xs) < 2 {
		t.Fatalf("expected 4 leaf cards packed into >=2 columns with 1 leaf-group box, got groups=%d cols=%d", len(groups), len(xs))
	}

	// Board mode also lays out the 4 cards across 2 columns inside the nested framework container.
	app.settings.GraphLayout = notebook.LayoutBoard
	bNodes, bSecs, _ := app.mapLayout()
	bXs := map[int]bool{}
	for _, n := range bNodes {
		bXs[int(n.x)] = true
	}
	if len(bSecs) != 1 || len(bXs) < 2 {
		t.Fatalf("expected board framework to pack 4 cards across >=2 columns, got secs=%d cols=%d", len(bSecs), len(bXs))
	}

	// Verify zoom capsule buttons: zoom in, reset to 100%, zoom out, fit view.
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if err := tester.Click("重置为 100%"); err != nil {
		t.Fatal(err)
	}
	if abs(app.scale-1) > .01 {
		t.Fatalf("reset button did not restore 100%% scale: got %v", app.scale)
	}
	if err := tester.Click("放大"); err != nil {
		t.Fatal(err)
	}
	if app.scale <= 1.1 {
		t.Fatalf("zoom in button did not increase scale: got %v", app.scale)
	}
	if err := tester.Click("适应视图"); err != nil {
		t.Fatal(err)
	}
	if app.scale <= 0 || app.scale > 1.01 {
		t.Fatalf("fit view button produced invalid scale: %v", app.scale)
	}

	// Clicking a framework container header selects it in-place and reveals the floating action bar.
	if err := tester.Click("框架 重点专题"); err != nil {
		t.Fatal(err)
	}
	if app.selected != "b1" || !app.cardMenuOpen || app.page != browse {
		t.Fatalf("clicking framework header did not select in-place: sel=%q menu=%v page=%v", app.selected, app.cardMenuOpen, app.page)
	}

	// Pinch-zooming & dragging starting ON a card both work cleanly without opening detail view.
	if cardRect, ok := tester.Find("卡片一"); ok {
		cx, cy := cardRect.X+cardRect.W/2, cardRect.Y+cardRect.H/2
		prevScale := app.scale
		tester.Pinch(ui.Point{X: cx, Y: cy}, 1.2)
		if app.scale <= prevScale*1.1 {
			t.Fatalf("pinch-zooming directly over a card did not zoom canvas: %v -> %v", prevScale, app.scale)
		}
		prevPan := app.panX
		tester.Press(ui.Point{X: cx, Y: cy}, 0)
		tester.MoveTo(ui.Point{X: cx + 60, Y: cy + 20})
		tester.Release(ui.Point{X: cx + 60, Y: cy + 20})
		if app.panX < prevPan+50 {
			t.Fatalf("dragging starting on a card did not pan canvas: %v -> %v", prevPan, app.panX)
		}
		if app.page != browse {
			t.Fatalf("dragging on a card should not open detail view: page=%v", app.page)
		}
	}

	// Clicking the framework fold pill collapses b1 in-place (not stolen by viewport & no fake "核心卡片"),
	// and clicking the collapsed card's expand pill expands it right back!
	if err := tester.Click("折叠框架重点专题"); err != nil {
		t.Fatal(err)
	}
	_, collapsedSecs, _ := app.mapLayout()
	if app.expanded["b1"] {
		t.Fatal("clicking framework fold pill did not collapse b1")
	}
	for _, s := range collapsedSecs {
		if s.title == "核心卡片" {
			t.Fatalf("collapsing top-level framework must not move it into 核心卡片: %+v", collapsedSecs)
		}
	}
	if err := tester.Click("展开或收起重点专题"); err != nil {
		t.Fatal(err)
	}
	if !app.expanded["b1"] {
		t.Fatal("clicking collapsed card fold pill did not re-expand b1")
	}
}

func TestFullCardExpansionAndRichSpans(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.settings.GraphLayout = notebook.LayoutBoard
	app.settings.SidebarCollapsed = true

	var longLines []string
	for i := 1; i <= 22; i++ {
		longLines = append(longLines, "示例要点与考点详解第"+string(rune('A'+i-1))+"条内容")
	}
	longLines = append(longLines, "尾行重点标记-完全展开不可截断")
	longBody := ""
	for i, ln := range longLines {
		if i > 0 {
			longBody += "\n"
		}
		longBody += ln
	}
	richText := "普通说明" + "红字关键词" + "蓝字例题" + "\n" + longBody

	book := notebook.Book{
		ID:    "rich-book",
		Title: "方法论",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "方法论", Children: []string{"sec"}},
			{ID: "sec", Title: "重点专题", Children: []string{"n1"}},
			{
				ID:    "n1",
				Title: "彩色完整卡片",
				Body:  richText,
				Blocks: []notebook.ContentBlock{{
					Text: richText,
					Spans: []notebook.TextSpan{
						{Text: "普通说明"},
						{Text: "红字关键词", Color: "#ff0000", Bold: true},
						{Text: "蓝字例题", Color: "#2000ff", Underline: true},
						{Text: "\n" + longBody},
					},
				}},
			},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.scale = 0.85
	app.canvasReady = true
	app.recenter = false
	nodes, sections, _ := app.mapLayout()
	world := layoutBounds(nodes, sections)
	app.panX = mapInset - world.X*app.scale
	app.panY = mapInset - world.Y*app.scale

	tester := ui.NewTester(app.view, 1280, 1200)
	tester.Frame()

	if tester.HasText("再次点击查看全文") {
		t.Fatal("card must never show truncation prompt")
	}
	if !tester.HasText("红字关键词") || !tester.HasText("尾行重点标记-完全展开不可截断") {
		t.Fatalf("expected full rich card text including final line to render on canvas; texts=%v", tester.Texts())
	}

	// Verify selecting a card causes ZERO inner layout shift or text re-wrapping (border thickness stays invariant).
	app.selected = "sec"
	app.activeTrail = app.tree.trail("sec")
	tester.Frame()
	beforeImg := tester.Image()
	cardRect, ok := tester.Find("彩色完整卡片")
	if !ok {
		t.Fatal("could not locate card before selection")
	}
	// Click card to select it in-place.
	if err := tester.Click("彩色完整卡片"); err != nil {
		t.Fatalf("select card: %v", err)
	}
	if app.selected != "n1" || app.page != browse {
		t.Fatalf("expected in-place selection of n1, got sel=%q page=%v", app.selected, app.page)
	}
	afterImg := tester.Image()
	// Every pixel inside the card body interior (below header, inside border) must remain pixel-identical.
	x0 := int(cardRect.X) + 8
	x1 := int(cardRect.X+cardRect.W) - 8
	y0 := int(cardRect.Y) + 42
	y1 := int(cardRect.Y+cardRect.H) - 8
	diffPixels := 0
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			if beforeImg.RGBAAt(px, py) != afterImg.RGBAAt(px, py) {
				diffPixels++
			}
		}
	}
	if diffPixels != 0 {
		t.Fatalf("selecting card shifted or re-wrapped inner text: %d body pixels changed", diffPixels)
	}

	// Verify Outline mode also renders full rich text spans cleanly.
	app.settings.GraphLayout = notebook.LayoutOutline
	tester.Frame()
	if !tester.HasText("红字关键词") || !tester.HasText("尾行重点标记-完全展开不可截断") {
		t.Fatal("outline mode did not render rich text block")
	}

	// Verify Detail focus reader renders rich text block cleanly.
	app.selected = "n1"
	app.page = detail
	tester.Frame()
	if !tester.HasText("蓝字例题") || !tester.HasText("尾行重点标记-完全展开不可截断") {
		t.Fatal("detail reader did not render rich text block")
	}
}

func TestMultiBlockCommentsTagsLinksAndMetadata(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.settings.GraphLayout = notebook.LayoutBoard
	app.settings.SidebarCollapsed = true

	blk1 := "第一段核心摘录与定义说明"
	blk2 := "第二段补充评论与注意事项"
	fullBody := blk1 + "\n\n" + blk2
	book := notebook.Book{
		ID:    "meta-book",
		Title: "通用学习集",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "通用学习集", Children: []string{"sec"}},
			{ID: "sec", Title: "专题一", Children: []string{"n1", "n2"}},
			{
				ID:        "n1",
				Title:     "多评论卡片",
				Body:      fullBody,
				BookTitle: "示例参考书",
				Tags:      []string{"重点", "定理"},
				Links:     []string{"n2"},
				UpdatedAt: 1763370300,
				Blocks: []notebook.ContentBlock{
					{Text: blk1},
					{Text: blk2},
				},
			},
			{ID: "n2", Title: "关联定理卡片", Body: "被双向链接引用的卡片内容"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.scale = 1
	app.canvasReady = true
	app.recenter = true

	tester := ui.NewTester(app.view, 1280, 900)
	tester.Frame()

	// Both comment blocks render completely in Canvas mode (no artificial quiz toggle).
	if !tester.HasText(blk1) || !tester.HasText(blk2) {
		t.Fatalf("expected all comment blocks visible on canvas; texts=%v", tester.Texts())
	}
	if tester.HasText("刷题模式") || tester.HasText("显示答案与解析") {
		t.Fatal("generic MarginNote viewer should not inject file-specific quiz mode controls")
	}

	// Verify Outline mode displays both blocks and hashtags.
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notifyAll()
	tester.Frame()
	if !tester.HasText(blk1) || !tester.HasText(blk2) || !tester.HasText("#重点") {
		t.Fatalf("outline mode missing multi-block content or tags; texts=%v", tester.Texts())
	}

	// Verify Detail Focus Reader displays book title, tags, cross-note link, and navigates on link click.
	app.selected = "n1"
	app.page = detail
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("示例参考书") || !tester.HasText("#定理") || !tester.HasText("关联定理卡片") {
		t.Fatalf("detail reader missing book title, tag, or linked note chip; texts=%v", tester.Texts())
	}
	if err := tester.Click("跳转到关联笔记 关联定理卡片"); err != nil {
		t.Fatalf("click linked note chip: %v", err)
	}
	if app.selected != "n2" {
		t.Fatalf("expected clicking linked note chip to jump to n2, got %q", app.selected)
	}
}

func TestHybridBoardMiniTreeLayout(t *testing.T) {
	frameMode := 100
	treeMode := 0
	colorBlue := 2
	colorGreen := 5
	colorCoral := 7
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.settings.GraphLayout = notebook.LayoutBoard
	app.settings.SidebarCollapsed = true

	book := notebook.Book{
		ID:    "hybrid-book",
		Title: "数项级数",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "常数项级数", Children: []string{"sec"}},
			{ID: "sec", Title: "任意项级数", LayoutMode: &frameMode, Color: &colorBlue, Children: []string{"sib", "branch"}},
			{ID: "sib", Title: "交错级数莱布尼茨判别法", Body: "单调递减趋于零则收敛", Color: &colorBlue},
			{ID: "branch", Title: "绝对值相加", LayoutMode: &treeMode, Color: &colorGreen, Children: []string{"c1", "c2"}},
			{ID: "c1", Title: "收敛", Body: "原级数绝对收敛", Color: &colorGreen},
			{ID: "c2", Title: "发散", Body: "再判断原级数是否条件收敛", Color: &colorCoral},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.scale = 1
	app.canvasReady = true
	app.recenter = true

	nodes, sections, _ := app.mapLayout()
	if len(sections) != 1 || sections[0].id != "sec" {
		t.Fatalf("expected outer framework section 'sec' only (mini-tree should not create a framework box), got %+v", sections)
	}
	idxByID := make(map[string]int, len(nodes))
	for i, n := range nodes {
		idxByID[n.id] = i
	}
	bIdx, okB := idxByID["branch"]
	c1Idx, okC1 := idxByID["c1"]
	c2Idx, okC2 := idxByID["c2"]
	if !okB || !okC1 || !okC2 {
		t.Fatalf("missing mini-tree nodes in board layout: %+v", idxByID)
	}
	if nodes[bIdx].parent != -1 {
		t.Fatalf("mini-tree root should have parent=-1, got %d", nodes[bIdx].parent)
	}
	if nodes[c1Idx].parent != bIdx || nodes[c2Idx].parent != bIdx {
		t.Fatalf("mini-tree children must link to branch parent %d for bezier edges: c1=%d c2=%d", bIdx, nodes[c1Idx].parent, nodes[c2Idx].parent)
	}
	if nodes[c1Idx].x <= nodes[bIdx].x+nodes[bIdx].w || nodes[c2Idx].x <= nodes[bIdx].x+nodes[bIdx].w {
		t.Fatalf("mini-tree children should be positioned horizontally right of parent: branch=%+v c1=%+v c2=%+v", nodes[bIdx], nodes[c1Idx], nodes[c2Idx])
	}
	// Verify zero overlap across all rendered cards.
	for i, aNode := range nodes {
		for j := i + 1; j < len(nodes); j++ {
			bNode := nodes[j]
			overlapX := aNode.x < bNode.x+bNode.w && bNode.x < aNode.x+aNode.w
			overlapY := (aNode.y-aNode.h/2) < (bNode.y+bNode.h/2) && (bNode.y-bNode.h/2) < (aNode.y+aNode.h/2)
			if overlapX && overlapY {
				t.Fatalf("hybrid board nodes %q and %q overlap: %+v vs %+v", aNode.id, bNode.id, aNode, bNode)
			}
		}
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if !tester.HasText("绝对值相加") || !tester.HasText("原级数绝对收敛") || !tester.HasText("再判断原级数是否条件收敛") {
		t.Fatalf("hybrid mini-tree cards did not render expected text; texts=%v", tester.Texts())
	}

	// Verify bezier edge pixels actually draw in the corridor between branch right edge and child left edge.
	bRect, okBR := tester.Find("绝对值相加")
	c1Rect, okC1R := tester.Find("收敛")
	if !okBR || !okC1R {
		t.Fatalf("could not locate mini-tree card rects: branch=%v c1=%v", okBR, okC1R)
	}
	img := tester.Image()
	bgPixel := img.RGBAAt(int(bRect.X+bRect.W+4), int(bRect.Y-2))
	edgePixels := 0
	xStart := int(bRect.X + bRect.W + 6)
	xEnd := int(c1Rect.X - 6)
	yStart := int(min(bRect.Y, c1Rect.Y))
	yEnd := int(max(bRect.Y+bRect.H, c1Rect.Y+c1Rect.H))
	for py := yStart; py <= yEnd; py++ {
		for px := xStart; px <= xEnd; px++ {
			if img.RGBAAt(px, py) != bgPixel {
				edgePixels++
			}
		}
	}
	if edgePixels == 0 {
		t.Fatalf("expected bezier edges drawn between mini-tree parent (%+v) and children (%+v), found 0 edge pixels", bRect, c1Rect)
	}
}

func TestBatch3VirtualizationAndReactiveGuards(t *testing.T) {
	const totalNotes = 400
	roots := make([]string, totalNotes)
	notes := make([]notebook.Note, totalNotes)
	for i := range totalNotes {
		id := fmt.Sprintf("n%d", i)
		roots[i] = id
		notes[i] = notebook.Note{
			ID:    id,
			Title: fmt.Sprintf("大纲节点 %d", i),
			Body:  fmt.Sprintf("正文内容 %d", i),
		}
	}
	docID := "doc-virt"
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:        "virt-book",
		Title:     "虚拟化性能测试",
		Roots:     roots,
		Notes:     notes,
		Documents: []notebook.Document{{ID: docID, Title: "长文档", LastPage: 150}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = notebook.LayoutOutline

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// Both outline and sidebar virtualize: head row exists, tail row 399 is off-screen and not mounted.
	if !tester.HasText("大纲节点 0") {
		t.Fatal("expected head row 大纲节点 0 mounted")
	}
	if tester.HasText("大纲节点 399") {
		t.Fatal("expected tail row 大纲节点 399 to stay virtualized off-screen")
	}

	// Selection change via ui.NewSelector stays O(1) instead of rebuilding 400 outline cards.
	before := tester.Stats()
	app.setNote("n1")
	app.notify()
	tester.Frame()
	after := tester.Stats()
	if made := after.Made - before.Made; made > 4 {
		t.Fatalf("expected O(1) element budget on outline selection change across 400 notes, got made=%d", made)
	}

	// PDF search hits list removes 80-item cap and virtualizes 150 hits.
	app.setMode(pdfMode)
	app.pdf.searchOpen = true
	hits := make([]pdfSearchHit, 150)
	for i := range hits {
		hits[i] = pdfSearchHit{Page: i, Snippet: fmt.Sprintf("第 %d 页命中摘要", i+1)}
	}
	app.applyPDFSearchResult(app.pdf.searchSeq, docID, hits, false, nil)
	app.notifyAll()
	tester.Frame()

	if !tester.HasText("1/150") {
		t.Fatalf("expected 1/150 search counter without 80-hit truncation, texts=%v", tester.Texts())
	}
	if tester.HasText("第 150 页命中摘要") {
		t.Fatal("expected off-screen PDF search hit 150 to be virtualized")
	}
	if err := tester.Click("下一处"); err != nil {
		t.Fatalf("click 下一处: %v", err)
	}
	if !tester.HasText("2/150") || app.pdf.searchIndex != 1 {
		t.Fatalf("expected counter 2/150 and searchIndex=1, idx=%d texts=%v", app.pdf.searchIndex, tester.Texts())
	}

	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected reactive owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects reading no signals: %v", se)
	}
}

func TestLargeMindmapScaleAndReactiveInvariants(t *testing.T) {
	const totalNotes = 1000
	const branches = 20
	roots := make([]string, 0, branches)
	notes := make([]notebook.Note, 0, totalNotes)
	perBranch := totalNotes / branches
	idx := 0
	for br := 0; br < branches && idx < totalNotes; br++ {
		rootID := fmt.Sprintf("br-%d", br)
		roots = append(roots, rootID)
		idx++
		var kids []string
		for c := 1; c < perBranch && idx < totalNotes; c++ {
			cid := fmt.Sprintf("card-%d", idx)
			idx++
			kids = append(kids, cid)
			col := idx % 8
			body := fmt.Sprintf("考点解析内容 %d\n补充要点 %d", idx, idx)
			notes = append(notes, notebook.Note{
				ID:    cid,
				Title: fmt.Sprintf("卡片 %d", idx),
				Body:  body,
				Blocks: []notebook.ContentBlock{{
					Text: body,
					Spans: []notebook.TextSpan{
						{Text: fmt.Sprintf("考点解析内容 %d", idx), FontSize: 18},
						{Text: "\n"},
						{Text: fmt.Sprintf("补充要点 %d", idx), Color: "#ff0000", Bold: true, FontSize: 18},
					},
				}},
				Color: &col,
			})
		}
		col := br % 8
		notes = append(notes, notebook.Note{
			ID:       rootID,
			Title:    fmt.Sprintf("专题 %d", br),
			Color:    &col,
			Children: kids,
		})
	}

	book := notebook.Book{
		ID:    "large-mindmap",
		Title: "一千张卡片压测笔记本",
		Roots: roots,
		Notes: notes,
	}

	for _, layout := range []string{notebook.LayoutCards, notebook.LayoutBoard} {
		app := &workspace{store: notebook.NewStore(t.TempDir())}
		app.settings.GraphLayout = layout
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

		tester := ui.NewTester(app.view, 1280, 800)
		sInit0 := tester.Stats()
		tester.Frame()
		sInit1 := tester.Stats()
		initMade := sInit1.Made - sInit0.Made
		// Viewport windowing must avoid mounting all 1000 cards (~15k+ nodes) on initial open.
		if initMade > 4500 {
			t.Fatalf("%s initial frame mounted too many nodes: made=%d", layout, initMade)
		}

		// Local pan keeps mounted widgets intact (0 Made, 0 Shaped).
		sPan0 := tester.Stats()
		app.panX -= 16
		app.panY -= 12
		app.notifyCanvas()
		tester.Frame()
		sPan1 := tester.Stats()
		if made := sPan1.Made - sPan0.Made; made != 0 {
			t.Fatalf("%s pan rebuilt widgets: made=%d", layout, made)
		}
		if shaped := sPan1.Shaped - sPan0.Shaped; shaped != 0 {
			t.Fatalf("%s pan reshaped texts: shaped=%d", layout, shaped)
		}

		// Smooth zoom above LOD threshold keeps mounted cards intact via LivePose (0 Made, 0 Shaped).
		sZoom0 := tester.Stats()
		app.zoomAt(app.scale*0.88, 640, 400)
		app.cancelCameraAnim()
		tester.Frame()
		sZoom1 := tester.Stats()
		if made := sZoom1.Made - sZoom0.Made; made != 0 {
			t.Fatalf("%s zoom rebuilt widgets: made=%d", layout, made)
		}
		if shaped := sZoom1.Shaped - sZoom0.Shaped; shaped > 1 {
			t.Fatalf("%s zoom reshaped card texts (only zoom readout may reshape): shaped=%d", layout, shaped)
		}

		// Selection change updates only the 2 affected cards via Selector (0 Shaped, 0 card rebuilds).
		nodes, _, _ := app.mapLayout()
		target := nodes[min(2, len(nodes)-1)]
		sSel0 := tester.Stats()
		app.setNoteAt(target.id, app.tree.trail(target.id), false)
		app.notify()
		tester.Frame()
		sSel1 := tester.Stats()
		if made := sSel1.Made - sSel0.Made; made > 4 {
			t.Fatalf("%s selection rebuilt unexpected widgets: made=%d", layout, made)
		}
		if shaped := sSel1.Shaped - sSel0.Shaped; shaped != 0 {
			t.Fatalf("%s selection reshaped texts: shaped=%d", layout, shaped)
		}

		// Overview LOD (scale < 0.28) unmounts widget cards and still selects on click.
		app.zoomAt(0.16, 640, 400)
		app.cancelCameraAnim()
		tester.Frame()
		sOv0 := tester.Stats()
		app.panX -= 10
		app.notifyCanvas()
		tester.Frame()
		sOv1 := tester.Stats()
		if made := sOv1.Made - sOv0.Made; made != 0 {
			t.Fatalf("%s overview pan mounted widgets: made=%d", layout, made)
		}

		// Click on an overview node still selects it via canvasPointerInput.
		clickNode := nodes[0]
		sx := app.panX + (clickNode.x+clickNode.w/2)*app.scale
		sy := app.panY + clickNode.y*app.scale
		// Offset by desktop sidebar (240) + main surface padding + toolbar height (~48+8).
		// Use mindmap-viewport bounds directly.
		if vp, ok := tester.Find("无限画布"); ok {
			tester.ClickAt(ui.Point{X: vp.X + sx, Y: vp.Y + sy})
			if app.selected != clickNode.id {
				t.Fatalf("%s overview click did not select %q, got %q", layout, clickNode.id, app.selected)
			}
		}

		if u := tester.Untracked(); len(u) > 0 {
			t.Fatalf("%s untracked reads: %v", layout, u)
		}
		if ow := tester.OwnedWrites(); len(ow) > 0 {
			t.Fatalf("%s owned writes: %v", layout, ow)
		}
		if se := tester.StaticEffects(); len(se) > 0 {
			t.Fatalf("%s static effects: %v", layout, se)
		}
	}
}

func TestShiftWheelHorizontalPanAndScroll(t *testing.T) {
	// 1. Mindmap canvas + card overlay: Shift + vertical wheel pans left/right.
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	book := notebook.Book{
		ID:    "shift-wheel-book",
		Title: "横向滚动测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "中心节点", Body: "测试 Shift+滚轮横向平移"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	vp, ok := tester.Find("无限画布")
	if !ok {
		t.Fatal("mindmap viewport missing")
	}
	vpPt := ui.Point{X: vp.X + vp.W*0.8, Y: vp.Y + vp.H*0.8}

	panX0, panY0 := app.panX, app.panY
	tester.Scroll(vpPt, 0, 120)
	if app.panX != panX0 || math.Abs(float64(app.panY-(panY0-120))) > 0.5 {
		t.Fatalf("plain wheel should pan vertically: before=(%g,%g) after=(%g,%g)", panX0, panY0, app.panX, app.panY)
	}

	tester.HoldModifiers(ui.Shift)
	panX1, panY1 := app.panX, app.panY
	tester.Scroll(vpPt, 0, 120)
	if math.Abs(float64(app.panX-(panX1-120))) > 0.5 || app.panY != panY1 {
		t.Fatalf("Shift+wheel down should pan horizontally left (viewport right): before=(%g,%g) after=(%g,%g)", panX1, panY1, app.panX, app.panY)
	}

	panX2, panY2 := app.panX, app.panY
	tester.Scroll(vpPt, 0, -90)
	if math.Abs(float64(app.panX-(panX2+90))) > 0.5 || app.panY != panY2 {
		t.Fatalf("Shift+wheel up should pan horizontally right (viewport left): before=(%g,%g) after=(%g,%g)", panX2, panY2, app.panX, app.panY)
	}

	// Preserve genuine horizontal scroll deltas even when Shift is held.
	panX3, panY3 := app.panX, app.panY
	tester.Scroll(vpPt, 45, 0)
	if math.Abs(float64(app.panX-(panX3-45))) > 0.5 || app.panY != panY3 {
		t.Fatalf("Shift+horizontal wheel should preserve DX: before=(%g,%g) after=(%g,%g)", panX3, panY3, app.panX, app.panY)
	}

	// Scrolling over a card must also pan horizontally via attachCardOverlayHandlers.
	nodes, _, _ := app.mapLayout()
	if len(nodes) == 0 {
		t.Fatal("expected mindmap nodes")
	}
	cardPt := ui.Point{
		X: vp.X + app.panX + (nodes[0].x+nodes[0].w/2)*app.scale,
		Y: vp.Y + app.panY + nodes[0].y*app.scale,
	}
	panX4, panY4 := app.panX, app.panY
	tester.Scroll(cardPt, 0, 80)
	if math.Abs(float64(app.panX-(panX4-80))) > 0.5 || app.panY != panY4 {
		t.Fatalf("Shift+wheel over card should pan horizontally: before=(%g,%g) after=(%g,%g)", panX4, panY4, app.panX, app.panY)
	}

	// Ctrl+wheel still zooms rather than panning, and keeps cursor world point anchored over a panned/scaled card.
	app.panX, app.panY, app.scale = 180, 260, 0.75
	app.cancelCameraAnim()
	app.notifyCanvas()
	tester.Frame()
	cardCenter := ui.Point{
		X: vp.X + app.panX + (nodes[0].x+nodes[0].w/2)*app.scale,
		Y: vp.Y + app.panY + nodes[0].y*app.scale,
	}
	worldBeforeX := (cardCenter.X - vp.X - app.panX) / app.scale
	worldBeforeY := (cardCenter.Y - vp.Y - app.panY) / app.scale
	tester.HoldModifiers(ui.Ctrl)
	scaleBefore := app.scale
	tester.Scroll(cardCenter, 0, -120)
	if app.scale <= scaleBefore {
		t.Fatalf("Ctrl+wheel up should zoom in: before=%g after=%g", scaleBefore, app.scale)
	}
	worldAfterX := (cardCenter.X - vp.X - app.panX) / app.scale
	worldAfterY := (cardCenter.Y - vp.Y - app.panY) / app.scale
	if math.Abs(float64(worldAfterX-worldBeforeX)) > 0.5 || math.Abs(float64(worldAfterY-worldBeforeY)) > 0.5 {
		t.Fatalf("Ctrl+wheel over card shifted zoom anchor (overlaid scroll): before=(%g,%g) after=(%g,%g)",
			worldBeforeX, worldBeforeY, worldAfterX, worldAfterY)
	}
	tester.HoldModifiers(0)

	// 2. Zoomed PDF ScrollView: Shift + vertical wheel scrolls horizontally.
	tmpPDF := filepath.Join(t.TempDir(), "horizontal.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
		t.Fatalf("write sample pdf: %v", err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatalf("import sample pdf: %v", err)
	}
	app.setLibrary(res.Library, res.BookID)
	docID := app.tree.book.Documents[0].ID
	app.setPDFPage(0)
	pageImg := image.NewRGBA(image.Rect(0, 0, 450, 600))
	draw.Draw(pageImg, pageImg.Bounds(), image.NewUniform(color.RGBA{R: 255, G: 255, B: 255, A: 255}), image.Point{}, draw.Src)
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, 0}: {light: bmp, night: bmp, raster: pageImg, count: 1},
	}
	app.setMode(pdfMode)
	app.pdf.zoom = 3.0
	app.notifyPDF()
	tester.Frame()

	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF page sheet missing")
	}
	scrollX0 := app.pdf.scroll.X()
	scrollY0 := app.pdf.scroll.Y()
	tester.HoldModifiers(ui.Shift)
	tester.Scroll(ui.Point{X: sheet.X + 120, Y: sheet.Y + 120}, 0, 140)
	tester.HoldModifiers(0)
	if app.pdf.scroll.X() <= scrollX0 || app.pdf.scroll.Y() != scrollY0 {
		t.Fatalf("Shift+wheel on zoomed PDF should scroll horizontally: before=(%g,%g) after=(%g,%g) maxX=%g",
			scrollX0, scrollY0, app.pdf.scroll.X(), app.pdf.scroll.Y(), app.pdf.scroll.MaxX())
	}
}

func TestEmojiKeycapNormalizationAndSpans(t *testing.T) {
	if got := normalizeEmojiText("1\u20e3知识性认识\n2\u20e3评价\n\u26a0提示\n\u2733要点"); got != "1\ufe0f\u20e3知识性认识\n2\ufe0f\u20e3评价\n\u26a0\ufe0f提示\n\u2733\ufe0f要点" {
		t.Fatalf("unexpected normalized emoji text: %q", got)
	}
	// Already normalized or ordinary digits/checks must remain unchanged.
	unchanged := "1\ufe0f\u20e3第123章 ✓ ①②③"
	if got := normalizeEmojiText(unchanged); got != unchanged {
		t.Fatalf("expected unchanged text %q, got %q", unchanged, got)
	}
	// Rich span text builds cleanly and splits keycap sequences cleanly on Windows.
	spans := buildUISpans(dark, []notebook.TextSpan{
		{Text: "1\u20e3", Bold: true},
		{Text: "知识性认识", Bold: true, Color: "#ff0000"},
	}, 12.2)
	if len(spans) < 2 {
		t.Fatalf("expected at least 2 UI spans, got %d", len(spans))
	}
	if spans[0].Text != "1\ufe0f\u20e3" {
		t.Fatalf("expected first UI span to normalize keycap to 1\\ufe0f\\u20e3, got %q", spans[0].Text)
	}
}

func TestTouchZoomHitTargetsAndMinimapInvalidation(t *testing.T) {
	// 1. Touch-UI zoomed out under LivePose must preserve minimum screen hit target sizes
	// and never clip the enlarged fold button on compact single-line heading cards.
	page3 := int64(3)
	touchApp := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	touchBook := notebook.Book{
		ID:    "touch-zoom",
		Title: "触控缩放热区",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "总览", Children: []string{"branch"}},
			{ID: "branch", Title: "分支节点", Page: &page3, Children: []string{"leaf"}},
			{ID: "leaf", Title: "子卡片", Body: "叶子"},
		},
	}
	touchApp.setLibrary(notebook.Library{Books: []notebook.Book{touchBook}}, touchBook.ID)
	touchApp.setAllExpanded(true)
	touchApp.setNote("root")
	tt := ui.NewTester(touchApp.view, 1280, 800)
	tt.Frame()

	// At scale=0.48, 24px target expands to 50 world units (> 44px heading card height).
	touchApp.zoomAt(0.48, 640, 400)
	touchApp.cancelCameraAnim()
	touchApp.notifyCanvas()
	tt.Frame()

	foldRect, ok := tt.Find("展开或收起分支节点")
	if !ok {
		t.Fatalf("expected branch fold toggle to be visible at scale=0.48; texts=%v", tt.Texts())
	}
	if foldRect.H < 23.0 {
		t.Fatalf("expected touch fold toggle screen height >= 23px at scale=0.48, got %.2f", foldRect.H)
	}
	// Clicking near the bottom and top edges of the enlarged toggle must toggle the branch (unclipped).
	wasExpanded := touchApp.expanded["branch"]
	tt.ClickAt(ui.Point{X: foldRect.X + foldRect.W/2, Y: foldRect.Y + foldRect.H - 2})
	if touchApp.expanded["branch"] == wasExpanded {
		t.Fatalf("expected bottom edge tap on enlarged touch fold toggle to toggle branch (expanded=%v)", touchApp.expanded["branch"])
	}
	tt.ClickAt(ui.Point{X: foldRect.X + foldRect.W/2, Y: foldRect.Y + 2})
	if touchApp.expanded["branch"] != wasExpanded {
		t.Fatalf("expected top edge tap on enlarged touch fold toggle to re-expand branch (expanded=%v)", touchApp.expanded["branch"])
	}

	// At scale=0.50, page badge is shown with >= 21px touch height.
	touchApp.zoomAt(0.50, 640, 400)
	touchApp.cancelCameraAnim()
	touchApp.notifyCanvas()
	tt.Frame()
	pageRect, ok := tt.Find("P.3")
	if !ok {
		t.Fatalf("expected page badge P.3 to be visible at scale=0.50; texts=%v", tt.Texts())
	}
	if pageRect.H < 21.0 {
		t.Fatalf("expected touch page badge screen height >= 21px at scale=0.50, got %.2f", pageRect.H)
	}

	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("touch zoom untracked reads: %v", u)
	}
	if ow := tt.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("touch zoom owned writes: %v", ow)
	}
	if se := tt.StaticEffects(); len(se) > 0 {
		t.Fatalf("touch zoom static effects: %v", se)
	}

	// 2. Minimap rendered bitmap updates on shared-DAG trail switches and committed ink edits,
	// while avoiding unnecessary cache invalidation during in-flight pen strokes.
	dagApp := &workspace{store: notebook.NewStore(t.TempDir())}
	dagBook := notebook.Book{
		ID:    "dag-minimap",
		Title: "共享路径与笔迹缩略图",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"b1", "b2"}},
			{ID: "b1", Title: "分支一", Children: []string{"shared"}},
			{ID: "b2", Title: "分支二", Children: []string{"shared"}},
			{ID: "shared", Title: "共享卡片", Body: "位于两条路径下"},
		},
	}
	dagApp.setLibrary(notebook.Library{Books: []notebook.Book{dagBook}}, dagBook.ID)
	dagApp.setAllExpanded(true)
	dagTester := ui.NewTester(dagApp.view, 1280, 800)
	dagTester.Frame()

	dagApp.zoomAt(2.6, 640, 400)
	dagApp.cancelCameraAnim()
	dagApp.notifyCanvas()
	dagTester.Frame()

	miniRect, ok := dagTester.Find("导航缩略图")
	if !ok {
		t.Fatalf("expected minimap to be visible when zoomed to 2.6x; texts=%v", dagTester.Texts())
	}
	cropRGBA := func(img *image.RGBA, r ui.Rect) []byte {
		b := img.Bounds()
		x0 := max(b.Min.X, int(math.Floor(float64(r.X)))+1)
		y0 := max(b.Min.Y, int(math.Floor(float64(r.Y)))+1)
		x1 := min(b.Max.X, int(math.Ceil(float64(r.X+r.W)))-1)
		y1 := min(b.Max.Y, int(math.Ceil(float64(r.Y+r.H)))-1)
		var out []byte
		for y := y0; y < y1; y++ {
			off := img.PixOffset(x0, y)
			out = append(out, img.Pix[off:off+(x1-x0)*4]...)
		}
		return out
	}

	// Switch between two trails pointing to the same selected note ID ("shared").
	dagApp.selectGraphNode("shared", []string{"root", "b1", "shared"})
	dagTester.Frame()
	pxTrail1 := cropRGBA(dagTester.Image(), miniRect)
	buildsAfterInit := dagApp.minimapBuilds
	if buildsAfterInit == 0 {
		t.Fatal("expected initial minimap bitmap build")
	}

	dagApp.selectGraphNode("shared", []string{"root", "b2", "shared"})
	dagTester.Frame()
	pxTrail2 := cropRGBA(dagTester.Image(), miniRect)
	if bytes.Equal(pxTrail1, pxTrail2) {
		t.Fatal("expected minimap rendered pixels to update when switching shared-DAG trail with same selected ID")
	}
	if dagApp.minimapBuilds != buildsAfterInit {
		t.Fatalf("expected trail switch not to rebuild static minimap bitmap: before=%d after=%d", buildsAfterInit, dagApp.minimapBuilds)
	}

	// Panning (even outside worldExtent) and zooming must reuse the cached static minimap bitmap.
	prevPanX, prevPanY := dagApp.panX, dagApp.panY
	dagApp.panX = 950
	dagApp.panY = -750
	dagApp.cancelCameraAnim()
	dagApp.notifyCanvas()
	dagTester.Frame()
	dagApp.zoomAt(3.1, 640, 400)
	dagApp.cancelCameraAnim()
	dagApp.notifyCanvas()
	dagTester.Frame()
	if dagApp.minimapBuilds != buildsAfterInit {
		t.Fatalf("expected pan/zoom not to rebuild static minimap bitmap: before=%d after=%d", buildsAfterInit, dagApp.minimapBuilds)
	}
	dagApp.panX, dagApp.panY = prevPanX, prevPanY
	dagApp.zoomAt(2.6, 640, 400)
	dagApp.cancelCameraAnim()
	dagApp.notifyCanvas()
	dagTester.Frame()

	// In-flight pen drawing must not invalidate committed strokeBoundsCache revision;
	// releasing commits the stroke and updates the minimap bitmap.
	vp, ok := dagTester.Find("无限画布")
	if !ok {
		t.Fatal("mindmap viewport missing")
	}
	dagApp.drawing.tool = penTool
	dagApp.notifyInk()
	dagTester.Frame()
	inkRev0 := dagApp.drawing.canvas.bounds.revision

	pStart := ui.Point{X: vp.X + 40, Y: vp.Y + 40}
	pEnd := ui.Point{X: vp.X + 180, Y: vp.Y + 120}
	dagTester.PressButton(pStart, 0, 1)
	dagTester.MoveTo(pEnd)
	dagTester.Frame()
	if dagApp.drawing.canvas.bounds.revision != inkRev0 {
		t.Fatalf("in-flight stroke should not bump committed strokeBoundsCache revision: before=%d after=%d",
			inkRev0, dagApp.drawing.canvas.bounds.revision)
	}
	dagTester.ReleaseButton(pEnd, 0)
	dagTester.Frame()
	inkRev1 := dagApp.drawing.canvas.bounds.revision
	if inkRev1 <= inkRev0 {
		t.Fatalf("expected committed stroke to advance strokeBoundsCache revision: before=%d after=%d", inkRev0, inkRev1)
	}
	if dagApp.minimapBuilds <= buildsAfterInit {
		t.Fatalf("expected committed stroke to rebuild minimap bitmap: before=%d after=%d", buildsAfterInit, dagApp.minimapBuilds)
	}
	buildsAfterInk1 := dagApp.minimapBuilds
	pxInk1 := cropRGBA(dagTester.Image(), miniRect)
	if bytes.Equal(pxTrail2, pxInk1) {
		t.Fatal("expected minimap rendered pixels to update after committing a canvas stroke")
	}

	// Replacing committed ink via commitStrokes (same stroke count = 1, moved/resized bounds) updates minimap pixels.
	dagApp.commitStrokes("", []notebook.Stroke{
		{Color: "#0a66ff", Width: 2, Points: []notebook.InkPoint{{X: -120, Y: -80}, {X: 380, Y: 280}}},
	})
	dagApp.notifyInk()
	dagTester.Frame()
	inkRev2 := dagApp.drawing.canvas.bounds.revision
	if inkRev2 <= inkRev1 {
		t.Fatalf("expected same-count stroke replacement to advance strokeBoundsCache revision: rev1=%d rev2=%d", inkRev1, inkRev2)
	}
	if dagApp.minimapBuilds <= buildsAfterInk1 {
		t.Fatalf("expected same-count stroke bounds change to rebuild minimap bitmap: before=%d after=%d", buildsAfterInk1, dagApp.minimapBuilds)
	}
	buildsAfterInk2 := dagApp.minimapBuilds
	pxInk2 := cropRGBA(dagTester.Image(), miniRect)
	if bytes.Equal(pxInk1, pxInk2) {
		t.Fatal("expected minimap rendered pixels to update when same-count stroke bounds change")
	}

	// Toggling branch layout and dark theme must rebuild the static minimap bitmap.
	dagApp.toggleBranch("b1")
	dagTester.Frame()
	if dagApp.minimapBuilds <= buildsAfterInk2 {
		t.Fatalf("expected branch toggle to rebuild minimap bitmap: before=%d after=%d", buildsAfterInk2, dagApp.minimapBuilds)
	}
	buildsAfterToggle := dagApp.minimapBuilds
	dagApp.settings.Appearance = "dark"
	dagApp.notifyAll()
	dagTester.Frame()
	if dagApp.minimapBuilds <= buildsAfterToggle {
		t.Fatalf("expected dark theme switch to rebuild minimap bitmap: before=%d after=%d", buildsAfterToggle, dagApp.minimapBuilds)
	}

	if u := dagTester.Untracked(); len(u) > 0 {
		t.Fatalf("minimap untracked reads: %v", u)
	}
	if ow := dagTester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("minimap owned writes: %v", ow)
	}
	if se := dagTester.StaticEffects(); len(se) > 0 {
		t.Fatalf("minimap static effects: %v", se)
	}
}

func TestBranchStateCacheAndSinglePass(t *testing.T) {
	book := notebook.Book{
		ID:        "branch-cache",
		Title:     "分支缓存测试",
		Documents: []notebook.Document{{ID: "doc-bc", Title: "讲义.pdf", LastPage: 1}},
		Roots:     []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"b1", "b2"}},
			{ID: "b1", Title: "分支1", Children: []string{"c1"}},
			{ID: "c1", Title: "叶子1", Body: "正文"},
			{ID: "b2", Title: "分支2"},
		},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setAllExpanded(true)

	hasExpand, hasCollapsed := app.branchState()
	if !hasExpand || hasCollapsed || !app.branchCache.valid {
		t.Fatalf("expected expandable=true collapsed=false cached, got expand=%v collapsed=%v valid=%v", hasExpand, hasCollapsed, app.branchCache.valid)
	}
	app.setNote("c1")
	if allocs := testing.AllocsPerRun(20, func() { _, _ = app.branchState() }); allocs != 0 {
		t.Fatalf("expected 0 allocs on branchState cache hit, got %v", allocs)
	}

	app.toggleBranch("b1")
	if _, collapsed := app.branchState(); !collapsed {
		t.Fatal("expected toggleBranch(b1) to invalidate cache and report collapsed=true")
	}
	app.setAllExpanded(true)
	if _, collapsed := app.branchState(); collapsed {
		t.Fatal("expected setAllExpanded(true) to report collapsed=false")
	}
	app.setAllExpanded(false)
	if _, collapsed := app.branchState(); !collapsed {
		t.Fatal("expected setAllExpanded(false) to report collapsed=true")
	}

	// Scope change to leaf-bearing branch b1 has no nested expandable sub-branches.
	app.selectScope("b1")
	if exp, col := app.branchState(); exp || col {
		t.Fatalf("expected scoped b1 to have expand=false collapsed=false, got %v/%v", exp, col)
	}
	app.selectScope("")
	if exp, _ := app.branchState(); !exp {
		t.Fatal("expected clearing scope to restore expand=true")
	}

	// expandedNil distinction: nil map means never collapsed; empty non-nil map means collapsed.
	app.expanded = nil
	if exp, col := app.branchState(); !exp || col {
		t.Fatalf("expected nil expanded to report expand=true collapsed=false, got %v/%v", exp, col)
	}
	app.expanded = map[string]bool{}
	if exp, col := app.branchState(); !exp || !col {
		t.Fatalf("expected empty non-nil expanded to report expand=true collapsed=true, got %v/%v", exp, col)
	}

	// Reloading library updates cached treeID.
	prevTreeID := app.branchCache.treeID
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.branchState()
	if app.branchCache.treeID == prevTreeID {
		t.Fatal("expected branchCache.treeID to update after setLibrary")
	}

	// Empty-leaf selection makes its parent expandable (emptySelID key).
	emptyBook := notebook.Book{
		ID:    "empty-leaf-bc",
		Title: "空叶子测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"p"}},
			{ID: "p", Title: "父", Children: []string{"empty"}},
			{ID: "empty"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{emptyBook}}, emptyBook.ID)
	app.setAllExpanded(true)
	app.setNote("p")
	if exp, _ := app.branchState(); exp {
		t.Fatal("expected parent of unselected empty leaf to be non-expandable")
	}
	app.setNote("empty")
	if exp, _ := app.branchState(); !exp {
		t.Fatal("expected selecting empty leaf to invalidate branchCache and make parent expandable")
	}

	// Cyclic DAG terminates safely.
	cyclicBook := notebook.Book{
		ID:    "cyclic-bc",
		Title: "循环图测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"a"}},
			{ID: "a", Title: "A", Children: []string{"b"}},
			{ID: "b", Title: "B", Children: []string{"a"}},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{cyclicBook}}, cyclicBook.ID)
	app.setAllExpanded(true)
	if exp, _ := app.branchState(); !exp {
		t.Fatal("expected cyclic DAG branchState to terminate and report expand=true")
	}

	// pdfMode skips branchState computation in rtKey.
	pdfApp := &workspace{store: notebook.NewStore(t.TempDir())}
	pdfApp.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	pdfApp.mode = pdfMode
	pdfApp.branchCache = branchStateCache{}
	tester := ui.NewTester(pdfApp.view, 1280, 800)
	tester.Frame()
	if pdfApp.branchCache.valid {
		t.Fatal("expected pdfMode not to compute/populate branchCache")
	}
}

func TestExpandedRevInvalidationAcrossCaches(t *testing.T) {
	book := notebook.Book{
		ID:    "exprev-book",
		Title: "展开版本缓存测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"b1", "b2"}},
			{ID: "b1", Title: "分支一", Children: []string{"c1"}},
			{ID: "c1", Title: "子项一", Body: "正文"},
			{ID: "b2", Title: "分支二"},
		},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setNote("b2")
	app.setAllExpanded(true)

	// No-op setExpanded must not bump expandedRev.
	rev0 := app.expandedRev
	app.setExpanded("b1", true)
	if app.expandedRev != rev0 {
		t.Fatalf("no-op setExpanded bumped expandedRev: before=%d after=%d", rev0, app.expandedRev)
	}

	nodes0, _, _ := app.mapLayout()
	gen0 := app.layoutCache.gen
	rows0 := app.outlineRowItems(50)
	if len(nodes0) != 4 || len(rows0) != 3 {
		t.Fatalf("unexpected initial counts: nodes=%d rows=%d", len(nodes0), len(rows0))
	}

	// toggleBranch invalidates mapLayout, outlineRowItems, and branchState.
	app.toggleBranch("b1")
	if app.expandedRev <= rev0 {
		t.Fatal("toggleBranch did not bump expandedRev")
	}
	nodes1, _, _ := app.mapLayout()
	if app.layoutCache.gen <= gen0 || len(nodes1) != 3 {
		t.Fatalf("expected toggleBranch to rebuild layout without c1: gen=%d->%d nodes=%d", gen0, app.layoutCache.gen, len(nodes1))
	}
	rows1 := app.outlineRowItems(50)
	if len(rows1) != 2 {
		t.Fatalf("expected outlineRowItems to hide c1 after collapse, got %d", len(rows1))
	}
	if _, col := app.branchState(); !col {
		t.Fatal("expected branchState collapsed=true after toggleBranch")
	}

	// revealNoteInWorkspace expands ancestor b1 and invalidates caches.
	app.setNote("b2")
	app.revealNoteInWorkspace("c1")
	rows2 := app.outlineRowItems(50)
	if len(rows2) != 3 {
		t.Fatalf("expected revealNoteInWorkspace to re-expand b1 in outline, got %d", len(rows2))
	}
	if _, col := app.branchState(); col {
		t.Fatal("expected branchState collapsed=false after revealNoteInWorkspace")
	}

	// setAllExpanded(false) -> setAllExpanded(true).
	app.setAllExpanded(false)
	if len(app.outlineRowItems(50)) != 2 {
		t.Fatalf("expected setAllExpanded(false) to collapse b1")
	}
	if _, col := app.branchState(); !col {
		t.Fatal("expected branchState collapsed=true after setAllExpanded(false)")
	}
	app.setAllExpanded(true)
	if len(app.outlineRowItems(50)) != 3 {
		t.Fatalf("expected setAllExpanded(true) to expand b1")
	}

	// selectScope and resetExpanded.
	app.selectScope("b1")
	if len(app.outlineRowItems(50)) != 1 {
		t.Fatalf("expected selectScope(b1) outline count 1, got %d", len(app.outlineRowItems(50)))
	}
	app.selectScope("")
	revBeforeReset := app.expandedRev
	app.resetExpanded()
	if app.expandedRev <= revBeforeReset {
		t.Fatal("resetExpanded did not bump expandedRev")
	}
	if _, col := app.branchState(); col {
		t.Fatal("expected nil expanded after resetExpanded to report collapsed=false")
	}
}

func TestSpatialIndexParityAndWideItems(t *testing.T) {
	nodes := []mapNode{
		{id: "neg", x: -1200, y: -640, w: 200, h: 100, parent: -1},
		{id: "root", x: 0, y: 0, w: 220, h: 80, parent: -1},
		{id: "c1", x: 300, y: -400, w: 280, h: 140, parent: 1},
		{id: "c2", x: 300, y: 400, w: 280, h: 140, parent: 1},
		{id: "grp-leaf", x: 700, y: 0, w: 240, h: 90, parent: 1, inGroup: true},
		{id: "far", x: 25000, y: -12000, w: 300, h: 120, parent: 2},
		{id: "wide-node", x: -800, y: 1200, w: 40000, h: 60, parent: -1},
	}
	sections := []boardSection{
		{id: "wide-sec", x: -2000, y: -2000, w: 50000, h: 30000, depth: 0},
		{id: "nested-sec", x: 200, y: -500, w: 480, h: 1080, depth: 1},
		{id: "leaf-grp", x: 660, y: -120, w: 320, h: 240, depth: 1, isLeafGroup: true, parentNode: 1},
		{id: "neg-sec", x: -1400, y: -800, w: 420, h: 300, depth: 0},
	}

	var sp mindmapSpatialIndex
	sp.build(nodes, sections)

	queries := []ui.Rect{
		{X: -1300, Y: -750, W: 300, H: 250},
		{X: 180, Y: -480, W: 520, H: 960},
		{X: 5000, Y: 5000, W: 800, H: 600},
		{X: -3000, Y: -3000, W: 30000, H: 20000},
		{X: 100, Y: 100, W: 0, H: 0},
		{X: -50000, Y: -50000, W: 400, H: 400},
	}

	for qi, q := range queries {
		var wantNodes []int
		for i, nd := range nodes {
			if spatialOverlaps(nd.x, nd.y-nd.h/2, nd.x+nd.w, nd.y+nd.h/2, q) {
				wantNodes = append(wantNodes, i)
			}
		}
		if got := sp.queryNodes(q, nodes); !slices.Equal(got, wantNodes) {
			t.Fatalf("query %d nodes mismatch: got=%v want=%v", qi, got, wantNodes)
		}

		var wantSecs []int
		for i, sec := range sections {
			if spatialOverlaps(sec.x, sec.y, sec.x+sec.w, sec.y+sec.h, q) {
				wantSecs = append(wantSecs, i)
			}
		}
		if got := sp.querySections(q, sections); !slices.Equal(got, wantSecs) {
			t.Fatalf("query %d sections mismatch: got=%v want=%v", qi, got, wantSecs)
		}

		var wantEdges []int
		for i, e := range sp.edges {
			if spatialOverlaps(min(e.x1, e.x2), min(e.y1, e.y2), max(e.x1, e.x2), max(e.y1, e.y2), q) {
				wantEdges = append(wantEdges, i)
			}
		}
		if got := sp.queryEdges(q); !slices.Equal(got, wantEdges) {
			t.Fatalf("query %d edges mismatch: got=%v want=%v", qi, got, wantEdges)
		}
	}

	// Steady-state spatial queries must allocate 0 bytes.
	q := ui.Rect{X: -100, Y: -500, W: 1000, H: 1000}
	if allocs := testing.AllocsPerRun(50, func() {
		_ = sp.queryNodes(q, nodes)
		_ = sp.querySections(q, sections)
		_ = sp.queryEdges(q)
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs on steady-state spatial queries, got %v", allocs)
	}
}

func TestSpatialIndexEdgeCases(t *testing.T) {
	nodes := []mapNode{
		{id: "a", x: 0, y: 0, w: 100, h: 60, parent: -1},
		{id: "b", x: 4000, y: 4000, w: 100, h: 60, parent: 0},
	}
	sections := []boardSection{
		{id: "s0", x: -50, y: -50, w: 200, h: 200},
	}
	q := ui.Rect{X: -10, Y: -40, W: 150, H: 100}

	// Unbuilt/invalid spatial index falls back to linear scan.
	var unbuilt mindmapSpatialIndex
	if got := unbuilt.queryNodes(q, nodes); !slices.Equal(got, []int{0}) {
		t.Fatalf("unbuilt queryNodes mismatch: got=%v want=[0]", got)
	}
	if got := unbuilt.querySections(q, sections); !slices.Equal(got, []int{0}) {
		t.Fatalf("unbuilt querySections mismatch: got=%v want=[0]", got)
	}
	if got := unbuilt.queryNodes(q, nil); len(got) != 0 {
		t.Fatalf("empty queryNodes mismatch: got=%v want=[]", got)
	}
	if got := unbuilt.queryEdges(q); len(got) != 0 {
		t.Fatalf("empty queryEdges mismatch: got=%v want=[]", got)
	}

	// Built index with stale stamp length falls back to linear scan.
	var sp mindmapSpatialIndex
	sp.build(nodes[:1], sections)
	if got := sp.queryNodes(ui.Rect{X: -10, Y: -40, W: 5000, H: 5000}, nodes); !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("stale-length queryNodes mismatch: got=%v want=[0 1]", got)
	}

	// Generation wraparound resets stamps cleanly without dropping results.
	sp.build(nodes, sections)
	sp.nodeGrid.gen = ^uint32(0)
	if got := sp.queryNodes(q, nodes); !slices.Equal(got, []int{0}) {
		t.Fatalf("wraparound queryNodes mismatch: got=%v want=[0]", got)
	}
	if sp.nodeGrid.gen != 1 {
		t.Fatalf("expected gen=1 after wraparound, got %d", sp.nodeGrid.gen)
	}

	// Rebuild reuses maps/slices cleanly and clears prior items.
	sp.build(nil, nil)
	if got := sp.queryNodes(q, nil); len(got) != 0 {
		t.Fatalf("rebuilt empty queryNodes mismatch: got=%v want=[]", got)
	}
	if got := sp.queryEdges(q); len(got) != 0 {
		t.Fatalf("rebuilt empty queryEdges mismatch: got=%v want=[]", got)
	}
}

func TestPickedTargetsSelectedBoxParity(t *testing.T) {
	// 1. Cards mode with shared-DAG node on two trails.
	dagBook := notebook.Book{
		ID:    "picked-dag",
		Title: "选取缓存DAG",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"b1", "b2"}},
			{ID: "b1", Title: "分支一", Children: []string{"shared"}},
			{ID: "b2", Title: "分支二", Children: []string{"shared"}},
			{ID: "shared", Title: "共享节点", Body: "正文"},
		},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{dagBook}}, dagBook.ID)
	app.setAllExpanded(true)
	app.setNoteWithTrail("shared", []string{"root", "b1", "shared"})
	nodes, _, _ := app.mapLayout()
	ni1 := app.layoutCache.pickedNode
	if ni1 < 0 || nodes[ni1].id != "shared" || app.layoutCache.nodeTrailKey[ni1] != "root\x00b1\x00shared" {
		t.Fatalf("expected pickedNode on trail b1, got idx=%d key=%v", ni1, app.layoutCache.nodeTrailKey)
	}
	app.setNoteWithTrail("shared", []string{"root", "b2", "shared"})
	app.mapLayout()
	ni2 := app.layoutCache.pickedNode
	if ni2 < 0 || ni2 == ni1 || app.layoutCache.nodeTrailKey[ni2] != "root\x00b2\x00shared" {
		t.Fatalf("expected pickedNode to switch to trail b2, ni1=%d ni2=%d", ni1, ni2)
	}

	// 2. Board mode: section with introCard body (isFrameHead) keeps section priority when header is on-screen
	// at scale >= 0.35, and falls back to isFrameHead node when header is off-screen or scale < 0.35.
	boardBook := notebook.Book{
		ID:    "picked-board",
		Title: "专题框架选取",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "根", Children: []string{"fw"}},
			{ID: "fw", Title: "主框架", Body: "框架导言正文", Children: []string{"c1", "c2"}},
			{ID: "c1", Title: "子卡1", Body: "正文1"},
			{ID: "c2", Title: "子卡2", Body: "正文2"},
		},
	}
	bApp := &workspace{store: notebook.NewStore(t.TempDir())}
	bApp.settings.GraphLayout = notebook.LayoutBoard
	bApp.setLibrary(notebook.Library{Books: []notebook.Book{boardBook}}, boardBook.ID)
	bApp.setAllExpanded(true)
	bApp.setNote("fw")
	bApp.cardMenuOpen = true
	tt := ui.NewTester(bApp.view, 1280, 800)
	tt.Frame()

	si := bApp.layoutCache.pickedSection
	ni := bApp.layoutCache.pickedNode
	if si < 0 || bApp.layoutCache.sections[si].id != "fw" {
		t.Fatalf("expected pickedSection=fw in board mode, got %d", si)
	}
	if ni < 0 || !bApp.layoutCache.nodes[ni].isFrameHead || bApp.layoutCache.nodes[ni].id != "fw" {
		t.Fatalf("expected pickedNode to point to fw isFrameHead node, got %d", ni)
	}
	// When scale >= 0.35 and header is visible, action bar aligns with the framework header (wider than or flush to header).
	bApp.scale, bApp.panX, bApp.panY = 1, 100, 100
	bApp.cancelCameraAnim()
	bApp.notifyCanvas()
	tt.Frame()
	if !tt.HasText("详情") {
		t.Fatalf("expected cardActionBar visible for fw section header; texts=%v", tt.Texts())
	}
	// When header scrolls just above viewport while introCard body stays on-screen, action bar falls back to isFrameHead node.
	hdrY := bApp.layoutCache.sections[si].y
	hdrH := float32(boardHeaderH)
	bApp.panY = -(hdrY + hdrH + 4)
	bApp.cancelCameraAnim()
	bApp.notifyCanvas()
	tt.Frame()
	if !tt.HasText("详情") {
		t.Fatalf("expected cardActionBar fallback to fw isFrameHead node when header is off-screen; texts=%v", tt.Texts())
	}
}

func TestBatch2MindmapReciteFilterAndClickUX(t *testing.T) {
	p5 := int64(5)
	book := notebook.Book{
		ID:    "b2-book",
		Title: "批次2验证",
		Roots: []string{"root"},
		Documents: []notebook.Document{
			{ID: "docA", Title: "A.pdf"},
			{ID: "docB", Title: "B.pdf"},
		},
		Notes: []notebook.Note{
			{ID: "root", Title: "根章节", Children: []string{"branch", "tagOnly", "pagedSecret"}},
			{ID: "branch", Title: "分支A", Children: []string{"leaf"}, Tags: []string{"重点"}},
			{ID: "leaf", Title: "叶子A", Body: "分支下内容", BookMD5: "docA", MaskRects: []notebook.HighlightRect{{Page: 1, X: 0.1, Y: 0.1, W: 0.2, H: 0.1}}},
			{ID: "tagOnly", Title: "纯标签卡", Tags: []string{"概念"}},
			{ID: "pagedSecret", Title: "", Page: &p5, Body: "绝不能剧透的答案", BookMD5: "docB", MaskRects: []notebook.HighlightRect{{Page: 1, X: 0.3, Y: 0.3, W: 0.2, H: 0.1}}},
		},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setExpanded("branch", true)
	app.setNote("leaf")

	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()

	// 1. Collapsing an ancestor of selected node in 卡片树 moves selection up and stays collapsed.
	app.toggleBranch("branch")
	tt.Frame()
	if app.expanded["branch"] || app.selected != "branch" {
		t.Fatalf("expected branch collapsed and selection moved up: expanded=%v selected=%q", app.expanded["branch"], app.selected)
	}
	app.setExpanded("branch", true)
	app.setNote("leaf")
	app.setAllExpanded(false)
	tt.Frame()
	if app.expanded["branch"] || app.selected != "branch" {
		t.Fatalf("expected setAllExpanded(false) to collapse branch and move selection to direct child: expanded=%v selected=%q", app.expanded["branch"], app.selected)
	}

	// 2. Click / slow re-click / double-click decoupling & cardActionBar overflow menu.
	app.cardMenuOpen = false
	app.selectGraphNodeAt("branch", []string{"root", "branch"}, time.Unix(100, 0))
	if app.page != browse || !app.cardMenuOpen {
		t.Fatalf("1st click on already-selected closed card must open bar, not detail: page=%v menu=%v", app.page, app.cardMenuOpen)
	}
	// Slow re-click retracts action bar.
	app.selectGraphNodeAt("branch", []string{"root", "branch"}, time.Unix(101, 0))
	if app.page != browse || app.cardMenuOpen {
		t.Fatalf("slow re-click must close bar without opening detail: page=%v menu=%v", app.page, app.cardMenuOpen)
	}
	// Open bar then fast double-click opens detail.
	base := time.Unix(200, 0)
	app.selectGraphNodeAt("branch", []string{"root", "branch"}, base)
	app.selectGraphNodeAt("branch", []string{"root", "branch"}, base.Add(200*time.Millisecond))
	if app.page != detail || app.cardMenuOpen {
		t.Fatalf("double-click must open detail modal: page=%v menu=%v", app.page, app.cardMenuOpen)
	}
	app.page = browse
	app.cardMenuOpen = true
	app.notify()
	tt.Frame()
	if _, ok := tt.AccessNamed("更多操作"); !ok {
		t.Fatal("expected 更多操作 button in cardActionBar")
	}

	// 3. Recite mode: untitled paged card does NOT leak body text on mindmap, outline, or reader.
	app.cardMenuOpen = false
	app.reciteMode = true
	app.revealRev++
	app.notifyAll()
	tt.Frame()
	if tt.HasText("绝不能剧透的答案") {
		t.Fatalf("mindmap leaked untitled paged card answer while masked; texts=%v", tt.Texts())
	}
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notifyAll()
	tt.Frame()
	if tt.HasText("绝不能剧透的答案") {
		t.Fatalf("outline leaked untitled paged card answer while masked; texts=%v", tt.Texts())
	}
	// Tag-only note must NOT show a dead mask in outline mode.
	app.openNote("tagOnly")
	app.notify()
	tt.Frame()
	if tt.HasText("背诵模式：已隐藏正文") {
		t.Fatal("tag-only note should not be masked")
	}
	app.openNote("pagedSecret")
	app.notify()
	tt.Frame()
	if tt.HasText("绝不能剧透的答案") {
		t.Fatalf("reader leaked untitled paged card answer while masked; texts=%v", tt.Texts())
	}

	// 4. Multi-PDF MaskRects filtering & reciteStudyBar button disabling.
	app.page = browse
	app.mode = pdfMode
	app.pdf.document = "docA"
	app.revealRev++
	rev, tot := app.reciteProgress()
	if rev != 0 || tot != 1 {
		t.Fatalf("expected only docA mask counted (0/1), got %d/%d", rev, tot)
	}
	app.notifyAll()
	tt.Frame()
	if info, ok := tt.AccessNamed("全部重新遮盖"); !ok || !info.Disabled {
		t.Fatalf("expected 全部重新遮盖 disabled at 0/1; ok=%v info=%+v", ok, info)
	}
	app.revealAllRecite()
	tt.Frame()
	if info, ok := tt.AccessNamed("全部揭晓"); !ok || !info.Disabled {
		t.Fatalf("expected 全部揭晓 disabled at 1/1; ok=%v info=%+v", ok, info)
	}

	// 5. Global active filter bar & clicking #tag in reader closes modal and shows filter bar.
	app.reciteMode = false
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutOutline
	app.openNote("branch")
	app.notify()
	tt.Frame()
	app.applyTagFilter("重点")
	tt.Frame()
	if app.page != browse || !tt.HasText("清空") || !tt.HasText("命中 1 / 4 条") {
		t.Fatalf("expected tag filter to close reader and show active filter bar; page=%v texts=%v", app.page, tt.Texts())
	}
	// Filtered outline omits fold buttons and 全部收起.
	if tt.HasText("全部收起") {
		t.Fatal("filtered outline must not show 全部收起")
	}

	// 6. Empty pure-PDF book in 大纲流 shows actionable empty state CTA.
	emptyBook := notebook.Book{
		ID:        "empty-pdf",
		Title:     "纯PDF",
		Documents: []notebook.Document{{ID: "only-pdf", Title: "Only.pdf"}},
	}
	app.clearFilters()
	app.setLibrary(notebook.Library{Books: []notebook.Book{emptyBook}}, emptyBook.ID)
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notifyAll()
	tt.Frame()
	if !tt.HasText("还没有笔记") || !tt.HasText("新建笔记") {
		t.Fatalf("expected actionable empty state in outline mode; texts=%v", tt.Texts())
	}

	assertReactiveClean(t, tt)
}
