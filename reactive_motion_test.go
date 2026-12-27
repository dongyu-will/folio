package main

import (
	"image"
	"math"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func TestOverlayPositionMathParity(t *testing.T) {
	// Reference formulas matching the pre-refactor static calculations in
	// cardActionBar and lassoMenu.
	refCardActionBar := func(box ui.Rect, width, height float32, touch, hasNote, showRehide, dockOrSplit bool) (float32, float32) {
		compact := width < 380
		barH, estW := float32(34), float32(266)
		if touch {
			barH, estW = 42, 316
		}
		if compact {
			estW = min(estW, max(120, width-24))
		}
		if !hasNote {
			estW = min(132, max(108, width-24))
		} else if showRehide {
			if touch {
				estW += 96
			} else {
				estW += 78
			}
			if compact {
				estW = min(estW, max(120, width-24))
			}
		}
		bottomSafe := float32(12)
		if dockOrSplit {
			bottomSafe = 78
		}
		barX := clamp(box.X+(box.W-estW)/2, 12, max(12, width-estW-12))
		barY := box.Y - (barH + 8)
		if barY < 10 {
			barY = clamp(box.Y+box.H+8, 12, max(12, height-barH-bottomSafe))
		}
		return barX, barY
	}

	cardCases := []struct {
		name        string
		box         ui.Rect
		w, h        float32
		touch       bool
		hasNote     bool
		showRehide  bool
		dockOrSplit bool
	}{
		{"desktop centered above", ui.Rect{X: 400, Y: 240, W: 220, H: 90}, 1000, 700, false, true, false, false},
		{"desktop top-edge flip", ui.Rect{X: 300, Y: 20, W: 200, H: 80}, 1000, 700, false, true, false, false},
		{"desktop top-edge flip near bottom with dock", ui.Rect{X: 300, Y: 20, W: 200, H: 660}, 1000, 700, false, true, false, true},
		{"desktop left clamp", ui.Rect{X: -40, Y: 200, W: 100, H: 80}, 1000, 700, false, true, false, false},
		{"desktop right clamp", ui.Rect{X: 950, Y: 200, W: 100, H: 80}, 1000, 700, false, true, false, false},
		{"desktop recite rehide", ui.Rect{X: 400, Y: 240, W: 220, H: 90}, 1000, 700, false, true, true, false},
		{"desktop empty note", ui.Rect{X: 400, Y: 240, W: 220, H: 90}, 1000, 700, false, false, false, false},
		{"narrow viewport compact", ui.Rect{X: 120, Y: 180, W: 140, H: 70}, 320, 600, false, true, true, true},
		{"touch top-edge flip", ui.Rect{X: 180, Y: 30, W: 200, H: 100}, 800, 600, true, true, true, true},
		{"touch narrow clamp", ui.Rect{X: 250, Y: 200, W: 140, H: 90}, 340, 600, true, true, false, false},
	}
	for _, tc := range cardCases {
		gotX, gotY := calcCardActionBarPos(tc.box, tc.w, tc.h, tc.touch, tc.hasNote, tc.showRehide, tc.dockOrSplit)
		wantX, wantY := refCardActionBar(tc.box, tc.w, tc.h, tc.touch, tc.hasNote, tc.showRehide, tc.dockOrSplit)
		if gotX != wantX || gotY != wantY {
			t.Errorf("cardActionBar[%s]: got (%g, %g), want (%g, %g)", tc.name, gotX, gotY, wantX, wantY)
		}
	}
	// Explicitly assert top-edge flip places bar below card (box.Y + box.H + 8).
	_, flippedY := calcCardActionBarPos(ui.Rect{X: 300, Y: 20, W: 200, H: 80}, 1000, 700, false, true, false, false)
	if flippedY != 108 {
		t.Fatalf("expected top-edge flip barY=108, got %g", flippedY)
	}

	refLassoMenu := func(b ui.Rect, camX, camY, camScale, width, height float32, touch bool) (float32, float32) {
		barH, menuW := float32(32), float32(180)
		if touch {
			barH, menuW = 42, 224
		}
		x := clamp(camX+(b.X+b.W/2)*camScale-menuW/2, 4, max(4, width-menuW-4))
		y := clamp(camY+b.Y*camScale-(barH+6), 4, max(4, height-barH-4))
		return x, y
	}

	lassoCases := []struct {
		name              string
		bounds            ui.Rect
		camX, camY, scale float32
		w, h              float32
		touch             bool
	}{
		{"desktop centered", ui.Rect{X: 100, Y: 120, W: 80, H: 60}, 200, 150, 1.0, 1000, 700, false},
		{"desktop zoomed top-left clamp", ui.Rect{X: 10, Y: 10, W: 40, H: 40}, -50, -30, 1.5, 1000, 700, false},
		{"desktop narrow right-bottom clamp", ui.Rect{X: 500, Y: 800, W: 60, H: 50}, 100, 100, 1.0, 260, 400, false},
		{"touch centered", ui.Rect{X: 120, Y: 200, W: 90, H: 70}, 100, 80, 0.85, 900, 700, true},
		{"touch narrow clamp", ui.Rect{X: 200, Y: 20, W: 50, H: 50}, 50, -10, 1.0, 240, 500, true},
	}
	for _, tc := range lassoCases {
		gotX, gotY := calcLassoMenuPos(tc.bounds, tc.camX, tc.camY, tc.scale, tc.w, tc.h, tc.touch)
		wantX, wantY := refLassoMenu(tc.bounds, tc.camX, tc.camY, tc.scale, tc.w, tc.h, tc.touch)
		if gotX != wantX || gotY != wantY {
			t.Errorf("lassoMenu[%s]: got (%g, %g), want (%g, %g)", tc.name, gotX, gotY, wantX, wantY)
		}
	}
}

func assertReactiveHygiene(t *testing.T, label string, tester *ui.Tester) {
	t.Helper()
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("%s: untracked reads: %v", label, u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("%s: owned writes: %v", label, ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("%s: static effects: %v", label, se)
	}
}

func TestCardActionBarZeroRebuildsAcrossPanFrames(t *testing.T) {
	book := notebook.Book{
		ID:    "pan-overlay-book",
		Title: "Overlay Pan Test",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "Root Card", Body: "Body text", Children: []string{"n2"}},
			{ID: "n2", Title: "Child Card", Body: "More text"},
		},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.replaceExpanded(map[string]bool{"n1": true})

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	app.selectGraphNodeAt("n1", app.tree.trail("n1"), time.Now())
	app.cancelCameraAnim()
	tester.Frame()

	if app.cardActionBarMounts == 0 {
		t.Fatal("expected cardActionBar to mount after selecting card")
	}
	barBefore, ok := tester.Find("查看笔记详情")
	if !ok {
		t.Fatal("expected cardActionBar button to be visible after selecting card")
	}

	mountsBefore := app.cardActionBarMounts
	basePanX, basePanY := app.panX, app.panY
	for i := 1; i <= 10; i++ {
		app.panX = basePanX + float32(i)*8
		app.panY = basePanY + float32(i)*4
		app.notifyCanvas()
		tester.Frame()
	}

	if app.cardActionBarMounts != mountsBefore {
		t.Fatalf("expected 0 cardActionBar rebuilds across 10 pan frames, got %d", app.cardActionBarMounts-mountsBefore)
	}
	barAfter, ok := tester.Find("查看笔记详情")
	if !ok {
		t.Fatal("expected cardActionBar button to remain visible after pan")
	}
	if math.Abs(float64(barAfter.X-barBefore.X)) < 10 {
		t.Fatalf("expected cardActionBar to move with pan: beforeX=%g afterX=%g", barBefore.X, barAfter.X)
	}
	assertReactiveHygiene(t, "cardActionBar pan", tester)
}

func TestLassoMenuZeroRebuildsAcrossPanFrames(t *testing.T) {
	book := notebook.Book{
		ID:    "lasso-overlay-book",
		Title: "Lasso Pan Test",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "Root Card", Body: "Body text"},
		},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.drawing.data.Ink = []inkStroke{{
		Color: penColors[0],
		Width: 3,
		Points: []inkPoint{
			{X: 120, Y: 140},
			{X: 200, Y: 180},
		},
	}}
	app.drawing.selected = []int{0}
	app.drawing.lasso = []inkPoint{
		{X: 100, Y: 120},
		{X: 220, Y: 120},
		{X: 220, Y: 200},
		{X: 100, Y: 200},
	}

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	if app.lassoMenuMounts == 0 {
		t.Fatal("expected lassoMenu to mount with active lasso selection")
	}
	delBefore, ok := tester.Find("删除")
	if !ok {
		t.Fatal("expected lassoMenu delete button to be visible")
	}

	mountsBefore := app.lassoMenuMounts
	basePanX, basePanY := app.panX, app.panY
	for i := 1; i <= 10; i++ {
		app.panX = basePanX + float32(i)*7
		app.panY = basePanY + float32(i)*3
		app.notifyCanvas()
		tester.Frame()
	}

	if app.lassoMenuMounts != mountsBefore {
		t.Fatalf("expected 0 lassoMenu rebuilds across 10 pan frames, got %d", app.lassoMenuMounts-mountsBefore)
	}
	delAfter, ok := tester.Find("删除")
	if !ok {
		t.Fatal("expected lassoMenu delete button to remain visible after pan")
	}
	if math.Abs(float64(delAfter.X-delBefore.X)) < 10 {
		t.Fatalf("expected lassoMenu to move with pan: beforeX=%g afterX=%g", delBefore.X, delAfter.X)
	}
	assertReactiveHygiene(t, "lassoMenu pan", tester)
}

func newTestSplitWorkspace(t *testing.T, layout string) *workspace {
	t.Helper()
	book := notebook.Book{
		ID:    "split-reactive-book",
		Title: "Split Reactive Test",
		Roots: []string{"g1", "g2"},
		Notes: []notebook.Note{
			{ID: "g1", Title: "分组甲", Body: "第一部分内容", Children: []string{"c1"}},
			{ID: "c1", Title: "子项一", Body: "详细推导"},
			{ID: "g2", Title: "分组乙", Body: "第二部分内容"},
		},
		Documents: []notebook.Document{{ID: "doc1", Title: "教材"}},
	}
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = layout
	app.replaceExpanded(map[string]bool{"g1": true})
	pageImg := image.NewRGBA(image.Rect(0, 0, 450, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, count: 2},
	}
	app.setMode(splitMode)
	return app
}

func TestSplitDividerZeroRebuildsGraphAndOutline(t *testing.T) {
	t.Run("horizontal mindmap split", func(t *testing.T) {
		app := newTestSplitWorkspace(t, notebook.LayoutCards)
		tester := ui.NewTester(app.view, 1280, 800)
		tester.Frame()

		if app.graphMounts == 0 {
			t.Fatal("expected graph to mount in split mode")
		}
		grip, ok := tester.Find("Divider")
		if !ok {
			t.Fatal("expected Divider in horizontal split mode")
		}
		gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
		initialW := app.canvasWidth
		mountsBefore := app.graphMounts

		tester.Press(ui.Point{X: gx, Y: gy}, 0)
		tester.Frame()
		for i := 1; i <= 10; i++ {
			tester.MoveTo(ui.Point{X: gx + float32(i)*8, Y: gy})
			tester.Frame()
		}
		tester.Release(ui.Point{X: gx + 80, Y: gy})
		tester.Frame()

		if app.graphMounts != mountsBefore {
			t.Fatalf("expected 0 graph rebuilds across 10 split-divider updates, got %d", app.graphMounts-mountsBefore)
		}
		if math.Abs(float64(app.canvasWidth-initialW)) < 20 {
			t.Fatalf("expected canvasWidth to update with split drag: before=%g after=%g", initialW, app.canvasWidth)
		}
		assertReactiveHygiene(t, "horizontal mindmap split", tester)
	})

	t.Run("vertical mindmap split", func(t *testing.T) {
		app := newTestSplitWorkspace(t, notebook.LayoutCards)
		tester := ui.NewTester(app.view, 420, 800)
		tester.Frame()

		if app.graphMounts == 0 {
			t.Fatal("expected graph to mount in vertical split mode")
		}
		grip, ok := tester.Find("Divider")
		if !ok {
			t.Fatal("expected Divider in vertical split mode")
		}
		gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
		initialH := app.canvasHeight
		mountsBefore := app.graphMounts

		tester.Press(ui.Point{X: gx, Y: gy}, 0)
		tester.Frame()
		for i := 1; i <= 10; i++ {
			tester.MoveTo(ui.Point{X: gx, Y: gy + float32(i)*6})
			tester.Frame()
		}
		tester.Release(ui.Point{X: gx, Y: gy + 60})
		tester.Frame()

		if app.graphMounts != mountsBefore {
			t.Fatalf("expected 0 graph rebuilds across 10 vertical split updates, got %d", app.graphMounts-mountsBefore)
		}
		if math.Abs(float64(app.canvasHeight-initialH)) < 20 {
			t.Fatalf("expected canvasHeight to update with vertical split drag: before=%g after=%g", initialH, app.canvasHeight)
		}
		assertReactiveHygiene(t, "vertical mindmap split", tester)
	})

	t.Run("horizontal outline split", func(t *testing.T) {
		app := newTestSplitWorkspace(t, notebook.LayoutOutline)
		tester := ui.NewTester(app.view, 1280, 800)
		tester.Frame()

		if app.outlineViewMounts == 0 {
			t.Fatal("expected outlineView to mount in split mode")
		}
		grip, ok := tester.Find("Divider")
		if !ok {
			t.Fatal("expected Divider in outline split mode")
		}
		gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
		mountsBefore := app.outlineViewMounts

		tester.Press(ui.Point{X: gx, Y: gy}, 0)
		tester.Frame()
		for i := 1; i <= 10; i++ {
			tester.MoveTo(ui.Point{X: gx + float32(i)*8, Y: gy})
			tester.Frame()
		}
		tester.Release(ui.Point{X: gx + 80, Y: gy})
		tester.Frame()

		if app.outlineViewMounts != mountsBefore {
			t.Fatalf("expected 0 outlineView rebuilds across 10 split-divider updates, got %d", app.outlineViewMounts-mountsBefore)
		}
		if _, ok := tester.Find("大纲笔记列表"); !ok {
			t.Fatal("expected outline-list to remain mounted across split drag")
		}
		assertReactiveHygiene(t, "horizontal outline split", tester)
	})
}
