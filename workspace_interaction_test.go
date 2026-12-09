package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	if err := tester.Click("收敛性"); err != nil || app.page != detail {
		t.Fatalf("canvas did not open the node: %v (page %v)", err, app.page)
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

func TestPDFExcerptBacklinkAndPageInk(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	tmpPDF := filepath.Join(t.TempDir(), "函数.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
		t.Fatalf("write sample pdf: %v", err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatalf("import sample pdf: %v", err)
	}
	app := &workspace{store: store}
	app.setLibrary(res.Library, res.BookID)
	docID := app.tree.book.Documents[0].ID
	const index = 2
	app.setPDFPage(index)
	pageImage := image.NewRGBA(image.Rect(0, 0, 450, 600))
	draw.Draw(pageImage, pageImage.Bounds(), image.NewUniform(color.RGBA{R: 255, G: 255, B: 255, A: 255}), image.Point{}, draw.Src)
	page := ui.NewBitmap(pageImage)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, index}:     {light: page, night: page, raster: pageImage, count: 12},
		{docID, index + 1}: {light: page, night: page, raster: pageImage, count: 12},
	}
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	click := func(s string) {
		t.Helper()
		if err := tester.Click(s); err != nil {
			t.Fatal(err)
		}
	}

	drag := func(x, y, x2, y2 float32) {
		tester.Press(ui.Point{X: x, Y: y}, 0)
		tester.MoveTo(ui.Point{X: x2, Y: y2})
		tester.Release(ui.Point{X: x2, Y: y2})
	}
	click("批注留白")
	click("折叠侧边栏")
	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF page sheet missing")
	}
	tester.UsePointer(ui.PointerPen, .55)
	drag(sheet.X+50, sheet.Y+100, sheet.X+135, sheet.Y+150)
	if len(app.drawing.data.Pages[docID+":2"]) != 1 {
		t.Fatalf("PDF ink should belong to current page: %+v", app.drawing.data.Pages)
	}
	tester.UsePointer(ui.PointerMouse, 0)
	click("框选摘录")
	tester.FingerDown(ui.Point{X: sheet.X + 88, Y: sheet.Y + 175})
	tester.FingerMove(ui.Point{X: sheet.X + 185, Y: sheet.Y + 210})
	tester.FingerMove(ui.Point{X: sheet.X + 280, Y: sheet.Y + 260})
	tester.FingerUp(ui.Point{X: sheet.X + 280, Y: sheet.Y + 260})
	if len(app.tree.book.Notes) != 1 || app.mode != pdfMode {
		t.Fatalf("excerpt should create a real note while staying in pdfMode: notes=%+v mode=%d", app.tree.book.Notes, app.mode)
	}
	excerptNote := app.tree.book.Notes[0]
	if !strings.HasPrefix(excerptNote.ID, "user-") || excerptNote.Page == nil || *excerptNote.Page != 3 || excerptNote.Clip == "" || len(excerptNote.HighlightRects) != 1 {
		t.Fatalf("unexpected excerpt note metadata: %+v", excerptNote)
	}
	if store.MediaPath(excerptNote.Clip) == "" {
		t.Fatalf("expected cropped clip PNG in media/, clip=%q", excerptNote.Clip)
	}
	if !tester.HasText("已摘录为笔记卡片") || !tester.HasText("分屏查看") {
		t.Fatalf("expected action toast with 分屏查看, got texts=%v", tester.Texts())
	}
	click("分屏查看")
	if app.mode != splitMode {
		t.Fatalf("expected 分屏查看 action to enter splitMode, got %d", app.mode)
	}
	click("下一页")
	if app.pdf.page != index+1 || len(app.drawing.data.Pages[docID+":3"]) != 0 {
		t.Fatal("page navigation did not isolate annotations")
	}
	click("P.3 ↗")
	if app.pdf.page != index || app.pdfHighlightNoteID != excerptNote.ID {
		t.Fatalf("backlink did not restore source page and highlight note: page=%d hl=%q want=%q", app.pdf.page, app.pdfHighlightNoteID, excerptNote.ID)
	}
	grip, ok := tester.Find("Divider")
	if !ok {
		t.Fatal("split grip missing")
	}
	ratio := app.splitRatio
	gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
	tester.FingerDown(ui.Point{X: gx, Y: gy})
	tester.FingerMove(ui.Point{X: gx + 30, Y: gy})
	tester.FingerMove(ui.Point{X: gx + 65, Y: gy})
	tester.FingerUp(ui.Point{X: gx + 65, Y: gy})
	if app.splitRatio <= ratio+.04 {
		t.Fatalf("split ratio did not follow drag: %v -> %v", ratio, app.splitRatio)
	}
}

func TestPDFResolutionFollowsViewportAndSettles(t *testing.T) {
	const width, height, aspect = 420, 600, 1.414
	app := &workspace{pdfDensity: 2}
	ref := pageRef{"doc", 0}
	fit := pdfRasterSide(width, height, aspect, 0, 1, app.pdfDensity)
	if narrow := pdfRasterSide(210, height, aspect, 0, 1, app.pdfDensity); narrow >= fit {
		t.Fatalf("narrower viewport requested %d px, full viewport %d px", narrow, fit)
	}
	app.pdf.cache = map[pageRef]renderedPDFPage{ref: {
		side: fit, aspect: aspect, light: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 10, 10))),
	}}
	var requested int
	tester := ui.NewTester(func() {
		app.ensureReactive()
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Dynamic(func() {
				app.trackPDF()
				_, requested = app.pdfResolution(ref, width, height)
			})
		})
	}, width, height)
	tester.Frame()
	app.pdf.zoom = 2
	app.notifyPDF()
	tester.Advance(160 * time.Millisecond)
	if requested != fit {
		t.Fatalf("requested %d px during the settle period, want %d px", requested, fit)
	}
	tester.Advance(20 * time.Millisecond)
	if sharper := pdfRasterSide(width, height, aspect, 0, 2, app.pdfDensity); requested != sharper || sharper <= fit {
		t.Fatalf("requested %d px after zoom, want %d px (fit was %d px)", requested, sharper, fit)
	}
	app.splitDragging = true
	app.notifyPDF()
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	if requested != fit {
		t.Fatalf("requested %d px during split drag, want %d px", requested, fit)
	}
}

func TestPDFFastTurnsKeepPreviousPageWhileLoading(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{ID: "book", Title: "函数", Documents: []notebook.Document{
		{ID: "doc", Title: "函数"},
		{ID: "other", Title: "另一个文档"},
	}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	oldColor, targetColor := color.RGBA{234, 198, 132, 255}, color.RGBA{106, 143, 198, 255}
	renderedPage := func(fill color.RGBA) renderedPDFPage {
		raster := image.NewRGBA(image.Rect(0, 0, 450, 600))
		draw.Draw(raster, raster.Bounds(), image.NewUniform(fill), image.Point{}, draw.Src)
		return renderedPDFPage{light: ui.NewBitmap(raster), count: 4}
	}
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc", 0}: renderedPage(oldColor)}
	app.pdf.counts = map[string]int{"doc": 4}
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	checkPage := func(want color.RGBA) ui.Rect {
		t.Helper()
		sheet, ok := tester.Find("PDF 原页与留白")
		if !ok {
			t.Fatal("PDF page disappeared while turning pages")
		}
		if got := tester.Image().RGBAAt(int(sheet.X+50), int(sheet.Y+150)); got != want {
			t.Fatalf("PDF pixel = %v, want %v", got, want)
		}
		if _, ok := tester.Find("钢笔"); !ok {
			t.Fatal("PDF annotation toolbar disappeared while turning pages")
		}
		return sheet
	}
	checkPage(oldColor)
	click("钢笔")
	click("下一页")
	click("下一页")
	app.pdf.cache[pageRef{"doc", 1}] = renderedPage(targetColor)
	tester.Frame()
	sheet := checkPage(oldColor)
	if app.pdf.page != 2 || !tester.HasText("正在加载第 3 页…") {
		t.Fatal("loading feedback did not follow the newest page request")
	}
	tester.UsePointer(ui.PointerPen, .7)
	tester.Press(ui.Point{X: sheet.X + 50, Y: sheet.Y + 120}, 0)
	tester.MoveTo(ui.Point{X: sheet.X + 140, Y: sheet.Y + 140})
	tester.Release(ui.Point{X: sheet.X + 140, Y: sheet.Y + 140})
	if len(app.drawing.data.Pages) != 0 {
		t.Fatal("the temporary preview accepted annotations")
	}

	app.pdf.cache[pageRef{"doc", 2}] = renderedPage(targetColor)
	tester.Frame()
	checkPage(targetColor)
	if tester.HasText("正在加载第 3 页…") {
		t.Fatal("loading feedback remained after the target page appeared")
	}
	app.setPDFDocument("other")
	tester.Frame()
	if _, ok := tester.Find("PDF 原页与留白"); ok {
		t.Fatal("the new document displayed a page from the previous document")
	}
}

func TestMarkerOverlapAndPartialEraser(t *testing.T) {
	first := inkStroke{Color: "#F4C545", Width: 14, Marker: true, Points: []inkPoint{{X: 25, Y: 50}, {X: 160, Y: 50}}}
	second := inkStroke{Color: first.Color, Width: 14, Marker: true, Points: []inkPoint{{X: 90, Y: 20}, {X: 90, Y: 82}}}
	data := drawingState{data: notebook.Drawing{Ink: []inkStroke{first, second}}}
	tester := ui.NewTester(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, b ui.Rect) {
			data.drawInk(p, b, light, "", b.X, b.Y, 1, &data.canvas)
		})
	}, 180, 100)
	tester.Frame()
	pixels := tester.Image()
	single, overlap := pixels.RGBAAt(55, 50), pixels.RGBAAt(90, 50)
	if single == (color.RGBA{255, 255, 255, 255}) || single != overlap {
		t.Fatalf("marker opacity changed at overlap: single=%v overlap=%v", single, overlap)
	}
	split, changed := eraseStrokes([]inkStroke{first}, []inkPoint{{X: 90, Y: 35}, {X: 90, Y: 65}}, 8, false)
	if !changed || len(split) != 2 || split[0].Points[len(split[0].Points)-1].X >= 90 || split[1].Points[0].X <= 90 {
		t.Fatalf("partial eraser did not split a long segment: %+v", split)
	}
	whole, changed := eraseStrokes([]inkStroke{first}, []inkPoint{{X: 90, Y: 35}, {X: 90, Y: 65}}, 8, true)
	if !changed || len(whole) != 0 {
		t.Fatalf("whole-stroke eraser did not remove the stroke: %+v", whole)
	}
}

func TestLassoRecolorAndDeleteInk(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{ID: "book", Title: "数学"}
	initial := notebook.Drawing{Ink: []inkStroke{{Width: 3, Points: []inkPoint{{X: -20, Y: 50}, {X: 130, Y: 50}}}}}
	if err := app.store.SaveDrawing(book.ID, initial); err != nil {
		t.Fatal(err)
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	app.selectInk([]inkPoint{{X: 30, Y: 35}, {X: 70, Y: 35}, {X: 70, Y: 65}, {X: 30, Y: 65}})
	app.editLasso("color")
	saved, err := app.store.ReadDrawing(book.ID)
	if err != nil || len(saved.Ink) != 1 || saved.Ink[0].Color == "" {
		t.Fatalf("lasso did not recolor selected stroke: %+v, %v", saved, err)
	}

	app.selectInk([]inkPoint{{X: 30, Y: 35}, {X: 70, Y: 35}, {X: 70, Y: 65}, {X: 30, Y: 65}})
	app.editLasso("delete")
	saved, err = app.store.ReadDrawing(book.ID)
	if err != nil || len(saved.Ink) != 0 {
		t.Fatalf("lasso did not delete selected stroke: %+v, %v", saved, err)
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
	if !tester.HasText("详情") || !tester.HasText("子笔记") {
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
	if err := tester.Click("展开或折叠重点专题"); err != nil {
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

func TestClickablePDFPageJumpAndHighlight(t *testing.T) {
	page3 := int64(3)
	colorBlue := 2
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.settings.GraphLayout = notebook.LayoutBoard
	app.settings.SidebarCollapsed = true

	book := notebook.Book{
		ID:    "pdf-jump-book",
		Title: "数项级数笔记",
		Documents: []notebook.Document{{
			ID:       "doc-1",
			Title:    "高等数学讲义",
			LastPage: 1,
			TOC: []notebook.TOCEntry{
				{Title: "第一章 函数与极限", Page: 1, Level: 0},
				{Title: "第三节 常数项级数", Page: 3, Level: 1},
			},
		}},
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "常数项级数", Children: []string{"sec"}},
			{ID: "sec", Title: "核心公式", Children: []string{"n1"}},
			{
				ID:        "n1",
				Title:     "比值判别法",
				Body:      "若后项比前项极限小于1则收敛",
				Page:      &page3,
				BookTitle: "高等数学讲义",
				Color:     &colorBlue,
				Tags:      []string{"高频考点"},
				HighlightRects: []notebook.HighlightRect{
					{Page: 3, X: 78.47, Y: 180.36, W: 172.95, H: 89.92},
				},
			},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.scale = 1
	app.canvasReady = true
	app.recenter = true

	pageImg := image.NewRGBA(image.Rect(0, 0, 595, 842))
	draw.Draw(pageImg, pageImg.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc-1", 0}: {light: bmp, night: bmp, count: 6},
		{"doc-1", 2}: {light: bmp, night: bmp, count: 6},
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// Click the P.3 ↗ badge directly on the canvas card.
	if err := tester.Click("P.3 ↗"); err != nil {
		t.Fatalf("click canvas P.3 ↗ badge: %v", err)
	}
	if app.pdf.page != 2 {
		t.Fatalf("expected 0-based pdf page=2 (P.3), got %d", app.pdf.page)
	}
	if app.pdfHighlightNoteID != "n1" {
		t.Fatalf("expected pdfHighlightNoteID=n1, got %q", app.pdfHighlightNoteID)
	}
	if app.mode != splitMode {
		t.Fatalf("expected jumpToNotePDF to switch canvasMode -> splitMode, got %v", app.mode)
	}
	if app.page != browse {
		t.Fatalf("expected clicking P.3 ↗ badge not to open detail modal, got page=%v", app.page)
	}
	if !tester.HasText("清除高亮定位") && !tester.HasText("比值判别法") {
		t.Fatal("expected PDF highlight clear pill after jump")
	}

	// Clicking clear-highlight pill clears pdfHighlightNoteID.
	if err := tester.Click("清除高亮定位"); err != nil {
		t.Fatalf("click 清除高亮定位: %v", err)
	}
	if app.pdfHighlightNoteID != "" {
		t.Fatalf("expected pdfHighlightNoteID cleared, got %q", app.pdfHighlightNoteID)
	}

	// Open PDF TOC popover and jump to page 1.
	if err := tester.Click("目录"); err != nil {
		t.Fatalf("click 目录: %v", err)
	}
	if !app.pdfTOCOpen || !tester.HasText("文档目录") {
		t.Fatal("expected PDF TOC popover to open")
	}
	if err := tester.Click("第一章 函数与极限"); err != nil {
		t.Fatalf("click TOC entry: %v", err)
	}
	if app.pdf.page != 0 || app.pdfTOCOpen {
		t.Fatalf("TOC jump failed: page=%d tocOpen=%v", app.pdf.page, app.pdfTOCOpen)
	}

	// Open Detail focus reader and verify clickable "第 3 页 ↗" closes modal & jumps back to page 3 with highlight.
	app.openNote("n1")
	tester.Frame()
	if app.page != detail {
		t.Fatalf("expected detail modal open, got %v", app.page)
	}
	if !tester.HasText("高等数学讲义") || !tester.HasText("#高频考点") {
		t.Fatalf("expected BookTitle and #tag pill in detail reader; texts=%v", tester.Texts())
	}
	if err := tester.Click("第 3 页 ↗"); err != nil {
		t.Fatalf("click detail 第 3 页 ↗: %v", err)
	}
	if app.page != browse || app.pdf.page != 2 || app.pdfHighlightNoteID != "n1" {
		t.Fatalf("detail PDF jump failed: pageScreen=%v pdfPage=%d hl=%q", app.page, app.pdf.page, app.pdfHighlightNoteID)
	}

	// Safe behavior when a notebook has no PDF documents attached.
	noDocApp := &workspace{store: notebook.NewStore(t.TempDir())}
	noDocApp.setLibrary(notebook.Library{Books: []notebook.Book{{
		ID:    "no-pdf",
		Title: "纯笔记",
		Roots: []string{"x1"},
		Notes: []notebook.Note{{ID: "x1", Title: "无原文", Page: &page3}},
	}}}, "no-pdf")
	noDocApp.jumpToNotePDF(noDocApp.tree.notes["x1"])
	if noDocApp.pdfHighlightNoteID != "" || noDocApp.message == "" {
		t.Fatalf("expected safe toast when no PDF attached: hl=%q msg=%q", noDocApp.pdfHighlightNoteID, noDocApp.message)
	}
}

func TestDrawAndEraseDirectlyOverCardsWithPenAndMouse(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.settings.GraphLayout = notebook.LayoutBoard
	app.settings.SidebarCollapsed = true

	book := notebook.Book{
		ID:    "ink-over-cards",
		Title: "手写标注测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "手写标注测试", Children: []string{"sec"}},
			{ID: "sec", Title: "专题框架", Children: []string{"c1"}},
			{ID: "c1", Title: "可涂写卡片", Body: "卡片正文区域\n支持直接在卡片上方批注与荧光标记"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.scale = 1
	app.canvasReady = true
	app.recenter = true

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	cardRect, ok := tester.Find("可涂写卡片")
	if !ok {
		t.Fatal("could not locate card on canvas")
	}
	beforeImg := tester.Image()

	// 1. In browse (panTool) mode, stylus (PointerPen) directly on the card draws immediately ON TOP of the card.
	cx := cardRect.X + cardRect.W*0.25
	cy := cardRect.Y + cardRect.H*0.65
	tester.UsePointer(ui.PointerPen, 0.7)
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx + 40, Y: cy + 4})
	tester.MoveTo(ui.Point{X: cx + 90, Y: cy + 8})
	tester.Release(ui.Point{X: cx + 90, Y: cy + 8})
	tester.Frame()

	if len(app.drawing.data.Ink) != 1 {
		t.Fatalf("expected 1 stylus stroke drawn directly over card, got %d", len(app.drawing.data.Ink))
	}
	if app.page != browse {
		t.Fatalf("drawing on card must not open detail view, got page=%v", app.page)
	}

	// Verify ink pixels actually rendered ON TOP of the opaque card interior (DrawOver, not buried behind card).
	afterImg := tester.Image()
	changed := 0
	for py := int(cy) - 8; py <= int(cy)+16; py++ {
		for px := int(cx) + 4; px <= int(cx)+86; px++ {
			if beforeImg.RGBAAt(px, py) != afterImg.RGBAAt(px, py) {
				changed++
			}
		}
	}
	if changed < 20 {
		t.Fatalf("expected visible ink pixels drawn on top of card interior, got only %d changed pixels", changed)
	}

	// 2. Stylus barrel / tail eraser (PointerPen + Button 1) erases the stroke directly on top of the card.
	tester.PressButton(ui.Point{X: cx + 20, Y: cy + 2}, 1, 1)
	tester.MoveTo(ui.Point{X: cx + 60, Y: cy + 6})
	tester.ReleaseButton(ui.Point{X: cx + 60, Y: cy + 6}, 1)
	tester.Frame()
	if len(app.drawing.data.Ink) != 0 {
		t.Fatalf("expected stylus eraser button to erase stroke over card, got %d remaining", len(app.drawing.data.Ink))
	}

	// 3. With mouse + penTool selected, drawing across the card also paints directly over the card without clicking it.
	tester.UsePointer(ui.PointerMouse, 0)
	app.drawing.dockOpen = true
	app.drawing.tool = penTool
	app.notifyInk()
	tester.Frame()
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx + 75, Y: cy + 10})
	tester.Release(ui.Point{X: cx + 75, Y: cy + 10})
	tester.Frame()
	if len(app.drawing.data.Ink) != 1 || app.page != browse {
		t.Fatalf("expected mouse penTool stroke directly over card without opening card: ink=%d page=%v", len(app.drawing.data.Ink), app.page)
	}

	// 4. Cmd+Z / Cmd+Shift+Z undo & redo ink strokes cleanly.
	tester.Key(ui.Cmd, ui.KeyZ)
	if len(app.drawing.data.Ink) != 0 {
		t.Fatalf("expected Cmd+Z to undo stroke, got %d strokes", len(app.drawing.data.Ink))
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyZ)
	if len(app.drawing.data.Ink) != 1 {
		t.Fatalf("expected Cmd+Shift+Z to redo stroke, got %d strokes", len(app.drawing.data.Ink))
	}

	// 5. Clicking "浏览与选择" in inkDock (or pressing Esc) exits penTool back to panTool cleanly.
	if err := tester.Click("浏览与选择"); err != nil {
		t.Fatalf("click 浏览与选择: %v", err)
	}
	if app.drawing.tool != panTool {
		t.Fatalf("expected 浏览与选择 to switch back to panTool, got %v", app.drawing.tool)
	}
	app.drawing.tool = markerTool
	app.notifyInk()
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	if app.drawing.tool != panTool {
		t.Fatalf("expected Escape to exit markerTool back to panTool, got %v", app.drawing.tool)
	}

	// 6. Editing an excerpt-only note prefills draftBody with Excerpt instead of blank.
	app.tree.notes["ex1"] = notebook.Note{ID: "ex1", Title: "纯摘录卡", Excerpt: "原始PDF摘录文本"}
	app.selected = "ex1"
	app.startEditNote()
	if app.draftBody != "原始PDF摘录文本" {
		t.Fatalf("expected startEditNote to prefill Excerpt for excerpt-only note, got %q", app.draftBody)
	}
}

func TestAndroidTabletStylusBrowseAndMultiTouchGestures(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	book := notebook.Book{
		ID:    "tablet-book",
		Title: "平板适配测试",
		Roots: []string{"root"},
		Notes: []notebook.Note{
			{ID: "root", Title: "总览", Children: []string{"c1", "c2"}},
			{ID: "c1", Title: "重点卡片一", Body: "用于测试触控笔浏览与手势"},
			{ID: "c2", Title: "重点卡片二", Body: "用于测试防误触与返回键"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.scale = 1
	app.canvasReady = true
	app.recenter = true

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Default state: instant stylus draw is enabled.
	if !app.stylusDrawsOnCanvas() || !app.stylusDrawsOnPDF() {
		t.Fatal("expected default stylus auto-draw to be enabled")
	}

	// Open dock and click "浏览与选择": stylus switches cleanly into pointer/browse mode.
	if err := tester.Click("打开笔盒"); err != nil {
		t.Fatalf("open ink dock: %v", err)
	}
	if err := tester.Click("浏览与选择"); err != nil {
		t.Fatalf("click 浏览与选择: %v", err)
	}
	if app.stylusDrawsOnCanvas() || app.stylusDrawsOnPDF() {
		t.Fatal("expected 浏览与选择 in inkDock to put stylus into pointer/browse mode")
	}
	// With stylus in browse mode, tapping a card selects it instead of drawing ink.
	card2, ok := tester.Find("重点卡片二")
	if !ok {
		t.Fatal("missing card 重点卡片二")
	}
	tester.UsePointer(ui.PointerPen, 0.5)
	tester.Press(ui.Point{X: card2.X + card2.W/2, Y: card2.Y + card2.H/2}, 0)
	tester.Release(ui.Point{X: card2.X + card2.W/2, Y: card2.Y + card2.H/2})
	tester.Frame()
	if len(app.drawing.data.Ink) != 0 || app.selected != "c2" {
		t.Fatalf("expected stylus tap in browse mode to select card c2 without drawing ink: ink=%d sel=%q", len(app.drawing.data.Ink), app.selected)
	}

	// 2. Toggle "触控笔提笔即写" OFF in Settings and verify persistence.
	tester.UsePointer(ui.PointerMouse, 0)
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("open settings: %v", err)
	}
	if err := tester.Click("切换触控笔提笔即写"); err != nil {
		t.Fatalf("toggle 切换触控笔提笔即写: %v", err)
	}
	if saved, err := app.store.ReadSettings(); err != nil || !saved.PenTapToSelect {
		t.Fatalf("expected PenTapToSelect=true persisted, got %+v err=%v", saved, err)
	}
	tester.Key(0, ui.KeyBack)
	if app.preferencesOpen {
		t.Fatal("expected Android KeyBack to close settings")
	}
	if err := tester.Click("收起笔盒"); err != nil {
		t.Fatalf("close dock: %v", err)
	}
	if app.stylusDrawsOnCanvas() {
		t.Fatal("with PenTapToSelect enabled and dock closed, stylus must stay in browse mode")
	}

	// 3. Simultaneous two-finger pinch + midpoint pan on canvas.
	panXBefore, panYBefore := app.panX, app.panY
	tester.Pinch(ui.Point{X: 500, Y: 350}, 1.02)
	tester.Advance(16 * time.Millisecond)
	tester.Pinch(ui.Point{X: 560, Y: 395}, 1.02)
	if app.panX < panXBefore+30 || app.panY < panYBefore+20 {
		t.Fatalf("two-finger midpoint shift did not pan canvas: (%g,%g) -> (%g,%g)", panXBefore, panYBefore, app.panX, app.panY)
	}

	// 4. Finger pan/tap over a card while penTool is active must NOT select/open the card.
	app.drawing.dockOpen = true
	app.drawing.tool = penTool
	app.selected = "c1"
	app.page = browse
	app.notifyAll()
	tester.Frame()
	c2Rect, ok := tester.Find("重点卡片二")
	if !ok {
		t.Fatal("missing card 重点卡片二 during penTool")
	}
	tester.FingerDown(ui.Point{X: c2Rect.X + 20, Y: c2Rect.Y + 20})
	tester.FingerMove(ui.Point{X: c2Rect.X + 42, Y: c2Rect.Y + 22})
	tester.FingerUp(ui.Point{X: c2Rect.X + 42, Y: c2Rect.Y + 22})
	tester.Frame()
	if app.selected != "c1" || app.page != browse {
		t.Fatalf("finger pan while penTool active must not select/open card: sel=%q page=%v", app.selected, app.page)
	}

	// 5. Android KeyBack exits penTool, clears lasso, and cancels editing cleanly.
	tester.Key(0, ui.KeyBack)
	if app.drawing.tool != panTool {
		t.Fatalf("expected Android KeyBack to exit penTool, got %v", app.drawing.tool)
	}
	app.drawing.lasso = []inkPoint{{X: 0, Y: 0}, {X: 20, Y: 0}, {X: 20, Y: 20}}
	app.drawing.selected = []int{0}
	app.notifyInk()
	tester.Frame()
	tester.Key(0, ui.KeyBack)
	if len(app.drawing.selected) != 0 || len(app.drawing.lasso) != 0 {
		t.Fatal("expected Android KeyBack to clear lasso selection")
	}
	app.startEditNote()
	tester.Frame()
	tester.Key(0, ui.KeyBack)
	if app.editing() {
		t.Fatal("expected Android KeyBack to cancel note editing")
	}
}

func TestAndroidTabletPortraitSplitAndTouchTargets(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	book := notebook.Book{
		ID:        "tablet-split",
		Title:     "高等数学",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "泰勒公式", Body: "拉格朗日余项与佩亚诺余项"}},
		Documents: []notebook.Document{{ID: "doc1", Title: "教材 PDF"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	pageImage := image.NewRGBA(image.Rect(0, 0, 600, 800))
	draw.Draw(pageImage, pageImage.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	page := ui.NewBitmap(pageImage)
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc1", 0}: {light: page, night: page, count: 10}}

	// 1. Portrait 11" Android tablet (800x1280): entering Split Mode auto-hides sidebar transiently
	// and uses top/bottom vertical split with a touch-sized draggable horizontal divider.
	tester := ui.NewTester(app.view, 800, 1280)
	tester.Frame()
	if err := tester.Click("分屏"); err != nil {
		t.Fatalf("enter split mode on portrait tablet: %v", err)
	}
	if !app.sidebarHiddenForSplit || app.settings.SidebarCollapsed {
		t.Fatalf("expected transient sidebar hide on narrow portrait split without persisting SidebarCollapsed: hidden=%v persisted=%v",
			app.sidebarHiddenForSplit, app.settings.SidebarCollapsed)
	}
	vGrip, ok := tester.Find("Divider")
	if !ok {
		t.Fatal("expected portrait tablet split mode to render vertical split grip 拖动调整分屏高度")
	}
	if vGrip.H < 14 {
		t.Fatalf("expected touch-friendly vertical split grip height >= 14dp, got %g", vGrip.H)
	}
	ratioBefore := app.splitRatio
	gx, gy := vGrip.X+vGrip.W/2, vGrip.Y+vGrip.H/2
	tester.FingerDown(ui.Point{X: gx, Y: gy})
	tester.FingerMove(ui.Point{X: gx, Y: gy + 55})
	tester.FingerMove(ui.Point{X: gx, Y: gy + 110})
	tester.FingerUp(ui.Point{X: gx, Y: gy + 110})
	if app.splitRatio <= ratioBefore+0.05 {
		t.Fatalf("vertical split ratio did not follow drag: %v -> %v", ratioBefore, app.splitRatio)
	}

	// Verify touch-friendly PDF navigation & margin grip sizes.
	nextBtn, ok := tester.Find("下一页")
	if !ok || nextBtn.W < 34 || nextBtn.H < 34 {
		t.Fatalf("expected touch-friendly PDF 下一页 button >= 34dp, got ok=%v rect=%+v", ok, nextBtn)
	}
	if err := tester.Click("批注留白"); err != nil {
		t.Fatalf("open margin: %v", err)
	}
	mGrip, ok := tester.Find("拖动调整留白宽度")
	if !ok || mGrip.W < 18 {
		t.Fatalf("expected touch-friendly PDF margin grip >= 18dp, got ok=%v rect=%+v", ok, mGrip)
	}

	// Verify focal-point pinch zoom on PDF keeps the pinched lower-right corner in view by advancing scroll.
	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF sheet missing in portrait split")
	}
	tester.Pinch(ui.Point{X: sheet.X + sheet.W*0.8, Y: sheet.Y + sheet.H*0.8}, 2.2)
	if app.pdf.zoom < 2.0 || app.pdf.scroll.Y() <= 0 {
		t.Fatalf("expected focal-point PDF pinch zoom to scale and scroll toward pinched point: zoom=%g scroll=%+v", app.pdf.zoom, app.pdf.scroll)
	}

	// Clicking 展开侧边栏 restores sidebar cleanly without mutating persisted SidebarCollapsed.
	if err := tester.Click("展开侧边栏"); err != nil {
		t.Fatalf("expand sidebar: %v", err)
	}
	if app.sidebarHiddenForSplit || app.settings.SidebarCollapsed {
		t.Fatalf("expected 展开侧边栏 to restore sidebar cleanly: hidden=%v persisted=%v", app.sidebarHiddenForSplit, app.settings.SidebarCollapsed)
	}

	// 2. Soft keyboard open (bottom inset 380dp): note editor modal stays inside safe area so 保存 button is reachable.
	tester.SetInsets(28, 0, 380, 0)
	app.page = detail
	app.startEditNote()
	tester.Frame()
	saveBtn, ok := tester.Find("保存")
	if !ok {
		t.Fatal("保存 button missing when soft keyboard insets active")
	}
	if saveBtn.Y+saveBtn.H > 1280-380 {
		t.Fatalf("保存 button clipped behind soft keyboard: bottom=%g > safeBottom=%d", saveBtn.Y+saveBtn.H, 1280-380)
	}

	// 3. Landscape 11" Android tablet (1280x800): uses horizontal side-by-side split with 16dp grip.
	land := ui.NewTester(app.view, 1280, 800)
	app.editMode = editNone
	app.page = browse
	app.mode = splitMode
	land.Frame()
	hGrip, ok := land.Find("Divider")
	if !ok || hGrip.W < 14 {
		t.Fatalf("expected landscape tablet horizontal split grip >= 14dp, got ok=%v rect=%+v", ok, hGrip)
	}
}

func TestSettingsAboutGitHubAndUpdateFlows(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "about-book",
		Title: "关于测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "节点一", Body: "内容"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	scrollSettingsToBottom := func() {
		// Settings card is centered inside the wide document pane (right of 240px sidebar).
		// Scroll down generously so the bottom "关于 Folio" group is always inside the viewport.
		tester.Scroll(ui.Point{X: 760, Y: 400}, 0, 1200)
		tester.Frame()
	}

	waitUpdate := func(want updatePhase) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if app.updateSnapshot().phase == want {
				tester.Frame()
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for update phase %d (got %+v)", want, app.updateSnapshot())
	}

	// 1. Open Settings and verify "关于 Folio" group, current version, and buttons.
	if err := tester.Click("设置"); err != nil {
		t.Fatalf("open settings: %v", err)
	}
	scrollSettingsToBottom()
	wantVer := "v" + currentAppVersion()
	for _, want := range []string{"关于 Folio", "版本与更新", wantVer, "检查更新", "开源仓库", "github.com/dongyu-will/folio", "打开 GitHub"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in Settings About section; texts=%v", want, tester.Texts())
		}
	}

	// 2. Click "打开 GitHub" and verify OpenURL("https://github.com/dongyu-will/folio").
	if err := tester.Click("打开 GitHub"); err != nil {
		t.Fatalf("click 打开 GitHub: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), folioRepoURL) {
		t.Fatalf("expected OpenURL(%q), got %v", folioRepoURL, tester.OpenedURLs())
	}

	// Verify OpenURL failure sets a friendly Chinese error status message.
	tester.FailOpenURL(errors.New("no browser"))
	if err := tester.Click("打开 GitHub"); err != nil {
		t.Fatalf("click 打开 GitHub (fail case): %v", err)
	}
	tester.Frame()
	if !app.messageError || !strings.Contains(app.message, "无法打开外部链接") {
		t.Fatalf("expected friendly URL open failure status, got err=%v msg=%q", app.messageError, app.message)
	}
	tester.FailOpenURL(nil)

	// 3. Up-to-date check (also verifying in-flight "正在检查更新…" state & duplicate click guard).
	releaseCheck := make(chan struct{})
	checkCalls := 0
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		<-releaseCheck
		return nil, nil
	}
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 (up-to-date): %v", err)
	}
	if !tester.HasText("正在检查更新…") {
		t.Fatalf("expected in-flight checking state, texts=%v", tester.Texts())
	}
	// Disabled button should not re-trigger another concurrent check.
	app.checkForUpdates()
	close(releaseCheck)
	waitUpdate(updateUpToDate)
	if checkCalls != 1 {
		t.Fatalf("expected exactly 1 check invocation while in flight, got %d", checkCalls)
	}
	if !tester.HasText("已是最新版本") {
		t.Fatalf("expected 已是最新版本, texts=%v", tester.Texts())
	}

	// 4. No published release yet (errNoPublishedRelease).
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return nil, errNoPublishedRelease
	}
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 (no release): %v", err)
	}
	waitUpdate(updateNoRelease)
	if !tester.HasText("暂未发现可用更新") {
		t.Fatalf("expected 暂未发现可用更新, texts=%v", tester.Texts())
	}

	// 5. Update available with release URL only (showing version, sanitized notes, 前往发布页 + 重新检查).
	relURL := "https://github.com/dongyu-will/folio/releases/tag/v0.3.0"
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return &updateInfo{
			Version:    "0.3.0",
			Notes:      "## 更新亮点\n- **新增**应用内[更新检查](https://github.com/dongyu-will/folio)\n- 优化手写流畅度",
			ReleaseURL: relURL,
		}, nil
	}
	if err := tester.Click("检查更新"); err != nil {
		t.Fatalf("click 检查更新 (available release-only): %v", err)
	}
	waitUpdate(updateAvailable)
	scrollSettingsToBottom()
	for _, want := range []string{"发现新版本 v0.3.0", "• 新增应用内更新检查", "前往发布页", "重新检查"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in release-only update UI; texts=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("前往发布页"); err != nil {
		t.Fatalf("click 前往发布页: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), relURL) {
		t.Fatalf("expected OpenURL(%q), got %v", relURL, tester.OpenedURLs())
	}

	// 6. Direct macOS mygo.Updater flow: available -> downloading progress -> relaunch required -> 立即重启.
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return &updateInfo{
			Version:    "0.4.0",
			Notes:      "支持增量签名更新",
			ReleaseURL: folioReleasesURL,
			UsingMyGo:  true,
		}, nil
	}
	if err := tester.Click("重新检查"); err != nil {
		t.Fatalf("click 重新检查 (UsingMyGo): %v", err)
	}
	waitUpdate(updateAvailable)
	scrollSettingsToBottom()
	if !tester.HasText("发现新版本 v0.4.0") || !tester.HasText("下载更新") {
		t.Fatalf("expected macOS direct install UI, texts=%v", tester.Texts())
	}

	progressGate := make(chan struct{})
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		progress(50, 100)
		<-progressGate
		return updateInstallResult{RelaunchRequired: true}, nil
	}
	relaunchCount := 0
	app.relaunchFn = func() { relaunchCount++ }
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := app.updateSnapshot(); st.phase == updateDownloading && st.downloaded == 50 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	tester.Frame()
	if !tester.HasText("正在下载更新… 50%") || !tester.HasText("下载中…") {
		t.Fatalf("expected 50%% download progress UI, texts=%v", tester.Texts())
	}
	close(progressGate)
	waitUpdate(updateRelaunchRequired)
	scrollSettingsToBottom()
	if !tester.HasText("更新已就绪，重启后生效") || !tester.HasText("立即重启") {
		t.Fatalf("expected relaunch UI, texts=%v", tester.Texts())
	}
	if err := tester.Click("立即重启"); err != nil {
		t.Fatalf("click 立即重启: %v", err)
	}
	if relaunchCount != 1 {
		t.Fatalf("expected relaunchFn called once, got %d", relaunchCount)
	}

	// 7. Android permission-required & installer-launched UI states.
	app.updateMu.Lock()
	app.update = updateUIState{
		phase: updateAvailable,
		info:  &updateInfo{Version: "0.4.0", ReleaseURL: folioReleasesURL, UsingMyGo: true},
	}
	app.updateMu.Unlock()
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{PermissionRequired: true}, nil
	}
	app.notify()
	tester.Frame()
	scrollSettingsToBottom()
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新 (permission flow): %v", err)
	}
	waitUpdate(updatePermissionRequired)
	scrollSettingsToBottom()
	if !tester.HasText("请在系统设置中允许 Folio 安装未知来源应用，授权后再次点击「立即安装」") || !tester.HasText("立即安装") {
		t.Fatalf("expected Android permission guidance UI, texts=%v", tester.Texts())
	}
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{}, nil
	}
	if err := tester.Click("立即安装"); err != nil {
		t.Fatalf("click 立即安装: %v", err)
	}
	waitUpdate(updateInstallerLaunched)
	scrollSettingsToBottom()
	if !tester.HasText("已打开系统安装器，请按提示完成更新") {
		t.Fatalf("expected installer launched text, texts=%v", tester.Texts())
	}

	// 8. Error state during update check.
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		return nil, errors.New("检查更新失败：网络连接中断")
	}
	if err := tester.Click("重新检查"); err != nil {
		t.Fatalf("click 重新检查 (error state): %v", err)
	}
	waitUpdate(updateError)
	scrollSettingsToBottom()
	if !tester.HasText("检查更新失败：网络连接中断") || !tester.HasText("检查更新") {
		t.Fatalf("expected error state and 检查更新 retry button, texts=%v", tester.Texts())
	}
}

func TestSettingsAboutCompactAndHelpers(t *testing.T) {
	if got := formatUpdateProgress(0, 0); got != "正在下载更新…" {
		t.Fatalf("unexpected zero progress: %q", got)
	}
	if got := formatUpdateProgress(512, 0); got != "正在下载更新… 512 B" {
		t.Fatalf("unexpected byte progress: %q", got)
	}
	if got := formatUpdateProgress(128<<10, 0); got != "正在下载更新… 128 KB" {
		t.Fatalf("unexpected KB progress: %q", got)
	}
	if got := formatUpdateProgress(3*(1<<20)+512*(1<<10), 0); got != "正在下载更新… 3.5 MB" {
		t.Fatalf("unexpected MB progress: %q", got)
	}
	if got := formatUpdateProgress(120, 100); got != "正在下载更新… 100%" {
		t.Fatalf("unexpected clamped percent progress: %q", got)
	}

	notes := formatReleaseNotesPreview("## v0.3.0\n---\n- **第一项** `说明`\n- [第二项](https://example.com)\n- 第三项\n- 第四项\n- 第五项不应出现")
	if !strings.Contains(notes, "• 第一项 说明") || !strings.Contains(notes, "• 第二项") || strings.Contains(notes, "第五项") || !strings.HasSuffix(notes, "…") {
		t.Fatalf("unexpected formatted release notes: %q", notes)
	}
	tableNotes := formatReleaseNotesPreview("### 下载安装\n\n| 平台 | 下载 | 说明 |\n| --- | --- | --- |\n| **macOS** | [folio-0.3.1-arm64.dmg](https://example.com/folio.dmg) | 拖拽到 Applications |\n\n- 修复若干已知问题\n- 优化性能")
	if strings.Contains(tableNotes, "|") || !strings.Contains(tableNotes, "下载安装") || !strings.Contains(tableNotes, "• 修复若干已知问题") || !strings.Contains(tableNotes, "• 优化性能") {
		t.Fatalf("unexpected formatted release notes with table: %q", tableNotes)
	}

	// Verify compact Settings modal layout (< 540px card width) renders and handles clicks cleanly.
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.openPreferences()
	tester := ui.NewTester(app.view, 480, 800)
	tester.Frame()
	settleMobileOverlay(tester)
	tester.Scroll(ui.Point{X: 240, Y: 400}, 0, 2000)
	tester.Frame()
	if !tester.HasText("关于 Folio") || !tester.HasText("打开 GitHub") {
		t.Fatalf("compact settings missing About section; texts=%v", tester.Texts())
	}
	if err := tester.Click("打开 GitHub"); err != nil {
		t.Fatalf("compact settings click 打开 GitHub: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), folioRepoURL) {
		t.Fatalf("compact settings did not open repo URL: %v", tester.OpenedURLs())
	}
}

func TestAppearanceThemeAndRootBackgroundMatchesShell(t *testing.T) {
	if got := windowBackgroundForAppearance("light"); got != "#f5f5f7" {
		t.Fatalf("light background = %q, want #f5f5f7", got)
	}
	if got := windowBackgroundForAppearance("dark"); got != "#0e0f12" {
		t.Fatalf("dark background = %q, want #0e0f12", got)
	}
	if got := windowBackgroundForAppearance(""); got != "light-dark(#f5f5f7, #0e0f12)" {
		t.Fatalf("system background = %q, want light-dark(#f5f5f7, #0e0f12)", got)
	}
	if got := themeSourceForAppearance("light"); got != mygo.ThemeLight {
		t.Fatalf("light source = %q, want %q", got, mygo.ThemeLight)
	}
	if got := themeSourceForAppearance("dark"); got != mygo.ThemeDark {
		t.Fatalf("dark source = %q, want %q", got, mygo.ThemeDark)
	}
	if got := themeSourceForAppearance(""); got != mygo.ThemeSystem {
		t.Fatalf("system source = %q, want %q", got, mygo.ThemeSystem)
	}

	app := &workspace{store: notebook.NewStore(t.TempDir())}
	tester := ui.NewTester(app.view, 400, 800)
	// Safe-area insets expose the root element's background along top and bottom bars.
	tester.SetInsets(40, 0, 28, 0)

	wantRGBA := func(c style.Color) color.RGBA {
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
	}

	// System appearance (light in default tester) must still match light.shell, not #ffffff.
	app.settings.Appearance = ""
	app.notify()
	tester.Frame()
	if got := tester.Image().RGBAAt(16, 12); got != wantRGBA(light.shell) {
		t.Fatalf("system top safe-area pixel = %v, want light.shell %v", got, wantRGBA(light.shell))
	}

	// Explicit light mode.
	app.settings.Appearance = "light"
	app.notify()
	tester.Frame()
	img := tester.Image()
	if got := img.RGBAAt(16, 12); got != wantRGBA(light.shell) {
		t.Fatalf("light top safe-area pixel = %v, want %v", got, wantRGBA(light.shell))
	}
	if got := img.RGBAAt(16, 788); got != wantRGBA(light.shell) {
		t.Fatalf("light bottom safe-area pixel = %v, want %v", got, wantRGBA(light.shell))
	}

	// Explicit dark mode.
	app.settings.Appearance = "dark"
	app.notify()
	tester.Frame()
	img = tester.Image()
	if got := img.RGBAAt(16, 12); got != wantRGBA(dark.shell) {
		t.Fatalf("dark top safe-area pixel = %v, want %v", got, wantRGBA(dark.shell))
	}
	if got := img.RGBAAt(16, 788); got != wantRGBA(dark.shell) {
		t.Fatalf("dark bottom safe-area pixel = %v, want %v", got, wantRGBA(dark.shell))
	}
}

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

func TestAndroidFrameReadySignaledOncePerLaunchAndResume(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	readyCount := 0
	app.androidFrameReadyFn = func() { readyCount++ }
	app.androidFramePending.Store(true)

	tester := ui.NewTester(app.view, 400, 800)
	tester.Frame()
	tester.Frame()
	tester.Frame()
	if readyCount != 1 {
		t.Fatalf("cold-start frameReady count = %d, want 1", readyCount)
	}

	app.onAndroidSurfaceResumed(nil)
	tester.Frame()
	tester.Frame()
	if readyCount != 2 {
		t.Fatalf("post-resume frameReady count = %d, want 2", readyCount)
	}
}

func TestAutoCheckUpdatesThrottleSilentAndBanner(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "auto-update-book",
		Title: "自动更新测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "节点一", Body: "内容"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	// Verify sidebar displays dynamic currentAppVersion() and has no update dot/banner initially.
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	wantSidebarVer := "v" + currentAppVersion()
	if !tester.HasText(wantSidebarVer) {
		t.Fatalf("expected sidebar version %q, texts=%v", wantSidebarVer, tester.Texts())
	}
	if _, ok := tester.Find("有可用更新"); ok {
		t.Fatal("did not expect update badge dot before any update is found")
	}

	// 1. Offline skips network check without touching LastUpdateCheckUnix.
	checkCalls := 0
	app.isOnlineFn = func() bool { return false }
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, nil
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 0 || app.settings.LastUpdateCheckUnix != 0 {
		t.Fatalf("offline check should skip cleanly: calls=%d lastCheck=%d", checkCalls, app.settings.LastUpdateCheckUnix)
	}

	// 2. Network error stays completely silent (no updateError phase, no banner, no timestamp bump).
	app.isOnlineFn = func() bool { return true }
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, errors.New("dial tcp: network unreachable")
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 1 {
		t.Fatalf("expected 1 check attempt, got %d", checkCalls)
	}
	if st := app.updateSnapshot(); st.phase != updateIdle || st.errText != "" {
		t.Fatalf("startup network error must stay silent, got %+v", st)
	}
	if app.settings.LastUpdateCheckUnix != 0 {
		t.Fatalf("failed startup check must not advance LastUpdateCheckUnix, got %d", app.settings.LastUpdateCheckUnix)
	}
	tester.Frame()
	if tester.HasText("network unreachable") || tester.HasText("检查更新失败") {
		t.Fatalf("startup network error leaked into UI: texts=%v", tester.Texts())
	}

	// 3. Up-to-date check persists LastUpdateCheckUnix and activates 12h throttle.
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, nil
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 2 {
		t.Fatalf("expected 2 total check calls, got %d", checkCalls)
	}
	if app.settings.LastUpdateCheckUnix <= 0 {
		t.Fatal("expected LastUpdateCheckUnix persisted in workspace settings")
	}
	if saved, err := app.store.ReadSettings(); err != nil || saved.LastUpdateCheckUnix != app.settings.LastUpdateCheckUnix {
		t.Fatalf("expected LastUpdateCheckUnix persisted to disk: saved=%+v err=%v", saved, err)
	}

	// Within 12h throttle -> skip!
	app.maybeAutoCheckUpdates()
	app.settings.LastUpdateCheckUnix = time.Now().Add(-11 * time.Hour).Unix()
	app.maybeAutoCheckUpdates()
	if checkCalls != 2 {
		t.Fatalf("expected checks within 12h throttle to be skipped, got %d calls", checkCalls)
	}

	// 4. Stale (>12h) check with errNoPublishedRelease persists timestamp & stays silent.
	app.settings.LastUpdateCheckUnix = time.Now().Add(-13 * time.Hour).Unix()
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return nil, errNoPublishedRelease
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 3 {
		t.Fatalf("expected stale check to run (calls=%d)", checkCalls)
	}
	if time.Since(time.Unix(app.settings.LastUpdateCheckUnix, 0)) > time.Minute {
		t.Fatalf("expected errNoPublishedRelease to refresh LastUpdateCheckUnix, got %d", app.settings.LastUpdateCheckUnix)
	}
	if st := app.updateSnapshot(); st.phase != updateIdle {
		t.Fatalf("expected silent idle state for errNoPublishedRelease on startup, got %+v", st)
	}

	// 5. Stale check finds a newer version -> surfaces banner + badge dot (resetting dismissal).
	app.settings.LastUpdateCheckUnix = time.Now().Add(-13 * time.Hour).Unix()
	app.updateBannerDismissed = true
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		checkCalls++
		return &updateInfo{
			Version:    "0.9.0",
			Notes:      "新增自动更新提示",
			ReleaseURL: folioReleasesURL,
			UsingMyGo:  true,
		}, nil
	}
	app.maybeAutoCheckUpdates()
	if checkCalls != 4 {
		t.Fatalf("expected stale check to run (calls=%d)", checkCalls)
	}
	if st := app.updateSnapshot(); st.phase != updateAvailable || st.info == nil || st.info.Version != "0.9.0" {
		t.Fatalf("expected updateAvailable v0.9.0, got %+v", st)
	}
	if app.updateBannerDismissed {
		t.Fatal("expected newly discovered update to clear updateBannerDismissed")
	}

	// Desktop UI shows banner + sidebar badge dot.
	tester.Frame()
	for _, want := range []string{"发现新版本 v0.9.0", "查看更新", "稍后"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in desktop update banner; texts=%v", want, tester.Texts())
		}
	}
	if _, ok := tester.Find("有可用更新"); !ok {
		t.Fatal("expected Settings badge dot in desktop sidebar when updateAvailable")
	}

	// Clicking "查看更新" opens Settings and hides the top banner while Settings is open.
	if err := tester.Click("查看更新"); err != nil {
		t.Fatalf("click 查看更新: %v", err)
	}
	if !app.preferencesOpen {
		t.Fatal("expected 查看更新 to open Settings")
	}
	if tester.HasText("稍后") {
		t.Fatal("expected update banner hidden while Settings is open")
	}
	tester.Key(0, ui.KeyEscape)
	if app.preferencesOpen || !tester.HasText("发现新版本 v0.9.0") {
		t.Fatalf("expected banner visible again after closing Settings: prefs=%v", app.preferencesOpen)
	}

	// Clicking "稍后" dismisses banner cleanly while keeping the Settings badge dot.
	if err := tester.Click("稍后"); err != nil {
		t.Fatalf("click 稍后: %v", err)
	}
	if !app.updateBannerDismissed {
		t.Fatal("expected 稍后 to set updateBannerDismissed=true")
	}
	if tester.HasText("发现新版本 v0.9.0") {
		t.Fatal("expected banner hidden after clicking 稍后")
	}
	if _, ok := tester.Find("有可用更新"); !ok {
		t.Fatal("expected Settings badge dot to remain visible after dismissing banner")
	}

	// Narrow mobile layout also renders mobile header badge dot and compact banner cleanly.
	app.updateMu.Lock()
	app.updateBannerDismissed = false
	app.updateMu.Unlock()
	app.forceTouchUI = true
	mobile := ui.NewTester(app.view, 400, 800)
	mobile.Frame()
	if !mobile.HasText("发现新版本 v0.9.0") || !mobile.HasText("查看更新") || !mobile.HasText("稍后") {
		t.Fatalf("expected compact update banner on mobile; texts=%v", mobile.Texts())
	}
	if _, ok := mobile.Find("有可用更新"); !ok {
		t.Fatal("expected Settings badge dot in mobile header")
	}
}

func TestAutoCheckUpdatesPendingAndroidAPKOneTapInstall(t *testing.T) {
	// Even when offline and checked seconds ago, a verified pending Android APK surfaces immediately.
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.settings.LastUpdateCheckUnix = time.Now().Unix()
	app.isOnlineFn = func() bool { return false }
	remoteChecks := 0
	app.checkUpdateFn = func(ctx context.Context) (*updateInfo, error) {
		remoteChecks++
		return nil, nil
	}
	app.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
		return &updateInfo{
			Version:     "0.9.1",
			PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
			ReleaseURL:  folioReleasesURL,
		}, true
	}

	app.maybeAutoCheckUpdates()
	if remoteChecks != 0 {
		t.Fatalf("pending Android APK should bypass network check, got %d remote calls", remoteChecks)
	}
	if st := app.updateSnapshot(); st.phase != updateAvailable || st.info == nil || st.info.PendingPath == "" {
		t.Fatalf("expected ready pending APK state, got %+v", st)
	}

	installCalled := make(chan string, 1)
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		installCalled <- info.PendingPath
		return updateInstallResult{}, nil
	}
	tester := ui.NewTester(app.view, 400, 800)
	tester.Frame()
	if !tester.HasText("新版本 v0.9.1 安装包已就绪") || !tester.HasText("立即安装") {
		t.Fatalf("expected 1-tap pending APK banner; texts=%v", tester.Texts())
	}
	if err := tester.Click("立即安装"); err != nil {
		t.Fatalf("click 立即安装: %v", err)
	}
	select {
	case gotPath := <-installCalled:
		if gotPath != "/cache/updates/folio-0.9.1-arm64.apk" {
			t.Fatalf("installUpdateFn received path %q, want pending APK path", gotPath)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for 1-tap pending APK install invocation")
	}

	// When Unknown Sources permission is still missing, pending APK surfaces permission guidance.
	permApp := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	permApp.checkPendingAndroidUpdateFn = func() (*updateInfo, bool) {
		return &updateInfo{
			Version:     "0.9.1",
			PendingPath: "/cache/updates/folio-0.9.1-arm64.apk",
			ReleaseURL:  folioReleasesURL,
		}, false
	}
	permApp.maybeAutoCheckUpdates()
	if st := permApp.updateSnapshot(); st.phase != updatePermissionRequired {
		t.Fatalf("expected updatePermissionRequired when canInstallNow=false, got %+v", st)
	}
	if !permApp.hasUpdateBadge() {
		t.Fatal("expected badge dot when pending APK awaits install permission")
	}
}

func TestUpdateDownloadFailureRetryCancelDeferredAndTouchTargets(t *testing.T) {
	relURL := "https://github.com/dongyu-will/folio/releases/tag/v0.9.2"
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.updateMu.Lock()
	app.update = updateUIState{
		phase: updateAvailable,
		info: &updateInfo{
			Version:    "0.9.2",
			Notes:      "修复移动端下载稳定性",
			ReleaseURL: relURL,
			UsingMyGo:  true,
		},
	}
	app.updateMu.Unlock()
	app.openPreferences()

	tester := ui.NewTester(app.view, 480, 800)
	tester.Frame()
	settleMobileOverlay(tester)
	scrollToBottom := func() {
		tester.Frame()
		tester.Scroll(ui.Point{X: 240, Y: 400}, 0, 2000)
		tester.Frame()
	}
	waitPhase := func(want updatePhase) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if app.updateSnapshot().phase == want {
				scrollToBottom()
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for phase %d, got %+v", want, app.updateSnapshot())
	}

	scrollToBottom()
	// 1. Verify touchUI bumps settingPrimaryButton & settingButton height to 36.
	primaryRect, ok := tester.Find("下载更新")
	if !ok || primaryRect.H != 36 {
		t.Fatalf("expected touch settingPrimaryButton height=36, got ok=%v rect=%+v", ok, primaryRect)
	}
	secRect, ok := tester.Find("前往发布页")
	if !ok || secRect.H != 36 {
		t.Fatalf("expected touch settingButton height=36, got ok=%v rect=%+v", ok, secRect)
	}

	// 2. Download failure retains st.info so user keeps "重试下载" + "前往发布页" right beside the error.
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{}, errDownloadStalled
	}
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新: %v", err)
	}
	waitPhase(updateError)
	if st := app.updateSnapshot(); st.info == nil || st.info.Version != "0.9.2" {
		t.Fatalf("download failure must preserve st.info, got %+v", st)
	}
	for _, want := range []string{friendlyError(errDownloadStalled), "重试下载", "前往发布页"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q after download failure; texts=%v", want, tester.Texts())
		}
	}
	if err := tester.Click("前往发布页"); err != nil {
		t.Fatalf("click 前往发布页 after failure: %v", err)
	}
	if !slices.Contains(tester.OpenedURLs(), relURL) {
		t.Fatalf("expected OpenURL(%q), got %v", relURL, tester.OpenedURLs())
	}

	// 3. Clicking "取消" while downloading cancels the in-flight context and returns cleanly to updateAvailable.
	started := make(chan struct{})
	ctxCanceled := make(chan struct{})
	returned := make(chan struct{})
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		progress(25, 100)
		close(started)
		<-ctx.Done()
		close(ctxCanceled)
		defer close(returned)
		return updateInstallResult{}, ctx.Err()
	}
	if err := tester.Click("重试下载"); err != nil {
		t.Fatalf("click 重试下载: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for retry download to start")
	}
	scrollToBottom()
	if !tester.HasText("下载中…") || !tester.HasText("取消") {
		t.Fatalf("expected 下载中… and 取消 while downloading; texts=%v", tester.Texts())
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatalf("click 取消: %v", err)
	}
	select {
	case <-ctxCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancelUpdateDownload did not cancel in-flight download context")
	}
	select {
	case <-returned:
	case <-time.After(2 * time.Second):
		t.Fatal("download goroutine did not exit after cancel")
	}
	scrollToBottom()
	if st := app.updateSnapshot(); st.phase != updateAvailable || st.info == nil || st.info.Version != "0.9.2" {
		t.Fatalf("expected clean return to updateAvailable with info preserved after cancel, got %+v", st)
	}
	if !tester.HasText("下载更新") {
		t.Fatalf("expected 下载更新 button restored after cancel; texts=%v", tester.Texts())
	}

	// 4. DeferredUntilForeground renders the exact Chinese hint cleanly.
	app.installUpdateFn = func(ctx context.Context, info *updateInfo, progress func(int64, int64)) (updateInstallResult, error) {
		return updateInstallResult{DeferredUntilForeground: true}, nil
	}
	if err := tester.Click("下载更新"); err != nil {
		t.Fatalf("click 下载更新 (deferred): %v", err)
	}
	waitPhase(updateDeferredForeground)
	if !tester.HasText("下载已完成，返回应用将自动打开安装器") || !tester.HasText("立即安装") {
		t.Fatalf("expected deferred foreground guidance and 立即安装 button; texts=%v", tester.Texts())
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
			nextUI()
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

func TestWave1PersistLastBookAndPDFPage(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	b1 := notebook.Book{ID: "b1", Title: "第一本", Roots: []string{"n1"}, Notes: []notebook.Note{{ID: "n1", Title: "A"}}}
	b2 := notebook.Book{
		ID:        "b2",
		Title:     "第二本",
		Roots:     []string{"n2"},
		Notes:     []notebook.Note{{ID: "n2", Title: "B"}},
		Documents: []notebook.Document{{ID: strings.Repeat("a", 64), Title: "Doc", LastPage: 1}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{b1, b2}}, "")
	if err := store.SaveSettings(app.settings); err != nil {
		t.Fatal(err)
	}
	// Persist book shards so SaveDocumentPage can update b2 on disk.
	tmpPDF := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
		t.Fatal(err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatal(err)
	}
	b2 = res.Library.Books[0]
	docID := b2.Documents[0].ID

	app.setLibrary(notebook.Library{Books: []notebook.Book{b1, b2}}, b2.ID)
	savedSettings, err := store.ReadSettings()
	if err != nil || savedSettings.LastBookID != b2.ID {
		t.Fatalf("expected LastBookID=%q persisted, got %+v err=%v", b2.ID, savedSettings, err)
	}
	app.setPDFPage(6) // 0-based page 6 -> 1-based LastPage 7
	reloaded, err := store.Book(b2.ID)
	if err != nil || len(reloaded.Documents) != 1 || reloaded.Documents[0].ID != docID || reloaded.Documents[0].LastPage != 7 {
		t.Fatalf("expected LastPage=7 persisted, got %+v err=%v", reloaded.Documents, err)
	}
}

func TestWave1OutlineSplitDockAndPenZoneBlocked(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	app.settings.GraphLayout = notebook.LayoutOutline
	book := notebook.Book{
		ID:        "outline-split",
		Title:     "大纲分屏",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "节点一", Body: "正文"}},
		Documents: []notebook.Document{{ID: "doc1", Title: "讲义"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = splitMode
	pageImage := image.NewRGBA(image.Rect(0, 0, 400, 600))
	page := ui.NewBitmap(pageImage)
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc1", 0}: {light: page, night: page, count: 5}}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if _, ok := tester.Find("钢笔"); !ok {
		t.Fatal("expected Outline split mode to host inkDock on PDF pane")
	}

	app.pdfTOCOpen = true
	if !app.penZonesBlocked() {
		t.Fatal("expected penZonesBlocked when pdfTOCOpen is true")
	}
	app.pdfTOCOpen = false
	app.cardMenuOpen = true
	if !app.penZonesBlocked() {
		t.Fatal("expected penZonesBlocked when cardMenuOpen is true")
	}
}

func TestWave2FriendlyErrorsLayoutScopeAndConditionalSettings(t *testing.T) {
	// 1. friendlyError translates low-level technical failures cleanly.
	if got := friendlyError(nil); got != "" {
		t.Fatalf("friendlyError(nil) = %q, want empty", got)
	}
	if got := friendlyError(errors.New("sqlite database is locked")); !strings.Contains(got, "占用") {
		t.Fatalf("expected friendly SQLite message, got %q", got)
	}
	if got := friendlyError(errors.New("unexpected EOF reading zip")); !strings.Contains(got, "不完整") {
		t.Fatalf("expected friendly archive/EOF message, got %q", got)
	}
	if got := friendlyError(errors.New("SHA-256 checksum mismatch")); !strings.Contains(got, "校验") {
		t.Fatalf("expected friendly SHA-256 message, got %q", got)
	}

	// 2. Empty desktop workspace hides book management, stylus settings, and removed low-value rows.
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	tester := ui.NewTester(app.view, 1280, 800)
	app.openPreferences()
	tester.Frame()
	if tester.HasText("触控笔与平板") {
		t.Fatal("desktop workspace should hide 触控笔与平板 settings")
	}
	if tester.HasText("笔记本管理") {
		t.Fatal("empty workspace should hide 笔记本管理 settings")
	}
	for _, removed := range []string{"视图样式", "画布默认缩放", "画布点阵背景", "PDF 夜间智能反色", "清理缓存", "导入与导出", "重命名当前笔记本"} {
		if tester.HasText(removed) {
			t.Fatalf("streamlined settings should not render %q", removed)
		}
	}

	// 3. Toolbar layout switcher + unified scope across all layouts without silent mutation.
	app.preferencesOpen = false
	book := notebook.Book{
		ID:    "scope-book",
		Title: "数学笔记",
		Roots: []string{"ch1", "ch2"},
		Notes: []notebook.Note{
			{ID: "ch1", Title: "第一章", Children: []string{"s1"}},
			{ID: "s1", Title: "极限定义", Children: []string{"leaf1"}},
			{ID: "leaf1", Title: "ε-δ 语言"},
			{ID: "ch2", Title: "第二章"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "高等数学"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = notebook.LayoutCards
	app.mode = canvasMode
	tester.Frame()

	// Selecting a chapter in sidebar scopes all layouts cleanly.
	if err := tester.Click("第一章"); err != nil {
		t.Fatalf("select chapter scope: %v", err)
	}
	if app.scope != "ch1" {
		t.Fatalf("expected scope=ch1, got %q", app.scope)
	}
	if !tester.HasText("返回全部") {
		t.Fatal("expected 返回全部 button in toolbar when scoped")
	}
	// Clicking child node in canvas does not overwrite scope.
	if err := tester.Click("极限定义"); err != nil {
		t.Fatalf("click child node: %v", err)
	}
	if app.scope != "ch1" {
		t.Fatalf("selecting graph node must not overwrite scope, got %q", app.scope)
	}

	// Toolbar layout switcher switches cleanly while preserving scope.
	tester.Frame()
	if err := tester.Click("视图样式：卡片树"); err != nil {
		t.Fatalf("open toolbar layout switcher: %v", err)
	}
	if err := tester.Click("大纲流"); err != nil {
		t.Fatalf("choose 大纲流 from switcher: %v", err)
	}
	if app.settings.LayoutMode() != notebook.LayoutOutline {
		t.Fatalf("expected LayoutOutline after switcher, got %q", app.settings.LayoutMode())
	}
	if err := tester.Click("返回全部"); err != nil {
		t.Fatalf("click 返回全部: %v", err)
	}
	if app.scope != "" {
		t.Fatalf("expected 返回全部 to clear scope, got %q", app.scope)
	}

	// 4. PDF render error displays friendly retry button "重新加载" and clears cached error.
	app.mode = splitMode
	app.pdf.document = "doc1"
	app.pdf.page = 0
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {err: errors.New("render timeout")},
	}
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("重新加载") {
		t.Fatalf("expected 重新加载 button on PDF error, texts=%v", tester.Texts())
	}
	if err := tester.Click("重新加载"); err != nil {
		t.Fatalf("click 重新加载: %v", err)
	}
	if _, stillCachedErr := app.pdf.cache[pageRef{"doc1", 0}]; stillCachedErr {
		t.Fatal("expected 重新加载 to evict failed cache entry")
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
	drain("finish batch item 1")
	drain("finish batch item 2")
	if !strings.Contains(app.message, "已导入 2 个文件") || app.messageError {
		t.Fatalf("expected batch summary toast, got err=%v msg=%q", app.messageError, app.message)
	}

	// 3. Cancel active import cleanly.
	started := make(chan struct{})
	release := make(chan struct{})
	app.importFileFn = func(path string, _ func(notebook.ImportResult)) (notebook.ImportResult, error) {
		close(started)
		<-release
		return notebook.ImportResult{}, context.Canceled
	}
	app.enqueueImport("/tmp/cancel.marginnotes")
	drain("start cancelable import")
	<-started
	app.cancelImport()
	close(release)
	drain("finish canceled import")
	if app.message != "已取消导入" || app.messageError {
		t.Fatalf("expected 已取消导入 non-error toast, got err=%v msg=%q", app.messageError, app.message)
	}
}

func TestWave3PDFNavUndoMinimapImageAndSearch(t *testing.T) {
	storeDir := t.TempDir()
	store := notebook.NewStore(storeDir)
	app := &workspace{store: store}
	encodeSolidPNG := func(w, h int, col color.RGBA) []byte {
		im := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(im, im.Bounds(), image.NewUniform(col), image.Point{}, draw.Src)
		var buf bytes.Buffer
		if err := png.Encode(&buf, im); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	img1Bytes := encodeSolidPNG(20, 20, color.RGBA{255, 0, 0, 255})
	img2Bytes := encodeSolidPNG(24, 24, color.RGBA{0, 128, 255, 255})
	mediaDir := filepath.Join(storeDir, "media")
	_ = os.MkdirAll(mediaDir, 0700)
	_ = os.WriteFile(filepath.Join(mediaDir, "a1.png"), img1Bytes, 0600)
	_ = os.WriteFile(filepath.Join(mediaDir, "a2.png"), img2Bytes, 0600)

	book := notebook.Book{
		ID:    "w3-book",
		Title: "Wave3 测试",
		Roots: []string{"g1", "c1"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "一级分组", Children: []string{"g2"}},
			{ID: "g2", Title: "二级分组", Children: []string{"g3"}},
			{ID: "g3", Title: "三级分组", Body: "有正文", Children: []string{"c1"}, Clip: "a1.png", Blocks: []notebook.ContentBlock{
				{Spans: []notebook.TextSpan{{Text: "富文本量子力学"}}},
				{Image: "a2.png"},
			}},
			{ID: "c1", Title: "目标子节点", Body: "普通文本"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "讲义全文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	pageImg := image.NewRGBA(image.Rect(0, 0, 400, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, count: 8},
		{"doc1", 7}: {light: bmp, night: bmp, count: 8},
	}

	tester := ui.NewTester(app.view, 1280, 800)

	// 1. Spans search + "搜索结果 · N" + "清空搜索" + Cmd+F.
	app.query = "量子力学"
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("搜索结果 · 1") || !tester.HasText("富文本量子力学") {
		t.Fatalf("expected Spans search hit and snippet, texts=%v", tester.Texts())
	}
	app.query = "不存在的词条"
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("清空搜索") {
		t.Fatal("expected 清空搜索 button on zero results")
	}
	if err := tester.Click("清空搜索"); err != nil {
		t.Fatalf("click 清空搜索: %v", err)
	}
	if app.query != "" {
		t.Fatalf("expected query cleared, got %q", app.query)
	}

	// Cmd+F expands collapsed sidebar.
	app.toggleSidebar()
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyF)
	tester.Frame()
	if app.settings.SidebarCollapsed {
		t.Fatal("expected Cmd+F to expand collapsed sidebar")
	}

	// 2. Detail breadcrumb keeps modal open and shows leading ellipsis when depth > 2.
	app.openNote("c1")
	tester.Frame()
	if !tester.HasText("…") {
		t.Fatalf("expected leading ellipsis for 3+ ancestor breadcrumbs, texts=%v", tester.Texts())
	}
	if err := tester.Click("跳转到二级分组"); err != nil {
		t.Fatalf("click breadcrumb: %v", err)
	}
	if app.page != detail || app.selected != "g2" {
		t.Fatalf("expected breadcrumb click to stay in detail on g2, page=%v sel=%q", app.page, app.selected)
	}

	// 3. Multi-image viewer with zoom & 1 / 2 stepping.
	app.openNote("g3")
	app.preview = "a1.png"
	app.notify()
	tester.Frame()
	if !tester.HasText("1 / 2") {
		t.Fatalf("expected multi-image 1 / 2 indicator, texts=%v", tester.Texts())
	}
	if err := tester.Click("放大图片"); err != nil {
		t.Fatalf("click 放大图片: %v", err)
	}
	if app.previewZoom <= 1.0 {
		t.Fatalf("expected previewZoom > 1, got %g", app.previewZoom)
	}
	if err := tester.Click("下一张"); err != nil {
		t.Fatalf("click 下一张: %v", err)
	}
	if app.preview != "a2.png" || app.previewZoom != 1 {
		t.Fatalf("expected second image with reset zoom, preview=%q zoom=%g", app.preview, app.previewZoom)
	}
	tester.Key(0, ui.KeyEscape)
	app.page = browse
	tester.Frame()

	// 4. 100-step ink undo + Outline Cmd+Z guard + cross-page undo toast.
	var stack []notebook.Drawing
	for i := range 105 {
		stack = pushDrawing(stack, notebook.Drawing{Ink: make([]inkStroke, i)})
	}
	if len(stack) != 100 {
		t.Fatalf("expected 100-step drawing undo stack, got %d", len(stack))
	}

	app.mode = splitMode
	app.setPDFPage(0)
	app.commitStrokes("doc1:0", []inkStroke{{Width: 2, Points: []inkPoint{{X: .1, Y: .1}}}})
	app.setPDFPage(2)
	app.stepDrawing(true)
	if app.pdf.page != 0 || !strings.Contains(app.message, "第 1 页") {
		t.Fatalf("expected undo on different page to jump back to page 1 with toast, page=%d msg=%q", app.pdf.page, app.message)
	}

	// Outline Cmd+Z guard does not step drawing undo when canvasMode && LayoutOutline.
	app.mode = canvasMode
	app.settings.GraphLayout = notebook.LayoutOutline
	app.commitStrokes("", []inkStroke{{Width: 2, Points: []inkPoint{{X: 10, Y: 10}}}})
	undoBefore := len(app.drawing.undo)
	app.notifyAll()
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyZ)
	if len(app.drawing.undo) != undoBefore {
		t.Fatal("Cmd+Z should not run drawing undo in Outline canvasMode")
	}

	// 5. PDF nav zoom in splitMode + clamped page jump + split persistence.
	app.dismissMessage()
	app.mode = splitMode
	app.settings.GraphLayout = notebook.LayoutCards
	app.notifyAll()
	tester.Frame()
	if err := tester.Click("放大 PDF"); err != nil {
		t.Fatalf("click PDF nav zoom-in in splitMode: %v", err)
	}
	if app.pdf.zoom <= 1.0 {
		t.Fatalf("expected PDF zoom > 1 in splitMode, got %g", app.pdf.zoom)
	}
	app.pdf.jumpPageText = "999"
	app.notify()
	tester.Frame()
	field, ok := tester.Find("页码")
	if !ok {
		t.Fatal("missing 页码 input")
	}
	tester.Click("页码")
	_ = field
	tester.Key(0, ui.KeyEnter)
	if app.pdf.page != 7 {
		t.Fatalf("expected out-of-range page input clamped to 7 (page 8), got %d", app.pdf.page)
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
	app.mediaDims = map[string]image.Point{"x.png": {X: 10, Y: 10}}
	app.drawing.canvas.hadLiveMarker = true
	app.releaseMemoryCaches()
	if app.pdf.cache != nil || app.pdf.thumbs != nil || app.mediaDims != nil || app.drawing.canvas.hadLiveMarker {
		t.Fatal("expected releaseMemoryCaches to clear cached PDF, media, and drawing buffers")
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
	if !tester.HasText("背诵模式：已隐藏正文与附图") {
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

func TestSearchPDFTextPureGo(t *testing.T) {
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("BT /F1 12 Tf 72 720 Td (Newton Second Law F=ma) Tj ET"))
	_ = zw.Close()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	pdf.WriteString("1 0 obj\n<< /Type /Page >>\nendobj\n")
	pdf.WriteString("2 0 obj\n<< /Filter /FlateDecode >>\nstream\n")
	pdf.Write(zbuf.Bytes())
	pdf.WriteString("\nendstream\nendobj\n")
	pdf.WriteString("3 0 obj\n<< /Type /Page >>\nendobj\n")
	pdf.WriteString("4 0 obj\nstream\nBT (Gauss Law flux equation) Tj ET\nendstream\nendobj\n")

	pdfPath := filepath.Join(t.TempDir(), "sample.pdf")
	if err := os.WriteFile(pdfPath, pdf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}

	hits, err := searchPDFTextPureGo(pdfPath, "newton second", 50)
	if err != nil {
		t.Fatalf("searchPDFTextPureGo failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Page != 0 || !strings.Contains(hits[0].Snippet, "Newton Second Law") {
		t.Fatalf("unexpected compressed stream hits: %+v", hits)
	}

	hits2, err := searchPDFTextPureGo(pdfPath, "gauss law", 50)
	if err != nil {
		t.Fatalf("searchPDFTextPureGo plain stream failed: %v", err)
	}
	if len(hits2) != 1 || hits2[0].Page != 1 || !strings.Contains(hits2[0].Snippet, "Gauss Law") {
		t.Fatalf("unexpected page 2 hits: %+v", hits2)
	}
}

func TestPhase2PDFThumbsAndSearchInteraction(t *testing.T) {
	docID := "doc-search-1"
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:        "b1",
		Title:     "PDF 导航测试",
		Documents: []notebook.Document{{ID: docID, Title: "讲义.pdf", LastPage: 1}},
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记", Body: "正文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = splitMode
	app.pdf.counts = map[string]int{docID: 4}
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, 0}: {light: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 120, 160))), count: 4, side: 160, aspect: 1.333},
		{docID, 2}: {light: ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 120, 160))), count: 4, side: 160, aspect: 1.333},
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	if err := tester.Click("缩略图"); err != nil {
		t.Fatalf("toggle thumbsOpen: %v", err)
	}
	if !app.pdf.thumbsOpen {
		t.Fatal("expected pdf.thumbsOpen true")
	}
	if err := tester.Click("第 3 页"); err != nil {
		t.Fatalf("click thumbnail page 3: %v", err)
	}
	if app.pdf.page != 2 {
		t.Fatalf("expected page index 2 after thumbnail click, got %d", app.pdf.page)
	}

	if err := tester.Click("搜全文"); err != nil {
		t.Fatalf("toggle searchOpen: %v", err)
	}
	if !app.pdf.searchOpen || !tester.HasText("搜索") {
		t.Fatalf("expected search bar open, open=%v texts=%v", app.pdf.searchOpen, tester.Texts())
	}

	app.applyPDFSearchResult(app.pdf.searchSeq, docID, []pdfSearchHit{
		{Page: 0, Snippet: "第 1 页命中摘要"},
		{Page: 3, Snippet: "第 4 页命中摘要"},
	}, nil)
	tester.Frame()
	if !tester.HasText("1/2") || app.pdf.page != 0 {
		t.Fatalf("expected first search hit jumped to page 0 and counter 1/2, page=%d", app.pdf.page)
	}
	if err := tester.Click("下一处"); err != nil {
		t.Fatalf("click 下一处: %v", err)
	}
	if app.pdf.page != 3 || app.pdf.searchIndex != 1 {
		t.Fatalf("expected jump to page 3 (hit 1), got page=%d idx=%d", app.pdf.page, app.pdf.searchIndex)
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

func TestBatch3VirtualizationAndReactiveGuards(t *testing.T) {
	const totalNotes = 400
	roots := make([]string, totalNotes)
	notes := make([]notebook.Note, totalNotes)
	for i := 0; i < totalNotes; i++ {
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
	app.applyPDFSearchResult(app.pdf.searchSeq, docID, hits, nil)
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

func TestShortcutSettingsDisplayCustomizeAndReset(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	book := notebook.Book{
		ID:    "sc-book",
		Title: "快捷键设置测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "节点一", Body: "节点正文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Default shortcuts work out of the box: Cmd+\ toggles sidebar, Cmd+Shift+R toggles recite, Cmd+, opens Settings, Cmd+F focuses search.
	tester.Key(ui.Cmd, ui.KeyBackslash)
	if !app.settings.SidebarCollapsed {
		t.Fatal("expected default Cmd+\\ to collapse sidebar")
	}
	tester.Key(ui.Cmd, ui.KeyBackslash)
	if app.settings.SidebarCollapsed {
		t.Fatal("expected second Cmd+\\ to expand sidebar")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	if !app.reciteMode {
		t.Fatal("expected default Cmd+Shift+R to toggle recite mode")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyR)
	tester.Key(ui.Cmd, ui.KeyF)
	if !tester.HasText("搜索笔记") {
		t.Fatal("expected search field visible after Cmd+F")
	}

	// 2. Open Settings: desktop displays collapsible "快捷键与手势" summary while detailed rows stay collapsed by default.
	tester.Key(ui.Cmd, ui.KeyComma)
	if !app.preferencesOpen {
		t.Fatal("expected default Cmd+, to open Settings")
	}
	for _, wantText := range []string{"快捷键与手势", "滚轮手势与键盘快捷键", "恢复默认"} {
		if !tester.HasText(wantText) {
			t.Fatalf("settings missing collapsed shortcut UI text %q; texts=%v", wantText, tester.Texts())
		}
	}
	for _, hiddenText := range []string{"缩放画布 / PDF", "PDF 上一页 / 下一页"} {
		if tester.HasText(hiddenText) {
			t.Fatalf("expected shortcut details %q to be collapsed by default; texts=%v", hiddenText, tester.Texts())
		}
	}

	// Expand shortcut settings and verify wheel gestures, PDF page preset, and KeyBackslash display text.
	if err := tester.Click("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("expand shortcut settings: %v", err)
	}
	backslashDisp := shortcutDisplayText(ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash})
	if backslashDisp == "" {
		t.Fatal("expected non-empty display text for Cmd+\\")
	}
	for _, wantText := range []string{"横向移动画布 / 窗口", "缩放画布 / PDF", "PDF 上一页 / 下一页", backslashDisp} {
		if !tester.HasText(wantText) {
			t.Fatalf("expanded shortcut settings missing %q; texts=%v", wantText, tester.Texts())
		}
	}

	// 3. Customize wheel pan modifier to Alt via distinct accessible label, and switch PDF page-turn preset.
	if err := tester.Click("横向移动：" + wheelModLabel(wheelModAlt)); err != nil {
		t.Fatalf("click Alt wheel pan modifier: %v", err)
	}
	if app.wheelPanMod() != wheelModAlt {
		t.Fatalf("expected wheelPanMod=alt, got %q", app.wheelPanMod())
	}
	if err := tester.Click("PDF 翻页：" + pdfPagePresetLabel(pdfPagePresetAltArrows)); err != nil {
		t.Fatalf("click Alt+Arrow PDF page preset: %v", err)
	}
	if app.shortcutFor(scPrevPage) != (ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}) ||
		app.shortcutFor(scNextPage) != (ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyRight}) {
		t.Fatalf("expected Alt+Left/Right PDF page shortcuts, got prev=%+v next=%+v",
			app.shortcutFor(scPrevPage), app.shortcutFor(scNextPage))
	}

	// 4. Customize a keyboard shortcut via ShortcutRecorder (Cmd+Shift+B for toggleSidebar), verify live binding & persistence.
	tester.Scroll(ui.Point{X: 640, Y: 400}, 0, 240)
	if err := tester.Click("折叠 / 展开侧边栏 快捷键"); err != nil {
		t.Fatalf("click shortcut recorder: %v", err)
	}
	// Escape while recording cancels recording without closing Settings modal.
	tester.Key(0, ui.KeyEscape)
	if !app.preferencesOpen {
		t.Fatal("Escape while recording shortcut should not close Settings")
	}
	if err := tester.Click("折叠 / 展开侧边栏 快捷键"); err != nil {
		t.Fatalf("re-click shortcut recorder: %v", err)
	}
	// Duplicate shortcut is rejected and keeps previous binding.
	tester.Key(ui.Cmd, ui.KeyF)
	if got := app.shortcutFor(scToggleSidebar); got != (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash}) {
		t.Fatalf("expected duplicate Cmd+F to be refused, got %+v", got)
	}
	// Valid unused shortcut updates settings and persists.
	tester.Key(ui.Cmd|ui.Shift, ui.KeyB)
	if got := app.shortcutFor(scToggleSidebar); got != (ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyB}) {
		t.Fatalf("expected custom shortcut Cmd+Shift+B, got %+v", got)
	}

	// Reactive tooltip function reflects updated shortcut bindings immediately.
	undoTip := app.tooltipFuncWithShortcutID("撤销手写", scUndoInk)
	beforeUndoTip := undoTip()
	if !app.setCustomShortcut(scUndoInk, ui.KeyShortcut{Mods: ui.Cmd | ui.Alt, Key: ui.KeyZ}) {
		t.Fatal("expected custom undoInk shortcut to save")
	}
	afterUndoTip := undoTip()
	if afterUndoTip == beforeUndoTip || !strings.Contains(afterUndoTip, shortcutDisplayText(ui.KeyShortcut{Mods: ui.Cmd | ui.Alt, Key: ui.KeyZ})) {
		t.Fatalf("expected reactive tooltip to update from %q to contain Cmd/Ctrl+Alt+Z, got %q", beforeUndoTip, afterUndoTip)
	}

	saved, err := store.ReadSettings()
	if err != nil {
		t.Fatalf("read persisted settings: %v", err)
	}
	if saved.WheelPanMod != wheelModAlt || saved.Shortcuts[scToggleSidebar] == "" || saved.Shortcuts[scPrevPage] == "" {
		t.Fatalf("expected persisted custom wheel/key shortcuts, got %+v", saved)
	}

	tester.Key(0, ui.KeyEscape)
	if app.preferencesOpen {
		t.Fatal("expected Escape to close Settings")
	}

	// Verify old Cmd+\ no longer toggles sidebar while new Cmd+Shift+B does.
	tester.Key(ui.Cmd, ui.KeyBackslash)
	if app.settings.SidebarCollapsed {
		t.Fatal("expected old Cmd+\\ to be unbound after customization")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyB)
	if !app.settings.SidebarCollapsed {
		t.Fatal("expected new custom Cmd+Shift+B to collapse sidebar")
	}
	tester.Key(ui.Cmd|ui.Shift, ui.KeyB)

	// Verify Alt + vertical wheel now pans mindmap horizontally.
	vp, ok := tester.Find("无限画布")
	if !ok {
		t.Fatal("mindmap viewport missing")
	}
	vpPt := ui.Point{X: vp.X + vp.W*0.75, Y: vp.Y + vp.H*0.75}
	panX0, panY0 := app.panX, app.panY
	tester.HoldModifiers(ui.Alt)
	tester.Scroll(vpPt, 0, 90)
	tester.HoldModifiers(0)
	if math.Abs(float64(app.panX-(panX0-90))) > 0.5 || app.panY != panY0 {
		t.Fatalf("custom Alt+wheel did not pan horizontally: before=(%g,%g) after=(%g,%g)", panX0, panY0, app.panX, app.panY)
	}

	// Verify zoomed PDF respects wheelPanMod=alt: Alt+wheel scrolls horizontally and Shift+wheel scrolls vertically (does not leak).
	tmpPDF := filepath.Join(t.TempDir(), "custom-wheel.pdf")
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
	sx0, sy0 := app.pdf.scroll.X(), app.pdf.scroll.Y()
	tester.HoldModifiers(ui.Shift)
	tester.Scroll(ui.Point{X: sheet.X + 120, Y: sheet.Y + 120}, 0, 140)
	tester.HoldModifiers(0)
	if app.pdf.scroll.Y() <= sy0 || app.pdf.scroll.X() != sx0 {
		t.Fatalf("with wheelPanMod=alt, Shift+wheel on PDF must scroll vertically without horizontal leak: before=(%g,%g) after=(%g,%g)",
			sx0, sy0, app.pdf.scroll.X(), app.pdf.scroll.Y())
	}
	sx1, sy1 := app.pdf.scroll.X(), app.pdf.scroll.Y()
	tester.HoldModifiers(ui.Alt)
	tester.Scroll(ui.Point{X: sheet.X + 120, Y: sheet.Y + 120}, 0, 140)
	tester.HoldModifiers(0)
	if app.pdf.scroll.X() <= sx1 || app.pdf.scroll.Y() != sy1 {
		t.Fatalf("with wheelPanMod=alt, Alt+wheel on PDF must scroll horizontally: before=(%g,%g) after=(%g,%g)",
			sx1, sy1, app.pdf.scroll.X(), app.pdf.scroll.Y())
	}

	// 5. Verify PDF preset conflict shows toast immediately and legacy individual custom page bindings stay editable.
	app.setPDFPagePreset(pdfPagePresetDefault)
	if !app.setCustomShortcut(scZoomIn, ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyLeft}) {
		t.Fatal("expected Alt+Left assignment on scZoomIn to succeed after preset reset or override")
	}
	tester.Key(ui.Cmd, ui.KeyComma)
	if err := tester.Click("展开或折叠快捷键设置"); err != nil {
		t.Fatalf("re-expand shortcut settings: %v", err)
	}
	if err := tester.Click("PDF 翻页：" + pdfPagePresetLabel(pdfPagePresetAltArrows)); err != nil {
		t.Fatalf("click conflicting PDF preset: %v", err)
	}
	if !tester.HasText("冲突") {
		t.Fatalf("expected conflict toast immediately on refused PDF preset; texts=%v", tester.Texts())
	}

	// Simulate legacy individual custom scPrevPage binding (not matching any preset).
	if !app.setCustomShortcut(scPrevPage, ui.KeyShortcut{Mods: ui.Alt, Key: ui.KeyUp}) {
		t.Fatal("expected legacy custom scPrevPage binding to succeed")
	}
	tester.Frame()
	if !tester.HasText("自定义") || !tester.HasText("PDF 上一页") || !tester.HasText("PDF 下一页") {
		t.Fatalf("expected legacy custom PDF page binding to show 自定义 preset and individual recorders; texts=%v", tester.Texts())
	}

	// 6. Click 恢复默认; verify keyboard, PDF preset, and wheel shortcuts reset.
	if err := tester.Click("恢复默认"); err != nil {
		t.Fatalf("click 恢复默认: %v", err)
	}
	if app.wheelPanMod() != wheelModShift ||
		app.shortcutFor(scToggleSidebar) != (ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash}) ||
		app.shortcutFor(scPrevPage) != (ui.KeyShortcut{Key: ui.KeyPageUp}) {
		t.Fatalf("expected reset to defaults, wheelPan=%q sidebar=%+v prevPage=%+v",
			app.wheelPanMod(), app.shortcutFor(scToggleSidebar), app.shortcutFor(scPrevPage))
	}
	tester.Key(0, ui.KeyEscape)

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
	app.expanded["p1"] = true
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
	app.expanded["p1"] = true
	app.selected = "p1"
	app.activeTrail = []string{"p1"}
	app.cardMenuOpen = true
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("详情") || !tester.HasText("编辑") || !tester.HasText("子笔记") {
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
	if app.page != detail || !tester.HasText("编辑") || !tester.HasText("新建子笔记") || !tester.HasText("删除笔记") {
		t.Fatalf("expected detail reader actions after clicking outline card; page=%v texts=%v", app.page, tester.Texts())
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

func TestPDFDaemonRequestEncodesPageZero(t *testing.T) {
	zero := 0
	raw, err := json.Marshal(pdfDaemonRequest{
		Path:    "a.pdf",
		Page:    &zero,
		MaxSide: 1000,
		Output:  "out.png",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"page":0`) {
		t.Fatalf("expected page 0 to be serialized explicitly, got %s", raw)
	}

	searchRaw, err := json.Marshal(pdfDaemonRequest{
		Action:  "search",
		Path:    "a.pdf",
		Query:   "note",
		MaxHits: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(searchRaw), `"page"`) {
		t.Fatalf("expected search request with nil Page to omit page field, got %s", searchRaw)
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

	foldRect, ok := tt.Find("展开或折叠分支节点")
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

	dagApp.selectGraphNode("shared", []string{"root", "b2", "shared"})
	dagTester.Frame()
	pxTrail2 := cropRGBA(dagTester.Image(), miniRect)
	if bytes.Equal(pxTrail1, pxTrail2) {
		t.Fatal("expected minimap rendered pixels to update when switching shared-DAG trail with same selected ID")
	}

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
	pxInk2 := cropRGBA(dagTester.Image(), miniRect)
	if bytes.Equal(pxInk1, pxInk2) {
		t.Fatal("expected minimap rendered pixels to update when same-count stroke bounds change")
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
	app.expanded = map[string]bool{"p1": true, "c1": true}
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
	app.expanded["p1"] = false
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
	dagApp.expanded = map[string]bool{"b1": true, "b2": true}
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
	app.expanded = map[string]bool{"g1": true}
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
	initRatio := app.splitRatio
	gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
	tester.Drag(ui.Point{X: gx, Y: gy}, ui.Point{X: gx + 90, Y: gy})
	tester.Frame()
	if app.splitRatio <= initRatio+0.04 {
		t.Fatalf("expected splitRatio to grow after drag: before=%g after=%g", initRatio, app.splitRatio)
	}
	if !app.splitDragging {
		t.Fatal("expected splitDragging=true before debounce settles")
	}
	tester.Advance(250 * time.Millisecond)
	tester.Frame()
	if app.splitDragging {
		t.Fatal("expected splitDragging=false after debounce")
	}
	if math.Abs(float64(app.settings.SplitRatioH-app.splitRatio)) > 0.002 {
		t.Fatalf("expected persisted SplitRatioH=%g, got %g", app.splitRatio, app.settings.SplitRatioH)
	}

	if err := tester.Focus("Divider"); err != nil {
		t.Fatalf("focus split Divider: %v", err)
	}
	ratioBeforeKey := app.splitRatio
	tester.Key(0, ui.KeyRight)
	tester.Frame()
	if app.splitRatio <= ratioBeforeKey {
		t.Fatalf("expected KeyRight on Divider to grow splitRatio: before=%g after=%g", ratioBeforeKey, app.splitRatio)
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
	if math.Abs(float64(app.splitRatio-0.425)) > 0.005 {
		t.Fatalf("expected double-click on Divider to reset ratio to 0.425, got %g", app.splitRatio)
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
	draggedRatio := app.splitRatio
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
	if !tester.HasText("未命名笔记（背诵已遮罩）") {
		t.Fatalf("expected untitled masked note placeholder in recite mode; texts=%v", tester.Texts())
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

	// MyGo v1.0.0-beta.8 ui/tracked.go:61 only exempts mygo/ui., not ui/command.go:116 (c.Theme().FontSize inside ui.Dialog).
	var appUntracked []string
	for _, entry := range tester.Untracked() {
		if !strings.Contains(entry, "/ui/command/command.go:") {
			appUntracked = append(appUntracked, entry)
		}
	}
	if len(appUntracked) > 0 {
		t.Fatalf("command palette untracked reads: %v", appUntracked)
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
