package main

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestRecognizeShapeBasics(t *testing.T) {
	line := []inkPoint{
		{X: 0, Y: 0, Pressure: 0.5},
		{X: 25, Y: 0.5, Pressure: 0.5},
		{X: 50, Y: -0.5, Pressure: 0.5},
		{X: 80, Y: 0, Pressure: 0.5},
	}
	if got := recognizeShape(line); len(got) != 2 {
		t.Fatalf("expected snapped 2-point line, got %d points", len(got))
	}

	rect := []inkPoint{
		{X: 0, Y: 0, Pressure: 0.4},
		{X: 100, Y: 0, Pressure: 0.4},
		{X: 100, Y: 80, Pressure: 0.4},
		{X: 0, Y: 80, Pressure: 0.4},
		{X: 1, Y: 1, Pressure: 0.4},
	}
	if got := recognizeShape(rect); len(got) != 5 {
		t.Fatalf("expected snapped 5-point rectangle, got %d points", len(got))
	}

	circle := make([]inkPoint, 24)
	for i := range circle {
		ang := 2 * math.Pi * float64(i) / float64(len(circle)-1)
		circle[i] = inkPoint{
			X:        100 + 40*float32(math.Cos(ang)),
			Y:        100 + 40*float32(math.Sin(ang)),
			Pressure: 0.6,
		}
	}
	if got := recognizeShape(circle); len(got) != 65 {
		t.Fatalf("expected snapped 65-point ellipse, got %d points", len(got))
	}
}

func FuzzRecognizeShape(f *testing.F) {
	encode := func(pts []inkPoint) []byte {
		buf := make([]byte, 0, len(pts)*5)
		for _, p := range pts {
			var rec [5]byte
			binary.LittleEndian.PutUint16(rec[0:2], uint16(int16(clamp(p.X, -8000, 8000))))
			binary.LittleEndian.PutUint16(rec[2:4], uint16(int16(clamp(p.Y, -8000, 8000))))
			rec[4] = uint8(clamp(p.Pressure, 0, 1) * 255)
			buf = append(buf, rec[:]...)
		}
		return buf
	}

	f.Add([]byte{})
	f.Add(encode([]inkPoint{{X: 0, Y: 0, Pressure: 0.5}, {X: 40, Y: 0, Pressure: 0.5}, {X: 80, Y: 0, Pressure: 0.5}, {X: 120, Y: 0, Pressure: 0.5}}))
	f.Add(encode([]inkPoint{{X: 0, Y: 0, Pressure: 0.5}, {X: 100, Y: 0, Pressure: 0.5}, {X: 100, Y: 100, Pressure: 0.5}, {X: 0, Y: 100, Pressure: 0.5}, {X: 0, Y: 0, Pressure: 0.5}}))

	f.Fuzz(func(t *testing.T, data []byte) {
		n := min(len(data)/5, 256)
		pts := make([]inkPoint, n)
		for i := range n {
			off := i * 5
			x := float32(int16(binary.LittleEndian.Uint16(data[off : off+2])))
			y := float32(int16(binary.LittleEndian.Uint16(data[off+2 : off+4])))
			p := float32(data[off+4]) / 255.0
			pts[i] = inkPoint{X: x, Y: y, Pressure: p}
		}

		snapped := recognizeShape(pts)
		if snapped == nil {
			return
		}
		if len(snapped) < 2 {
			t.Fatalf("recognizeShape returned %d points (< 2)", len(snapped))
		}
		for i, pt := range snapped {
			if math.IsNaN(float64(pt.X)) || math.IsNaN(float64(pt.Y)) || math.IsInf(float64(pt.X), 0) || math.IsInf(float64(pt.Y), 0) {
				t.Fatalf("snapped point %d has non-finite coordinates: %+v", i, pt)
			}
		}
	})
}

func makeBenchInkDataset() ([]inkStroke, []inkPoint, []inkPoint) {
	const cols, rows = 50, 20
	strokes := make([]inkStroke, 0, cols*rows)
	for r := range rows {
		for c := range cols {
			gx := float32(c) * 100
			gy := float32(r) * 40
			if (r+c)%2 == 0 {
				pts := make([]inkPoint, 50)
				for k := range pts {
					t := float32(k) / 49
					pts[k] = inkPoint{
						X:        gx + 80*t,
						Y:        gy + 4*float32(math.Sin(float64(t)*2*math.Pi)),
						Pressure: 0.3 + 0.5*t,
					}
				}
				strokes = append(strokes, inkStroke{Points: pts, Width: 3.5})
			} else {
				strokes = append(strokes, inkStroke{
					Points: []inkPoint{
						{X: gx, Y: gy, Pressure: 0.4},
						{X: gx + 80, Y: gy, Pressure: 0.8},
					},
					Width: 3.5,
				})
			}
		}
	}

	// 100-point vertical eraser trail cutting through the middle of all 20 strokes in col 0.
	trail := make([]inkPoint, 100)
	for i := range trail {
		t := float32(i) / 99
		trail[i] = inkPoint{X: 40, Y: -10 + t*780, Pressure: 0.5}
	}

	// 120-vertex rectangular lasso enclosing cols 0..4 and rows 0..9 (50 strokes).
	const (
		left   float32 = -10
		right  float32 = 490
		top    float32 = -10
		bottom float32 = 390
	)
	polygon := make([]inkPoint, 0, 120)
	const perEdge = 30
	for i := range perEdge {
		t := float32(i) / perEdge
		polygon = append(polygon, inkPoint{X: left + t*(right-left), Y: top})
	}
	for i := range perEdge {
		t := float32(i) / perEdge
		polygon = append(polygon, inkPoint{X: right, Y: top + t*(bottom-top)})
	}
	for i := range perEdge {
		t := float32(i) / perEdge
		polygon = append(polygon, inkPoint{X: right - t*(right-left), Y: bottom})
	}
	for i := range perEdge {
		t := float32(i) / perEdge
		polygon = append(polygon, inkPoint{X: left, Y: bottom - t*(bottom-top)})
	}
	return strokes, trail, polygon
}

func BenchmarkInkEraseWhole1000Strokes(b *testing.B) {
	strokes, trail, _ := makeBenchInkDataset()
	var cache strokeBoundsCache
	cache.update(strokes)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got, changed := eraseStrokesWithBounds(strokes, cache.boxes, trail, 9, true)
		if !changed || len(got) != 980 {
			b.Fatalf("expected 980 remaining strokes, got %d (changed=%v)", len(got), changed)
		}
	}
}

func BenchmarkInkErasePartial1000Strokes(b *testing.B) {
	strokes, trail, _ := makeBenchInkDataset()
	var cache strokeBoundsCache
	cache.update(strokes)
	var totalSplitPts int
	var splitCount int
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got, changed := eraseStrokesWithBounds(strokes, cache.boxes, trail, 9, false)
		if !changed || len(got) != 1020 {
			b.Fatalf("expected 1020 strokes after splitting 20, got %d (changed=%v)", len(got), changed)
		}
		if splitCount == 0 {
			newPts := 0
			for _, st := range got {
				newPts += len(st.Points)
			}
			untouchedPts := 0
			for i, st := range strokes {
				if i%50 != 0 {
					untouchedPts += len(st.Points)
				}
			}
			totalSplitPts = newPts - untouchedPts
			splitCount = 20
		}
	}
	b.ReportMetric(float64(totalSplitPts)/float64(splitCount), "pts/split-stroke")
}

func BenchmarkInkSelectLasso1000Strokes(b *testing.B) {
	strokes, _, polygon := makeBenchInkDataset()
	app := &workspace{}
	app.drawing.data.Ink = strokes
	app.drawing.canvas.bounds.update(strokes)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		app.drawing.selected = nil
		app.drawing.lasso = nil
		app.selectInk(polygon)
		if len(app.drawing.selected) != 50 {
			b.Fatalf("expected 50 selected strokes, got %d", len(app.drawing.selected))
		}
	}
}

func BenchmarkInkEditLasso1000Strokes(b *testing.B) {
	strokes, _, _ := makeBenchInkDataset()
	selected := make([]int, 300)
	for i := range selected {
		selected[i] = i * 3
	}
	app := &workspace{bookID: "bench"}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		app.drawing.data.Ink = strokes
		app.drawing.selected = selected
		app.drawing.undo = nil
		app.drawing.redo = nil
		app.editLasso("color")
		if len(app.drawing.data.Ink) != len(strokes) {
			b.Fatalf("expected %d strokes, got %d", len(strokes), len(app.drawing.data.Ink))
		}
	}
}

func TestErasePartialSplits2PointLineIntoTwo2PointFragments(t *testing.T) {
	line := inkStroke{
		Width: 4,
		Points: []inkPoint{
			{X: 0, Y: 50, Pressure: 0.2},
			{X: 1000, Y: 50, Pressure: 0.8},
		},
	}
	trail := []inkPoint{{X: 500, Y: 0}, {X: 500, Y: 100}}
	// Effective radius r = 8 + 4/2 = 10 -> erased X in [490, 510].
	got, changed := eraseStrokes([]inkStroke{line}, trail, 8, false)
	if !changed {
		t.Fatal("expected partial erase to modify 2-point line")
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 fragments, got %d: %+v", len(got), got)
	}
	if len(got[0].Points) != 2 || len(got[1].Points) != 2 {
		t.Fatalf("expected two 2-point fragments, got lens %d and %d", len(got[0].Points), len(got[1].Points))
	}
	// Verify exact endpoints and interpolated cut points & pressure.
	if got[0].Points[0] != line.Points[0] {
		t.Fatalf("left start mismatch: got %+v want %+v", got[0].Points[0], line.Points[0])
	}
	if math.Abs(float64(got[0].Points[1].X-490)) > 1e-3 || math.Abs(float64(got[0].Points[1].Y-50)) > 1e-3 {
		t.Fatalf("left cut point mismatch: got %+v", got[0].Points[1])
	}
	wantLeftP := float32(0.2 + 0.49*(0.8-0.2))
	if math.Abs(float64(got[0].Points[1].Pressure-wantLeftP)) > 1e-3 {
		t.Fatalf("left cut pressure mismatch: got %v want %v", got[0].Points[1].Pressure, wantLeftP)
	}
	if math.Abs(float64(got[1].Points[0].X-510)) > 1e-3 || math.Abs(float64(got[1].Points[0].Y-50)) > 1e-3 {
		t.Fatalf("right cut point mismatch: got %+v", got[1].Points[0])
	}
	wantRightP := float32(0.2 + 0.51*(0.8-0.2))
	if math.Abs(float64(got[1].Points[0].Pressure-wantRightP)) > 1e-3 {
		t.Fatalf("right cut pressure mismatch: got %v want %v", got[1].Points[0].Pressure, wantRightP)
	}
	if got[1].Points[1] != line.Points[1] {
		t.Fatalf("right end mismatch: got %+v want %+v", got[1].Points[1], line.Points[1])
	}
}

func TestPartialEraserRepeatedTapNoOpAndUndo(t *testing.T) {
	orig := inkStroke{
		Width: 2,
		Points: []inkPoint{
			{X: 0, Y: 50, Pressure: 1},
			{X: 100, Y: 50, Pressure: 1},
		},
	}
	app := &workspace{bookID: "test-book"}
	app.drawing.tool = partialEraser
	app.drawing.data.Ink = []inkStroke{orig}

	tap := func(at time.Time, p inkPoint) {
		t.Helper()
		press := ui.PointerEvent{Kind: ui.PointerPress, Pointer: ui.PointerPen, Button: 0}
		release := ui.PointerEvent{Kind: ui.PointerRelease, Pointer: ui.PointerPen, Button: 0}
		if !app.inkInput(press, at, "", p, 1, true) {
			t.Fatal("expected pen press to be accepted by partialEraser")
		}
		if !app.inkInput(release, at.Add(16*time.Millisecond), "", p, 1, true) {
			t.Fatal("expected pen release to be accepted by partialEraser")
		}
	}

	base := time.Now()
	center := inkPoint{X: 50, Y: 50, Pressure: 1}
	tap(base, center)

	if len(app.drawing.undo) != 1 {
		t.Fatalf("expected undo depth 1 after first partial erase, got %d", len(app.drawing.undo))
	}
	if len(app.drawing.data.Ink) != 2 {
		t.Fatalf("expected 2 fragments after first tap, got %d: %+v", len(app.drawing.data.Ink), app.drawing.data.Ink)
	}
	afterFirst := slices.Clone(app.drawing.data.Ink)
	revAfterFirst := app.drawing.canvas.bounds.revision

	// Second and third taps at the exact same gap must be no-ops and must not push undo entries.
	tap(base.Add(100*time.Millisecond), center)
	tap(base.Add(200*time.Millisecond), center)

	if len(app.drawing.undo) != 1 {
		t.Fatalf("expected undo depth to remain 1 after repeated taps, got %d", len(app.drawing.undo))
	}
	if !slices.EqualFunc(app.drawing.data.Ink, afterFirst, inkStrokeEqual) {
		t.Fatalf("expected drawing unchanged after repeated taps: got %+v want %+v", app.drawing.data.Ink, afterFirst)
	}
	// Cached bounds should have been updated once for the 2 fragments and reused on the third tap.
	if len(app.drawing.canvas.bounds.boxes) != 2 {
		t.Fatalf("expected 2 cached bounds boxes, got %d", len(app.drawing.canvas.bounds.boxes))
	}
	if app.drawing.canvas.bounds.revision > revAfterFirst+1 {
		t.Fatalf("expected cached bounds to be reused across no-op taps: rev=%d afterFirst=%d", app.drawing.canvas.bounds.revision, revAfterFirst)
	}

	// One undo must restore the original line.
	app.stepDrawing(true)
	if len(app.drawing.undo) != 0 {
		t.Fatalf("expected undo depth 0 after one undo, got %d", len(app.drawing.undo))
	}
	if len(app.drawing.data.Ink) != 1 || !inkStrokeEqual(app.drawing.data.Ink[0], orig) {
		t.Fatalf("expected original line restored after one undo: got %+v want %+v", app.drawing.data.Ink, orig)
	}
}

func TestPartialEraserTangentAndRepeatedCuts(t *testing.T) {
	// 1. Exact interior tangent on horizontal line: radius 9 + width 2/2 = 10, center (50, 60) touches (50, 50).
	horiz := inkStroke{Width: 2, Points: []inkPoint{{X: 0, Y: 50, Pressure: 1}, {X: 100, Y: 50, Pressure: 1}}}
	if got, changed := eraseStrokes([]inkStroke{horiz}, []inkPoint{{X: 50, Y: 60}}, 9, false); changed || len(got) != 1 || !inkStrokeEqual(got[0], horiz) {
		t.Fatalf("interior horizontal tangent should be a no-op: changed=%v got=%+v", changed, got)
	}
	// Whole-stroke eraser still treats exact tangent (dist == r) as a hit.
	if got, changed := eraseStrokes([]inkStroke{horiz}, []inkPoint{{X: 50, Y: 60}}, 9, true); !changed || len(got) != 0 {
		t.Fatalf("whole-stroke eraser should still erase on exact tangent: changed=%v got=%+v", changed, got)
	}

	// 2. Exact diagonal tangent (3-4-5 right triangle): (0,0)->(60,80), midpoint (30,40), center (22,46) at distance 10.
	diagTangent := inkStroke{Width: 2, Points: []inkPoint{{X: 0, Y: 0, Pressure: 0.4}, {X: 60, Y: 80, Pressure: 0.8}}}
	if got, changed := eraseStrokes([]inkStroke{diagTangent}, []inkPoint{{X: 22, Y: 46}}, 9, false); changed || len(got) != 1 || !inkStrokeEqual(got[0], diagTangent) {
		t.Fatalf("interior diagonal tangent should be a no-op: changed=%v got=%+v", changed, got)
	}

	// 3. Exact vertex tangent on multi-segment polyline: shared vertex (40,50) at distance 10 from (50,50).
	corner := inkStroke{Width: 2, Points: []inkPoint{{X: 0, Y: 50, Pressure: 1}, {X: 40, Y: 50, Pressure: 1}, {X: 40, Y: 100, Pressure: 1}}}
	if got, changed := eraseStrokes([]inkStroke{corner}, []inkPoint{{X: 50, Y: 50}}, 9, false); changed || len(got) != 1 || !inkStrokeEqual(got[0], corner) {
		t.Fatalf("vertex tangent should be a no-op: changed=%v got=%+v", changed, got)
	}

	// 4. Repeated identical cuts on a diagonal stroke with offset coordinates and varying pressure.
	diag := inkStroke{
		Width: 2,
		Points: []inkPoint{
			{X: 1000, Y: 1000, Pressure: 0.2},
			{X: 1050, Y: 1036.5, Pressure: 0.8},
		},
	}
	tapPt := []inkPoint{{X: 1025, Y: 1018.25}}
	cut1, changed := eraseStrokes([]inkStroke{diag}, tapPt, 9, false)
	if !changed || len(cut1) != 2 {
		t.Fatalf("expected first diagonal cut to split into 2 fragments, changed=%v got=%+v", changed, cut1)
	}
	if cut1[0].Points[1].Pressure <= 0.2 || cut1[0].Points[1].Pressure >= 0.8 ||
		cut1[1].Points[0].Pressure <= cut1[0].Points[1].Pressure || cut1[1].Points[0].Pressure >= 0.8 {
		t.Fatalf("expected interpolated pressures along diagonal cut: left=%+v right=%+v", cut1[0].Points, cut1[1].Points)
	}
	for repeat := 2; repeat <= 3; repeat++ {
		cutN, changedN := eraseStrokes(cut1, tapPt, 9, false)
		if changedN || !slices.EqualFunc(cutN, cut1, inkStrokeEqual) {
			t.Fatalf("diagonal repeated cut #%d should be a no-op: changed=%v got=%+v want=%+v", repeat, changedN, cutN, cut1)
		}
	}

	// 5. Repeated identical swipe trail across a line.
	swipe := []inkPoint{{X: 50, Y: 0}, {X: 50, Y: 100}}
	swiped1, changed := eraseStrokes([]inkStroke{horiz}, swipe, 9, false)
	if !changed || len(swiped1) != 2 {
		t.Fatalf("expected first swipe to split line into 2 fragments, changed=%v got=%+v", changed, swiped1)
	}
	if swiped2, changed2 := eraseStrokes(swiped1, swipe, 9, false); changed2 || !slices.EqualFunc(swiped2, swiped1, inkStrokeEqual) {
		t.Fatalf("repeated swipe across existing gap should be a no-op: changed=%v got=%+v", changed2, swiped2)
	}
}

func TestEraseSinglePointStrokesAndTaps(t *testing.T) {
	dotHit := inkStroke{Width: 4, Points: []inkPoint{{X: 50, Y: 50, Pressure: 0.5}}}
	dotMiss := inkStroke{Width: 4, Points: []inkPoint{{X: 200, Y: 50, Pressure: 0.5}}}
	strokes := []inkStroke{dotHit, dotMiss}

	// Single-point tap hitting dotHit.
	for _, whole := range []bool{true, false} {
		got, changed := eraseStrokes(strokes, []inkPoint{{X: 55, Y: 50}}, 6, whole)
		if !changed || len(got) != 1 || got[0].Points[0].X != 200 {
			t.Fatalf("single-point tap (whole=%v) failed: changed=%v got=%+v", whole, changed, got)
		}
	}

	// Single-point tap on a 2-point line (partial splits into 2 fragments, whole deletes).
	line := inkStroke{Width: 4, Points: []inkPoint{{X: 0, Y: 0}, {X: 100, Y: 0}}}
	gotPartial, changed := eraseStrokes([]inkStroke{line}, []inkPoint{{X: 50, Y: 0}}, 8, false)
	if !changed || len(gotPartial) != 2 || len(gotPartial[0].Points) != 2 || len(gotPartial[1].Points) != 2 {
		t.Fatalf("single-point tap partial split failed: changed=%v got=%+v", changed, gotPartial)
	}
	gotWhole, changed := eraseStrokes([]inkStroke{line}, []inkPoint{{X: 50, Y: 0}}, 8, true)
	if !changed || len(gotWhole) != 0 {
		t.Fatalf("single-point tap whole erase failed: changed=%v got=%+v", changed, gotWhole)
	}
}

func TestEraseSelfCrossingTrailAndMultiCutSplits(t *testing.T) {
	line := inkStroke{
		Width: 2,
		Points: []inkPoint{
			{X: 0, Y: 50, Pressure: 0.5},
			{X: 300, Y: 50, Pressure: 0.5},
		},
	}
	// Self-crossing trail crossing y=50 at x=60, x=150 (multiple overlapping passes), and x=240.
	trail := []inkPoint{
		{X: 60, Y: 0},
		{X: 60, Y: 100},
		{X: 150, Y: 100},
		{X: 150, Y: 0},
		{X: 240, Y: 0},
		{X: 240, Y: 100},
		{X: 150, Y: 100},
		{X: 150, Y: 20},
		{X: 150, Y: 80},
	}
	got, changed := eraseStrokes([]inkStroke{line}, trail, 5, false)
	if !changed {
		t.Fatal("expected multi-cut partial erase to modify stroke")
	}
	if len(got) != 4 {
		t.Fatalf("expected 4 surviving fragments from 3 cuts, got %d: %+v", len(got), got)
	}
	prevX := float32(-1)
	for i, frag := range got {
		if len(frag.Points) != 2 {
			t.Fatalf("fragment %d expected 2 points, got %d", i, len(frag.Points))
		}
		if frag.Points[0].X <= prevX || frag.Points[1].X <= frag.Points[0].X {
			t.Fatalf("fragment %d out of order: prevX=%v frag=%+v", i, prevX, frag.Points)
		}
		prevX = frag.Points[1].X
	}
}

func TestEraseAndLassoDegenerateInputs(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))

	zeroSeg := inkStroke{Width: 4, Points: []inkPoint{{X: 10, Y: 10}, {X: 10, Y: 10}}}
	nanStroke := inkStroke{Width: 4, Points: []inkPoint{{X: nan, Y: 0}, {X: 10, Y: inf}}}
	emptyStroke := inkStroke{Width: 4}
	normal := inkStroke{Width: 4, Points: []inkPoint{{X: 0, Y: 0}, {X: 100, Y: 0}}}
	strokes := []inkStroke{emptyStroke, zeroSeg, nanStroke, normal}

	// Empty trail, negative radius, NaN radius, NaN trail.
	if got, changed := eraseStrokes(strokes, nil, 8, false); changed || len(got) != len(strokes) {
		t.Fatalf("empty trail should be no-op: changed=%v len=%d", changed, len(got))
	}
	if got, changed := eraseStrokes(strokes, []inkPoint{{X: 10, Y: 10}}, -1, false); changed || len(got) != len(strokes) {
		t.Fatalf("negative radius should be no-op: changed=%v len=%d", changed, len(got))
	}
	if got, changed := eraseStrokes(strokes, []inkPoint{{X: 10, Y: 10}}, nan, false); changed || len(got) != len(strokes) {
		t.Fatalf("NaN radius should be no-op: changed=%v len=%d", changed, len(got))
	}
	if got, changed := eraseStrokes(strokes, []inkPoint{{X: nan, Y: inf}}, 8, false); changed || len(got) != len(strokes) {
		t.Fatalf("non-finite trail should be no-op: changed=%v len=%d", changed, len(got))
	}

	// Zero-length segment hit should be removed without panic or NaN.
	got, changed := eraseStrokes([]inkStroke{zeroSeg}, []inkPoint{{X: 10, Y: 10}}, 4, false)
	if !changed || len(got) != 0 {
		t.Fatalf("expected zero-length segment to be erased, changed=%v got=%+v", changed, got)
	}

	// Lasso with < 3 points or NaN polygon should select nothing.
	if sel := selectStrokesWithBounds(strokes, nil, []inkPoint{{X: 0, Y: 0}, {X: 10, Y: 10}}); len(sel) != 0 {
		t.Fatalf("polygon with <3 points should select nothing, got %v", sel)
	}
	if sel := selectStrokesWithBounds(strokes, nil, []inkPoint{{X: 0, Y: 0}, {X: nan, Y: 0}, {X: 10, Y: 10}}); len(sel) != 0 {
		t.Fatalf("non-finite polygon should select nothing, got %v", sel)
	}
}

func TestLassoSelectionCasesAndEditLasso(t *testing.T) {
	poly := []inkPoint{{X: 100, Y: 100}, {X: 200, Y: 100}, {X: 200, Y: 200}, {X: 100, Y: 200}}
	strokes := []inkStroke{
		// 0: fully inside polygon
		{Width: 3, Points: []inkPoint{{X: 120, Y: 120}, {X: 180, Y: 180}}},
		// 1: only middle segment crosses polygon (endpoints far outside)
		{Width: 3, Points: []inkPoint{{X: 0, Y: 150}, {X: 300, Y: 150}}},
		// 2: completely outside polyBounds
		{Width: 3, Points: []inkPoint{{X: 400, Y: 400}, {X: 500, Y: 450}}},
		// 3: single-point stroke inside
		{Width: 3, Points: []inkPoint{{X: 150, Y: 150}}},
		// 4: bounding box overlaps polyBounds, but diagonal misses polygon (triangle corner)
		{Width: 3, Points: []inkPoint{{X: 50, Y: 50}, {X: 50, Y: 250}}},
	}
	var cache strokeBoundsCache
	cache.update(strokes)

	got := selectStrokesWithBounds(strokes, cache.boxes, poly)
	want := []int{0, 1, 3}
	if len(got) != len(want) {
		t.Fatalf("lasso selected %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("lasso selected %v, want %v", got, want)
		}
	}

	// Verify editLasso color and delete with linear cursor.
	app := &workspace{bookID: "test-book"}
	app.drawing.data.Ink = strokes
	app.selectInk(poly)
	app.editLasso("color")
	if len(app.drawing.data.Ink) != 5 {
		t.Fatalf("color edit changed stroke count: %d", len(app.drawing.data.Ink))
	}
	for _, idx := range want {
		if app.drawing.data.Ink[idx].Color == "" {
			t.Fatalf("expected stroke %d to be recolored", idx)
		}
	}
	if app.drawing.data.Ink[2].Color != "" || app.drawing.data.Ink[4].Color != "" {
		t.Fatalf("unselected strokes were recolored: %+v", app.drawing.data.Ink)
	}

	app.selectInk(poly)
	app.editLasso("delete")
	if len(app.drawing.data.Ink) != 2 {
		t.Fatalf("expected 2 remaining strokes after delete, got %d", len(app.drawing.data.Ink))
	}
}

// refSampleStroke is the reference dense point-sampling implementation used for differential testing.
func refSampleStroke(points []inkPoint, step float32, visit func(inkPoint) bool) bool {
	if len(points) == 0 || visit(points[0]) {
		return len(points) != 0
	}
	for i, end := range points[1:] {
		start := points[i]
		parts := min(8000, max(1, int(math.Ceil(float64(distance(start, end)/step)))))
		for j := 1; j <= parts; j++ {
			if visit(pointOn(start, end, float32(j)/float32(parts))) {
				return true
			}
		}
	}
	return false
}

func TestAnalyticMatchesReferenceSampling(t *testing.T) {
	// Deterministic differential test across varied strokes, trails, and lassos.
	trails := [][]inkPoint{
		{{X: 50, Y: 10}, {X: 50, Y: 90}},
		{{X: 20, Y: 20}, {X: 80, Y: 80}, {X: 20, Y: 80}},
		{{X: 60, Y: 50}},
	}
	strokes := []inkStroke{
		{Width: 4, Points: []inkPoint{{X: 0, Y: 50}, {X: 100, Y: 50}}},
		{Width: 4, Points: []inkPoint{{X: 0, Y: 10}, {X: 100, Y: 90}}},
		{Width: 4, Points: []inkPoint{{X: 120, Y: 0}, {X: 120, Y: 100}}},
		{Width: 4, Points: []inkPoint{{X: 50, Y: 50}}},
		{Width: 4, Points: []inkPoint{{X: 0, Y: 0}, {X: 30, Y: 70}, {X: 70, Y: 30}, {X: 100, Y: 100}}},
	}
	const radius float32 = 8
	for ti, trail := range trails {
		for si, st := range strokes {
			r := radius + st.Width/2
			// Interior reference hit: shrink radius slightly so boundary epsilon differences don't flake.
			refHitInner := refSampleStroke(st.Points, 0.5, func(p inkPoint) bool {
				if distance(p, trail[0]) <= r-0.5 {
					return true
				}
				for i, q := range trail[1:] {
					if distanceToSegment(p, trail[i], q) <= r-0.5 {
						return true
					}
				}
				return false
			})
			_, analyticWholeHit := eraseStrokes([]inkStroke{st}, trail, radius, true)
			if refHitInner && !analyticWholeHit {
				t.Fatalf("trail %d stroke %d: reference interior hit missed by analytic whole erase", ti, si)
			}

			gotPartial, analyticPartialHit := eraseStrokes([]inkStroke{st}, trail, radius, false)
			if analyticPartialHit != analyticWholeHit {
				t.Fatalf("trail %d stroke %d: whole=%v vs partial=%v mismatch", ti, si, analyticWholeHit, analyticPartialHit)
			}
			for fi, frag := range gotPartial {
				for pi, pt := range frag.Points {
					if !isFinitePoint(pt) || !isFinite(pt.Pressure) {
						t.Fatalf("trail %d stroke %d frag %d pt %d non-finite: %+v", ti, si, fi, pi, pt)
					}
				}
			}
		}
	}

	// Lasso differential check.
	poly := []inkPoint{{X: 25, Y: 25}, {X: 75, Y: 25}, {X: 75, Y: 75}, {X: 25, Y: 75}}
	var cache strokeBoundsCache
	cache.update(strokes)
	analyticSel := selectStrokesWithBounds(strokes, cache.boxes, poly)
	selMap := make(map[int]bool, len(analyticSel))
	for _, idx := range analyticSel {
		selMap[idx] = true
	}
	for i, st := range strokes {
		refHit := refSampleStroke(st.Points, 0.5, func(p inkPoint) bool { return pointInLasso(p, poly) })
		if refHit && !selMap[i] {
			t.Fatalf("stroke %d hit by reference lasso sampling but missed by analytic selectStrokesWithBounds", i)
		}
	}
}

func FuzzAnalyticEraseAndLasso(f *testing.F) {
	f.Add(int16(0), int16(50), int16(100), int16(50), int16(50), int16(10), int16(50), int16(90), uint8(8))
	f.Add(int16(-50), int16(0), int16(150), int16(100), int16(40), int16(40), int16(40), int16(40), uint8(10))
	f.Add(int16(10), int16(10), int16(10), int16(10), int16(10), int16(10), int16(20), int16(20), uint8(4))

	f.Fuzz(func(t *testing.T, ax, ay, bx, by, cx, cy, dx, dy int16, rad uint8) {
		r := float32(rad%30) + 1
		st := inkStroke{
			Width: 2,
			Points: []inkPoint{
				{X: float32(ax) / 100, Y: float32(ay) / 100, Pressure: 0.25},
				{X: float32(bx) / 100, Y: float32(by) / 100, Pressure: 0.75},
			},
		}
		trail := []inkPoint{
			{X: float32(cx) / 100, Y: float32(cy) / 100},
			{X: float32(dx) / 100, Y: float32(dy) / 100},
		}

		_, wholeHit := eraseStrokes([]inkStroke{st}, trail, r, true)
		gotPartial, partialHit := eraseStrokes([]inkStroke{st}, trail, r, false)
		if partialHit && !wholeHit {
			t.Fatalf("partialHit=true without wholeHit for st=%+v trail=%+v r=%v", st.Points, trail, r)
		}
		if !partialHit && (len(gotPartial) != 1 || !inkStrokeEqual(gotPartial[0], st)) {
			t.Fatalf("partialHit=false mutated stroke: got=%+v want=%+v", gotPartial, st)
		}

		// Any interior reference sample strictly inside (r + width/2 - 0.5) must be detected.
		effR := r + st.Width/2
		if effR > 1 {
			refInner := refSampleStroke(st.Points, 0.5, func(p inkPoint) bool {
				return distanceToSegment(p, trail[0], trail[1]) <= effR-0.5
			})
			if refInner && (!wholeHit || !partialHit) {
				t.Fatalf("reference interior hit missed: wholeHit=%v partialHit=%v st=%+v trail=%+v r=%v", wholeHit, partialHit, st.Points, trail, r)
			}
		}

		// Verify finite coordinates and monotonic parameter order along the 2-point segment.
		segDx := float64(st.Points[1].X - st.Points[0].X)
		segDy := float64(st.Points[1].Y - st.Points[0].Y)
		segLenSq := segDx*segDx + segDy*segDy
		prevT := -1e-4
		for fi, frag := range gotPartial {
			for pi, pt := range frag.Points {
				if !isFinitePoint(pt) || !isFinite(pt.Pressure) {
					t.Fatalf("non-finite point in frag %d pt %d: %+v", fi, pi, pt)
				}
				if segLenSq > 1e-6 {
					proj := ((float64(pt.X)-float64(st.Points[0].X))*segDx + (float64(pt.Y)-float64(st.Points[0].Y))*segDy) / segLenSq
					if proj < prevT-1e-3 {
						t.Fatalf("out-of-order fragment point: prevT=%v curT=%v frag=%+v", prevT, proj, gotPartial)
					}
					prevT = proj
				}
			}
		}

		// Check lasso selection consistency against reference sampling on a box around trail.
		minX, maxX := min(trail[0].X, trail[1].X)-r, max(trail[0].X, trail[1].X)+r
		minY, maxY := min(trail[0].Y, trail[1].Y)-r, max(trail[0].Y, trail[1].Y)+r
		poly := []inkPoint{
			{X: minX, Y: minY},
			{X: maxX, Y: minY},
			{X: maxX, Y: maxY},
			{X: minX, Y: maxY},
		}
		sel := selectStrokesWithBounds([]inkStroke{st}, nil, poly)
		refLasso := refSampleStroke(st.Points, 0.5, func(p inkPoint) bool {
			return p.X > minX+0.25 && p.X < maxX-0.25 && p.Y > minY+0.25 && p.Y < maxY-0.25
		})
		if refLasso && len(sel) == 0 {
			t.Fatalf("reference interior lasso hit missed: st=%+v poly=%+v", st.Points, poly)
		}
	})
}

func TestStrokeBoundsCachePerLayerAndAppend(t *testing.T) {
	var cache strokeBoundsCache
	p1Pts := []inkPoint{{X: 10, Y: 10}, {X: 50, Y: 20}}
	m1Pts := []inkPoint{{X: 20, Y: 30}, {X: 80, Y: 30}}
	p2Pts := []inkPoint{{X: 40, Y: 50}, {X: 90, Y: 60}}

	s1 := []inkStroke{{Color: "", Width: 3.5, Points: p1Pts}}
	cache.update(s1)
	if cache.revision != 1 || cache.penRev != 1 || cache.markerRev != 0 || !cache.penAppended || cache.markerAppended || cache.penCount != 1 || cache.markerCount != 0 {
		t.Fatalf("unexpected cache state after first pen: %+v", cache)
	}

	// Appending a marker advances only markerRev and sets markerAppended.
	s2 := append(slices.Clone(s1), inkStroke{Color: "#F4C545", Width: 14, Marker: true, Points: m1Pts})
	cache.update(s2)
	if cache.revision != 2 || cache.penRev != 1 || cache.markerRev != 1 || cache.penAppended || !cache.markerAppended || cache.penCount != 1 || cache.markerCount != 1 || cache.penResetRev != 0 || cache.markerResetRev != 0 {
		t.Fatalf("unexpected cache state after marker append: %+v", cache)
	}

	// Appending a pen advances only penRev and keeps penResetRev and sliceResetRev unchanged.
	s3 := append(slices.Clone(s2), inkStroke{Color: "#0A66FF", Width: 3.5, Points: p2Pts})
	cache.update(s3)
	if cache.revision != 3 || cache.penRev != 2 || cache.markerRev != 1 || !cache.penAppended || cache.markerAppended || cache.penCount != 2 || cache.markerCount != 1 || cache.penResetRev != 0 || cache.sliceResetRev != 0 {
		t.Fatalf("unexpected cache state after second pen append: %+v", cache)
	}

	// Undoing the trailing pen stroke shrinks len(strokes): markerResetRev stays 0,
	// but sliceResetRev MUST advance so marker layer invalidates its drawnIndex cursor.
	sUndo := slices.Clone(s2)
	cache.update(sUndo)
	if cache.penResetRev != 1 || cache.markerResetRev != 0 || cache.sliceResetRev != 1 || cache.penAppended || cache.markerAppended {
		t.Fatalf("tail undo did not advance sliceResetRev properly: %+v", cache)
	}
	// Restore s3 via pure tail append: sliceResetRev stays 1.
	cache.update(s3)
	if cache.sliceResetRev != 1 || !cache.penAppended {
		t.Fatalf("re-appending pen after undo should keep sliceResetRev=1: %+v", cache)
	}

	// Same-point-slice lasso recolor of pen stroke must advance penRev, penResetRev, and sliceResetRev without touching markerRev.
	s4 := slices.Clone(s3)
	s4[0].Color = "#DF343B"
	cache.update(s4)
	if cache.penRev != 5 || cache.penResetRev != 2 || cache.sliceResetRev != 2 || cache.penAppended || cache.markerRev != 1 || cache.markerResetRev != 0 {
		t.Fatalf("same-slice pen recolor not detected as non-append pen change: %+v", cache)
	}

	// Same-point-slice lasso recolor of marker stroke must advance markerRev, markerResetRev, and sliceResetRev without touching penRev.
	s5 := slices.Clone(s4)
	s5[1].Color = "#56B4FF"
	cache.update(s5)
	if cache.markerRev != 2 || cache.markerResetRev != 1 || cache.sliceResetRev != 3 || cache.markerAppended || cache.penRev != 5 || cache.penResetRev != 2 {
		t.Fatalf("same-slice marker recolor not detected as non-append marker change: %+v", cache)
	}

	// Deleting the marker stroke removes only the marker layer and bumps markerResetRev and sliceResetRev.
	s6 := []inkStroke{s5[0], s5[2]}
	cache.update(s6)
	if cache.markerCount != 0 || cache.penCount != 2 || cache.markerRev != 3 || cache.markerResetRev != 2 || cache.sliceResetRev != 4 || cache.markerAppended {
		t.Fatalf("deleting marker stroke did not update marker layer properly: %+v", cache)
	}

	// Width change on pen stroke with same Points slice is detected as non-append.
	s7 := slices.Clone(s6)
	s7[0].Width = 6
	penRevBefore, penResetBefore, sliceResetBefore := cache.penRev, cache.penResetRev, cache.sliceResetRev
	cache.update(s7)
	if cache.penRev != penRevBefore+1 || cache.penResetRev != penResetBefore+1 || cache.sliceResetRev != sliceResetBefore+1 || cache.penAppended {
		t.Fatalf("width change not detected as non-append: %+v", cache)
	}
}

func TestStrokeOverlapsRect(t *testing.T) {
	st := inkStroke{Width: 4, Points: []inkPoint{{X: 10, Y: 20}, {X: 30, Y: 40}}}
	b := inkBounds(st.Points)
	if !strokeOverlapsRect(st, b, 0, 0, 1, ui.Rect{X: 15, Y: 25, W: 10, H: 10}) {
		t.Fatal("expected interior rect to overlap stroke")
	}
	// Margin is stroke.Width * scale = 4, so rect at X=33 (3px right of 30) overlaps.
	if !strokeOverlapsRect(st, b, 0, 0, 1, ui.Rect{X: 33, Y: 25, W: 10, H: 10}) {
		t.Fatal("expected rect within stroke width margin to overlap")
	}
	// Rect at X=35 (5px right of 30) is outside margin 4.
	if strokeOverlapsRect(st, b, 0, 0, 1, ui.Rect{X: 35, Y: 25, W: 10, H: 10}) {
		t.Fatal("expected rect outside stroke width margin not to overlap")
	}
	if strokeOverlapsRect(inkStroke{}, b, 0, 0, 1, ui.Rect{X: 0, Y: 0, W: 100, H: 100}) {
		t.Fatal("expected empty stroke not to overlap")
	}
	if strokeOverlapsRect(st, b, 0, 0, 1, ui.Rect{X: 15, Y: 25, W: 0, H: 10}) {
		t.Fatal("expected zero-width rect not to overlap")
	}
}
