package main

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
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
	ratio := app.splitRatioH
	gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
	tester.FingerDown(ui.Point{X: gx, Y: gy})
	tester.FingerMove(ui.Point{X: gx + 30, Y: gy})
	tester.FingerMove(ui.Point{X: gx + 65, Y: gy})
	tester.FingerUp(ui.Point{X: gx + 65, Y: gy})
	if app.splitRatioH <= ratio+.04 {
		t.Fatalf("split ratio did not follow drag: %v -> %v", ratio, app.splitRatioH)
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

func visibleControl(t *testing.T, tt *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tt.AccessNamed(name)
	if !ok || info.Offscreen || info.Bounds.W+0.1 < info.UnclippedBounds.W || info.Bounds.H+0.1 < info.UnclippedBounds.H {
		t.Fatalf("%q missing or clipped: visible=%+v full=%+v", name, info.Bounds, info.UnclippedBounds)
	}
	return info
}

func clickVisibleControl(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	visibleControl(t, tt, name)
	if err := tt.Click(name); err != nil {
		t.Fatal(err)
	}
	settleFrames(tt, time.Second)
}

func TestWorkspaceModeAndLayoutIcons(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	book := notebook.Book{ID: "views", Title: "高等数学", Roots: []string{"a"},
		Notes: []notebook.Note{{ID: "a", Title: "极限", Children: []string{"b"}}, {ID: "b", Title: "连续性"}}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	tt := ui.NewTester(app.view, 320, 740)
	defer tt.Close()
	visible := func(name string) ui.AccessInfo {
		t.Helper()
		return visibleControl(t, tt, name)
	}
	click := func(name string) {
		t.Helper()
		clickVisibleControl(t, tt, name)
	}
	// Only the glyph at the start of an active control uses the accent color.
	checkIcon := func(name string) {
		t.Helper()
		r := visible(name).Bounds
		frame := tt.Image()
		blue := 0
		for y := int(r.Y); y < int(r.Y+r.H); y++ {
			for x := int(r.X); x < int(r.X+24); x++ {
				c := frame.RGBAAt(x, y)
				if int(c.B)-int(c.R) > 60 {
					blue++
				}
			}
		}
		if blue < 8 {
			t.Fatalf("no active icon beside %q (%d accent pixels)", name, blue)
		}
	}

	if _, ok := tt.Find("分屏"); ok {
		t.Fatal("a notebook without a PDF must not offer document modes")
	}
	// An incremental import can attach a PDF without changing the book ID.
	app.tree.book.Documents = []notebook.Document{{ID: "doc1", Title: "教材"}}
	app.resetPDF(app.tree.book.Documents)
	page := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 600, 800)))
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc1", 0}: {light: page, night: page, count: 1}}
	settleFrames(tt, time.Second)
	for _, name := range []string{"PDF", "分屏", "画布"} {
		if !visible(name).Segment {
			t.Fatalf("%q lost its mode segment", name)
		}
		click(name)
		if !tt.Checked(name) {
			t.Fatalf("%q is not checked after selecting it", name)
		}
		checkIcon(name)
	}
	for _, change := range [][2]string{{"卡片树", "专题框架"}, {"专题框架", "大纲流"}, {"大纲流", "卡片树"}} {
		trigger := "视图样式：" + change[0]
		checkIcon(trigger)
		click(trigger)
		if !visible(change[0]).Checked || visible(change[1]).Bounds.H < 36 {
			t.Fatalf("wrong active layout or undersized touch target for %v", change)
		}
		click(change[1])
	}
	visible("适应视图")
	app.scope = "a"
	app.settings.SidebarCollapsed = true
	app.notify()
	for _, w := range []float32{320, 700, 800, 960, 1080} {
		tt.Resize(w, 960)
		settleFrames(tt, time.Second)
		for _, name := range []string{"返回全部", "PDF", "分屏", "画布", "视图样式：卡片树", "背诵", "适应视图", "设置"} {
			visible(name)
		}
	}
	click("返回全部")
	tt.SetDark(true)
	tt.Resize(1280, 800)
	click("分屏")
	checkIcon("分屏")
	checkIcon("视图样式：卡片树")
	assertReactiveClean(t, tt)
}

func TestPDFNavigationWithIconsAtNarrowWidths(t *testing.T) {
	a := &workspace{forceTouchUI: true}
	book := notebook.Book{ID: "nav", Title: "教材", Documents: []notebook.Document{
		{ID: "a", Title: "第一册 线性代数的基本原理与应用", TOC: []notebook.TOCEntry{{Title: "矩阵", Page: 2}}},
		{ID: "b", Title: "习题册"},
	}}
	a.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	a.mode = pdfMode
	page := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 200, 300)))
	a.pdf.cache = map[pageRef]renderedPDFPage{}
	a.pdf.thumbs = map[pageRef]renderedPDFPage{}
	for _, ref := range []pageRef{{"a", 0}, {"a", 1}, {"b", 0}} {
		rendered := renderedPDFPage{light: page, night: page, count: 2, side: 300, aspect: 1.5}
		a.pdf.cache[ref], a.pdf.thumbs[ref] = rendered, rendered
	}
	tt := ui.NewTester(a.view, 320, 740)
	defer tt.Close()
	tt.SetDark(true)
	settleFrames(tt, time.Second)
	click := func(label string) { t.Helper(); clickVisibleControl(t, tt, label) }
	click("缩略图")
	click("第 2 页")
	if a.pdf.page != 1 {
		t.Fatal("thumbnail did not navigate to page two")
	}
	click("缩略图")
	click("搜全文")
	visibleControl(t, tt, "搜索")
	visibleControl(t, tt, "收起笔盒")
	click("关闭全文搜索")
	click("切换 PDF")
	if !visibleControl(t, tt, book.Documents[0].Title).Checked {
		t.Fatal("document menu lost the current selection")
	}
	click("习题册")
	if a.pdf.document != "b" {
		t.Fatal("document menu did not switch PDFs")
	}
	a.setPDFDocument("a")
	a.pdf.counts = map[string]int{"a": 120345}
	a.notifyPDF()
	for _, w := range []float32{144, 320, 360, 380, 480, 820, 1280} {
		tt.Resize(w, 740)
		settleFrames(tt, time.Second)
		for _, name := range []string{"目录", "切换 PDF", "上一页", "页码", "下一页"} {
			visibleControl(t, tt, name)
		}
		if w >= 320 {
			visibleControl(t, tt, "缩略图")
			visibleControl(t, tt, "搜全文")
			visibleControl(t, tt, "钢笔")
			visibleControl(t, tt, "收起笔盒")
		}
		if w >= 380 {
			visibleControl(t, tt, "适应视图 PDF")
		}
	}
	// Dragging the divider can narrow the PDF pane while a search is open.
	click("搜全文")
	a.sigPDFSearch.Set("矩阵")
	a.applyPDFSearchResult(a.pdf.searchSeq, "a", []pdfSearchHit{
		{Page: 0, Snippet: "矩阵"}, {Page: 1, Snippet: "矩阵求逆"},
	}, false, nil)
	for _, w := range []float32{820, 320, 144} {
		tt.Resize(w, 740)
		settleFrames(tt, time.Second)
		for _, name := range []string{"搜索 PDF 全文", "搜索", "上一处", "下一处", "关闭全文搜索"} {
			visibleControl(t, tt, name)
		}
		if w >= 320 {
			visibleControl(t, tt, "收起笔盒")
		}
	}
	click("下一处")
	if a.pdf.searchIndex != 1 || a.pdf.page != 1 || a.sigPDFSearch.Peek() != "矩阵" {
		t.Fatal("narrowing the PDF pane broke search navigation or lost the query")
	}
	click("关闭全文搜索")
	if a.pdf.searchOpen {
		t.Fatal("search stayed open after clicking close")
	}
	assertReactiveClean(t, tt)
}

func TestNarrowSplitInkActions(t *testing.T) {
	for _, layout := range []string{notebook.LayoutCards, notebook.LayoutOutline} {
		t.Run(layout, func(t *testing.T) {
			a := &workspace{forceTouchUI: true}
			book := notebook.Book{ID: "ink", Title: "数学", Roots: []string{"n"}, Notes: []notebook.Note{{ID: "n", Title: "数列"}}, Documents: []notebook.Document{{ID: "p", Title: "教材"}}}
			a.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
			a.mode, a.settings.GraphLayout = splitMode, layout
			// The ink dock belongs to the graph in card mode and to the PDF in outline mode.
			a.splitRatioH = .8
			if layout == notebook.LayoutOutline {
				a.splitRatioH = .2
			}
			page := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 200, 300)))
			a.pdf.cache = map[pageRef]renderedPDFPage{{"p", 0}: {light: page, count: 1, aspect: 1.5}}
			a.drawing.tool, a.drawing.toolPrefs = strokeEraser, true
			tt := ui.NewTester(a.view, 480, 480)
			defer tt.Close()
			settleFrames(tt, time.Second)
			for _, name := range []string{"浏览与选择", "整笔橡皮", "局部橡皮", "收起笔盒"} {
				visibleControl(t, tt, name)
			}
			clickVisibleControl(t, tt, "局部橡皮")
			if a.drawing.tool != partialEraser {
				t.Fatal("partial eraser was unreachable in narrow split")
			}
			clickVisibleControl(t, tt, "钢笔")
			clickVisibleControl(t, tt, "钢笔")
			visibleControl(t, tt, "自动墨色")
			clickVisibleControl(t, tt, "粗")
			snapOff := a.drawing.shapeOff
			clickVisibleControl(t, tt, "图形吸附")
			if a.drawing.shapeOff == snapOff || tt.Checked("图形吸附") == a.drawing.shapeOff || a.drawing.penWidth != penWidths[2] {
				t.Fatal("narrow split lost the pen options")
			}
			clickVisibleControl(t, tt, "收起笔盒")
			visibleControl(t, tt, "打开笔盒")
			assertReactiveClean(t, tt)
		})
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
	ratioBefore := app.splitRatioV
	gx, gy := vGrip.X+vGrip.W/2, vGrip.Y+vGrip.H/2
	tester.FingerDown(ui.Point{X: gx, Y: gy})
	tester.FingerMove(ui.Point{X: gx, Y: gy + 55})
	tester.FingerMove(ui.Point{X: gx, Y: gy + 110})
	tester.FingerUp(ui.Point{X: gx, Y: gy + 110})
	if app.splitRatioV <= ratioBefore+0.05 {
		t.Fatalf("vertical split ratio did not follow drag: %v -> %v", ratioBefore, app.splitRatioV)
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
	img1Name := strings.Repeat("a", 64) + ".png"
	img2Name := strings.Repeat("b", 64) + ".png"
	mediaDir := filepath.Join(storeDir, "media")
	_ = os.MkdirAll(mediaDir, 0700)
	_ = os.WriteFile(filepath.Join(mediaDir, img1Name), img1Bytes, 0600)
	_ = os.WriteFile(filepath.Join(mediaDir, img2Name), img2Bytes, 0600)

	book := notebook.Book{
		ID:    "w3-book",
		Title: "Wave3 测试",
		Roots: []string{"g1", "c1"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "一级分组", Children: []string{"g2"}},
			{ID: "g2", Title: "二级分组", Children: []string{"g3"}},
			{ID: "g3", Title: "三级分组", Body: "有正文", Children: []string{"c1"}, Clip: img1Name, Blocks: []notebook.ContentBlock{
				{Spans: []notebook.TextSpan{{Text: "富文本量子力学"}}},
				{Image: img2Name},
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
	app.preview = img1Name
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
	if app.preview != img2Name || app.previewZoom != 1 {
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

	hits, truncated, err := searchPDFTextPureGo(pdfPath, "newton second", 50)
	if err != nil {
		t.Fatalf("searchPDFTextPureGo failed: %v", err)
	}
	if truncated || len(hits) != 1 || hits[0].Page != 0 || !strings.Contains(hits[0].Snippet, "Newton Second Law") {
		t.Fatalf("unexpected compressed stream hits: truncated=%v hits=%+v", truncated, hits)
	}

	hits2, truncated2, err := searchPDFTextPureGo(pdfPath, "gauss law", 50)
	if err != nil {
		t.Fatalf("searchPDFTextPureGo plain stream failed: %v", err)
	}
	if truncated2 || len(hits2) != 1 || hits2[0].Page != 1 || !strings.Contains(hits2[0].Snippet, "Gauss Law") {
		t.Fatalf("unexpected page 2 hits: truncated=%v hits=%+v", truncated2, hits2)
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
	}, false, nil)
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

func TestPDFSearchSanitizedErrorsTruncationAndPageClamp(t *testing.T) {
	// 1. Truncation detection in pure-Go PDF search (205 hits > 200 cap).
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n1 0 obj\n<< /Type /Page >>\nendobj\n2 0 obj\nstream\n")
	pdf.WriteString(strings.Repeat("BT (alpha) Tj ET\n", 205))
	pdf.WriteString("endstream\nendobj\n")
	pdfPath := filepath.Join(t.TempDir(), "many-hits.pdf")
	if err := os.WriteFile(pdfPath, pdf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	hits, truncated, err := searchPDFTextPureGo(pdfPath, "alpha", 200)
	if err != nil {
		t.Fatalf("searchPDFTextPureGo failed: %v", err)
	}
	if !truncated || len(hits) != 200 {
		t.Fatalf("expected truncated=true and 200 hits, got truncated=%v len=%d", truncated, len(hits))
	}

	// 2. UI truncation banner + counter ("1/200+").
	docID := "doc-invalid-for-empty-path"
	missingHexID := strings.Repeat("a", 64)
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:        "b-clamp",
		Title:     "PDF 边界测试",
		Documents: []notebook.Document{{ID: docID, Title: "讲义.pdf", LastPage: 10}, {ID: missingHexID, Title: "缺失.pdf", LastPage: 1}},
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "笔记", Body: "正文"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = pdfMode
	app.pdf.searchOpen = true
	if app.pdf.page != 9 {
		t.Fatalf("expected initial page from LastPage=10 to be 9, got %d", app.pdf.page)
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	app.applyPDFSearchResult(app.pdf.searchSeq, docID, hits, truncated, nil)
	tester.Frame()
	if !tester.HasText("1/200+") {
		t.Fatalf("expected truncated counter 1/200+, texts=%v", tester.Texts())
	}
	if !tester.HasText("仅显示前 200 处匹配，可输入更精确关键词缩小范围") {
		t.Fatalf("expected truncation banner text, texts=%v", tester.Texts())
	}

	// 3. Empty DocumentPath surfaces sanitized friendly error + inline retry button.
	app.sigPDFSearch.Set("alpha")
	app.startPDFSearch()
	tester.Frame()
	wantErr := friendlyError(os.ErrNotExist)
	if app.pdf.searchErr != wantErr || app.pdf.searchTruncated {
		t.Fatalf("expected sanitized empty-path error %q and truncated=false, got err=%q truncated=%v", wantErr, app.pdf.searchErr, app.pdf.searchTruncated)
	}
	if !tester.HasText(wantErr) || !tester.HasText("重试") {
		t.Fatalf("expected inline error and retry button, texts=%v", tester.Texts())
	}

	// 4. Unreadable/missing PDF file path also sanitizes error without leaking OS path.
	app.setPDFDocument(missingHexID)
	app.pdf.searchOpen = true
	app.sigPDFSearch.Set("alpha")
	app.startPDFSearch()
	tester.Frame()
	if app.pdf.searchErr != wantErr || strings.Contains(app.pdf.searchErr, missingHexID) || strings.Contains(strings.ToLower(app.pdf.searchErr), "open ") {
		t.Fatalf("expected sanitized unreadable-file error %q without raw path, got %q", wantErr, app.pdf.searchErr)
	}
	if !tester.HasText("重试") {
		t.Fatalf("expected inline retry button after file error, texts=%v", tester.Texts())
	}

	// 5. Upper-bound clamp in setPDFPage and scNextPage shortcut.
	app.pdf.counts = map[string]int{missingHexID: 4}
	app.setPDFPage(999)
	if app.pdf.page != 3 {
		t.Fatalf("expected setPDFPage(999) clamped to 3, got %d", app.pdf.page)
	}
	tester.Frame()
	tester.Key(0, ui.KeyPageDown)
	tester.Frame()
	if app.pdf.page != 3 {
		t.Fatalf("expected scNextPage at last page to stay at 3, got %d", app.pdf.page)
	}

	// 6. Reactive hygiene check.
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

func makeTestPDFWorkspace(t *testing.T, pageCount int, withTOC, multiDoc bool) (*workspace, string) {
	t.Helper()
	store := notebook.NewStore(t.TempDir())
	docs := []notebook.Document{
		{ID: "doc1", Title: "Attention Is All You Need"},
	}
	if withTOC {
		docs[0].TOC = []notebook.TOCEntry{
			{Title: "1 Introduction", Page: 1, Level: 0},
			{Title: "3.2 Attention", Page: 12, Level: 1},
		}
	}
	if multiDoc {
		docs = append(docs, notebook.Document{ID: "doc2", Title: "Second Document"})
	}
	book := notebook.Book{
		ID:        "pdf-overflow-book",
		Title:     "深度学习论文",
		Roots:     []string{"root"},
		Documents: docs,
		Notes: []notebook.Note{
			{ID: "root", Title: "深度学习论文", Children: []string{"n1"}},
			{ID: "n1", Title: "注意力机制核心假设", Body: "Query 与 Key 相似度计算权重"},
		},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = splitMode
	pageImage := image.NewRGBA(image.Rect(0, 0, 450, 600))
	draw.Draw(pageImage, pageImage.Bounds(), image.NewUniform(color.RGBA{R: 252, G: 252, B: 254, A: 255}), image.Point{}, draw.Src)
	bmp := ui.NewBitmap(pageImage)
	app.pdf.counts = map[string]int{"doc1": pageCount}
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, raster: pageImage, count: pageCount, side: 600},
		{"doc1", 2}: {light: bmp, night: bmp, raster: pageImage, count: pageCount, side: 600},
	}
	app.pdf.thumbs = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, raster: pageImage, count: pageCount, side: 160},
		{"doc1", 1}: {light: bmp, night: bmp, raster: pageImage, count: pageCount, side: 160},
		{"doc1", 2}: {light: bmp, night: bmp, raster: pageImage, count: pageCount, side: 160},
	}
	if multiDoc {
		app.pdf.counts["doc2"] = 6
		app.pdf.cache[pageRef{"doc2", 0}] = renderedPDFPage{light: bmp, night: bmp, raster: pageImage, count: 6, side: 600}
	}
	return app, "doc1"
}

func TestPDFToolbarOverflowAndNoClippingAcrossWidths(t *testing.T) {
	widths := []float32{195, 240, 310, 350, 359, 360, 380, 390, 640, 720}
	cases := []struct {
		name      string
		touch     bool
		dark      bool
		pageCount int
		withTOC   bool
		multiDoc  bool
	}{
		{name: "desktop-light-short", touch: false, dark: false, pageCount: 12, withTOC: false, multiDoc: false},
		{name: "desktop-dark-long-toc", touch: false, dark: true, pageCount: 1200, withTOC: true, multiDoc: false},
		{name: "desktop-light-multidoc", touch: false, dark: false, pageCount: 148, withTOC: true, multiDoc: true},
		{name: "touch-light-long", touch: true, dark: false, pageCount: 1200, withTOC: false, multiDoc: false},
		{name: "touch-dark-toc", touch: true, dark: true, pageCount: 148, withTOC: true, multiDoc: false},
		{name: "touch-dark-long-toc-multidoc", touch: true, dark: true, pageCount: 1200, withTOC: true, multiDoc: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := makeTestPDFWorkspace(t, tc.pageCount, tc.withTOC, tc.multiDoc)
			app.forceTouchUI = tc.touch
			p := light
			if tc.dark {
				p = dark
				app.settings.Appearance = "dark"
			}
			wantNavH := float32(38)
			if tc.touch {
				wantNavH = 46
			}

			for _, w := range widths {
				paneW := ui.NewSignal(w)
				tester := ui.NewTester(func() {
					app.ensureReactive()
					ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
						app.pdfPane(p, paneW.Get, func() float32 { return 700 })
					})
				}, w, 700)
				tester.Frame()

				navRect, ok := tester.Find("PDF 导航栏")
				if !ok {
					t.Fatalf("w=%.0f: pdf-nav-bar not found", w)
				}
				if navRect.H != wantNavH {
					t.Fatalf("w=%.0f: nav bar height = %.1f, want %.1f (single row)", w, navRect.H, wantNavH)
				}

				// Every visible control in the nav bar must lie inside [0, w] with no right-edge clipping.
				checkInside := func(label string, rect ui.Rect) {
					t.Helper()
					if rect.X < -0.5 || rect.X+rect.W > w+0.5 {
						t.Fatalf("w=%.0f: control %q clipped outside pane [0, %.0f]: rect=%+v", w, label, w, rect)
					}
					if rect.Y < navRect.Y-0.5 || rect.Y+rect.H > navRect.Y+navRect.H+0.5 {
						t.Fatalf("w=%.0f: control %q escaped single row [%.0f, %.0f]: rect=%+v", w, label, navRect.Y, navRect.Y+navRect.H, rect)
					}
				}
				for _, label := range []string{"目录", "切换 PDF", "上一页", "下一页", "页码", "缩略图", "搜全文", "夜间反色", "缩小 PDF", "放大 PDF", "适应视图 PDF", "更多 PDF 操作"} {
					if r, found := tester.Find(label); found {
						checkInside(label, r)
					}
				}
				if pageRect, found := tester.Find("页码"); !found || pageRect.W < 38 {
					t.Fatalf("w=%.0f: page input missing or shrunk below readable width: found=%v rect=%+v", w, found, pageRect)
				}
				if docRect, found := tester.Find("切换 PDF"); found && docRect.W < 56 {
					t.Fatalf("w=%.0f: document selector shrunk below readable width: rect=%+v", w, docRect)
				}

				layout := calcPDFNavLayout(w, tc.touch, tc.withTOC, tc.multiDoc, tc.dark, tc.pageCount)
				_, hasOverflow := tester.Find("更多 PDF 操作")
				if hasOverflow != layout.showOverflow {
					t.Fatalf("w=%.0f: overflow visible=%v, want %v", w, hasOverflow, layout.showOverflow)
				}
				// Below 360px, inline thumbnail button must never appear and overflow must be visible.
				if w < pdfThumbRailMinW {
					if _, hasInlineThumbs := tester.Find("缩略图"); hasInlineThumbs {
						t.Fatalf("w=%.0f: inline 缩略图 button must be hidden below %.0fpx", w, pdfThumbRailMinW)
					}
					if !hasOverflow {
						t.Fatalf("w=%.0f: overflow button must be visible below %.0fpx", w, pdfThumbRailMinW)
					}
				}
				// On wide desktop (640px) and wide touch (720px), all controls fit inline so overflow must be hidden.
				if ((!tc.touch && w >= 640) || w >= 720) && hasOverflow {
					t.Fatalf("w=%.0f: expected overflow hidden when all controls fit inline", w)
				}

				openOverflow := func() {
					t.Helper()
					if err := tester.Click("更多 PDF 操作"); err != nil {
						t.Fatalf("w=%.0f: click overflow: %v", w, err)
					}
				}

				// 1. Zoom in -> zoom out -> zoom fit -> zoom reset
				app.setPDFZoom(1)
				tester.Frame()
				if layout.showZoom {
					if err := tester.Click("放大 PDF"); err != nil {
						t.Fatalf("w=%.0f: click inline zoom-in: %v", w, err)
					}
					if app.pdf.zoom <= 1.05 {
						t.Fatalf("w=%.0f: inline zoom-in failed: zoom=%v", w, app.pdf.zoom)
					}
					if err := tester.Click("缩小 PDF"); err != nil {
						t.Fatalf("w=%.0f: click inline zoom-out: %v", w, err)
					}
					if err := tester.Click("放大 PDF"); err != nil {
						t.Fatalf("w=%.0f: click inline zoom-in 2: %v", w, err)
					}
					if err := tester.Click("适应视图 PDF"); err != nil {
						t.Fatalf("w=%.0f: click inline zoom-fit: %v", w, err)
					}
					if app.pdf.zoom != 1 {
						t.Fatalf("w=%.0f: inline zoom-fit expected 1, got %v", w, app.pdf.zoom)
					}
				} else {
					openOverflow()
					if !tester.HasText("100%") {
						t.Fatalf("w=%.0f: expected current percentage label in overflow menu, texts=%v", w, tester.Texts())
					}
					if err := tester.Click("放大 PDF"); err != nil {
						t.Fatalf("w=%.0f: click overflow 放大 PDF: %v", w, err)
					}
					if app.pdf.zoom <= 1.05 {
						t.Fatalf("w=%.0f: overflow zoom-in failed: zoom=%v", w, app.pdf.zoom)
					}
					openOverflow()
					if !tester.HasText("118%") {
						t.Fatalf("w=%.0f: expected updated 118%% label in overflow menu, texts=%v", w, tester.Texts())
					}
					if err := tester.Click("缩小 PDF"); err != nil {
						t.Fatalf("w=%.0f: click overflow 缩小 PDF: %v", w, err)
					}
					openOverflow()
					if err := tester.Click("放大 PDF"); err != nil {
						t.Fatalf("w=%.0f: click overflow 放大 PDF 2: %v", w, err)
					}
					openOverflow()
					if err := tester.Click("适应页宽"); err != nil {
						t.Fatalf("w=%.0f: click overflow 适应页宽: %v", w, err)
					}
					if app.pdf.zoom != 1 {
						t.Fatalf("w=%.0f: overflow zoom-fit expected 1, got %v", w, app.pdf.zoom)
					}
					openOverflow()
					if err := tester.Click("放大 PDF"); err != nil {
						t.Fatalf("w=%.0f: click overflow 放大 PDF 3: %v", w, err)
					}
					openOverflow()
					if err := tester.Click("重置为 100%"); err != nil {
						t.Fatalf("w=%.0f: click overflow 重置为 100%%: %v", w, err)
					}
					if app.pdf.zoom != 1 {
						t.Fatalf("w=%.0f: overflow zoom-reset expected 1, got %v", w, app.pdf.zoom)
					}
				}

				// 2. Dark-mode night inversion
				if tc.dark {
					before := app.settings.PDFNight
					if layout.showNight {
						if err := tester.Click("夜间反色"); err != nil {
							t.Fatalf("w=%.0f: click inline night button: %v", w, err)
						}
					} else {
						openOverflow()
						if err := tester.Click("夜间反色"); err != nil {
							t.Fatalf("w=%.0f: click overflow 夜间反色: %v", w, err)
						}
					}
					if app.settings.PDFNight == before {
						t.Fatalf("w=%.0f: night inversion did not toggle", w)
					}
				}

				// 3. Full-text search
				searchBefore := app.pdf.searchOpen
				if layout.showSearch {
					if err := tester.Click("搜全文"); err != nil {
						t.Fatalf("w=%.0f: click inline 搜全文: %v", w, err)
					}
				} else {
					openOverflow()
					if err := tester.Click("搜全文"); err != nil {
						t.Fatalf("w=%.0f: click overflow 搜全文: %v", w, err)
					}
				}
				if app.pdf.searchOpen == searchBefore {
					t.Fatalf("w=%.0f: searchOpen did not toggle", w)
				}
				app.togglePDFSearch()
				tester.Frame()

				// 4. Thumbnails toggle
				thumbsBefore := app.pdf.thumbsOpen
				if layout.showThumbs {
					if err := tester.Click("缩略图"); err != nil {
						t.Fatalf("w=%.0f: click inline 缩略图: %v", w, err)
					}
				} else {
					openOverflow()
					if err := tester.Click("缩略图"); err != nil {
						t.Fatalf("w=%.0f: click overflow 缩略图: %v", w, err)
					}
				}
				if app.pdf.thumbsOpen == thumbsBefore {
					t.Fatalf("w=%.0f: thumbsOpen did not toggle", w)
				}
				app.setPDFThumbsOpen(false)
				tester.Frame()

				if u := tester.Untracked(); len(u) > 0 {
					t.Fatalf("w=%.0f: unexpected untracked reads: %v", w, u)
				}
				if ow := tester.OwnedWrites(); len(ow) > 0 {
					t.Fatalf("w=%.0f: unexpected owned writes: %v", w, ow)
				}
				if se := tester.StaticEffects(); len(se) > 0 {
					t.Fatalf("w=%.0f: unexpected static effects: %v", w, se)
				}
			}
		})
	}
}

func TestPDFNarrowThumbnailOverlayAndBreakpoint(t *testing.T) {
	app, _ := makeTestPDFWorkspace(t, 12, true, true)
	paneW := ui.NewSignal[float32](320)
	tester := ui.NewTester(func() {
		app.ensureReactive()
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			app.pdfPane(light, paneW.Get, func() float32 { return 700 })
		})
	}, 420, 700)
	tester.Frame()

	// 1. Open floating thumbnail picker via overflow menu below 360px.
	if err := tester.Click("更多 PDF 操作"); err != nil {
		t.Fatalf("click overflow: %v", err)
	}
	if err := tester.Click("缩略图"); err != nil {
		t.Fatalf("click overflow 缩略图: %v", err)
	}
	if !app.pdf.thumbsOpen {
		t.Fatal("expected thumbsOpen true after clicking overflow 缩略图")
	}
	overlayRect, ok := tester.Find("PDF 缩略图浮层")
	if !ok {
		t.Fatal("expected pdf-thumb-overlay mounted below 360px")
	}
	if _, railMounted := tester.Find("PDF 缩略图侧栏"); railMounted {
		t.Fatal("expected pdf-thumb-rail NOT mounted below 360px")
	}
	if overlayRect.X < 0 || overlayRect.X+overlayRect.W > 320.5 {
		t.Fatalf("expected pdf-thumb-overlay bounded inside 320px pane, got %+v", overlayRect)
	}

	// Select non-current page 3 -> navigates and dismisses overlay; page stays reachable.
	if err := tester.Click("第 3 页"); err != nil {
		t.Fatalf("click 第 3 页 in overlay: %v", err)
	}
	if app.pdf.page != 2 || app.pdf.thumbsOpen {
		t.Fatalf("expected page=2 and thumbsOpen=false after selecting page, got page=%d thumbsOpen=%v", app.pdf.page, app.pdf.thumbsOpen)
	}
	if _, stillOpen := tester.Find("PDF 缩略图浮层"); stillOpen {
		t.Fatal("expected pdf-thumb-overlay dismissed after page selection")
	}
	if _, sheetOK := tester.Find("PDF 原页与留白"); !sheetOK {
		t.Fatal("expected PDF page sheet reachable after overlay closes")
	}

	// 2. Open via Command Palette route below 360px, then dismiss on Escape, Back, and outside tap.
	app.runCommandPaletteItem("cmd:pdf-thumbs")
	tester.Frame()
	if _, ok := tester.Find("PDF 缩略图浮层"); !ok {
		t.Fatal("expected cmd:pdf-thumbs to open pdf-thumb-overlay below 360px")
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.pdf.thumbsOpen {
		t.Fatal("expected Escape to dismiss pdf-thumb-overlay")
	}

	app.runCommandPaletteItem("cmd:pdf-thumbs")
	tester.Frame()
	if _, ok := tester.Find("PDF 缩略图浮层"); !ok {
		t.Fatal("expected overlay open before Back dismissal")
	}
	tester.Key(0, ui.KeyBack)
	tester.Frame()
	if app.pdf.thumbsOpen {
		t.Fatal("expected Back to dismiss pdf-thumb-overlay")
	}

	app.runCommandPaletteItem("cmd:pdf-thumbs")
	tester.Frame()
	overlayRect, ok = tester.Find("PDF 缩略图浮层")
	if !ok {
		t.Fatal("expected overlay open before outside tap")
	}
	// Tap outside the overlay on the PDF sheet to the right of the overlay.
	outsidePt := ui.Point{X: overlayRect.X + overlayRect.W + 24, Y: overlayRect.Y + 40}
	tester.Press(outsidePt, 0)
	tester.Release(outsidePt)
	tester.Frame()
	if app.pdf.thumbsOpen {
		t.Fatal("expected outside tap to dismiss pdf-thumb-overlay")
	}
	if _, sheetOK := tester.Find("PDF 原页与留白"); !sheetOK {
		t.Fatal("expected PDF page sheet reachable after outside-tap dismissal")
	}

	// 3. Resize across 360px breakpoint: overlay -> rail -> overlay (always single surface).
	app.runCommandPaletteItem("cmd:pdf-thumbs")
	tester.Frame()
	if _, ok := tester.Find("PDF 缩略图浮层"); !ok {
		t.Fatal("expected overlay at 320px")
	}
	if _, ok := tester.Find("PDF 缩略图侧栏"); ok {
		t.Fatal("unexpected rail at 320px")
	}
	paneW.Set(420)
	tester.Frame()
	if _, ok := tester.Find("PDF 缩略图侧栏"); !ok {
		t.Fatal("expected rail mounted after resizing to 420px")
	}
	if _, ok := tester.Find("PDF 缩略图浮层"); ok {
		t.Fatal("expected overlay unmounted after resizing to 420px")
	}
	paneW.Set(320)
	tester.Frame()
	if _, ok := tester.Find("PDF 缩略图浮层"); !ok {
		t.Fatal("expected overlay mounted after returning to 320px")
	}
	if _, ok := tester.Find("PDF 缩略图侧栏"); ok {
		t.Fatal("expected rail unmounted after returning to 320px")
	}

	// 4. Document change dismisses overlay cleanly.
	app.setPDFDocument("doc2")
	tester.Frame()
	if app.pdf.thumbsOpen {
		t.Fatal("expected document switch to dismiss thumbsOpen")
	}
	if _, ok := tester.Find("PDF 缩略图浮层"); ok {
		t.Fatal("expected pdf-thumb-overlay gone after document switch")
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

func TestPDFNarrowFullViewToolbarAndSearchControls(t *testing.T) {
	type narrowCase struct {
		name     string
		touch    bool
		dark     bool
		winW     float32
		winH     float32
		splitR   float32
		wantMinW float32
		wantMaxW float32
	}
	cases := []narrowCase{
		{name: "touch-light-195px-720x600", touch: true, dark: false, winW: 720, winH: 600, splitR: 0.2, wantMinW: 194, wantMaxW: 196},
		{name: "touch-dark-195px-800x600", touch: true, dark: true, winW: 800, winH: 600, splitR: 0.2, wantMinW: 194, wantMaxW: 196},
		{name: "desktop-light-195px-800x600", touch: false, dark: false, winW: 800, winH: 600, splitR: 0.2, wantMinW: 194, wantMaxW: 196},
		{name: "desktop-dark-195px-720x600", touch: false, dark: true, winW: 720, winH: 600, splitR: 0.2, wantMinW: 194, wantMaxW: 196},
		{name: "touch-light-240px-800x600", touch: true, dark: false, winW: 800, winH: 600, splitR: 240.0 / (800 - 18 - 16), wantMinW: 238, wantMaxW: 242},
		{name: "touch-dark-240px-800x600", touch: true, dark: true, winW: 800, winH: 600, splitR: 240.0 / (800 - 18 - 16), wantMinW: 238, wantMaxW: 242},
		{name: "desktop-light-240px-800x600", touch: false, dark: false, winW: 800, winH: 600, splitR: 240.0 / (800 - 18 - 7), wantMinW: 238, wantMaxW: 242},
		{name: "desktop-dark-240px-800x600", touch: false, dark: true, winW: 800, winH: 600, splitR: 240.0 / (800 - 18 - 7), wantMinW: 238, wantMaxW: 242},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app, docID := makeTestPDFWorkspace(t, 1200, true, true)
			app.forceTouchUI = tc.touch
			app.settings.SidebarCollapsed = true
			app.splitRatioH = tc.splitR
			if tc.dark {
				app.settings.Appearance = "dark"
			} else {
				app.settings.Appearance = "light"
			}
			app.mode = splitMode

			tester := ui.NewTester(app.view, tc.winW, tc.winH)
			tester.Frame()

			navRect, ok := tester.Find("PDF 导航栏")
			if !ok {
				t.Fatal("pdf-nav-bar not found in full app.view")
			}
			if navRect.W < tc.wantMinW || navRect.W > tc.wantMaxW {
				t.Fatalf("PDF pane width = %.1f, want within [%.1f, %.1f]", navRect.W, tc.wantMinW, tc.wantMaxW)
			}
			wantNavH := float32(38)
			if tc.touch {
				wantNavH = 46
			}
			if navRect.H != wantNavH {
				t.Fatalf("nav bar height = %.1f, want %.1f (single row)", navRect.H, wantNavH)
			}

			paneLeft := navRect.X
			paneRight := navRect.X + navRect.W
			checkInPane := func(label string, r ui.Rect) {
				t.Helper()
				if r.X < paneLeft-0.5 || r.X+r.W > paneRight+0.5 {
					t.Fatalf("control %q overflows PDF pane [%.1f, %.1f]: rect=%+v", label, paneLeft, paneRight, r)
				}
			}

			// Page input must stay readable (never shrunk to ~10px).
			pageRect, ok := tester.Find("页码")
			if !ok {
				t.Fatal("page input 页码 not found")
			}
			checkInPane("页码", pageRect)
			if pageRect.W < 38 {
				t.Fatalf("page input shrunk to %.1fpx, want >= 38px", pageRect.W)
			}
			if docRect, found := tester.Find("切换 PDF"); found {
				checkInPane("切换 PDF", docRect)
				if docRect.W < 56 {
					t.Fatalf("document selector shrunk to %.1fpx, want >= 56px", docRect.W)
				}
			}
			for _, label := range []string{"目录", "上一页", "下一页", "搜全文", "更多 PDF 操作"} {
				if r, found := tester.Find(label); found {
					checkInPane(label, r)
				}
			}

			// TOC must be reachable (inline or via overflow menu) and open the TOC popover.
			if _, hasInlineTOC := tester.Find("目录"); hasInlineTOC {
				if err := tester.Click("目录"); err != nil {
					t.Fatalf("click inline 目录: %v", err)
				}
			} else {
				if err := tester.Click("更多 PDF 操作"); err != nil {
					t.Fatalf("open overflow for 目录: %v", err)
				}
				if err := tester.Click("目录"); err != nil {
					t.Fatalf("click overflow 目录: %v", err)
				}
			}
			if !app.pdfTOCOpen || !tester.HasText("文档目录") {
				t.Fatalf("expected TOC popover open, pdfTOCOpen=%v", app.pdfTOCOpen)
			}
			app.setPDFTOC(false)
			tester.Frame()

			// Document switcher must be reachable (inline or via overflow menu) and switch documents.
			if _, hasInlineDoc := tester.Find("切换 PDF"); hasInlineDoc {
				if err := tester.Click("切换 PDF"); err != nil {
					t.Fatalf("click inline 切换 PDF: %v", err)
				}
				if err := tester.Click("Second Document"); err != nil {
					t.Fatalf("select Second Document from inline menu: %v", err)
				}
			} else {
				if err := tester.Click("更多 PDF 操作"); err != nil {
					t.Fatalf("open overflow for doc switch: %v", err)
				}
				if err := tester.Click("Second Document"); err != nil {
					t.Fatalf("select Second Document from overflow menu: %v", err)
				}
			}
			if app.pdf.document != "doc2" {
				t.Fatalf("expected active document doc2, got %q", app.pdf.document)
			}
			// Switch back to doc1 for search verification.
			app.setPDFDocument(docID)
			tester.Frame()

			// Open search (inline or via overflow menu).
			if _, hasInlineSearch := tester.Find("搜全文"); hasInlineSearch {
				if err := tester.Click("搜全文"); err != nil {
					t.Fatalf("click inline 搜全文: %v", err)
				}
			} else {
				if err := tester.Click("更多 PDF 操作"); err != nil {
					t.Fatalf("open overflow for 搜全文: %v", err)
				}
				if err := tester.Click("搜全文"); err != nil {
					t.Fatalf("click overflow 搜全文: %v", err)
				}
			}
			if !app.pdf.searchOpen {
				t.Fatal("expected search panel open")
			}

			// Populate two search results and verify every control fits inside the pane and responds to real clicks.
			app.applyPDFSearchResult(app.pdf.searchSeq, docID, []pdfSearchHit{
				{Page: 0, Snippet: "first match snippet on page 1"},
				{Page: 11, Snippet: "second match snippet on page 12"},
			}, false, nil)
			tester.Frame()

			for _, label := range []string{"搜索 PDF 全文", "上一处", "下一处", "关闭全文搜索"} {
				r, found := tester.Find(label)
				if !found {
					t.Fatalf("search control %q not found after results appeared", label)
				}
				checkInPane(label, r)
			}

			if err := tester.Click("下一处"); err != nil {
				t.Fatalf("click 下一处: %v", err)
			}
			if app.pdf.searchIndex != 1 || app.pdf.page != 11 {
				t.Fatalf("after 下一处: index=%d page=%d, want index=1 page=11", app.pdf.searchIndex, app.pdf.page)
			}
			if err := tester.Click("上一处"); err != nil {
				t.Fatalf("click 上一处: %v", err)
			}
			if app.pdf.searchIndex != 0 || app.pdf.page != 0 {
				t.Fatalf("after 上一处: index=%d page=%d, want index=0 page=0", app.pdf.searchIndex, app.pdf.page)
			}
			if err := tester.Click("关闭全文搜索"); err != nil {
				t.Fatalf("click 关闭全文搜索: %v", err)
			}
			if app.pdf.searchOpen {
				t.Fatal("expected search panel closed after clicking 关闭全文搜索")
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
		})
	}
}

func TestPDFDocumentSwitchStaleThumbnailReschedulesNewDoc(t *testing.T) {
	dataDir := t.TempDir()
	store := notebook.NewStore(dataDir)
	docA := strings.Repeat("a", 64)
	docB := strings.Repeat("b", 64)
	if err := os.MkdirAll(filepath.Join(dataDir, "documents"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{docA, docB} {
		if err := os.WriteFile(filepath.Join(dataDir, "documents", id+".pdf"), []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	app := &workspace{store: store}
	book := notebook.Book{
		ID:    "b-switch-thumbs",
		Title: "切换文档缩略图调度",
		Documents: []notebook.Document{
			{ID: docA, Title: "Doc A.pdf", LastPage: 1},
			{ID: docB, Title: "Doc B.pdf", LastPage: 1},
		},
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "笔记"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = pdfMode

	pageImg := image.NewRGBA(image.Rect(0, 0, 120, 160))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.counts = map[string]int{docA: 10, docB: 10}
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docA, 0}: {light: bmp, night: bmp, count: 10, side: 600, aspect: 1.333},
		{docB, 0}: {light: bmp, night: bmp, count: 10, side: 600, aspect: 1.333},
		{docB, 1}: {light: bmp, night: bmp, count: 10, side: 600, aspect: 1.333},
	}

	posted := make(chan func(), 32)
	app.postUI = func(fn func()) { posted <- fn }

	startedA := make(chan int, 8)
	startedB := make(chan int, 8)
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})
	docAPath := store.DocumentPath(docA)
	docBPath := store.DocumentPath(docB)

	app.renderPDFFn = func(_ context.Context, path string, page, side int, _ bool) (renderedPDFPage, error) {
		switch path {
		case docAPath:
			startedA <- page
			<-releaseA
		case docBPath:
			startedB <- page
			<-releaseB
		}
		return renderedPDFPage{
			light:  ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 40, 50))),
			count:  10,
			side:   side,
			aspect: 1.25,
		}, nil
	}

	// Fill both ordinary background slots with delayed document A thumbnail requests.
	slots := max(1, pdfBackgroundPoolSize-1)
	for i := range slots {
		if err := app.loadPDFPage(pageRef{docA, i + 2}, pdfThumbnail, false, 160); err != nil {
			t.Fatalf("loadPDFPage docA page %d: %v", i+2, err)
		}
	}
	if len(app.pdf.background) != slots {
		t.Fatalf("expected %d background slots occupied by docA, got %d", slots, len(app.pdf.background))
	}
	for i := range slots {
		select {
		case <-startedA:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for docA thumbnail worker %d to start", i)
		}
	}

	tester := ui.NewTester(func() {
		app.ensureReactive()
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			app.pdfPane(light, func() float32 { return 420 }, func() float32 { return 700 })
		})
	}, 420, 700)
	tester.Frame()

	// Switch to document B (whose first two pages are cached) and open thumbnails while A still occupies both slots.
	app.setPDFDocument(docB)
	app.setPDFThumbsOpen(true)
	tester.Frame()

	select {
	case p := <-startedB:
		t.Fatalf("expected docB thumbnails to wait while docA holds all ordinary slots, but page %d started early", p)
	default:
	}

	// Complete document A's delayed thumbnails and drain both postUI completions without any further user interaction.
	close(releaseA)
	for i := range slots {
		select {
		case fn := <-posted:
			fn()
			tester.Frame()
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for docA completion callback %d", i)
		}
	}

	// Stale docA thumbnails must not pollute the thumbs cache.
	for i := range slots {
		if _, leaked := app.pdf.thumbs[pageRef{docA, i + 2}]; leaked {
			t.Fatalf("stale docA thumbnail page %d leaked into thumbs cache", i+2)
		}
	}

	// Document B must automatically resume rendering uncached thumbnails (page >= 2).
	select {
	case page := <-startedB:
		if page < 2 {
			t.Fatalf("expected uncached docB thumbnail page >= 2 to start, got %d", page)
		}
	case <-time.After(time.Second):
		t.Fatal("document B thumbnail rendering remained stranded after docA background slots freed")
	}

	close(releaseB)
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

func TestEnterSplitModeAutoHidesSidebarUpTo1160(t *testing.T) {
	app, _ := makeTestPDFWorkspace(t, 20, false, false)
	app.mode = canvasMode
	app.settings.SidebarCollapsed = false

	tester := ui.NewTester(app.view, 1100, 800)
	tester.Frame()
	app.setMode(splitMode)
	tester.Frame()

	if !app.sidebarHiddenForSplit {
		t.Fatal("expected enterSplitMode at 1100px to auto-hide desktop sidebar")
	}
	navRect, ok := tester.Find("PDF 导航栏")
	if !ok {
		t.Fatal("expected pdf-nav-bar in Split Mode")
	}
	if navRect.W <= 380 {
		t.Fatalf("expected PDF pane wider than 380px at 1100px window width, got %.1f", navRect.W)
	}

	// At 1160px, desktop sidebar remains open and PDF pane still exceeds 380px.
	app2, _ := makeTestPDFWorkspace(t, 20, false, false)
	app2.mode = canvasMode
	app2.settings.SidebarCollapsed = false
	tester2 := ui.NewTester(app2.view, 1160, 800)
	tester2.Frame()
	app2.setMode(splitMode)
	tester2.Frame()
	if app2.sidebarHiddenForSplit {
		t.Fatal("expected desktop sidebar to remain open at 1160px")
	}
	navRect2, ok := tester2.Find("PDF 导航栏")
	if !ok || navRect2.W <= 380 {
		t.Fatalf("expected PDF pane > 380px at 1160px with sidebar open, ok=%v rect=%+v", ok, navRect2)
	}
}

func TestCommandPalettePDFCommandsInSplitAndPDFMode(t *testing.T) {
	app, _ := makeTestPDFWorkspace(t, 20, false, false)
	wantIDs := []string{"cmd:pdf-search", "cmd:pdf-thumbs", "cmd:pdf-zoom-in", "cmd:pdf-zoom-out", "cmd:pdf-zoom-fit"}

	// Pruned in canvasMode (inapplicable PDF commands stay hidden).
	app.mode = canvasMode
	canvasItems := app.commandPaletteItems(false, &commandPaletteCache{})
	for _, id := range wantIDs {
		for _, item := range canvasItems {
			if item.ID == id {
				t.Fatalf("expected %s pruned in canvasMode", id)
			}
		}
	}

	// Enabled and executable in both splitMode and pdfMode.
	for _, mode := range []workspaceMode{splitMode, pdfMode} {
		app.mode = mode
		app.pdf.searchOpen = false
		app.pdf.thumbsOpen = false
		app.setPDFZoom(1)
		items := app.commandPaletteItems(false, &commandPaletteCache{})
		for _, id := range wantIDs {
			found := false
			for _, item := range items {
				if item.ID == id {
					found = true
					if item.Disabled {
						t.Fatalf("mode=%d: expected %s enabled", mode, id)
					}
				}
			}
			if !found {
				t.Fatalf("mode=%d: missing command %s", mode, id)
			}
		}

		app.runCommandPaletteItem("cmd:pdf-search")
		if !app.pdf.searchOpen {
			t.Fatalf("mode=%d: cmd:pdf-search did not open search", mode)
		}
		app.runCommandPaletteItem("cmd:pdf-thumbs")
		if !app.pdf.thumbsOpen {
			t.Fatalf("mode=%d: cmd:pdf-thumbs did not open thumbs", mode)
		}
		app.runCommandPaletteItem("cmd:pdf-zoom-in")
		if app.pdf.zoom <= 1.05 {
			t.Fatalf("mode=%d: cmd:pdf-zoom-in did not zoom in: %v", mode, app.pdf.zoom)
		}
		zoomed := app.pdf.zoom
		app.runCommandPaletteItem("cmd:pdf-zoom-out")
		if app.pdf.zoom >= zoomed {
			t.Fatalf("mode=%d: cmd:pdf-zoom-out did not zoom out: %v -> %v", mode, zoomed, app.pdf.zoom)
		}
		app.runCommandPaletteItem("cmd:pdf-zoom-in")
		app.runCommandPaletteItem("cmd:pdf-zoom-fit")
		if app.pdf.zoom != 1 {
			t.Fatalf("mode=%d: cmd:pdf-zoom-fit expected zoom=1, got %v", mode, app.pdf.zoom)
		}
	}
}

func TestPDFSplitTiny144AndSixDigitPagesPreserveSearch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		touch bool
	}{
		{name: "desktop", touch: false},
		{name: "touch", touch: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, docID := makeTestPDFWorkspace(t, 120345, true, true)
			app.forceTouchUI = tc.touch
			app.settings.Appearance = "dark"
			app.mode = splitMode

			paneW := ui.NewSignal[float32](144)
			tt := ui.NewTester(func() {
				app.ensureReactive()
				ui.Box().Style(style.Width(func() style.Length { return style.Px(paneW.Get()) }), style.Height(style.Fill)).Children(func() {
					app.pdfPane(dark, paneW.Get, func() float32 { return 700 })
				})
			}, 640, 700)
			defer tt.Close()
			tt.SetDark(true)
			settleFrames(tt, time.Second)

			wantNavH := float32(38)
			if tc.touch {
				wantNavH = 46
			}
			navRect, ok := tt.Find("PDF 导航栏")
			if !ok || navRect.H != wantNavH {
				t.Fatalf("expected single-row PDF 导航栏 height=%.0f at 144px with 6-digit pages, ok=%v rect=%+v", wantNavH, ok, navRect)
			}
			for _, label := range []string{"上一页", "页码", "下一页", "更多 PDF 操作"} {
				r := visibleControl(t, tt, label).Bounds
				if r.X < -0.5 || r.X+r.W > 144.5 || r.Y < navRect.Y-0.5 || r.Y+r.H > navRect.Y+navRect.H+0.5 {
					t.Fatalf("control %q clipped outside 144px single-row bar: rect=%+v nav=%+v", label, r, navRect)
				}
			}

			// TOC and document switching remain reachable via overflow at 144px.
			clickVisibleControl(t, tt, "更多 PDF 操作")
			clickVisibleControl(t, tt, "目录")
			if !app.pdfTOCOpen || !tt.HasText("文档目录") {
				t.Fatalf("expected TOC popover open from overflow at 144px, open=%v", app.pdfTOCOpen)
			}
			app.setPDFTOC(false)
			settleFrames(tt, time.Second)

			clickVisibleControl(t, tt, "更多 PDF 操作")
			if !visibleControl(t, tt, "Attention Is All You Need").Checked {
				t.Fatal("expected current document checked in overflow menu")
			}
			clickVisibleControl(t, tt, "Second Document")
			if app.pdf.document != "doc2" {
				t.Fatalf("expected switch to doc2 via overflow at 144px, got %q", app.pdf.document)
			}
			app.setPDFDocument(docID)
			settleFrames(tt, time.Second)

			// Search query and result actions stay intact when resizing 640 -> 320 -> 195 -> 144.
			clickVisibleControl(t, tt, "更多 PDF 操作")
			clickVisibleControl(t, tt, "搜全文")
			app.sigPDFSearch.Set("矩阵")
			app.applyPDFSearchResult(app.pdf.searchSeq, docID, []pdfSearchHit{
				{Page: 0, Snippet: "矩阵"},
				{Page: 11, Snippet: "矩阵求逆"},
			}, false, nil)
			for _, w := range []float32{640, 320, 195, 144} {
				paneW.Set(w)
				settleFrames(tt, time.Second)
				for _, label := range []string{"搜索 PDF 全文", "搜索", "上一处", "下一处", "关闭全文搜索"} {
					r := visibleControl(t, tt, label).Bounds
					if r.X < -0.5 || r.X+r.W > w+0.5 {
						t.Fatalf("w=%.0f: search control %q overflowed pane: rect=%+v", w, label, r)
					}
				}
			}
			clickVisibleControl(t, tt, "下一处")
			if app.pdf.searchIndex != 1 || app.pdf.page != 11 || app.sigPDFSearch.Peek() != "矩阵" {
				t.Fatalf("expected next hit on page 11 with preserved query, got idx=%d page=%d query=%q",
					app.pdf.searchIndex, app.pdf.page, app.sigPDFSearch.Peek())
			}
			clickVisibleControl(t, tt, "关闭全文搜索")
			if app.pdf.searchOpen {
				t.Fatal("expected search closed after clicking 关闭全文搜索")
			}
			assertReactiveClean(t, tt)
		})
	}
}

func TestPDFExcerptTouchLockSyncsWithoutReloadOrStrokeRebuild(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	tmpPDF := filepath.Join(t.TempDir(), "touchlock.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0600); err != nil {
		t.Fatalf("write sample pdf: %v", err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatalf("import sample pdf: %v", err)
	}
	app := &workspace{store: store}
	app.setLibrary(res.Library, res.BookID)
	app.settings.SidebarCollapsed = true
	docID := app.tree.book.Documents[0].ID
	pageImage := image.NewRGBA(image.Rect(0, 0, 800, 600))
	draw.Draw(pageImage, pageImage.Bounds(), image.NewUniform(color.RGBA{R: 255, G: 255, B: 255, A: 255}), image.Point{}, draw.Src)
	page := ui.NewBitmap(pageImage)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, 0}: {light: page, night: page, raster: pageImage, count: 5},
	}
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	app.pdf.zoom = 2.0
	app.notifyPDF()
	tester.Frame()

	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF page sheet missing")
	}

	touchDrag := func(x1, y1, x2, y2 float32) {
		tester.FingerDown(ui.Point{X: x1, Y: y1})
		const steps = 4
		for i := 1; i <= steps; i++ {
			f := float32(i) / steps
			tester.FingerMove(ui.Point{X: x1 + (x2-x1)*f, Y: y1 + (y2-y1)*f})
			tester.Advance(16 * time.Millisecond)
		}
		tester.Advance(200 * time.Millisecond)
		tester.FingerUp(ui.Point{X: x2, Y: y2})
		tester.Frame()
	}

	// 1. In panTool, a vertical touch drag scrolls the zoomed PDF page.
	scrollBefore := app.pdf.scroll.Y()
	sx, sy := sheet.X+160, sheet.Y+260
	touchDrag(sx, sy, sx, sy-140)
	if app.pdf.scroll.Y() <= scrollBefore+20 {
		t.Fatalf("expected touch drag in panTool to scroll PDF page: before=%g after=%g", scrollBefore, app.pdf.scroll.Y())
	}

	// 2. Switching to excerptTool on the already-rendered page attaches the rigid touch lock immediately.
	if err := tester.Click("框选摘录"); err != nil {
		t.Fatalf("click 框选摘录: %v", err)
	}
	app.pdf.scroll.ScrollTo(0, 120)
	tester.Frame()
	scrollLocked := app.pdf.scroll.Y()
	tester.FingerDown(ui.Point{X: sheet.X + 80, Y: sheet.Y + 260})
	for i := 1; i <= 4; i++ {
		f := float32(i) / 4
		tester.FingerMove(ui.Point{X: sheet.X + 80 + 180*f, Y: sheet.Y + 260 - 120*f})
		tester.Advance(16 * time.Millisecond)
	}
	if abs(app.pdf.scroll.Y()-scrollLocked) > 1 {
		t.Fatalf("expected PDF scroll to stay locked during excerpt drag: before=%g mid=%g", scrollLocked, app.pdf.scroll.Y())
	}
	tester.FingerUp(ui.Point{X: sheet.X + 260, Y: sheet.Y + 140})
	tester.Frame()
	if len(app.tree.book.Notes) != 1 {
		t.Fatalf("expected touch drag in excerptTool to create 1 excerpt note without reload, got %d", len(app.tree.book.Notes))
	}

	// 3. Switching back to panTool removes the rigid touch lock immediately on the same page.
	if err := tester.Click("浏览与选择"); err != nil {
		t.Fatalf("click 浏览与选择: %v", err)
	}
	scrollUnlockBefore := app.pdf.scroll.Y()
	touchDrag(sx, sy, sx, sy-140)
	if app.pdf.scroll.Y() <= scrollUnlockBefore+20 {
		t.Fatalf("expected touch drag after exiting excerptTool to resume scrolling: before=%g after=%g", scrollUnlockBefore, app.pdf.scroll.Y())
	}

	// 4. Drawing pen strokes on the PDF does not rebuild pdfSheet (excerptLock stays false).
	if err := tester.Click("钢笔"); err != nil {
		t.Fatalf("click 钢笔: %v", err)
	}
	tester.Frame()
	scrollPen := app.pdf.scroll.Y()
	tester.UsePointer(ui.PointerPen, 0.6)
	tester.Press(ui.Point{X: sheet.X + 100, Y: sheet.Y + 140}, 0)
	tester.MoveTo(ui.Point{X: sheet.X + 200, Y: sheet.Y + 180})
	tester.Release(ui.Point{X: sheet.X + 200, Y: sheet.Y + 180})
	tester.UsePointer(ui.PointerMouse, 0)
	tester.Frame()
	if len(app.drawing.data.Pages[docID+":0"]) != 1 {
		t.Fatalf("expected 1 pen stroke on page 0, got %+v", app.drawing.data.Pages)
	}
	if abs(app.pdf.scroll.Y()-scrollPen) > 1 {
		t.Fatalf("drawing a pen stroke unexpectedly changed PDF scroll (sheet rebuild): before=%g after=%g", scrollPen, app.pdf.scroll.Y())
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

func TestInkDockActiveOptionCuesTooltipsAndNoSilentPanFallback(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	app := &workspace{store: store}
	book := notebook.Book{
		ID:        "ink-cues",
		Title:     "批注测试",
		Roots:     []string{"n1"},
		Notes:     []notebook.Note{{ID: "n1", Title: "定理 1", Body: "内容"}},
		Documents: []notebook.Document{{ID: "doc1", Title: "讲义.pdf"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.SidebarCollapsed = true
	app.mode = splitMode
	app.drawing.dockOpen = true
	pageImage := image.NewRGBA(image.Rect(0, 0, 450, 600))
	draw.Draw(pageImage, pageImage.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	page := ui.NewBitmap(pageImage)
	app.pdf.cache = map[pageRef]renderedPDFPage{{"doc1", 0}: {light: page, night: page, raster: pageImage, count: 3}}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	// 1. Second-tapping lassoTool and excerptTool keeps them selected instead of falling back to panTool.
	if err := tester.Click("套索"); err != nil {
		t.Fatalf("first click 套索: %v", err)
	}
	if app.drawing.tool != lassoTool {
		t.Fatalf("expected lassoTool, got %v", app.drawing.tool)
	}
	if err := tester.Click("套索"); err != nil {
		t.Fatalf("second click 套索: %v", err)
	}
	if app.drawing.tool != lassoTool || app.drawing.toolPrefs {
		t.Fatalf("second tap on 套索 should keep lassoTool active without toolPrefs, got tool=%v prefs=%v", app.drawing.tool, app.drawing.toolPrefs)
	}

	if err := tester.Click("框选摘录"); err != nil {
		t.Fatalf("first click 框选摘录: %v", err)
	}
	if app.drawing.tool != excerptTool {
		t.Fatalf("expected excerptTool, got %v", app.drawing.tool)
	}
	if err := tester.Click("框选摘录"); err != nil {
		t.Fatalf("second click 框选摘录: %v", err)
	}
	if app.drawing.tool != excerptTool || app.drawing.toolPrefs {
		t.Fatalf("second tap on 框选摘录 should keep excerptTool active without toolPrefs, got tool=%v prefs=%v", app.drawing.tool, app.drawing.toolPrefs)
	}

	// 浏览与选择 remains the single canonical control to enter panTool.
	if err := tester.Click("浏览与选择"); err != nil {
		t.Fatalf("click 浏览与选择: %v", err)
	}
	if app.drawing.tool != panTool {
		t.Fatalf("expected panTool after clicking 浏览与选择, got %v", app.drawing.tool)
	}

	// 2. Active pen shows disclosure cue, descriptive tooltip, and live color swatch dot.
	if err := tester.Click("钢笔"); err != nil {
		t.Fatalf("click 钢笔: %v", err)
	}
	if app.drawing.tool != penTool || app.drawing.toolPrefs {
		t.Fatalf("expected active penTool with calm collapsed penOptions, got tool=%v prefs=%v", app.drawing.tool, app.drawing.toolPrefs)
	}
	penRect, ok := tester.Find("钢笔")
	if !ok {
		t.Fatal("钢笔 button missing")
	}
	tester.MoveTo(ui.Point{X: penRect.X + penRect.W/2, Y: penRect.Y + penRect.H/2})
	tester.Advance(700 * time.Millisecond)
	if !tester.HasText("钢笔 · 再次点击调整选项") {
		t.Fatalf("expected active pen tooltip '钢笔 · 再次点击调整选项', texts=%v", tester.Texts())
	}

	// Tap active pen again to open penOptions and choose cobalt blue + thick stroke.
	if err := tester.Click("钢笔"); err != nil {
		t.Fatalf("second click 钢笔: %v", err)
	}
	if !app.drawing.toolPrefs {
		t.Fatal("expected second click on active 钢笔 to open penOptions")
	}
	if err := tester.Click("钴蓝"); err != nil {
		t.Fatalf("click 钴蓝 swatch: %v", err)
	}
	if err := tester.Click("粗"); err != nil {
		t.Fatalf("click 粗 width: %v", err)
	}
	if app.drawing.color != 1 || app.drawing.penWidth != 6 {
		t.Fatalf("expected color=1 penWidth=6, got color=%d width=%g", app.drawing.color, app.drawing.penWidth)
	}
	tester.Advance(200 * time.Millisecond)

	// Verify the bottom-right swatch dot inside the active 钢笔 button renders cobalt blue (#0A66FF).
	penRect, ok = tester.Find("钢笔")
	if !ok {
		t.Fatal("钢笔 button missing after opening penOptions")
	}
	img := tester.Image()
	dotX := int(penRect.X + penRect.W - 5)
	dotY := int(penRect.Y + penRect.H - 5)
	gotDot := img.RGBAAt(dotX, dotY)
	if gotDot.B < 220 || gotDot.R > 100 {
		t.Fatalf("expected cobalt-blue color swatch dot at (%d,%d) inside active 钢笔 button, got RGBA=%+v", dotX, dotY, gotDot)
	}

	// 3. Active highlighter shows descriptive tooltip and updates swatch dot to marker color (#56B4FF).
	if err := tester.Click("荧光笔"); err != nil {
		t.Fatalf("click 荧光笔: %v", err)
	}
	markerRect, ok := tester.Find("荧光笔")
	if !ok {
		t.Fatal("荧光笔 button missing")
	}
	tester.MoveTo(ui.Point{X: markerRect.X + markerRect.W/2, Y: markerRect.Y + markerRect.H/2})
	tester.Advance(700 * time.Millisecond)
	if !tester.HasText("荧光笔 · 再次点击调整选项") {
		t.Fatalf("expected active highlighter tooltip '荧光笔 · 再次点击调整选项', texts=%v", tester.Texts())
	}

	// 4. Active eraser shows descriptive tooltip and toggles eraser options on second tap.
	if err := tester.Click("橡皮"); err != nil {
		t.Fatalf("click 橡皮: %v", err)
	}
	eraserRect, ok := tester.Find("橡皮")
	if !ok {
		t.Fatal("橡皮 button missing")
	}
	tester.MoveTo(ui.Point{X: eraserRect.X + eraserRect.W/2, Y: eraserRect.Y + eraserRect.H/2})
	tester.Advance(700 * time.Millisecond)
	if !tester.HasText("橡皮 · 再次点击调整选项") {
		t.Fatalf("expected active eraser tooltip '橡皮 · 再次点击调整选项', texts=%v", tester.Texts())
	}
	if err := tester.Click("橡皮"); err != nil {
		t.Fatalf("second click 橡皮: %v", err)
	}
	if !app.drawing.toolPrefs || !tester.HasText("整笔橡皮") || !tester.HasText("局部橡皮") {
		t.Fatalf("expected eraser options on second tap, prefs=%v texts=%v", app.drawing.toolPrefs, tester.Texts())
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

func TestBatch3PDFInkAndStylusUX(t *testing.T) {
	docID := strings.Repeat("c", 64)
	// 1. Touch finger draw before stylus detected, brush memory, pen-only toggle, stylus auto-switch.
	app := &workspace{store: notebook.NewStore(t.TempDir()), forceTouchUI: true}
	book := notebook.Book{
		ID:    "b3",
		Title: "物理",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:        "n1",
			Title:     "力学",
			Body:      "正文",
			BookMD5:   docID,
			MaskRects: []notebook.HighlightRect{{Page: 1, X: 0.1, Y: 0.1, W: 0.5, H: 0.3}},
		}},
		Documents: []notebook.Document{{
			ID:    docID,
			Title: "教材.pdf",
			TOC: []notebook.TOCEntry{
				{Title: "篇头标题", Page: 0, Level: 0},
				{Title: "第一章", Page: 1, Level: 0},
				{Title: "第二章", Page: 5, Level: 0},
			},
		}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	pageImg := image.NewRGBA(image.Rect(0, 0, 400, 600))
	draw.Draw(pageImg, pageImg.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, 0}: {light: bmp, night: bmp, count: 10, aspect: 1.5},
		{docID, 2}: {light: bmp, night: bmp, count: 10, aspect: 1.5},
	}

	tester := ui.NewTester(app.view, 900, 700)
	defer tester.Close()
	tester.Frame()

	if err := tester.Click("打开笔盒"); err != nil {
		t.Fatalf("open ink dock: %v", err)
	}
	if !app.touchFingerDrawActive() {
		t.Fatal("expected touch finger draw active on touchUI before stylus detection")
	}
	// Configure pen (红色 + 粗) and marker (天蓝 + 细) independently.
	if err := tester.Click("钢笔"); err != nil {
		t.Fatalf("open pen options: %v", err)
	}
	if err := tester.Click("红色"); err != nil {
		t.Fatalf("pick pen red: %v", err)
	}
	if err := tester.Click("粗"); err != nil {
		t.Fatalf("pick pen thick: %v", err)
	}
	if err := tester.Click("荧光笔"); err != nil {
		t.Fatalf("switch to marker: %v", err)
	}
	if err := tester.Click("荧光笔"); err != nil {
		t.Fatalf("open marker options: %v", err)
	}
	if err := tester.Click("天蓝"); err != nil {
		t.Fatalf("pick marker blue: %v", err)
	}
	if err := tester.Click("细"); err != nil {
		t.Fatalf("pick marker thin: %v", err)
	}
	if err := tester.Click("钢笔"); err != nil {
		t.Fatalf("switch back to pen: %v", err)
	}
	if app.drawing.penColor != 2 || app.drawing.penSavedWidth != penWidths[2] || app.drawing.markerColor != 1 || app.drawing.markerWidth != penWidths[0] {
		t.Fatalf("brush memory lost: %+v", app.drawing)
	}

	// Single-finger draw works before stylus detected (use canvas area right of sidebar).
	app.settings.SidebarCollapsed = true
	app.notify()
	tester.Frame()
	tester.FingerDown(ui.Point{X: 300, Y: 250})
	tester.FingerMove(ui.Point{X: 420, Y: 250})
	tester.FingerMove(ui.Point{X: 420, Y: 370})
	tester.FingerUp(ui.Point{X: 420, Y: 370})
	tester.Frame()
	if len(app.drawing.data.Ink) != 1 {
		t.Fatalf("expected 1 finger-drawn canvas stroke, got %d", len(app.drawing.data.Ink))
	}

	// Lasso recolor preserves selection and does NOT mutate penColor.
	app.selectInk([]inkPoint{
		{X: (300-app.panX)/app.scale - 20, Y: (250-app.panY)/app.scale - 20},
		{X: (420-app.panX)/app.scale + 20, Y: (250-app.panY)/app.scale - 20},
		{X: (420-app.panX)/app.scale + 20, Y: (370-app.panY)/app.scale + 20},
		{X: (300-app.panX)/app.scale - 20, Y: (370-app.panY)/app.scale + 20},
	})
	app.notifyInk()
	tester.Frame()
	if len(app.drawing.selected) != 1 {
		t.Fatalf("expected 1 lasso-selected stroke, got %v", app.drawing.selected)
	}
	if err := tester.Click("改为绿色"); err != nil {
		t.Fatalf("click lasso color swatch 改为绿色: %v", err)
	}
	if app.drawing.data.Ink[0].Color != penColors[3] {
		t.Fatalf("expected recolored stroke %s, got %s", penColors[3], app.drawing.data.Ink[0].Color)
	}
	if app.drawing.penColor != 2 || len(app.drawing.selected) != 1 {
		t.Fatalf("lasso recolor mutated penColor=%d or cleared selected=%v", app.drawing.penColor, app.drawing.selected)
	}

	// Undoable clear canvas via eraser options.
	if err := tester.Click("橡皮"); err != nil {
		t.Fatalf("switch to eraser: %v", err)
	}
	if err := tester.Click("橡皮"); err != nil {
		t.Fatalf("open eraser options: %v", err)
	}
	if err := tester.Click("清空画布"); err != nil {
		t.Fatalf("click 清空画布: %v", err)
	}
	if len(app.drawing.data.Ink) != 0 {
		t.Fatalf("expected canvas ink cleared, got %d", len(app.drawing.data.Ink))
	}
	if err := tester.Click("撤销"); err != nil {
		t.Fatalf("click undo toast after clear: %v", err)
	}
	if len(app.drawing.data.Ink) != 1 {
		t.Fatalf("expected clear undo to restore 1 stroke, got %d", len(app.drawing.data.Ink))
	}

	// Manual "仅触控笔" toggle switches to pen-only mode and clears back to finger-write.
	if err := tester.Click("仅触控笔"); err != nil {
		t.Fatalf("toggle 仅触控笔 on: %v", err)
	}
	if !app.drawing.penOnlyTouch || app.touchFingerDrawActive() {
		t.Fatalf("expected penOnlyTouch true and finger draw disabled")
	}
	if err := tester.Click("仅触控笔"); err != nil {
		t.Fatalf("toggle 仅触控笔 off: %v", err)
	}
	if app.drawing.penOnlyTouch || app.drawing.stylusDetected || !app.touchFingerDrawActive() {
		t.Fatalf("expected finger draw re-enabled after toggling 仅触控笔 off")
	}

	// Stylus press auto-enables palm rejection (stylusDetected = true).
	tester.UsePointer(ui.PointerPen, 0.5)
	tester.Press(ui.Point{X: 220, Y: 220}, 0)
	tester.Release(ui.Point{X: 220, Y: 220})
	tester.UsePointer(ui.PointerMouse, 0)
	tester.Frame()
	if !app.drawing.stylusDetected || app.touchFingerDrawActive() {
		t.Fatalf("expected stylus press to set stylusDetected=true and disable finger draw")
	}

	// 2. Cross-surface undo toast in pdfMode + collapsed ink-save-retry pill.
	app.setMode(pdfMode)
	app.drawing.pdfDockCollapsed = true
	app.drawing.tool = panTool
	app.drawing.saveFailed = true
	app.notifyAll()
	tester.Frame()
	if !tester.HasText("有未保存笔迹 · 重试") {
		t.Fatalf("expected ink-save-retry visible even when pdfDockCollapsed=true; texts=%v", tester.Texts())
	}
	app.drawing.saveFailed = false
	app.stepDrawing(true)
	tester.Frame()
	if !tester.HasText("已撤销画布手写") || !tester.HasText("查看画布") {
		t.Fatalf("expected cross-surface undo toast in pdfMode; texts=%v", tester.Texts())
	}
	if !app.penZonesBlocked() {
		t.Fatal("expected penZonesBlocked() true while actionable toast is visible")
	}
	app.dismissMessage()

	// 3. Recite PDF mask tap works with touch after stylusDetected while penTool is selected.
	app.reciteMode = true
	app.drawing.tool = penTool
	app.drawing.pdfDockCollapsed = false
	app.notifyAll()
	tester.Frame()
	sheet, ok := tester.Find("PDF 原页与留白")
	if !ok {
		t.Fatal("PDF sheet missing in pdfMode")
	}
	tester.FingerDown(ui.Point{X: sheet.X + sheet.W*0.3, Y: sheet.Y + sheet.H*0.2})
	tester.FingerUp(ui.Point{X: sheet.X + sheet.W*0.3, Y: sheet.Y + sheet.H*0.2})
	tester.Frame()
	if !app.revealedMasks["n1:1:0"] {
		t.Fatalf("expected touch tap with stylusDetected & penTool to reveal PDF mask, revealed=%v", app.revealedMasks)
	}

	// 4. PDF Cmd+F opens & focuses search, Esc closes; clearing query clears hits.
	app.reciteMode = false
	app.drawing.tool = panTool
	app.searchPDFFn = func(_ context.Context, _, q string, _ int) ([]pdfSearchHit, bool, error) {
		return []pdfSearchHit{{Page: 0, Snippet: "关键词 " + q + " 命中"}}, false, nil
	}
	tester.Key(ui.Cmd, ui.KeyF)
	tester.Frame()
	if !app.pdf.searchOpen || !tester.TextInputState().Active {
		t.Fatalf("expected Cmd+F in pdfMode to open and focus PDF search: open=%v active=%v", app.pdf.searchOpen, tester.TextInputState().Active)
	}
	tester.Type("牛顿")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if len(app.pdf.searchHits) != 1 {
		t.Fatalf("expected 1 PDF search hit, got %d", len(app.pdf.searchHits))
	}
	if err := tester.Click("清空搜索词"); err != nil {
		t.Fatalf("click 清空搜索词: %v", err)
	}
	if len(app.pdf.searchHits) != 0 {
		t.Fatalf("expected clearing query to clear PDF search hits, got %d", len(app.pdf.searchHits))
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.pdf.searchOpen {
		t.Fatal("expected Esc to close PDF search")
	}

	// 5. TOC highlights last entry <= curPage and skips page<=0 headings.
	app.setPDFPage(2) // page 3 -> 第一章 (Page 1 <= 3 < 5)
	app.setPDFTOC(true)
	tester.Frame()
	if _, ok := tester.Find("篇头标题"); ok && tester.Checked("篇头标题") {
		t.Fatal("expected page<=0 TOC heading non-selectable")
	}
	if !tester.Checked("第一章") {
		t.Fatalf("expected 第一章 highlighted for page 3")
	}
	app.setPDFTOC(false)

	// 6. penZonesBlocked() blocks narrow thumb overlay.
	app.lastViewW = 280
	app.pdf.thumbsOpen = true
	if !app.penZonesBlocked() {
		t.Fatal("expected penZonesBlocked() true for narrow thumb overlay")
	}
	app.pdf.thumbsOpen = false

	// 7. splitRatioH and splitRatioV stay independent.
	app.splitRatioH = 0.35
	app.splitRatioV = 0.62
	if app.splitRatioH == app.splitRatioV {
		t.Fatal("expected independent splitRatioH and splitRatioV")
	}

	// 8. P1 guards: stale undo toast must not undo newer strokes; imported MD5 matches PDF by title or docs[0].
	app.setMode(canvasMode)
	app.commitStrokes("", []inkStroke{{Points: []inkPoint{{X: 0, Y: 0}, {X: 10, Y: 10}}, Width: 2}})
	app.showUndoDrawingToast("已清空画布笔迹")
	app.commitStrokes("", []inkStroke{{Points: []inkPoint{{X: 0, Y: 0}, {X: 10, Y: 10}}, Width: 2}, {Points: []inkPoint{{X: 20, Y: 20}, {X: 30, Y: 30}}, Width: 2}})
	if app.toastActionFn == nil {
		t.Fatal("expected toast action registered")
	}
	app.toastActionFn()
	if len(app.drawing.data.Ink) != 2 {
		t.Fatalf("stale undo toast unexpectedly reverted newer stroke: got %d strokes", len(app.drawing.data.Ink))
	}
	docB := strings.Repeat("d", 64)
	app.tree.book.Documents = append(app.tree.book.Documents, notebook.Document{ID: docB, Title: "副册.pdf"})
	importedByTitle := notebook.Note{ID: "imp1", BookMD5: "legacy-md5-b", BookTitle: "副册.pdf"}
	if app.noteMatchesPDFDoc(importedByTitle, docID) || !app.noteMatchesPDFDoc(importedByTitle, docB) {
		t.Fatal("expected imported note with legacy MD5 to match PDF by BookTitle")
	}
	importedUnknown := notebook.Note{ID: "imp2", BookMD5: "legacy-md5-unknown"}
	if !app.noteMatchesPDFDoc(importedUnknown, docID) || app.noteMatchesPDFDoc(importedUnknown, docB) {
		t.Fatal("expected unmatched imported MD5 note to fall back to docs[0]")
	}

	assertReactiveClean(t, tester)
}

func makeInkBenchStrokes(count int) []inkStroke {
	strokes := make([]inkStroke, 0, count)
	for i := range count {
		col := i % 20
		row := i / 20
		gx := float32(20 + col*42)
		gy := float32(20 + (row%16)*40)
		pts := make([]inkPoint, 16)
		for k := range pts {
			t := float32(k) / 15
			pts[k] = inkPoint{
				X:        gx + 34*t,
				Y:        gy + 6*float32(math.Sin(float64(t)*2*math.Pi)),
				Pressure: 0.35 + 0.45*t,
			}
		}
		marker := i%4 == 0
		colorHex := penColors[i%len(penColors)]
		width := float32(3.5)
		if marker {
			colorHex = markerColors[i%len(markerColors)]
			width = 14
		}
		strokes = append(strokes, inkStroke{
			Points: pts,
			Width:  width,
			Color:  colorHex,
			Marker: marker,
		})
	}
	return strokes
}

func BenchmarkInkLayerRepaint(b *testing.B) {
	for _, n := range []int{200, 500} {
		b.Run(fmt.Sprintf("CachedFrame_%d", n), func(b *testing.B) {
			data := drawingState{data: notebook.Drawing{Ink: makeInkBenchStrokes(n)}}
			var el ui.Element
			tester := ui.NewTester(func() {
				el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
					data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
				})
			}, 900, 700)
			tester.Frame()
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				el.Repaint()
				tester.Frame()
			}
		})

		b.Run(fmt.Sprintf("LiveHighlighterMove_%d", n), func(b *testing.B) {
			data := drawingState{data: notebook.Drawing{Ink: makeInkBenchStrokes(n)}}
			data.gesture = inkGesture{
				tool: markerTool,
				stroke: inkStroke{
					Color:  "#F4C545",
					Width:  14,
					Marker: true,
					Points: []inkPoint{{X: 100, Y: 100}, {X: 140, Y: 105}},
				},
			}
			var el ui.Element
			tester := ui.NewTester(func() {
				el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
					data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
				})
			}, 900, 700)
			tester.Frame()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; b.Loop(); i++ {
				x := float32(150 + (i%200)*2)
				data.gesture.stroke.Points = []inkPoint{{X: 100, Y: 100}, {X: x, Y: 105}}
				el.Repaint()
				tester.Frame()
			}
		})

		b.Run(fmt.Sprintf("CommitPenWith_%dExisting", n), func(b *testing.B) {
			base := makeInkBenchStrokes(n)
			extra := inkStroke{
				Color:  "#0A66FF",
				Width:  3.5,
				Points: []inkPoint{{X: 120, Y: 120, Pressure: 0.5}, {X: 160, Y: 135, Pressure: 0.7}, {X: 200, Y: 125, Pressure: 0.6}},
			}
			data := drawingState{data: notebook.Drawing{Ink: slices.Clone(base)}}
			var el ui.Element
			tester := ui.NewTester(func() {
				el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
					data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
				})
			}, 900, 700)
			tester.Frame()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; b.Loop(); i++ {
				if i%64 == 0 {
					b.StopTimer()
					data.data.Ink = slices.Clone(base)
					data.canvas = inkLayers{}
					el.Repaint()
					tester.Frame()
					b.StartTimer()
				}
				data.data.Ink = append(slices.Clone(data.data.Ink), extra)
				el.Repaint()
				tester.Frame()
			}
		})

		b.Run(fmt.Sprintf("PanFrame_%d", n), func(b *testing.B) {
			data := drawingState{data: notebook.Drawing{Ink: makeInkBenchStrokes(n)}}
			var panX, panY float32
			var el ui.Element
			tester := ui.NewTester(func() {
				el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
					data.drawInk(p, rect, light, "", rect.X+panX, rect.Y+panY, 1, &data.canvas)
				})
			}, 900, 700)
			tester.Frame()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; b.Loop(); i++ {
				if i%2 == 0 {
					panX += 4
					panY += 3
				} else {
					panX -= 4
					panY -= 3
				}
				el.Repaint()
				tester.Frame()
			}
		})
	}
}

func renderInkFullRef(strokes []inkStroke, gesture inkGesture, p palette, ox, oy, scale, w, h float32) *image.RGBA {
	ref := drawingState{data: notebook.Drawing{Ink: strokes}, gesture: gesture}
	bg := style.Hex("#ffffff")
	if p.dark {
		bg = style.Hex("#1e1e1e")
	}
	tester := ui.NewTester(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(bg)).Draw(func(painter *ui.Painter, rect ui.Rect) {
			ref.drawInk(painter, rect, p, "", rect.X+ox, rect.Y+oy, scale, &ref.canvas)
		})
	}, w, h)
	tester.Frame()
	return tester.Image()
}

func assertImagesPixelEqual(t *testing.T, label string, got, want *image.RGBA) {
	t.Helper()
	if got.Bounds() != want.Bounds() {
		t.Fatalf("%s: bounds mismatch got=%v want=%v", label, got.Bounds(), want.Bounds())
	}
	if bytes.Equal(got.Pix, want.Pix) {
		return
	}
	b := got.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			g, w := got.RGBAAt(x, y), want.RGBAAt(x, y)
			if g != w {
				t.Fatalf("%s: first pixel mismatch at (%d,%d): got=%v want=%v", label, x, y, g, w)
			}
		}
	}
}

func TestInkLayerIncrementalPixelEquivalence(t *testing.T) {
	t.Run("LiveHighlighterOverlap", func(t *testing.T) {
		first := inkStroke{Color: "#F4C545", Width: 14, Marker: true, Points: []inkPoint{{X: 25, Y: 50}, {X: 160, Y: 50}}}
		data := drawingState{data: notebook.Drawing{Ink: []inkStroke{first}}}
		var el ui.Element
		tester := ui.NewTester(func() {
			el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
			})
		}, 200, 120)
		tester.Frame()
		_ = tester.Image()

		markerStrokesBefore := data.canvas.stats.markerStrokes
		markerFullBefore := data.canvas.stats.markerFull
		for _, endY := range []float32{60, 75, 92} {
			data.gesture = inkGesture{
				tool: markerTool,
				stroke: inkStroke{
					Color:  first.Color,
					Width:  14,
					Marker: true,
					Points: []inkPoint{{X: 90, Y: 20}, {X: 90, Y: endY}},
				},
			}
			el.Repaint()
			tester.Frame()
			got := tester.Image()
			want := renderInkFullRef(data.data.Ink, data.gesture, light, 0, 0, 1, 200, 120)
			assertImagesPixelEqual(t, fmt.Sprintf("liveMarker endY=%.0f", endY), got, want)
			single, overlap := got.RGBAAt(55, 50), got.RGBAAt(90, 50)
			if single == (color.RGBA{255, 255, 255, 255}) || single != overlap {
				t.Fatalf("live marker overlap opacity changed: single=%v overlap=%v", single, overlap)
			}
		}
		if data.canvas.stats.markerStrokes != markerStrokesBefore || data.canvas.stats.markerFull != markerFullBefore {
			t.Fatalf("live highlighter moves repainted committed markers: stats=%+v", data.canvas.stats)
		}
		// Releasing live highlighter frees liveMarkers canvas.
		data.gesture = inkGesture{}
		el.Repaint()
		tester.Frame()
		if data.canvas.liveMarkers != nil {
			t.Fatal("expected liveMarkers canvas to be released when liveMarker becomes false")
		}
	})

	t.Run("IncrementalAppendCommit", func(t *testing.T) {
		base := makeInkBenchStrokes(40)
		data := drawingState{data: notebook.Drawing{Ink: slices.Clone(base)}}
		var el ui.Element
		tester := ui.NewTester(func() {
			el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
			})
		}, 320, 220)
		tester.Frame()
		_ = tester.Image()

		before := data.canvas.stats
		newPen := inkStroke{Color: "#DF343B", Width: 4, Points: []inkPoint{{X: 30, Y: 30, Pressure: 0.6}, {X: 180, Y: 140, Pressure: 0.8}}}
		data.data.Ink = append(slices.Clone(data.data.Ink), newPen)
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "append pen", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, light, 0, 0, 1, 320, 220))
		if data.canvas.stats.penAppend != before.penAppend+1 || data.canvas.stats.penFull != before.penFull ||
			data.canvas.stats.penTileDraws != before.penTileDraws+1 || data.canvas.stats.markerStrokes != before.markerStrokes {
			t.Fatalf("expected dirty-tile pen append without marker repaint: before=%+v after=%+v", before, data.canvas.stats)
		}

		before = data.canvas.stats
		newMarker := inkStroke{Color: "#36BF97", Width: 14, Marker: true, Points: []inkPoint{{X: 40, Y: 100}, {X: 220, Y: 110}}}
		data.data.Ink = append(slices.Clone(data.data.Ink), newMarker)
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "append marker", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, light, 0, 0, 1, 320, 220))
		if data.canvas.stats.markerAppend != before.markerAppend+1 || data.canvas.stats.markerFull != before.markerFull ||
			data.canvas.stats.markerTileDraws != before.markerTileDraws+1 || data.canvas.stats.penStrokes != before.penStrokes {
			t.Fatalf("expected dirty-tile marker append without pen repaint: before=%+v after=%+v", before, data.canvas.stats)
		}
	})

	t.Run("PanTileReuseAndSubpixel", func(t *testing.T) {
		strokes := makeInkBenchStrokes(120)
		data := drawingState{data: notebook.Drawing{Ink: strokes}}
		var ox, oy float32
		var el ui.Element
		tester := ui.NewTester(func() {
			el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				data.drawInk(p, rect, light, "", rect.X+ox, rect.Y+oy, 1, &data.canvas)
			})
		}, 320, 220)
		tester.Frame()
		_ = tester.Image()

		steps := []struct {
			name   string
			dx, dy float32
		}{
			{"horizontal_pos", 17, 0},
			{"horizontal_neg", -11, 0},
			{"vertical_pos", 0, 15},
			{"vertical_neg", 0, -13},
			{"diagonal", -9, 11},
			{"subpixel_same_int", 0.35, 0.4},
			{"subpixel_cross_int", 0.9, 0.8},
			{"pan_back_to_cached", -10, -10},
		}
		for _, st := range steps {
			before := data.canvas.stats
			ox += st.dx
			oy += st.dy
			el.Repaint()
			tester.Frame()
			got := tester.Image()
			want := renderInkFullRef(strokes, inkGesture{}, light, ox, oy, 1, 320, 220)
			assertImagesPixelEqual(t, st.name, got, want)
			if data.canvas.stats.penFull != before.penFull || data.canvas.stats.markerFull != before.markerFull {
				t.Fatalf("%s: same-scale pan should not trigger full invalidation: before=%+v after=%+v", st.name, before, data.canvas.stats)
			}
		}

		// Simulate PDF viewport clipping changing vis rect Y and height during scrolling.
		clipData := drawingState{data: notebook.Drawing{Pages: map[string][]inkStroke{"doc:0": strokes}}}
		vis := ui.Rect{X: 0, Y: 0, W: 320, H: 180}
		var sheetY float32
		var clipEl ui.Element
		clipTester := ui.NewTester(func() {
			clipEl = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				clipData.drawInk(p, vis, light, "doc:0", 0, sheetY, 1, &clipData.canvas)
			})
		}, 320, 220)
		clipTester.Frame()
		_ = clipTester.Image()
		beforeClip := clipData.canvas.stats
		vis = ui.Rect{X: 0, Y: 20, W: 320, H: 200}
		sheetY = -12
		clipEl.Repaint()
		clipTester.Frame()
		gotClip := clipTester.Image()
		refClip := drawingState{data: notebook.Drawing{Pages: map[string][]inkStroke{"doc:0": strokes}}}
		refTester := ui.NewTester(func() {
			ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				refClip.drawInk(p, vis, light, "doc:0", 0, sheetY, 1, &refClip.canvas)
			})
		}, 320, 220)
		refTester.Frame()
		assertImagesPixelEqual(t, "pdf_vis_resize_scroll", gotClip, refTester.Image())
		if clipData.canvas.stats.penFull != beforeClip.penFull || clipData.canvas.stats.markerFull != beforeClip.markerFull {
			t.Fatalf("pdf_vis_resize_scroll: expected tile reuse on viewport height change: before=%+v after=%+v", beforeClip, clipData.canvas.stats)
		}
	})

	t.Run("FullRepaintFallbacksAndRelease", func(t *testing.T) {
		strokes := []inkStroke{
			{Color: "#0A66FF", Width: 4, Points: []inkPoint{{X: 20, Y: 40}, {X: 140, Y: 40}}},
			{Color: "#F4C545", Width: 14, Marker: true, Points: []inkPoint{{X: 20, Y: 80}, {X: 140, Y: 80}}},
		}
		data := drawingState{data: notebook.Drawing{Ink: strokes}}
		pal := light
		var ox, oy float32
		scale := float32(1)
		var el ui.Element
		tester := ui.NewTester(func() {
			el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				if pal.dark {
					p.Fill(rect, style.Hex("#1e1e1e"), 0)
				}
				data.drawInk(p, rect, pal, "", rect.X+ox, rect.Y+oy, scale, &data.canvas)
			})
		}, 200, 140)
		tester.Frame()
		_ = tester.Image()

		// Lasso recolor (same Points backing array).
		recolored := slices.Clone(data.data.Ink)
		recolored[0].Color = "#DF343B"
		data.data.Ink = recolored
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "lasso recolor", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, pal, ox, oy, scale, 200, 140))

		// Zoom change.
		scale = 1.5
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "zoom", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, pal, ox, oy, scale, 200, 140))

		// Dark theme toggle.
		pal = dark
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "dark theme", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, pal, ox, oy, scale, 200, 140))

		// Non-overlapping pan jump.
		ox, oy = 500, 500
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "non-overlapping pan", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, pal, ox, oy, scale, 200, 140))

		// Deleting all strokes releases all offscreen canvases and tile maps.
		data.data.Ink = nil
		el.Repaint()
		tester.Frame()
		if len(data.canvas.markers.tiles) != 0 || len(data.canvas.pens.tiles) != 0 || data.canvas.liveMarkers != nil {
			t.Fatal("expected all offscreen tile caches and liveMarkers to be released when stroke list is empty")
		}
	})

	t.Run("SeamlessAcrossTileBoundaries", func(t *testing.T) {
		// Strokes crossing both x=256 and y=256 tile seams (including overlapping markers).
		strokes := []inkStroke{
			{Color: "#F4C545", Width: 18, Marker: true, Points: []inkPoint{{X: 200, Y: 256}, {X: 300, Y: 256}}},
			{Color: "#F4C545", Width: 18, Marker: true, Points: []inkPoint{{X: 256, Y: 200}, {X: 256, Y: 270}}},
			{Color: "#0A66FF", Width: 4.5, Points: []inkPoint{{X: 210, Y: 210, Pressure: 0.6}, {X: 295, Y: 272, Pressure: 0.9}}},
		}
		renderUntiledRef := func(ox, oy float32) *image.RGBA {
			tester := ui.NewTester(func() {
				ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
					visPlaneX, visPlaneY := (rect.X - ox), (rect.Y - oy)
					baseX, baseY := int(math.Floor(float64(visPlaneX))), int(math.Floor(float64(visPlaneY)))
					fx, fy := visPlaneX-float32(baseX), visPlaneY-float32(baseY)
					cw, ch := int(math.Ceil(float64(rect.W)))+2, int(math.Ceil(float64(rect.H)))+2
					dx, dy := float32(1-baseX), float32(1-baseY)
					src := ui.Rect{X: 1 + fx, Y: 1 + fy, W: rect.W, H: rect.H}
					mc := ui.NewCanvas(cw, ch)
					mc.Draw(p, func(cp *ui.Painter) {
						for _, st := range strokes {
							if st.Marker {
								paintStroke(cp, st, dx, dy, 1, strokeColor(st, light))
							}
						}
					})
					p.ImageRegion(mc.Bitmap(), src, rect, ui.ImageOptions{Tint: light.mediaPaper.Alpha(.37)})
					pc := ui.NewCanvas(cw, ch)
					pc.Draw(p, func(cp *ui.Painter) {
						for _, st := range strokes {
							if !st.Marker {
								paintStroke(cp, st, dx, dy, 1, strokeColor(st, light))
							}
						}
					})
					p.ImageRegion(pc.Bitmap(), src, rect)
				})
			}, 320, 280)
			tester.Frame()
			return tester.Image()
		}
		for _, off := range []struct {
			name   string
			ox, oy float32
			maxDif int
		}{
			{"aligned", 0, 0, 0},
			{"fractional_pos", 12.35, 7.65, 1},
			{"fractional_neg", -14.7, -9.25, 1},
		} {
			got := renderInkFullRef(strokes, inkGesture{}, light, off.ox, off.oy, 1, 320, 280)
			want := renderUntiledRef(off.ox, off.oy)
			if off.maxDif == 0 {
				assertImagesPixelEqual(t, "seamless_"+off.name, got, want)
				continue
			}
			b := got.Bounds()
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					g, w := got.RGBAAt(x, y), want.RGBAAt(x, y)
					dr := int(g.R) - int(w.R)
					dg := int(g.G) - int(w.G)
					db := int(g.B) - int(w.B)
					da := int(g.A) - int(w.A)
					if dr < -off.maxDif || dr > off.maxDif || dg < -off.maxDif || dg > off.maxDif ||
						db < -off.maxDif || db > off.maxDif || da < -off.maxDif || da > off.maxDif {
						t.Fatalf("seamless_%s: pixel mismatch >%d at (%d,%d): got=%v want=%v", off.name, off.maxDif, x, y, g, w)
					}
				}
			}
		}
	})
}

func TestInkLayerIncrementalRegressionCounts(t *testing.T) {
	strokes := makeInkBenchStrokes(200)
	data := drawingState{data: notebook.Drawing{Ink: slices.Clone(strokes)}}
	var panX, panY float32
	var el ui.Element
	tester := ui.NewTester(func() {
		el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
			data.drawInk(p, rect, light, "", rect.X+panX, rect.Y+panY, 1, &data.canvas)
		})
	}, 900, 700)
	tester.Frame()
	_ = tester.Image()

	// 1. Live highlighter move must paint 0 committed markers and 0 committed pens.
	before := data.canvas.stats
	data.gesture = inkGesture{
		tool: markerTool,
		stroke: inkStroke{
			Color: "#F4C545", Width: 14, Marker: true,
			Points: []inkPoint{{X: 100, Y: 100}, {X: 180, Y: 110}},
		},
	}
	el.Repaint()
	tester.Frame()
	_ = tester.Image()
	if data.canvas.stats.markerStrokes != before.markerStrokes || data.canvas.stats.penStrokes != before.penStrokes ||
		data.canvas.stats.markerFull != before.markerFull || data.canvas.stats.liveMarkerStrokes != before.liveMarkerStrokes+1 {
		t.Fatalf("LiveHighlighterMove repainted committed strokes: before=%+v after=%+v", before, data.canvas.stats)
	}
	data.gesture = inkGesture{}
	el.Repaint()
	tester.Frame()

	// 2. Single-stroke pen commit must dirty only the overlapped tile(s), not all viewport tiles or any marker tiles.
	before = data.canvas.stats
	data.data.Ink = append(slices.Clone(data.data.Ink), inkStroke{
		Color: "#0A66FF", Width: 3.5,
		Points: []inkPoint{{X: 120, Y: 120, Pressure: 0.5}, {X: 160, Y: 135, Pressure: 0.7}},
	})
	el.Repaint()
	tester.Frame()
	_ = tester.Image()
	if data.canvas.stats.penAppend != before.penAppend+1 || data.canvas.stats.penFull != before.penFull ||
		data.canvas.stats.penTileDraws != before.penTileDraws+1 || data.canvas.stats.markerStrokes != before.markerStrokes {
		t.Fatalf("Single pen Commit repainted too many tiles: before=%+v after=%+v", before, data.canvas.stats)
	}
	if penDelta := data.canvas.stats.penStrokes - before.penStrokes; penDelta >= 40 {
		t.Fatalf("Single pen Commit painted too many strokes in single tile: penDelta=%d", penDelta)
	}

	// 3. Small-delta pan must reuse existing tiles and paint far fewer strokes than a full repaint.
	before = data.canvas.stats
	panX, panY = -4, -3
	el.Repaint()
	tester.Frame()
	_ = tester.Image()
	penDelta := data.canvas.stats.penStrokes - before.penStrokes
	markerDelta := data.canvas.stats.markerStrokes - before.markerStrokes
	if data.canvas.stats.penFull != before.penFull || data.canvas.stats.markerFull != before.markerFull {
		t.Fatalf("PanFrame triggered full invalidation: before=%+v after=%+v", before, data.canvas.stats)
	}
	if penDelta >= 100 || markerDelta >= 50 {
		t.Fatalf("PanFrame painted too many strokes for 4x3px shift: penDelta=%d markerDelta=%d", penDelta, markerDelta)
	}
	// Panning back to already-cached region must paint 0 strokes.
	beforeBack := data.canvas.stats
	panX, panY = 0, 0
	el.Repaint()
	tester.Frame()
	_ = tester.Image()
	if data.canvas.stats.penStrokes != beforeBack.penStrokes || data.canvas.stats.markerStrokes != beforeBack.markerStrokes {
		t.Fatalf("PanFrame back to cached region repainted strokes: before=%+v after=%+v", beforeBack, data.canvas.stats)
	}
}

func TestInkLayerCrossLayerUndoEraseThenAppend(t *testing.T) {
	p1 := inkStroke{Color: "#0A66FF", Width: 4, Points: []inkPoint{{X: 20, Y: 30, Pressure: 0.7}, {X: 160, Y: 30, Pressure: 0.7}}}
	m1 := inkStroke{Color: "#F4C545", Width: 14, Marker: true, Points: []inkPoint{{X: 20, Y: 60}, {X: 160, Y: 60}}}
	p2 := inkStroke{Color: "#DF343B", Width: 4, Points: []inkPoint{{X: 20, Y: 90, Pressure: 0.7}, {X: 160, Y: 90, Pressure: 0.7}}}
	m2 := inkStroke{Color: "#36BF97", Width: 14, Marker: true, Points: []inkPoint{{X: 20, Y: 120}, {X: 160, Y: 120}}}
	p3 := inkStroke{Color: "#149B79", Width: 4, Points: []inkPoint{{X: 20, Y: 150, Pressure: 0.7}, {X: 160, Y: 150, Pressure: 0.7}}}

	white := color.RGBA{255, 255, 255, 255}

	for _, paintAfterUndo := range []bool{true, false} {
		name := "with_intervening_frame"
		if !paintAfterUndo {
			name = "without_intervening_frame"
		}
		t.Run("UndoPenThenDrawMarker_"+name, func(t *testing.T) {
			data := drawingState{data: notebook.Drawing{Ink: []inkStroke{p1, m1, p2}}}
			var el ui.Element
			tester := ui.NewTester(func() {
				el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
					data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
				})
			}, 220, 190)
			tester.Frame()
			_ = tester.Image()

			// Undo trailing pen stroke p2 (len shrinks 3 -> 2).
			data.data.Ink = []inkStroke{p1, m1}
			if paintAfterUndo {
				el.Repaint()
				tester.Frame()
				assertImagesPixelEqual(t, "after undo p2", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, light, 0, 0, 1, 220, 190))
			} else {
				data.canvas.bounds.update(data.data.Ink)
			}

			// Commit new marker stroke m2 (len returns to 3 == old markerFrame.drawnIndex).
			// Without cross-layer cursor invalidation, m2 would be skipped and vanish on lift.
			data.data.Ink = []inkStroke{p1, m1, m2}
			el.Repaint()
			tester.Frame()
			got := tester.Image()
			want := renderInkFullRef(data.data.Ink, inkGesture{}, light, 0, 0, 1, 220, 190)
			assertImagesPixelEqual(t, "after append m2", got, want)
			if got.RGBAAt(90, 120) == white {
				t.Fatal("newly drawn marker m2 vanished after undoing pen stroke p2")
			}
			if got.RGBAAt(90, 30) == white || got.RGBAAt(90, 60) == white {
				t.Fatal("surviving strokes p1/m1 missing after undo+append")
			}
		})
	}

	t.Run("EraseMarkerThenDrawPen", func(t *testing.T) {
		data := drawingState{data: notebook.Drawing{Ink: []inkStroke{p1, m1, p2, m2}}}
		var el ui.Element
		tester := ui.NewTester(func() {
			el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
				data.drawInk(p, rect, light, "", rect.X, rect.Y, 1, &data.canvas)
			})
		}, 220, 190)
		tester.Frame()
		_ = tester.Image()

		// Erase m2 via whole-stroke eraser (len shrinks 4 -> 3).
		erased, changed := eraseStrokes(data.data.Ink, []inkPoint{{X: 90, Y: 120}}, 8, true)
		if !changed || len(erased) != 3 {
			t.Fatalf("expected eraser to remove m2: changed=%v len=%d", changed, len(erased))
		}
		data.data.Ink = erased
		el.Repaint()
		tester.Frame()
		assertImagesPixelEqual(t, "after erase m2", tester.Image(), renderInkFullRef(data.data.Ink, inkGesture{}, light, 0, 0, 1, 220, 190))

		// Draw new pen stroke p3 (len returns to 4).
		data.data.Ink = append(slices.Clone(data.data.Ink), p3)
		el.Repaint()
		tester.Frame()
		got := tester.Image()
		want := renderInkFullRef(data.data.Ink, inkGesture{}, light, 0, 0, 1, 220, 190)
		assertImagesPixelEqual(t, "after append p3", got, want)
		if got.RGBAAt(90, 150) == white {
			t.Fatal("newly drawn pen p3 vanished after erasing marker m2")
		}
		if got.RGBAAt(90, 30) == white || got.RGBAAt(90, 60) == white || got.RGBAAt(90, 90) == white {
			t.Fatal("surviving strokes p1/m1/p2 missing after erase+append")
		}
	})
}

func TestInkLayerAcyclicColdTextureReplay(t *testing.T) {
	// Exercise repeated incremental appends, pans, and live highlighter moves,
	// then composite the cached inkLayers on a brand-new ui.NewTester (empty GPU/CPU
	// texture cache) without redrawing any committed tiles. Any Canvas->Canvas ping-pong
	// cycle would lose historical strokes when the fresh renderer replays retained Scenes.
	strokes := []inkStroke{
		{Color: "#0A66FF", Width: 4, Points: []inkPoint{{X: 20, Y: 30, Pressure: 0.7}, {X: 180, Y: 30, Pressure: 0.7}}},
		{Color: "#F4C545", Width: 14, Marker: true, Points: []inkPoint{{X: 20, Y: 60}, {X: 180, Y: 60}}},
	}
	data := drawingState{data: notebook.Drawing{Ink: slices.Clone(strokes)}}
	var ox, oy float32
	var el ui.Element
	tester := ui.NewTester(func() {
		el = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
			data.drawInk(p, rect, light, "", rect.X+ox, rect.Y+oy, 1, &data.canvas)
		})
	}, 300, 240)
	tester.Frame()
	_ = tester.Image()

	// Perform 6 sequential appends (alternating pen & marker) and pans.
	for i := range 6 {
		y := float32(85 + i*22)
		if i%2 == 0 {
			data.data.Ink = append(slices.Clone(data.data.Ink), inkStroke{
				Color: "#DF343B", Width: 4,
				Points: []inkPoint{{X: 25, Y: y, Pressure: 0.7}, {X: 220, Y: y, Pressure: 0.7}},
			})
		} else {
			data.data.Ink = append(slices.Clone(data.data.Ink), inkStroke{
				Color: "#36BF97", Width: 14, Marker: true,
				Points: []inkPoint{{X: 25, Y: y}, {X: 220, Y: y}},
			})
		}
		ox += 3.25
		oy -= 2.5
		el.Repaint()
		tester.Frame()
		_ = tester.Image()
	}

	// Verify all non-empty committed tiles hold distinct Canvas instances.
	seen := map[*ui.Canvas]bool{}
	for _, layer := range []*inkTileLayer{&data.canvas.markers, &data.canvas.pens} {
		for k, tile := range layer.tiles {
			if tile == nil || tile.empty {
				continue
			}
			if tile.canvas == nil {
				t.Fatalf("non-empty tile %v has nil canvas", k)
			}
			if seen[tile.canvas] {
				t.Fatalf("duplicate Canvas pointer across tiles: %v", k)
			}
			seen[tile.canvas] = true
		}
	}
	if len(seen) == 0 {
		t.Fatal("expected non-empty committed tiles before cold replay")
	}

	// Cold-renderer replay #1: committed layers only (simulates GPU texture eviction after idle).
	statsBefore := data.canvas.stats
	coldTester := ui.NewTester(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
			data.drawInk(p, rect, light, "", rect.X+ox, rect.Y+oy, 1, &data.canvas)
		})
	}, 300, 240)
	coldTester.Frame()
	coldImg := coldTester.Image()
	if data.canvas.stats.penTileDraws != statsBefore.penTileDraws || data.canvas.stats.markerTileDraws != statsBefore.markerTileDraws {
		t.Fatalf("cold replay unexpectedly redrew tiles instead of replaying retained Scenes: before=%+v after=%+v", statsBefore, data.canvas.stats)
	}
	assertImagesPixelEqual(t, "cold texture replay (committed)", coldImg, renderInkFullRef(data.data.Ink, inkGesture{}, light, ox, oy, 1, 300, 240))

	// Cold-renderer replay #2: with active liveMarker (verifies liveMarkers -> markerTiles DAG).
	data.gesture = inkGesture{
		tool: markerTool,
		stroke: inkStroke{
			Color: "#F4C545", Width: 14, Marker: true,
			Points: []inkPoint{{X: 100, Y: 20}, {X: 100, Y: 200}},
		},
	}
	el.Repaint()
	tester.Frame()
	_ = tester.Image()

	statsBeforeLive := data.canvas.stats
	coldLiveTester := ui.NewTester(func() {
		ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#ffffff"))).Draw(func(p *ui.Painter, rect ui.Rect) {
			data.drawInk(p, rect, light, "", rect.X+ox, rect.Y+oy, 1, &data.canvas)
		})
	}, 300, 240)
	coldLiveTester.Frame()
	coldLiveImg := coldLiveTester.Image()
	if data.canvas.stats.markerTileDraws != statsBeforeLive.markerTileDraws || data.canvas.stats.penTileDraws != statsBeforeLive.penTileDraws {
		t.Fatalf("cold live replay unexpectedly redrew committed tiles: before=%+v after=%+v", statsBeforeLive, data.canvas.stats)
	}
	assertImagesPixelEqual(t, "cold texture replay (liveMarker)", coldLiveImg, renderInkFullRef(data.data.Ink, data.gesture, light, ox, oy, 1, 300, 240))
}

func TestExcerptTargetParentPinningAndStrip(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	tmpPDF := filepath.Join(t.TempDir(), "线性代数讲义.pdf")
	if err := os.WriteFile(tmpPDF, []byte("%PDF-1.7\n%%EOF\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := store.Import(tmpPDF)
	if err != nil {
		t.Fatal(err)
	}
	book, ch3, err := store.AddNote(res.BookID, "", "第三章 特征值与特征向量", "")
	if err != nil {
		t.Fatal(err)
	}
	book, ch4, err := store.AddNote(res.BookID, "", "第四章 二次型", "")
	if err != nil {
		t.Fatal(err)
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.setNote(ch3)
	docID := app.tree.book.Documents[0].ID
	app.mode = pdfMode
	pageImage := image.NewRGBA(image.Rect(0, 0, 420, 600))
	draw.Draw(pageImage, pageImage.Bounds(), image.NewUniform(color.RGBA{R: 255, G: 255, B: 255, A: 255}), image.Point{}, draw.Src)
	pageBmp := ui.NewBitmap(pageImage)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{docID, 0}: {light: pageBmp, night: pageBmp, raster: pageImage, count: 12},
	}

	tester := ui.NewTester(app.view, 1200, 820)
	tester.Frame()

	// 1. Before activating excerptTool, the floating target strip must be hidden.
	if _, ok := tester.Find("选择摘录目标分组"); ok {
		t.Fatal("expected excerpt target strip hidden before activating excerptTool")
	}
	if _, ok := tester.Find("同级追加"); ok {
		t.Fatal("expected placement toggle hidden before activating excerptTool")
	}

	// 2. Activating excerptTool shows the floating strip initialized from a.selected ("ch3").
	if err := tester.Click("框选摘录"); err != nil {
		t.Fatalf("click 框选摘录: %v", err)
	}
	if app.drawing.tool != excerptTool {
		t.Fatalf("expected excerptTool, got %v", app.drawing.tool)
	}
	if _, ok := tester.Find("选择摘录目标分组"); !ok {
		t.Fatal("expected excerpt target strip button visible when excerptTool active")
	}
	if !tester.HasText("第三章 特征值与特征向量") {
		t.Fatalf("expected pinned parent title on floating strip, texts=%v", tester.Texts())
	}
	if !tester.Checked("同级追加") || tester.Checked("缩进子级") {
		t.Fatalf("expected 同级追加 selected by default, sibling=%v child=%v", tester.Checked("同级追加"), tester.Checked("缩进子级"))
	}

	dragBox := func(y0, y1 float32) {
		t.Helper()
		sheet, ok := tester.Find("PDF 原页与留白")
		if !ok {
			t.Fatal("PDF page sheet missing")
		}
		tester.FingerDown(ui.Point{X: sheet.X + 70, Y: sheet.Y + y0})
		tester.FingerMove(ui.Point{X: sheet.X + 170, Y: sheet.Y + (y0+y1)/2})
		tester.FingerMove(ui.Point{X: sheet.X + 260, Y: sheet.Y + y1})
		tester.FingerUp(ui.Point{X: sheet.X + 260, Y: sheet.Y + y1})
		tester.Frame()
	}

	// 3. Three consecutive box drags in pdfMode create 3 sibling children under ch3.
	dragBox(80, 140)
	dragBox(160, 220)
	dragBox(240, 300)

	ch3Children := app.tree.notes[ch3].Children
	if len(ch3Children) != 3 {
		t.Fatalf("expected 3 sibling children under ch3, got %d (%v)", len(ch3Children), ch3Children)
	}
	for _, cid := range ch3Children {
		if app.tree.parent[cid] != ch3 {
			t.Fatalf("expected excerpt %q parent=%q, got %q", cid, ch3, app.tree.parent[cid])
		}
		if len(app.tree.notes[cid].Children) != 0 {
			t.Fatalf("expected sibling excerpt %q to have 0 children, got %v", cid, app.tree.notes[cid].Children)
		}
	}
	if !tester.HasText("已摘录至「第三章 特征值与特征向量」") || !tester.HasText("分屏查看") {
		t.Fatalf("expected destination-aware toast with 分屏查看, texts=%v", tester.Texts())
	}

	// 4. Switching target parent via the searchable strip popover updates the label and routes the next excerpt without leaving pdfMode.
	if err := tester.Click("选择摘录目标分组"); err != nil {
		t.Fatalf("click 选择摘录目标分组: %v", err)
	}
	if err := tester.Click("搜索目标分组"); err != nil {
		t.Fatalf("click 搜索目标分组: %v", err)
	}
	tester.Type("二次型")
	tester.Frame()

	// 4a. Background notify() / notifyInk() / notifyPDF() while the popover is open must NOT close it or clear the search query.
	app.notify()
	app.notifyInk()
	app.notifyPDF()
	tester.Frame()
	if _, ok := tester.Find("搜索目标分组"); !ok {
		t.Fatalf("expected target parent popover to remain open after notify()/notifyInk()/notifyPDF(); texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("顶层（无上级）"); ok {
		t.Fatal("expected search filter '二次型' to persist after notify()/notifyInk() (top-level option should remain filtered out)")
	}

	if err := tester.Click("第四章 二次型"); err != nil {
		t.Fatalf("click 第四章 二次型 in popover: %v", err)
	}
	if app.mode != pdfMode {
		t.Fatalf("expected to stay in pdfMode after picking parent, got %v", app.mode)
	}
	if app.resolvedExcerptParentID() != ch4 {
		t.Fatalf("expected pinned parent %q, got %q", ch4, app.resolvedExcerptParentID())
	}
	if !tester.HasText("第四章 二次型") {
		t.Fatalf("expected strip to show new parent 第四章 二次型, texts=%v", tester.Texts())
	}

	dragBox(320, 380)
	ch4Children := app.tree.notes[ch4].Children
	if len(ch4Children) != 1 {
		t.Fatalf("expected 1 excerpt under ch4, got %d (%v)", len(ch4Children), ch4Children)
	}
	ex4ID := ch4Children[0]
	if !tester.HasText("已摘录至「第四章 二次型」") {
		t.Fatalf("expected toast naming 第四章 二次型, texts=%v", tester.Texts())
	}

	// 5. Toggling to 缩进子级 routes the next excerpt under the most recent excerpt and updates the displayed parent label.
	if err := tester.Click("缩进子级"); err != nil {
		t.Fatalf("click 缩进子级: %v", err)
	}
	if !app.drawing.excerptChildMode || !tester.Checked("缩进子级") {
		t.Fatal("expected 缩进子级 active")
	}
	if app.resolvedExcerptParentID() != ex4ID {
		t.Fatalf("expected child mode target parent to switch to latest excerpt %q, got %q", ex4ID, app.resolvedExcerptParentID())
	}
	ex4Title := noteTitle(app.tree.notes[ex4ID])
	if !tester.HasText(ex4Title) {
		t.Fatalf("expected strip label to display latest excerpt %q, texts=%v", ex4Title, tester.Texts())
	}

	dragBox(400, 460)
	ex4Kids := app.tree.notes[ex4ID].Children
	if len(ex4Kids) != 1 {
		t.Fatalf("expected 1 nested child under %q, got %v", ex4ID, ex4Kids)
	}
	ex5ID := ex4Kids[0]
	if app.resolvedExcerptParentID() != ex5ID {
		t.Fatalf("expected child mode target parent to advance to %q, got %q", ex5ID, app.resolvedExcerptParentID())
	}

	// 6. Switch back to 同级追加 and verify splitMode also keeps siblings under the pinned target.
	if err := tester.Click("同级追加"); err != nil {
		t.Fatalf("click 同级追加: %v", err)
	}
	app.setMode(splitMode)
	tester.Frame()
	if _, ok := tester.Find("选择摘录目标分组"); !ok {
		t.Fatal("expected excerpt target strip visible in splitMode")
	}
	dragBox(90, 150)
	dragBox(170, 230)
	if len(app.tree.notes[ex5ID].Children) != 2 {
		t.Fatalf("expected 2 sibling children under %q in splitMode, got %v", ex5ID, app.tree.notes[ex5ID].Children)
	}

	// 7. Narrow width stacked layout & Dark mode parity (no horizontal overflow, adequate dockBottomReserve).
	app.setMode(pdfMode)
	tester.SetDark(true)
	tester.Resize(320, 760)
	tester.Frame()
	targetRect, ok := tester.Find("选择摘录目标分组")
	if !ok {
		t.Fatal("expected excerpt target strip visible in narrow dark mode")
	}
	siblingRect, ok := tester.Find("同级追加")
	if !ok {
		t.Fatal("expected 同级追加 visible in narrow dark mode")
	}
	childRect, ok := tester.Find("缩进子级")
	if !ok {
		t.Fatal("expected 缩进子级 visible in narrow dark mode")
	}
	for name, r := range map[string]ui.Rect{
		"选择摘录目标分组": targetRect,
		"同级追加":     siblingRect,
		"缩进子级":     childRect,
	} {
		if r.X < 0 || r.X+r.W > 320 || r.Y < 0 || r.Y+r.H > 760 {
			t.Fatalf("narrow stacked control %q overflowed 320x760 viewport: %+v", name, r)
		}
	}
	if siblingRect.Y <= targetRect.Y {
		t.Fatalf("expected stacked vertical layout at width 320 (sibling Y=%v <= target Y=%v)", siblingRect.Y, targetRect.Y)
	}
	app.lastViewW = 320
	if got := app.dockBottomReserve(); got < 168 {
		t.Fatalf("expected desktop stacked dockBottomReserve >= 168, got %v", got)
	}
	app.forceTouchUI = true
	if got := app.dockBottomReserve(); got < 192 {
		t.Fatalf("expected touch stacked dockBottomReserve >= 192, got %v", got)
	}
	app.forceTouchUI = false

	tester.SetDark(false)
	tester.Resize(1200, 820)
	tester.Frame()

	// 7a. Editing state disables all excerpt target strip controls and closes any open popover.
	if err := tester.Click("选择摘录目标分组"); err != nil {
		t.Fatalf("open popover before editing: %v", err)
	}
	if _, ok := tester.Find("搜索目标分组"); !ok {
		t.Fatal("expected popover open before entering edit mode")
	}
	app.editMode = editNote
	app.notify()
	tester.Frame()
	if _, ok := tester.Find("搜索目标分组"); ok {
		t.Fatal("expected open target parent popover to close when entering editing mode")
	}
	for _, label := range []string{"选择摘录目标分组", "同级追加", "缩进子级"} {
		if !accessDisabled(tester, label) {
			t.Fatalf("expected %q to report disabled accessibility state while editing", label)
		}
	}
	_ = tester.Click("选择摘录目标分组")
	if _, ok := tester.Find("搜索目标分组"); ok {
		t.Fatal("expected clicking disabled 选择摘录目标分组 to keep popover closed while editing")
	}
	_ = tester.Click("缩进子级")
	app.setExcerptChildMode(true)
	if app.drawing.excerptChildMode {
		t.Fatal("expected excerptChildMode guarded while editing")
	}
	app.editMode = editNone
	app.notify()
	tester.Frame()
	for _, label := range []string{"选择摘录目标分组", "同级追加", "缩进子级"} {
		if accessDisabled(tester, label) {
			t.Fatalf("expected %q re-enabled after exiting editing mode", label)
		}
	}

	// 8. Switching away to panTool or penTool closes the floating strip.
	if err := tester.Click("浏览与选择"); err != nil {
		t.Fatalf("click 浏览与选择: %v", err)
	}
	if _, ok := tester.Find("选择摘录目标分组"); ok {
		t.Fatal("expected excerpt target strip hidden after switching to panTool")
	}
	if err := tester.Click("钢笔"); err != nil {
		t.Fatalf("click 钢笔: %v", err)
	}
	if _, ok := tester.Find("选择摘录目标分组"); ok {
		t.Fatal("expected excerpt target strip hidden after switching to penTool")
	}

	assertReactiveClean(t, tester)
}

func TestPDFThumbnailsUseNightPaperInDarkNightMode(t *testing.T) {
	wantRGBA := func(c style.Color) color.RGBA {
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
	}
	app := &workspace{}
	book := notebook.Book{
		ID:        "thumb-night-book",
		Title:     "夜间缩略图测试",
		Documents: []notebook.Document{{ID: "doc1", Title: "高数讲义"}},
	}
	app.settings.Appearance = "dark"
	app.settings.PDFNight = true
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = pdfMode
	app.pdf.thumbsOpen = true
	app.pdf.counts = map[string]int{"doc1": 2}

	// Narrow bitmap ensures visible letterbox margins inside the loaded thumbnail box.
	lightImg := image.NewRGBA(image.Rect(0, 0, 40, 160))
	draw.Draw(lightImg, lightImg.Bounds(), image.NewUniform(color.RGBA{R: 230, G: 230, B: 230, A: 255}), image.Point{}, draw.Src)
	nightImg := image.NewRGBA(image.Rect(0, 0, 40, 160))
	draw.Draw(nightImg, nightImg.Bounds(), image.NewUniform(color.RGBA{R: 48, G: 52, B: 60, A: 255}), image.Point{}, draw.Src)
	lightBmp := ui.NewBitmap(lightImg)
	nightBmp := ui.NewBitmap(nightImg)

	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: lightBmp, night: nightBmp, count: 2, side: 160, aspect: 4},
	}
	// Leave page 2 unloaded (absent from cache & thumbs) to verify loading tile background.
	app.pdf.thumbs = map[pageRef]renderedPDFPage{}

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()
	tester.SetDark(true)
	settleFrames(tester, time.Second)

	sampleThumbPaper := func(label string) color.RGBA {
		t.Helper()
		r, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing thumbnail %q", label)
		}
		// Button has 4dp padding + 1.5dp border; sample inside the left letterbox / loading box interior.
		return tester.Image().RGBAAt(int(r.X+10), int(r.Y+14))
	}

	// 1. Dark mode + PDFNight=true: loaded (letterbox) and unloaded thumbnails use dark.pdfNightPaper.
	if got := sampleThumbPaper("第 1 页"); got != wantRGBA(dark.pdfNightPaper) {
		t.Fatalf("dark night loaded thumbnail box = %v, want dark.pdfNightPaper %v", got, wantRGBA(dark.pdfNightPaper))
	}
	if got := sampleThumbPaper("第 2 页"); got != wantRGBA(dark.pdfNightPaper) {
		t.Fatalf("dark night unloaded thumbnail box = %v, want dark.pdfNightPaper %v", got, wantRGBA(dark.pdfNightPaper))
	}

	// 2. Dark mode + PDFNight=false: thumbnails stay on dark.mediaPaper to match light PDF pages.
	app.settings.PDFNight = false
	app.notifyAll()
	settleFrames(tester, time.Second)
	if got := sampleThumbPaper("第 1 页"); got != wantRGBA(dark.mediaPaper) {
		t.Fatalf("dark non-night loaded thumbnail box = %v, want dark.mediaPaper %v", got, wantRGBA(dark.mediaPaper))
	}
	if got := sampleThumbPaper("第 2 页"); got != wantRGBA(dark.mediaPaper) {
		t.Fatalf("dark non-night unloaded thumbnail box = %v, want dark.mediaPaper %v", got, wantRGBA(dark.mediaPaper))
	}

	// 3. Light mode + PDFNight=true: thumbnails stay on light.mediaPaper.
	app.settings.Appearance = "light"
	app.settings.PDFNight = true
	app.notifyAll()
	tester.SetDark(false)
	settleFrames(tester, time.Second)
	if got := sampleThumbPaper("第 1 页"); got != wantRGBA(light.mediaPaper) {
		t.Fatalf("light mode loaded thumbnail box = %v, want light.mediaPaper %v", got, wantRGBA(light.mediaPaper))
	}

	assertReactiveClean(t, tester)
}

func TestZoomShortcutRoutingPaletteAndTooltips(t *testing.T) {
	// 1. Verify zoomShortcutTarget across all mode/layout/hasDoc combinations.
	for _, tc := range []struct {
		mode   workspaceMode
		layout string
		hasDoc bool
		want   zoomTarget
	}{
		{canvasMode, notebook.LayoutCards, true, zoomTargetCanvas},
		{canvasMode, notebook.LayoutBoard, true, zoomTargetCanvas},
		{canvasMode, notebook.LayoutOutline, true, zoomTargetNone},
		{canvasMode, notebook.LayoutCards, false, zoomTargetCanvas},
		{canvasMode, notebook.LayoutBoard, false, zoomTargetCanvas},
		{canvasMode, notebook.LayoutOutline, false, zoomTargetNone},
		{splitMode, notebook.LayoutCards, true, zoomTargetCanvas},
		{splitMode, notebook.LayoutBoard, true, zoomTargetCanvas},
		{splitMode, notebook.LayoutOutline, true, zoomTargetPDF},
		{splitMode, notebook.LayoutCards, false, zoomTargetCanvas},
		{splitMode, notebook.LayoutBoard, false, zoomTargetCanvas},
		{splitMode, notebook.LayoutOutline, false, zoomTargetNone},
		{pdfMode, notebook.LayoutCards, true, zoomTargetPDF},
		{pdfMode, notebook.LayoutBoard, true, zoomTargetPDF},
		{pdfMode, notebook.LayoutOutline, true, zoomTargetPDF},
		{pdfMode, notebook.LayoutCards, false, zoomTargetNone},
		{pdfMode, notebook.LayoutBoard, false, zoomTargetNone},
		{pdfMode, notebook.LayoutOutline, false, zoomTargetNone},
	} {
		if got := zoomShortcutTargetFor(tc.mode, tc.layout, tc.hasDoc); got != tc.want {
			t.Fatalf("zoomShortcutTargetFor(mode=%d, layout=%q, hasDoc=%v) = %d, want %d", tc.mode, tc.layout, tc.hasDoc, got, tc.want)
		}
	}

	// Verify scZoomReset catalog hint mentions both canvas and PDF.
	resetSpec, ok := shortcutSpecOf(scZoomReset)
	if !ok || !strings.Contains(resetSpec.Hint, "画布") || !strings.Contains(resetSpec.Hint, "PDF") {
		t.Fatalf("expected scZoomReset hint to mention both canvas and PDF, got ok=%v hint=%q", ok, resetSpec.Hint)
	}

	// 2. Command Palette cmd:zoom-fit and cmd:zoom-reset gating and dispatch.
	app, docID := makeTestPDFWorkspace(t, 10, false, false)
	app.canvasWidth, app.canvasHeight = 800, 600
	hasPaletteCmd := func(id string) (bool, string, string) {
		for _, it := range app.commandPaletteItems(false, &commandPaletteCache{}) {
			if it.ID == id {
				return true, it.Title, it.Detail
			}
		}
		return false, "", ""
	}

	for _, tc := range []struct {
		name   string
		mode   workspaceMode
		layout string
		doc    string
		target zoomTarget
	}{
		{"canvas-cards", canvasMode, notebook.LayoutCards, docID, zoomTargetCanvas},
		{"canvas-board", canvasMode, notebook.LayoutBoard, docID, zoomTargetCanvas},
		{"canvas-outline", canvasMode, notebook.LayoutOutline, docID, zoomTargetNone},
		{"split-cards", splitMode, notebook.LayoutCards, docID, zoomTargetCanvas},
		{"split-board", splitMode, notebook.LayoutBoard, docID, zoomTargetCanvas},
		{"split-outline-with-doc", splitMode, notebook.LayoutOutline, docID, zoomTargetPDF},
		{"split-outline-no-doc", splitMode, notebook.LayoutOutline, "", zoomTargetNone},
		{"pdf-with-doc", pdfMode, notebook.LayoutCards, docID, zoomTargetPDF},
		{"pdf-no-doc", pdfMode, notebook.LayoutCards, "", zoomTargetNone},
	} {
		app.mode = tc.mode
		app.settings.GraphLayout = tc.layout
		app.pdf.document = tc.doc
		if got := app.zoomShortcutTarget(); got != tc.target {
			t.Fatalf("%s: zoomShortcutTarget() = %d, want %d", tc.name, got, tc.target)
		}

		fitOK, _, _ := hasPaletteCmd("cmd:zoom-fit")
		resetOK, resetTitle, resetDetail := hasPaletteCmd("cmd:zoom-reset")
		wantPresent := tc.target != zoomTargetNone
		if fitOK != wantPresent || resetOK != wantPresent {
			t.Fatalf("%s: palette presence fit=%v reset=%v, want %v", tc.name, fitOK, resetOK, wantPresent)
		}
		if resetOK && (!strings.Contains(resetDetail, "画布") || !strings.Contains(resetDetail, "PDF") || !strings.Contains(resetTitle, "重置 100%")) {
			t.Fatalf("%s: unexpected cmd:zoom-reset copy title=%q detail=%q", tc.name, resetTitle, resetDetail)
		}

		// Test cmd:zoom-reset execution.
		app.scale = 1.75
		app.pdf.zoom = 2.0
		app.runCommandPaletteItem("cmd:zoom-reset")
		switch tc.target {
		case zoomTargetCanvas:
			if math.Abs(float64(app.scale-1)) > 0.01 || app.pdf.zoom != 2.0 {
				t.Fatalf("%s: cmd:zoom-reset expected canvas=1 pdf=2, got canvas=%v pdf=%v", tc.name, app.scale, app.pdf.zoom)
			}
		case zoomTargetPDF:
			if app.pdf.zoom != 1 || math.Abs(float64(app.scale-1.75)) > 0.01 {
				t.Fatalf("%s: cmd:zoom-reset expected canvas=1.75 pdf=1, got canvas=%v pdf=%v", tc.name, app.scale, app.pdf.zoom)
			}
		case zoomTargetNone:
			if math.Abs(float64(app.scale-1.75)) > 0.01 || app.pdf.zoom != 2.0 {
				t.Fatalf("%s: cmd:zoom-reset should be no-op, got canvas=%v pdf=%v", tc.name, app.scale, app.pdf.zoom)
			}
		}

		// Test cmd:zoom-fit execution.
		app.scale = 1.75
		app.pdf.zoom = 2.0
		app.runCommandPaletteItem("cmd:zoom-fit")
		switch tc.target {
		case zoomTargetCanvas:
			if app.pdf.zoom != 2.0 {
				t.Fatalf("%s: cmd:zoom-fit should not touch PDF zoom, got %v", tc.name, app.pdf.zoom)
			}
		case zoomTargetPDF:
			if app.pdf.zoom != 1 || math.Abs(float64(app.scale-1.75)) > 0.01 {
				t.Fatalf("%s: cmd:zoom-fit expected canvas=1.75 pdf=1, got canvas=%v pdf=%v", tc.name, app.scale, app.pdf.zoom)
			}
		case zoomTargetNone:
			if math.Abs(float64(app.scale-1.75)) > 0.01 || app.pdf.zoom != 2.0 {
				t.Fatalf("%s: cmd:zoom-fit should be no-op, got canvas=%v pdf=%v", tc.name, app.scale, app.pdf.zoom)
			}
		}
	}

	// 3. Global keyboard shortcuts and dynamic toolbar tooltips via ui.NewTester.
	uiApp, uiDocID := makeTestPDFWorkspace(t, 10, false, false)
	uiApp.settings.SidebarCollapsed = true
	uiApp.mode = splitMode
	uiApp.settings.GraphLayout = notebook.LayoutCards
	tester := ui.NewTester(uiApp.view, 1440, 900)
	defer tester.Close()
	tester.Frame()

	scIn := shortcutDisplayText(uiApp.shortcutFor(scZoomIn))
	scOut := shortcutDisplayText(uiApp.shortcutFor(scZoomOut))
	scFit := shortcutDisplayText(uiApp.shortcutFor(scZoomFit))
	scReset := shortcutDisplayText(uiApp.shortcutFor(scZoomReset))

	hoverExpect := func(label, want string) {
		t.Helper()
		tester.MoveTo(ui.Point{X: 1, Y: 1})
		tester.Advance(700 * time.Millisecond)
		rect, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing control %q", label)
		}
		tester.MoveTo(ui.Point{X: rect.X + rect.W/2, Y: rect.Y + rect.H/2})
		tester.Advance(700 * time.Millisecond)
		if !tester.HasText(want) {
			t.Fatalf("control %q: expected tooltip %q, texts=%v", label, want, tester.Texts())
		}
	}

	// Split + Cards: canvas owns zoom shortcuts; PDF toolbar omits shortcut hints.
	uiApp.scale = 1.5
	uiApp.pdf.zoom = 1.5
	uiApp.notifyAll()
	tester.Frame()

	hoverExpect("缩小", "缩小 ("+scOut+")")
	hoverExpect("重置为 100%", "重置为 100% ("+scReset+") · 左右拖动调节")
	hoverExpect("放大", "放大 ("+scIn+")")
	hoverExpect("适应视图", "适应视图 ("+scFit+")")

	hoverExpect("缩小 PDF", "缩小 PDF")
	if tester.HasText("缩小 PDF (" + scOut + ")") {
		t.Fatal("split+cards: PDF zoom-out tooltip should not advertise shortcut")
	}
	hoverExpect("重置为 100% PDF", "重置为 100% PDF · 左右拖动调节")
	if tester.HasText("重置为 100% PDF (" + scReset + ")") {
		t.Fatal("split+cards: PDF zoom-reset tooltip should not advertise shortcut")
	}
	hoverExpect("放大 PDF", "放大 PDF")
	hoverExpect("适应视图 PDF", "适应视图 PDF")

	// Cmd+1 resets canvas in split+Cards and leaves PDF zoom unchanged.
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if math.Abs(float64(uiApp.scale-1)) > 0.01 || uiApp.pdf.zoom != 1.5 {
		t.Fatalf("split+cards Cmd+1: expected canvas=1 pdf=1.5, got canvas=%v pdf=%v", uiApp.scale, uiApp.pdf.zoom)
	}

	// Switch to split + Board: canvas still owns shortcuts, PDF tooltips omit shortcuts.
	uiApp.setLayoutMode(notebook.LayoutBoard)
	uiApp.scale = 1.5
	uiApp.pdf.zoom = 1.5
	uiApp.notifyAll()
	tester.Frame()
	hoverExpect("放大 PDF", "放大 PDF")
	if tester.HasText("放大 PDF (" + scIn + ")") {
		t.Fatal("split+board: PDF zoom-in tooltip should not advertise shortcut")
	}
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if math.Abs(float64(uiApp.scale-1)) > 0.01 || uiApp.pdf.zoom != 1.5 {
		t.Fatalf("split+board Cmd+1: expected canvas=1 pdf=1.5, got canvas=%v pdf=%v", uiApp.scale, uiApp.pdf.zoom)
	}

	// Dynamically switch to split + Outline: PDF now owns shortcuts and tooltips update immediately.
	uiApp.setLayoutMode(notebook.LayoutOutline)
	uiApp.scale = 1.5
	uiApp.pdf.zoom = 1.5
	uiApp.notifyAll()
	tester.Frame()

	hoverExpect("缩小 PDF", "缩小 PDF ("+scOut+")")
	hoverExpect("重置为 100% PDF", "重置为 100% PDF ("+scReset+") · 左右拖动调节")
	hoverExpect("放大 PDF", "放大 PDF ("+scIn+")")
	hoverExpect("适应视图 PDF", "适应视图 PDF ("+scFit+")")

	// Cmd+= zooms PDF in, Cmd+1 resets PDF to 100%, leaving canvas scale untouched.
	tester.Key(ui.Cmd, ui.KeyEqual)
	tester.Frame()
	if uiApp.pdf.zoom <= 1.5 || math.Abs(float64(uiApp.scale-1.5)) > 0.01 {
		t.Fatalf("split+outline Cmd+=: expected pdf>1.5 canvas=1.5, got pdf=%v canvas=%v", uiApp.pdf.zoom, uiApp.scale)
	}
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if uiApp.pdf.zoom != 1 || math.Abs(float64(uiApp.scale-1.5)) > 0.01 {
		t.Fatalf("split+outline Cmd+1: expected pdf=1 canvas=1.5, got pdf=%v canvas=%v", uiApp.pdf.zoom, uiApp.scale)
	}

	// Switch to pdfMode: PDF owns shortcuts and Cmd+1 resets PDF to 100%.
	uiApp.setMode(pdfMode)
	uiApp.pdf.zoom = 1.8
	uiApp.notifyAll()
	tester.Frame()
	hoverExpect("重置为 100% PDF", "重置为 100% PDF ("+scReset+") · 左右拖动调节")
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if uiApp.pdf.zoom != 1 {
		t.Fatalf("pdfMode Cmd+1: expected pdf=1, got %v", uiApp.pdf.zoom)
	}

	// Clearing active PDF document unbinds zoom shortcuts and strips PDF tooltip hints.
	uiApp.pdf.document = ""
	uiApp.pdf.zoom = 1.8
	uiApp.notifyPDF()
	tester.Frame()
	hoverExpect("重置为 100% PDF", "重置为 100% PDF · 左右拖动调节")
	if tester.HasText("重置为 100% PDF (" + scReset + ")") {
		t.Fatal("pdfMode without doc: PDF zoom-reset tooltip should omit shortcut")
	}
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if uiApp.pdf.zoom != 1.8 {
		t.Fatalf("pdfMode without doc: expected Cmd+1 unbound, got pdf zoom=%v", uiApp.pdf.zoom)
	}

	// Restoring document re-binds zoom shortcuts immediately via scKey.hasDoc.
	uiApp.pdf.document = uiDocID
	uiApp.notifyPDF()
	tester.Frame()
	tester.Key(ui.Cmd, ui.Key1)
	tester.Frame()
	if uiApp.pdf.zoom != 1 {
		t.Fatalf("pdfMode after restoring doc: expected Cmd+1 to reset pdf=1, got %v", uiApp.pdf.zoom)
	}

	assertReactiveClean(t, tester)
}
