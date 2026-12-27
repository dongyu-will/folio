package main

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type inkTool uint8

const (
	panTool inkTool = iota
	penTool
	markerTool
	strokeEraser
	partialEraser
	lassoTool
	excerptTool
)

type inkGesture struct {
	key         string
	tool        inkTool
	pointer     ui.PointerType
	stroke      inkStroke
	lastMove    time.Time
	scale       float32
	shapeTried  bool
	regularized []inkPoint
}

const inkTileSize = 256

type inkTileKey struct {
	tx, ty int
}

type inkTile struct {
	canvas   *ui.Canvas
	empty    bool
	dirty    bool
	lastUsed uint64
}

type inkLayerFrame struct {
	key           string
	rev           uint64
	resetRev      uint64
	sliceResetRev uint64
	drawnIndex    int
	scale, dpi    float32
	dark          bool
}

type inkTileLayer struct {
	tiles  map[inkTileKey]*inkTile
	frame  inkLayerFrame
	useSeq uint64
}

type inkPaintStats struct {
	markerStrokes     int
	penStrokes        int
	liveMarkerStrokes int
	markerFull        int
	markerAppend      int
	markerTileDraws   int
	penFull           int
	penAppend         int
	penTileDraws      int
}

type inkLayers struct {
	markers     inkTileLayer
	liveMarkers *ui.Canvas
	pens        inkTileLayer
	bounds      strokeBoundsCache
	stats       inkPaintStats
}

type drawingState struct {
	data                notebook.Drawing
	loading             bool
	loadErr             error
	saveFailed          bool
	undo                []notebook.Drawing
	redo                []notebook.Drawing
	historyGen          uint64
	gesture             inkGesture
	lasso               []inkPoint
	selected            []int
	tool                inkTool
	color               int
	penWidth            float32
	penColor            int
	markerColor         int
	penSavedWidth       float32
	markerWidth         float32
	lastEraser          inkTool
	lastWriteTool       inkTool
	stylusDetected      bool
	penOnlyTouch        bool
	gestureLockHold     bool
	shapeOff            bool
	dockOpen            bool
	pdfDockCollapsed    bool
	toolPrefs           bool
	penBrowseMode       bool
	strokeConsumed      bool
	canvas              inkLayers
	pdf                 inkLayers
	shapeSnapAt         time.Time
	shapeSnapKey        string
	shapeSnapPoints     []inkPoint
	shapeSnapWidth      float32
	shapeCancel         func()
	excerptTargetParent string
	excerptTargetSet    bool
	excerptChildMode    bool
	excerptLastNoteID   string
}

func (d *drawingState) canvasToolActive() bool {
	switch d.tool {
	case penTool, markerTool, strokeEraser, partialEraser, lassoTool:
		return true
	}
	return false
}

func (d *drawingState) effectiveLastEraser() inkTool {
	if d.lastEraser == partialEraser {
		return partialEraser
	}
	return strokeEraser
}

func (d *drawingState) effectiveLastWriteTool() inkTool {
	if d.lastWriteTool == markerTool {
		return markerTool
	}
	return penTool
}

func (d *drawingState) syncBrushForTool(tool inkTool) {
	switch tool {
	case markerTool:
		d.color = d.markerColor
		if d.markerWidth > 0 {
			d.penWidth = d.markerWidth
		} else {
			d.penWidth = 3.5
		}
	case penTool:
		d.color = d.penColor
		if d.penSavedWidth > 0 {
			d.penWidth = d.penSavedWidth
		} else {
			d.penWidth = 3.5
		}
	}
}

func (a *workspace) touchFingerDrawActive() bool {
	if !a.touchUI() || a.drawing.penOnlyTouch || a.drawing.stylusDetected {
		return false
	}
	switch a.drawing.tool {
	case penTool, markerTool, strokeEraser, partialEraser:
		return true
	}
	return false
}

func pageHasMarginInk(strokes []inkStroke) bool {
	for _, st := range strokes {
		for _, pt := range st.Points {
			if pt.X > 1.0 {
				return true
			}
		}
	}
	return false
}

func (a *workspace) currentInkTarget() (key string, isPDF bool) {
	if a.mode == pdfMode || (a.mode == splitMode && a.settings.LayoutMode() == notebook.LayoutOutline) {
		if a.pdf.document != "" {
			return a.pdf.document + ":" + strconv.Itoa(a.pdf.page), true
		}
	}
	return "", false
}

var penColors = [...]string{"", "#0A66FF", "#DF343B", "#149B79"}
var markerColors = [...]string{"#F4C545", "#56B4FF", "#FF7D97", "#36BF97"}
var penColorLabels = [...]string{"自动墨色", "钴蓝", "红色", "绿色"}
var markerColorLabels = [...]string{"暖黄", "天蓝", "樱粉", "薄荷绿"}
var penWidths = [...]float32{2, 3.5, 6}
var penWidthLabels = [...]string{"细", "中", "粗"}

const (
	dockLasso = iota
	dockPen
	dockHighlighter
	dockEraser
	dockExcerpt
	dockUndo
	dockRedo
)

var dockIcons = [2][7]*ui.SVG{
	{designIcon("lasso"), designIcon("pen"), designIcon("highlighter"), designIcon("eraser"), designIcon("excerpt"), designIcon("undo"), designIcon("redo")},
	{designIcon("lasso-dark"), designIcon("pen-dark"), designIcon("highlighter-dark"), designIcon("eraser-dark"), designIcon("excerpt-dark"), designIcon("undo-dark"), designIcon("redo-dark")},
}

func (a *workspace) loadDrawing(bookID string) {
	a.drawingLoadGen++
	gen := a.drawingLoadGen
	prev := a.drawing
	a.drawing = drawingState{
		historyGen:     prev.historyGen + 1,
		color:          prev.color,
		penWidth:       prev.penWidth,
		penColor:       prev.penColor,
		markerColor:    prev.markerColor,
		penSavedWidth:  prev.penSavedWidth,
		markerWidth:    prev.markerWidth,
		lastEraser:     prev.lastEraser,
		lastWriteTool:  prev.lastWriteTool,
		stylusDetected: prev.stylusDetected,
		penOnlyTouch:   prev.penOnlyTouch,
		shapeOff:       prev.shapeOff,
	}
	if a.store == nil || bookID == "" {
		return
	}
	if data, pending := a.drawingWrites.latest(bookID); pending {
		a.drawing.data = data
		a.drawing.saveFailed = false
		a.drawing.loadErr = nil
		return
	}
	if !a.hasUI() {
		data, rec, err := a.store.ReadDrawingWithRecovery(bookID)
		if err != nil {
			a.drawing.loadErr = err
			a.showError(err)
			return
		}
		a.drawing.data = data
		a.drawing.saveFailed = false
		a.drawing.loadErr = nil
		if rec.Recovered {
			a.showMessage("检测到受损的手写记录，已自动恢复有效笔迹", false)
		}
		return
	}
	a.drawing.loading = true
	store := a.store
	go func() {
		data, rec, err := store.ReadDrawingWithRecovery(bookID)
		a.updateUI(func() {
			if a.drawingLoadGen != gen || a.bookID != bookID {
				return
			}
			a.drawing.loading = false
			if err != nil {
				a.drawing.loadErr = err
				a.showError(err)
				return
			}
			a.drawing.data = data
			a.drawing.saveFailed = false
			a.drawing.loadErr = nil
			if rec.Recovered {
				a.showMessage("检测到受损的手写记录，已自动恢复有效笔迹", false)
			}
		})
	}()
}

func (d *drawingState) strokes(key string) []inkStroke {
	if key == "" {
		return d.data.Ink
	}
	return d.data.Pages[key]
}

func (a *workspace) saveDrawing(next notebook.Drawing) bool {
	if a.busy || a.drawing.loading {
		return false
	}
	if err := a.drawing.loadErr; err != nil {
		a.showError(err)
		return false
	}
	if a.store == nil {
		return true
	}
	before := a.drawing.data
	if a.hasUI() {
		a.drawing.saveFailed = false
		a.drawingWrites.enqueue(a.store, drawingSave{bookID: a.bookID, before: before, after: next}, func(err error) {
			a.updateUI(func() {
				a.drawing.saveFailed = true
				a.showError(fmt.Errorf("无法保存手写记录：%w", err))
			})
		})
		return true
	}
	if err := a.store.SaveDrawingChange(a.bookID, before, next); err != nil {
		a.drawing.saveFailed = true
		a.showError(err)
		return false
	}
	a.drawing.saveFailed = false
	return true
}

func pushDrawing(stack []notebook.Drawing, data notebook.Drawing) []notebook.Drawing {
	const limit = 100
	if len(stack) >= limit {
		stack = append(stack[:0], stack[1:]...)
	}
	return append(stack, data)
}

func (a *workspace) commitDrawing(next notebook.Drawing) bool {
	if a.busy || a.bookID == "" || a.drawing.loading {
		return false
	}
	if !a.saveDrawing(next) {
		return false
	}
	d := &a.drawing
	d.undo = pushDrawing(d.undo, d.data)
	d.data, d.redo = next, nil
	d.historyGen++
	d.lasso, d.selected = nil, nil
	return true
}

func (a *workspace) showUndoDrawingToast(msg string) {
	expectedBook := a.bookID
	expectedGen := a.drawing.historyGen
	a.showActionMessage(msg, "撤销", func() {
		if a.bookID != expectedBook || a.drawing.historyGen != expectedGen || len(a.drawing.undo) == 0 {
			a.showMessage("笔迹历史已变化，未执行撤销", false)
			a.notify()
			return
		}
		a.stepDrawing(true)
		a.notifyAll()
	})
}

func (a *workspace) commitStrokes(key string, next []inkStroke) {
	data := a.drawing.data
	if key == "" {
		data.Ink = next
	} else {
		pages := make(map[string][]inkStroke, len(data.Pages)+1)
		maps.Copy(pages, data.Pages)
		if len(next) > 0 {
			pages[key] = next
		} else {
			delete(pages, key)
		}
		data.Pages = pages
	}
	a.commitDrawing(data)
}

func (a *workspace) stepDrawing(undo bool) {
	if a.busy || a.drawing.loading {
		return
	}
	d := &a.drawing
	from, to := &d.undo, &d.redo
	if !undo {
		from, to = to, from
	}
	if len(*from) == 0 {
		return
	}
	last := len(*from) - 1
	next := (*from)[last]
	if !a.saveDrawing(next) {
		return
	}
	prevData := d.data
	*to = pushDrawing(*to, d.data)
	(*from)[last] = notebook.Drawing{}
	*from = (*from)[:last]
	d.data = next
	d.historyGen++
	d.lasso, d.selected = nil, nil
	d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
	action := "已撤销"
	if !undo {
		action = "已重做"
	}
	canvasChanged := !slices.EqualFunc(prevData.Ink, next.Ink, inkStrokeEqual)
	pageKey := diffDrawingPageKey(prevData.Pages, next.Pages)
	if canvasChanged && a.mode == pdfMode {
		a.showActionMessage(action+"画布手写", "查看画布", func() {
			a.setMode(canvasMode)
			a.notifyAll()
		})
	} else if pageKey != "" {
		if colon := strings.LastIndex(pageKey, ":"); colon > 0 {
			docID := pageKey[:colon]
			if pageIdx, err := strconv.Atoi(pageKey[colon+1:]); err == nil && pageIdx >= 0 {
				if a.mode == canvasMode {
					a.showActionMessage(fmt.Sprintf("%s第 %d 页 PDF 手写", action, pageIdx+1), "前往查看", func() {
						if docID != a.pdf.document {
							a.setPDFDocument(docID)
						}
						a.setPDFPage(pageIdx)
						a.setMode(splitMode)
						a.notifyAll()
					})
				} else if docID != a.pdf.document {
					a.setPDFDocument(docID)
					a.setPDFPage(pageIdx)
					a.showMessage(fmt.Sprintf("%s并切换到第 %d 页手写更改", action, pageIdx+1), false)
				} else if pageIdx != a.pdf.page {
					a.setPDFPage(pageIdx)
					a.showMessage(fmt.Sprintf("已定位到第 %d 页手写更改", pageIdx+1), false)
				}
			}
		}
	}
	a.notifyAll()
}

func diffDrawingPageKey(before, after map[string][]inkStroke) string {
	for k, bs := range before {
		as := after[k]
		if !slices.EqualFunc(bs, as, inkStrokeEqual) {
			return k
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			return k
		}
	}
	return ""
}

func inkStrokeEqual(a, b inkStroke) bool {
	return a.Color == b.Color && a.Width == b.Width && a.Marker == b.Marker && slices.Equal(a.Points, b.Points)
}

func (a *workspace) cancelShapeCheck() {
	if a.drawing.shapeCancel != nil {
		a.drawing.shapeCancel()
		a.drawing.shapeCancel = nil
	}
}

func (a *workspace) scheduleShapeCheck(wait time.Duration) {
	a.cancelShapeCheck()
	c := a.uiCtx
	if c == nil {
		return
	}
	a.drawing.shapeCancel = c.After(wait, func() {
		a.drawing.shapeCancel = nil
		a.checkShape()
		a.notifyInk()
	})
}

func (a *workspace) inkInput(ev ui.PointerEvent, now time.Time, key string, point inkPoint, scale float32, accept bool) bool {
	d := &a.drawing
	gesture := &d.gesture
	if ev.Pointer == ui.PointerTouch && len(gesture.stroke.Points) > 0 && gesture.pointer != ui.PointerTouch && gesture.tool != excerptTool && gesture.tool != lassoTool {
		return true
	}
	switch ev.Kind {
	case ui.PointerPress:
		isPenEraser := ev.Pointer == ui.PointerPen && ev.Button == 1
		if !accept || (ev.Button != 0 && !isPenEraser) || a.editing() || a.busy || a.drawing.loading {
			return false
		}
		wasFingerDraw := a.touchFingerDrawActive()
		if ev.Pointer == ui.PointerPen {
			d.stylusDetected = true
		}
		tool := d.tool
		autoPen := false
		if isPenEraser {
			tool = d.effectiveLastEraser()
		} else if tool == panTool && ev.Pointer == ui.PointerPen && a.stylusAutoDraw() {
			tool = penTool
			autoPen = true
		}
		if tool == panTool || (ev.Pointer == ui.PointerTouch && tool != excerptTool && tool != lassoTool && !a.touchFingerDrawActive()) ||
			key != "" && tool == lassoTool || key == "" && tool == excerptTool {
			return false
		}
		if ev.Pointer == ui.PointerPen && wasFingerDraw {
			d.gestureLockHold = true
		}
		if autoPen {
			d.tool = penTool
			d.pdfDockCollapsed = false
			d.syncBrushForTool(penTool)
		}
		if tool == penTool || tool == markerTool {
			d.lastWriteTool = tool
		}
		d.toolPrefs = false
		width := d.penWidth
		if tool == penTool && d.penSavedWidth > 0 {
			width = d.penSavedWidth
		} else if tool == markerTool && d.markerWidth > 0 {
			width = d.markerWidth
		}
		if width == 0 {
			width = 3.5
		}
		marker := tool == markerTool
		colorIdx := d.color
		if tool == penTool {
			colorIdx = d.penColor
		} else if tool == markerTool {
			colorIdx = d.markerColor
		}
		color := penColors[colorIdx]
		if marker {
			width *= 4
			color = markerColors[colorIdx]
		}
		d.dockOpen = d.dockOpen || key == ""
		d.lasso, d.selected = nil, nil
		if key == "" {
			a.cardMenuOpen = false
			d.strokeConsumed = true
		}
		width /= scale
		a.cancelShapeCheck()
		*gesture = inkGesture{key: key, tool: tool, pointer: ev.Pointer, lastMove: now, scale: scale,
			stroke: inkStroke{Points: []inkPoint{point}, Width: width, Color: color, Marker: marker}}
		return true
	case ui.PointerMove, ui.PointerRelease, ui.PointerCancel:
		if len(gesture.stroke.Points) == 0 || gesture.key != key {
			return false
		}
		if ev.Kind == ui.PointerCancel {
			a.cancelShapeCheck()
			*gesture = inkGesture{}
			d.gestureLockHold = false
			d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
			return true
		}
		points := gesture.stroke.Points
		last := points[len(points)-1]
		if ev.Kind == ui.PointerMove {
			dist := distance(point, last) * scale
			if dist >= .75 || abs(point.Pressure-last.Pressure) > .08 {
				gesture.stroke.Points = append(points, point)
			}
			if dist >= 1.8 {
				gesture.lastMove, gesture.regularized, gesture.shapeTried = now, nil, false
				d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
				if !d.shapeOff && gesture.tool == penTool && len(gesture.stroke.Points) >= 4 {
					a.scheduleShapeCheck(470 * time.Millisecond)
				} else {
					a.cancelShapeCheck()
				}
			}
			return true
		}
		a.cancelShapeCheck()
		d.gestureLockHold = false
		maxLiftJitter := float32(4)
		if len(gesture.regularized) > 0 {
			maxLiftJitter = 12
		}
		if distance(point, last)*scale > maxLiftJitter {
			gesture.regularized = nil
			d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
		}
		if distance(point, last)*scale > 1 {
			point.Pressure = last.Pressure
			gesture.stroke.Points = append(points, point)
		}
		stroke, tool, regularized := gesture.stroke, gesture.tool, gesture.regularized
		*gesture = inkGesture{}
		switch tool {
		case penTool, markerTool:
			if len(regularized) > 0 {
				stroke.Points = regularized
			}
			a.commitStrokes(key, append(slices.Clone(d.strokes(key)), stroke))
		case strokeEraser, partialEraser:
			strokes := d.strokes(key)
			layers := &d.canvas
			if key != "" {
				layers = &d.pdf
			}
			layers.bounds.update(strokes)
			if next, changed := eraseStrokesWithBounds(strokes, layers.bounds.boxes, stroke.Points, 9/scale, tool == strokeEraser); changed {
				a.commitStrokes(key, next)
			}
		case lassoTool:
			a.selectInk(stroke.Points)
		case excerptTool:
			a.createExcerpt(inkBounds(stroke.Points))
		}
		return true
	}
	return false
}

func (a *workspace) checkShape() {
	c := a.uiCtx
	d := &a.drawing
	g := &d.gesture
	if d.shapeOff || g.tool != penTool || len(g.stroke.Points) < 4 || g.shapeTried {
		return
	}
	now := time.Now()
	instant := true
	reduceMotion := false
	if c != nil {
		now = c.Now()
		instant = c.Instant()
		reduceMotion = c.Preferences().ReduceMotion
	}
	wait := 470*time.Millisecond - now.Sub(g.lastMove)
	if wait > 0 {
		a.scheduleShapeCheck(wait)
		return
	}
	g.shapeTried = true
	points := slices.Clone(g.stroke.Points)
	for i := range points {
		points[i].X *= g.scale
		points[i].Y *= g.scale
	}
	g.regularized = recognizeShape(points)
	for i := range g.regularized {
		g.regularized[i].X /= g.scale
		g.regularized[i].Y /= g.scale
	}
	if len(g.regularized) > 1 {
		hapticLight()
		if !instant && !reduceMotion {
			d.shapeSnapAt = now
			d.shapeSnapKey = g.key
			d.shapeSnapPoints = slices.Clone(g.regularized)
			d.shapeSnapWidth = g.stroke.Width
		}
	}
}

func (a *workspace) selectInk(polygon []inkPoint) {
	if len(polygon) < 3 {
		return
	}
	d := &a.drawing
	d.canvas.bounds.update(d.data.Ink)
	d.selected = selectStrokesWithBounds(d.data.Ink, d.canvas.bounds.boxes, polygon)
	if len(d.selected) > 0 {
		d.lasso = polygon
	}
}

func (a *workspace) recolorLasso(colorIdx int) {
	d := &a.drawing
	if len(d.selected) == 0 || colorIdx < 0 || colorIdx >= len(penColors) {
		return
	}
	savedLasso := slices.Clone(d.lasso)
	savedSel := slices.Clone(d.selected)
	next := d.data
	next.Ink = make([]inkStroke, len(d.data.Ink))
	copy(next.Ink, d.data.Ink)
	for _, idx := range d.selected {
		if idx < 0 || idx >= len(next.Ink) {
			continue
		}
		stroke := next.Ink[idx]
		if stroke.Marker {
			stroke.Color = markerColors[colorIdx]
		} else {
			stroke.Color = penColors[colorIdx]
		}
		next.Ink[idx] = stroke
	}
	if a.commitDrawing(next) {
		d.lasso = savedLasso
		d.selected = savedSel
	}
}

func (a *workspace) editLasso(action string) {
	d := &a.drawing
	if len(d.selected) == 0 {
		return
	}
	if action == "color" {
		a.recolorLasso((d.penColor + 1) % len(penColors))
		return
	}
	next := d.data
	next.Ink = make([]inkStroke, 0, len(d.data.Ink))
	selIdx := 0
	for i, stroke := range d.data.Ink {
		for selIdx < len(d.selected) && d.selected[selIdx] < i {
			selIdx++
		}
		if selIdx >= len(d.selected) || d.selected[selIdx] != i {
			next.Ink = append(next.Ink, stroke)
			continue
		}
		selIdx++
	}
	a.commitDrawing(next)
}

func (d *drawingState) drawInk(paint *ui.Painter, rect ui.Rect, p palette, key string, ox, oy, scale float32, layers *inkLayers) {
	strokes := d.strokes(key)
	gesture := d.gesture
	drawing := gesture.key == key && len(gesture.stroke.Points) > 0
	active := gesture.stroke
	if drawing && len(gesture.regularized) > 0 {
		active.Points = gesture.regularized
	}
	liveMarker := drawing && gesture.tool == markerTool
	layers.bounds.update(strokes)
	paintStrokes(paint, rect, p, strokes, active, liveMarker, key, ox, oy, scale, layers)
	if drawing && gesture.tool == penTool {
		paintStroke(paint, active, ox, oy, scale, strokeColor(active, p))
	}
	if d.shapeSnapKey == key && !d.shapeSnapAt.IsZero() && len(d.shapeSnapPoints) > 1 {
		if paint.Preferences().ReduceMotion {
			d.shapeSnapAt = time.Time{}
			d.shapeSnapPoints = nil
		} else {
			elapsed := paint.Now().Sub(d.shapeSnapAt)
			if elapsed >= 0 && elapsed < shapeSnapDur {
				t := ui.EaseOut(float32(elapsed) / float32(shapeSnapDur))
				alpha := 0.55 * (1 - t)
				haloW := max(2, d.shapeSnapWidth*scale) + 10*t
				paint.StrokePath(inkPath(d.shapeSnapPoints, ox, oy, scale), haloW, p.accent.Alpha(alpha))
				paint.RepaintNext()
			} else if elapsed >= shapeSnapDur {
				d.shapeSnapAt = time.Time{}
				d.shapeSnapPoints = nil
			}
		}
	}
	if gesture.key == key && len(gesture.stroke.Points) > 0 {
		switch gesture.tool {
		case lassoTool:
			paint.StrokePath(inkPath(gesture.stroke.Points, ox, oy, scale).Dash(0, 5, 4), 1.5, p.accent)
		case strokeEraser, partialEraser:
			tip := gesture.stroke.Points[len(gesture.stroke.Points)-1]
			paint.StrokePath((&ui.Path{}).Circle(ox+tip.X*scale, oy+tip.Y*scale, 9), 1, p.accent)
		}
	}
}

func ensureCanvasSize(cv **ui.Canvas, w, h int) {
	if *cv == nil {
		*cv = ui.NewCanvas(w, h)
		return
	}
	if cw, ch := (*cv).Size(); cw != w || ch != h {
		*cv = ui.NewCanvas(w, h)
	}
}

func floorDiv(a, b int) int {
	q := a / b
	if a < 0 && a%b != 0 {
		q--
	}
	return q
}

func evictInkTiles(layer *inkTileLayer, maxTiles int) {
	if len(layer.tiles) <= maxTiles {
		return
	}
	for len(layer.tiles) > maxTiles {
		var oldestKey inkTileKey
		var oldestSeq uint64
		found := false
		for k, t := range layer.tiles {
			if t.lastUsed == layer.useSeq {
				continue
			}
			if !found || t.lastUsed < oldestSeq {
				oldestKey, oldestSeq, found = k, t.lastUsed, true
			}
		}
		if !found {
			return
		}
		delete(layer.tiles, oldestKey)
	}
}

func paintStrokes(paint *ui.Painter, rect ui.Rect, p palette, strokes []inkStroke, active inkStroke, liveMarker bool, key string, ox, oy, scale float32, layers *inkLayers) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	dpi := min(paint.Scale(), 2, 3000/max(rect.W, rect.H))
	visPlaneX, visPlaneY := (rect.X-ox)*dpi, (rect.Y-oy)*dpi
	baseX, baseY := int(math.Floor(float64(visPlaneX))), int(math.Floor(float64(visPlaneY)))
	fx, fy := visPlaneX-float32(baseX), visPlaneY-float32(baseY)
	visW, visH := rect.W*dpi, rect.H*dpi
	scaled := scale * dpi

	visCeilW := max(1, int(math.Ceil(float64(visW))))
	visCeilH := max(1, int(math.Ceil(float64(visH))))
	minTX := floorDiv(baseX, inkTileSize)
	maxTX := floorDiv(baseX+visCeilW-1, inkTileSize)
	minTY := floorDiv(baseY, inkTileSize)
	maxTY := floorDiv(baseY+visCeilH-1, inkTileSize)
	visibleTiles := (maxTX - minTX + 1) * (maxTY - minTY + 1)

	tileCanvasSide := inkTileSize + 2
	tileLocalRect := ui.Rect{W: float32(tileCanvasSide), H: float32(tileCanvasSide)}

	updateTileLayer := func(layer *inkTileLayer, marker bool, rev, resetRev uint64, count int) {
		if count == 0 {
			layer.tiles = nil
			layer.frame = inkLayerFrame{}
			return
		}
		target := inkLayerFrame{
			key:           key,
			rev:           rev,
			resetRev:      resetRev,
			sliceResetRev: layers.bounds.sliceResetRev,
			drawnIndex:    len(strokes),
			scale:         scaled,
			dpi:           dpi,
			dark:          p.dark,
		}
		prev := layer.frame
		sameView := layer.tiles != nil &&
			prev.key == target.key &&
			prev.scale == target.scale &&
			prev.dpi == target.dpi &&
			prev.dark == target.dark

		if !sameView || prev.resetRev != target.resetRev || prev.sliceResetRev != target.sliceResetRev || prev.drawnIndex > len(strokes) {
			layer.tiles = make(map[inkTileKey]*inkTile, visibleTiles)
			if marker {
				layers.stats.markerFull++
			} else {
				layers.stats.penFull++
			}
		} else if prev.rev != target.rev {
			// Pure tail append: invalidate only cached tiles overlapped by newly appended strokes.
			for i := prev.drawnIndex; i < len(strokes); i++ {
				stroke := strokes[i]
				if stroke.Marker != marker || len(stroke.Points) == 0 {
					continue
				}
				b := layers.bounds.boxes[i]
				margin := stroke.Width * scaled
				sMinX := int(math.Floor(float64(b.X*scaled-margin))) - 1
				sMaxX := int(math.Ceil(float64((b.X+b.W)*scaled+margin))) + 1
				sMinY := int(math.Floor(float64(b.Y*scaled-margin))) - 1
				sMaxY := int(math.Ceil(float64((b.Y+b.H)*scaled+margin))) + 1
				tMinX, tMaxX := floorDiv(sMinX, inkTileSize), floorDiv(sMaxX, inkTileSize)
				tMinY, tMaxY := floorDiv(sMinY, inkTileSize), floorDiv(sMaxY, inkTileSize)
				for ty := tMinY; ty <= tMaxY; ty++ {
					for tx := tMinX; tx <= tMaxX; tx++ {
						if tile, ok := layer.tiles[inkTileKey{tx, ty}]; ok {
							tile.dirty = true
						}
					}
				}
			}
			if marker {
				layers.stats.markerAppend++
			} else {
				layers.stats.penAppend++
			}
		}

		layer.frame = target
		layer.useSeq++
		seq := layer.useSeq

		for ty := minTY; ty <= maxTY; ty++ {
			for tx := minTX; tx <= maxTX; tx++ {
				tk := inkTileKey{tx, ty}
				tile := layer.tiles[tk]
				if tile != nil && !tile.dirty {
					tile.lastUsed = seq
					continue
				}
				tileDrawX := float32(1 - tx*inkTileSize)
				tileDrawY := float32(1 - ty*inkTileSize)
				hasOverlap := false
				for i, stroke := range strokes {
					if stroke.Marker == marker && strokeOverlapsRect(stroke, layers.bounds.boxes[i], tileDrawX, tileDrawY, scaled, tileLocalRect) {
						hasOverlap = true
						break
					}
				}
				if !hasOverlap {
					if tile == nil {
						tile = &inkTile{}
						layer.tiles[tk] = tile
					}
					tile.canvas = nil
					tile.empty = true
					tile.dirty = false
					tile.lastUsed = seq
					continue
				}
				if tile == nil {
					tile = &inkTile{}
					layer.tiles[tk] = tile
				}
				ensureCanvasSize(&tile.canvas, tileCanvasSide, tileCanvasSide)
				painted := 0
				// Each committed tile paints only direct stroke geometry (never another Canvas),
				// guaranteeing an acyclic retained Scene that survives GPU texture eviction.
				tile.canvas.Draw(paint, func(cp *ui.Painter) {
					for i, stroke := range strokes {
						if stroke.Marker == marker && strokeOverlapsRect(stroke, layers.bounds.boxes[i], tileDrawX, tileDrawY, scaled, tileLocalRect) {
							paintBoundedStroke(cp, stroke, layers.bounds.boxes[i], tileDrawX, tileDrawY, scaled, strokeColor(stroke, p))
							painted++
						}
					}
				})
				tile.empty = false
				tile.dirty = false
				tile.lastUsed = seq
				if marker {
					layers.stats.markerStrokes += painted
					layers.stats.markerTileDraws++
				} else {
					layers.stats.penStrokes += painted
					layers.stats.penTileDraws++
				}
			}
		}
		evictInkTiles(layer, max(48, visibleTiles+16))
	}

	compositeTiles := func(layer *inkTileLayer, opts ...ui.ImageOptions) {
		if len(layer.tiles) == 0 {
			return
		}
		visEndX := float32(baseX) + visW
		visEndY := float32(baseY) + visH
		for ty := minTY; ty <= maxTY; ty++ {
			tileTop := float32(ty * inkTileSize)
			startY := max(tileTop, float32(baseY))
			endY := min(tileTop+float32(inkTileSize), visEndY)
			if endY <= startY {
				continue
			}
			for tx := minTX; tx <= maxTX; tx++ {
				tile := layer.tiles[inkTileKey{tx, ty}]
				if tile == nil || tile.empty || tile.canvas == nil {
					continue
				}
				tileLeft := float32(tx * inkTileSize)
				startX := max(tileLeft, float32(baseX))
				endX := min(tileLeft+float32(inkTileSize), visEndX)
				if endX <= startX {
					continue
				}
				srcW, srcH := endX-startX, endY-startY
				tileSrc := ui.Rect{
					X: (startX - tileLeft) + fx + 1,
					Y: (startY - tileTop) + fy + 1,
					W: srcW,
					H: srcH,
				}
				tileDst := ui.Rect{
					X: rect.X + (startX-float32(baseX))/dpi,
					Y: rect.Y + (startY-float32(baseY))/dpi,
					W: srcW / dpi,
					H: srcH / dpi,
				}
				paint.ImageRegion(tile.canvas.Bitmap(), tileSrc, tileDst, opts...)
			}
		}
	}

	updateTileLayer(&layers.markers, true, layers.bounds.markerRev, layers.bounds.markerResetRev, layers.bounds.markerCount)
	if liveMarker {
		liveW, liveH := visCeilW+2, visCeilH+2
		ensureCanvasSize(&layers.liveMarkers, liveW, liveH)
		liveDrawX, liveDrawY := float32(1-baseX), float32(1-baseY)
		liveMinX, liveMaxX := baseX-1, baseX-1+liveW
		liveMinY, liveMaxY := baseY-1, baseY-1+liveH
		layers.liveMarkers.Draw(paint, func(cp *ui.Painter) {
			// One-way DAG edge: ephemeral liveMarkers reads committed marker tiles, never vice versa.
			for ty := minTY; ty <= maxTY; ty++ {
				ty0, ty1 := ty*inkTileSize, (ty+1)*inkTileSize
				if ty == maxTY {
					ty1++
				}
				iy0, iy1 := max(ty0, liveMinY), min(ty1, liveMaxY)
				if iy1 <= iy0 {
					continue
				}
				for tx := minTX; tx <= maxTX; tx++ {
					tile := layers.markers.tiles[inkTileKey{tx, ty}]
					if tile == nil || tile.empty || tile.canvas == nil {
						continue
					}
					tx0, tx1 := tx*inkTileSize, (tx+1)*inkTileSize
					if tx == maxTX {
						tx1++
					}
					ix0, ix1 := max(tx0, liveMinX), min(tx1, liveMaxX)
					if ix1 <= ix0 {
						continue
					}
					tileSrc := ui.Rect{
						X: float32(ix0 - tx*inkTileSize + 1),
						Y: float32(iy0 - ty*inkTileSize + 1),
						W: float32(ix1 - ix0),
						H: float32(iy1 - iy0),
					}
					liveDst := ui.Rect{
						X: float32(ix0 - liveMinX),
						Y: float32(iy0 - liveMinY),
						W: float32(ix1 - ix0),
						H: float32(iy1 - iy0),
					}
					cp.ImageRegion(tile.canvas.Bitmap(), tileSrc, liveDst)
				}
			}
			paintStroke(cp, active, liveDrawX, liveDrawY, scaled, strokeColor(active, p))
		})
		layers.stats.liveMarkerStrokes++
		// Composite the opaque marker layer once so overlaps keep their opacity.
		paint.ImageRegion(layers.liveMarkers.Bitmap(), ui.Rect{X: 1 + fx, Y: 1 + fy, W: visW, H: visH}, rect, ui.ImageOptions{Tint: p.mediaPaper.Alpha(.37)})
	} else {
		layers.liveMarkers = nil
		// Composite non-overlapping opaque marker tiles once each so overlaps keep their opacity.
		compositeTiles(&layers.markers, ui.ImageOptions{Tint: p.mediaPaper.Alpha(.37)})
	}

	updateTileLayer(&layers.pens, false, layers.bounds.penRev, layers.bounds.penResetRev, layers.bounds.penCount)
	compositeTiles(&layers.pens)
}

func (a *workspace) renderInkRetryPills(p palette) {
	d := &a.drawing
	if d.loadErr != nil {
		inkRetryPill(p, "ink-load-retry", "手写读取异常 · 重试", func() {
			if a.busy {
				a.notify()
				return
			}
			a.loadDrawing(a.bookID)
			a.notifyAll()
		})
	} else if d.saveFailed {
		inkRetryPill(p, "ink-save-retry", "有未保存笔迹 · 重试", func() { a.saveDrawing(d.data); a.notify() })
	}
}

func penOptionsWidthBucket(width float32) float32 {
	switch {
	case width < 194:
		return 180
	case width < 300:
		return 250
	case width < 380:
		return 340
	case width < 430:
		return 400
	default:
		return 500
	}
}

func (a *workspace) inkDock(p palette, mode workspaceMode, widthFn func() float32) {
	collapsedMemo := ui.NewMemo(func() bool {
		a.trackInk()
		a.trackUI()
		d := &a.drawing
		return mode != canvasMode && d.pdfDockCollapsed && d.tool == panTool
	})

	type inkDockKey struct {
		inkRev    uint64
		uiRev     uint64
		collapsed bool
		wrap      bool
		wrapW     float32
		size      float32
		btnH      float32
		barH      float32
		gap       float32
		padV      float32
		padH      float32
		closeSize float32
		optsWidth float32
	}
	dockStateMemo := ui.NewMemo(func() inkDockKey {
		a.trackInk()
		a.trackUI()
		d := &a.drawing
		var k inkDockKey
		if a.inkRev != nil {
			k.inkRev = a.inkRev.Peek()
		}
		if a.rev != nil {
			k.uiRev = a.rev.Peek()
		}
		if mode != canvasMode && d.pdfDockCollapsed && d.tool == panTool {
			k.collapsed = true
			return k
		}
		width := max(1, widthFn())
		touch := a.touchUI()
		size, btnH, barH, gap, padV, padH := float32(32), float32(32), float32(44), float32(4), float32(5), float32(7)
		closeSize := float32(26)
		if touch {
			size, btnH, barH, gap, padV, padH = 38, 38, 52, 5, 6, 9
			closeSize = 34
		}
		maxButtons := float32(10)
		if mode == pdfMode {
			maxButtons = 8
		}
		// A thumbnail rail or a dragged split can leave less than one row
		// even at the minimum button size. Keep the end buttons reachable.
		wrap := width < 236
		var wrapW float32
		if wrap {
			cols := float32(4)
			if mode == splitMode {
				cols = 5
			}
			padV, padH, gap = 4, 4, 2
			frame := 2*padH + 2 + (cols-1)*gap
			size = clamp(float32(math.Floor(float64((width-8-frame)/cols))), 20, 34)
			btnH, closeSize = 30, min(size, 30)
			barH = 2*btnH + gap + 2*padV + 2
			wrapW = frame + cols*size
		} else if avail := width - 24 - 2*padH - 12; avail > 0 && maxButtons*(size+gap) > avail {
			gap = 2
			if width < 360 {
				gap = 1
			}
			size = clamp(float32(math.Floor(float64((avail-maxButtons*gap)/maxButtons))), 20, size)
			btnH = min(btnH, max(30, size))
			closeSize = min(closeSize, size)
		}
		k.wrap = wrap
		k.wrapW = wrapW
		k.size = size
		k.btnH = btnH
		k.barH = barH
		k.gap = gap
		k.padV = padV
		k.padH = padH
		k.closeSize = closeSize
		if d.toolPrefs {
			k.optsWidth = penOptionsWidthBucket(width)
		}
		return k
	})

	ui.Dynamic(func() {
		if collapsedMemo.Get() {
			fabMemo := ui.NewMemo(func() [3]bool {
				a.trackInk()
				a.trackUI()
				return [3]bool{a.drawing.loadErr != nil, a.drawing.saveFailed, a.editing()}
			})
			ui.Dynamic(func() {
				_ = fabMemo.Get()
				d := &a.drawing
				icons := dockIcons[0]
				if p.dark {
					icons = dockIcons[1]
				}
				dockBtnSize := float32(38)
				if a.touchUI() {
					dockBtnSize = 44
				}
				ui.Column().Style(
					s.Position(s.Absolute), s.Left(16), s.Bottom(16), s.ZIndex(4),
					s.Align(s.Start), s.Gap(8), trFloatingBarStatic,
				).Children(func() {
					a.renderInkRetryPills(p)
					ui.Box().Key("ink-fab").Style(
						s.Radius(99),
						s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
						s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 12, Spread: -2, Color: p.shadow}),
					).Children(func() {
						designToolbarButton(p, icons[dockPen], "打开笔盒", dockBtnSize, false, a.editing(), func() {
							nextTool := d.effectiveLastWriteTool()
							d.pdfDockCollapsed = false
							d.tool, d.toolPrefs, d.penBrowseMode = nextTool, false, false
							d.syncBrushForTool(nextTool)
							a.notify()
						})
					})
				})
			})
			return
		}
		ui.Column().Key("ink-dock").Style(
			s.Position(s.Absolute), s.Bottom(16), s.Left(0), s.Right(0), s.ZIndex(4),
			s.Align(s.Center), s.Gap(10), trFloatingBarStatic,
		).Children(func() {
			retryMemo := ui.NewMemo(func() [2]bool {
				a.trackInk()
				a.trackUI()
				return [2]bool{a.drawing.loadErr != nil, a.drawing.saveFailed}
			})
			ui.Dynamic(func() {
				st := retryMemo.Get()
				if st[0] || st[1] {
					a.renderInkRetryPills(p)
				}
			})
			if mode != canvasMode {
				a.excerptTargetStrip(p, widthFn)
			}
			ui.Dynamic(func() {
				dk := dockStateMemo.Get()
				if dk.collapsed {
					return
				}
				d := &a.drawing
				icons := dockIcons[0]
				if p.dark {
					icons = dockIcons[1]
				}
				size, btnH, barH, gap, padV, padH, closeSize := dk.size, dk.btnH, dk.barH, dk.gap, dk.padV, dk.padH, dk.closeSize
				wrap := dk.wrap
				var wrapStyle s.Attr
				if wrap {
					wrapStyle = s.Of(s.Width(dk.wrapW), s.Wrap(true), s.Justify(s.Center))
				}
				if d.toolPrefs {
					a.penOptions(p, dk.optsWidth)
				}
				ui.Row().Style(
					s.Height(barH), s.Padding(padV, padH), s.Gap(gap), s.Radius(14), s.Align(s.Center), wrapStyle,
					s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
					s.Shadow(s.BoxShadow{X: 0, Y: 5, Blur: 14, Spread: -3, Color: p.shadow}),
				).Children(func() {
					a.inkButton(p, size, btnH, icPointer, "浏览与选择", d.tool == panTool, false, func() {
						d.tool, d.toolPrefs, d.penBrowseMode = panTool, false, true
						hapticSelection()
						a.notify()
					})
					toolButton := func(tool inkTool, icon *ui.SVG, label, baseTip string) {
						configurable := tool == penTool || tool == markerTool
						active := d.tool == tool
						tip := func() string {
							if active && configurable {
								return baseTip + " · 再次点击调整选项"
							}
							return baseTip
						}
						var cue inkButtonCue
						if active && configurable {
							cue.chevron = true
							cue.expanded = d.toolPrefs
							cueColor := d.penColor
							if tool == markerTool {
								cueColor = d.markerColor
							}
							cue.color, cue.hasColor = activeInkSwatchColor(tool, cueColor, p)
						}
						a.inkButtonWithCue(p, size, btnH, icon, label, tip, active, false, cue, func() {
							d.penBrowseMode = false
							hapticSelection()
							if d.tool == tool {
								if configurable {
									d.toolPrefs = !d.toolPrefs
								}
							} else {
								d.tool, d.toolPrefs = tool, false
								if tool == penTool || tool == markerTool {
									d.lastWriteTool = tool
									d.syncBrushForTool(tool)
								} else if tool == excerptTool {
									a.initExcerptTarget()
								}
							}
							a.notify()
						})
					}
					if mode != pdfMode {
						lassoTip := "套索"
						if mode == splitMode {
							lassoTip = "套索（画布笔迹）"
						}
						toolButton(lassoTool, icons[dockLasso], "套索", lassoTip)
					}
					toolButton(penTool, icons[dockPen], "钢笔", "钢笔")
					toolButton(markerTool, icons[dockHighlighter], "荧光笔", "荧光笔")
					eraserActive := d.tool == strokeEraser || d.tool == partialEraser
					eraserTip := func() string {
						if eraserActive {
							return "橡皮 · 再次点击调整选项"
						}
						return "橡皮"
					}
					eraserCue := inkButtonCue{chevron: eraserActive, expanded: d.toolPrefs}
					a.inkButtonWithCue(p, size, btnH, icons[dockEraser], "橡皮", eraserTip, eraserActive, false, eraserCue, func() {
						d.penBrowseMode = false
						hapticSelection()
						if d.tool != strokeEraser && d.tool != partialEraser {
							d.tool, d.toolPrefs = d.effectiveLastEraser(), false
						} else {
							d.toolPrefs = !d.toolPrefs
						}
						a.notify()
					})
					if mode != canvasMode {
						excerptTip := "框选摘录"
						if mode == splitMode {
							excerptTip = "框选摘录（PDF 原页）"
						}
						toolButton(excerptTool, icons[dockExcerpt], "框选摘录", excerptTip)
					}
					if !wrap {
						ui.Box().Style(s.Width(1), s.Height(18), s.Background(p.rule))
					}
					a.inkButtonTip(p, size, btnH, icons[dockUndo], "撤销手写", a.tooltipFuncWithShortcutID("撤销手写", scUndoInk), false, len(d.undo) == 0, func() {
						a.stepDrawing(true)
						a.notifyAll()
					})
					a.inkButtonTip(p, size, btnH, icons[dockRedo], "重做手写", a.tooltipFuncWithShortcutID("重做手写", scRedoInk), false, len(d.redo) == 0, func() {
						a.stepDrawing(false)
						a.notifyAll()
					})
					designToolbarButton(p, icClose, "收起笔盒", closeSize, false, false, func() {
						if mode == canvasMode {
							d.dockOpen = false
						} else {
							d.pdfDockCollapsed = true
						}
						d.toolPrefs, d.tool = false, panTool
						a.notify()
					}).Style(touchHitSlop(a.touchUI(), closeSize, closeSize))
				})
			})
		})
	})
}

func inkRetryPill(p palette, key, label string, onClick func()) {
	ui.ButtonBase().Key(key).Style(
		s.Height(28), s.Padding(0, 12, 0, 12), s.Radius(14),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(p.dangerWash), s.BorderWidth(1), s.BorderColor(p.danger.Alpha(.35)),
		trFloatingPillPress,
	).Label(label).OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.FontSize(11.5), s.FontWeight(550), s.TextColor(p.danger), s.SingleLine(true))
	})
}

type inkButtonCue struct {
	chevron  bool
	expanded bool
	hasColor bool
	color    s.Color
}

func activeInkSwatchColor(tool inkTool, colorIdx int, p palette) (s.Color, bool) {
	switch tool {
	case penTool:
		if colorIdx < 0 || colorIdx >= len(penColors) {
			colorIdx = 0
		}
		return strokeColor(inkStroke{Color: penColors[colorIdx]}, p), true
	case markerTool:
		if colorIdx < 0 || colorIdx >= len(markerColors) {
			colorIdx = 0
		}
		return strokeColor(inkStroke{Color: markerColors[colorIdx]}, p), true
	default:
		return s.Color{}, false
	}
}

func (a *workspace) inkButton(p palette, size, height float32, icon *ui.SVG, label string, active, disabled bool, action func()) {
	a.inkButtonTip(p, size, height, icon, label, func() string { return label }, active, disabled, action)
}

func (a *workspace) inkButtonTip(p palette, size, height float32, icon *ui.SVG, label string, tip func() string, active, disabled bool, action func()) {
	a.inkButtonWithCue(p, size, height, icon, label, tip, active, disabled, inkButtonCue{}, action)
}

func (a *workspace) inkButtonWithCue(p palette, size, height float32, icon *ui.SVG, label string, tip func() string, active, disabled bool, cue inkButtonCue, action func()) {
	fg := p.secondary
	var activeAttr, hoverAttr s.Attr
	if disabled {
		fg = p.quiet.Alpha(.38)
	} else if active {
		activeAttr = s.Of(
			s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
			s.Checked(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
		)
		fg = p.accent
	} else {
		hoverAttr = s.Hover(s.Background(p.hover))
	}
	icSize := float32(16)
	chevronSize, chevronInset := float32(8), float32(2)
	dotSize, dotInset := float32(7), float32(2)
	if height >= 36 {
		icSize = 18
		chevronSize, chevronInset = 9, 2.5
		dotSize, dotInset = 8, 2.5
	} else if size < 28 {
		chevronSize, chevronInset = 7, 1
		dotSize, dotInset = 6, 1
	}
	ui.ButtonBase().Key(label).Style(
		s.Width(size), s.Height(height),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Radius(8),
		activeAttr, hoverAttr, touchHitSlop(a.touchUI(), size, height), pressPoseAttr(disabled),
	).Label(label).Tooltip(tip).FocusRingColor(p.accent).Selected(active).Disabled(disabled).OnClick(action).Children(func() {
		ui.Icon(icon).Style(s.Width(icSize), s.Height(icSize), s.TextColor(fg))
		if cue.chevron {
			chev := icChevronUp
			if cue.expanded {
				chev = icChevronDown
			}
			ui.Icon(chev).Key("ink-cue-chevron").Style(
				s.Position(s.Absolute), s.Top(chevronInset), s.Right(chevronInset),
				s.Width(chevronSize), s.Height(chevronSize), s.TextColor(fg),
			).IgnoreInput(true)
		}
		if cue.hasColor {
			ui.Box().Key("ink-cue-swatch").Style(
				s.Position(s.Absolute), s.Bottom(dotInset), s.Right(dotInset),
				s.Width(dotSize), s.Height(dotSize), s.Radius(99),
				s.Background(cue.color), s.BorderWidth(1), s.BorderColor(p.elevated),
				trColorMicro,
			).IgnoreInput(true)
		}
	})
}

func (a *workspace) penOptions(p palette, paneWidth float32) {
	d := &a.drawing
	touch := a.touchUI()
	tight := paneWidth < 194
	penOnlyBtn := func(h float32) {
		if !touch {
			return
		}
		penOnly := d.penOnlyTouch || d.stylusDetected
		var activeAttr s.Attr
		if penOnly {
			activeAttr = s.Of(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent))
		}
		tip := "开启后仅触控笔可书写，单指拖动用于浏览"
		if penOnly {
			tip = "已开启仅触控笔书写；点击允许单指直接书写"
		}
		toggle := func() {
			if penOnly {
				d.penOnlyTouch = false
				d.stylusDetected = false
			} else {
				d.penOnlyTouch = true
			}
			a.notify()
		}
		btn := settingButtonWithHeight(p, h, "仅触控笔", nil, false, false, toggle).
			Style(touchHitSlop(true, 44, h), activeAttr).Selected(penOnly).Tooltip(tip)
		_ = btn
	}
	if d.tool == strokeEraser || d.tool == partialEraser {
		inkKey, isPDF := a.currentInkTarget()
		hasStrokes := len(d.strokes(inkKey)) > 0
		segH := float32(28)
		if touch {
			segH = 34
		}
		ui.Row().Key("pen-options").Style(s.Gap(6), s.Align(s.Center), s.Wrap(true), s.Justify(s.Center), trFloatingBarStatic).Children(func() {
			segmentsWithLayout(p, touch, segmentLayout{stackIcons: tight}, []segment[inkTool]{
				{"整笔橡皮", strokeEraser, icEraseStroke}, {"局部橡皮", partialEraser, icErasePart},
			}, d.tool, func(value inkTool) {
				d.tool = value
				d.lastEraser = value
				a.notify()
			})
			if hasStrokes {
				clearLabel := "清空画布"
				if isPDF {
					clearLabel = "清空本页"
				}
				settingButtonWithHeight(p, segH, clearLabel, icSettingDelete, true, a.busy, func() {
					beforeGen := d.historyGen
					a.commitStrokes(inkKey, nil)
					if d.historyGen != beforeGen {
						a.showUndoDrawingToast("已" + clearLabel + "笔迹")
					}
					a.notifyAll()
				}).Style(touchHitSlop(touch, 44, segH))
			}
			penOnlyBtn(segH)
		})
		return
	}
	if d.tool != penTool && d.tool != markerTool {
		return
	}
	colors := penColors
	labels := penColorLabels
	activeColor := d.penColor
	activeW := d.penSavedWidth
	if d.tool == markerTool {
		colors = markerColors
		labels = markerColorLabels
		activeColor = d.markerColor
		activeW = d.markerWidth
	}
	if activeW == 0 {
		activeW = 3.5
	}
	barH, swBtnW, swBtnH, swDot, wBtnW, wBtnH := float32(30), float32(20), float32(24), float32(14), float32(22), float32(24)
	if touch {
		barH, swBtnW, swBtnH, swDot, wBtnW, wBtnH = 40, 30, 32, 18, 32, 32
	}
	padX, gap := float32(10), float32(5)
	direction := s.Direction(s.Horizontal)
	stack := paneWidth < 300 || (touch && paneWidth < 430)
	if paneWidth < 380 {
		padX, gap = 6, 2
		swBtnW, wBtnW = min(swBtnW, 24), min(wBtnW, 24)
	}
	if stack {
		// Keep colors and line weights together, inside the stylus exclusion zone.
		direction = s.Direction(s.Vertical)
		barH, swBtnH, wBtnH = 58, 24, 24
		if touch {
			barH = 68
		}
	}
	swatches := func() {
		for i, label := range labels {
			color := strokeColor(inkStroke{Color: colors[i]}, p)
			selected := activeColor == i
			var swBorder s.Attr
			if selected {
				swBorder = s.Of(s.BorderWidth(2), s.BorderColor(p.ink))
			}
			ui.ButtonBase().Key(label).Style(
				s.Width(swBtnW), s.Height(swBtnH),
				s.Align(s.Center), s.Justify(s.Center),
				s.Checked(s.Background(s.Color{})),
				touchHitSlop(touch, swBtnW, swBtnH),
				selectScalePoseAttr(func() bool { return selected }),
			).Label(label).Tooltip(label).FocusRingColor(p.accent).Selected(selected).OnClick(func() {
				if d.tool == markerTool {
					d.markerColor = i
				} else {
					d.penColor = i
				}
				d.color = i
				a.notify()
			}).Children(func() {
				ui.Box().Style(
					s.Width(swDot), s.Height(swDot),
					s.Radius(swDot/2), s.Background(color), swBorder, trColorMicro,
				)
			})
		}
	}
	weights := func() {
		for i, width := range penWidths {
			selected := activeW == width
			var activeAttr, hoverAttr s.Attr
			dotColor := p.quiet
			if selected {
				activeAttr = s.Of(
					s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
					s.Checked(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
				)
				dotColor = p.accent
			} else {
				hoverAttr = s.Hover(s.Background(p.hover))
			}
			r := width + 2.5
			if touch {
				r += 1.5
			}
			ui.ButtonBase().Key(width).Style(
				s.Width(wBtnW), s.Height(wBtnH),
				s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
				activeAttr, hoverAttr, touchHitSlop(touch, wBtnW, wBtnH), selectScalePoseAttr(func() bool { return selected }),
			).Label(penWidthLabels[i]).Tooltip("粗细：" + penWidthLabels[i]).FocusRingColor(p.accent).Selected(selected).OnClick(func() {
				if d.tool == markerTool {
					d.markerWidth = width
				} else {
					d.penSavedWidth = width
				}
				d.penWidth = width
				a.notify()
			}).Children(func() {
				ui.Box().Style(s.Width(r), s.Height(r), s.Radius(r/2), s.Background(dotColor), trColorMicro)
			})
		}
		if d.tool == penTool {
			shapeH := float32(24)
			if touch && !stack {
				shapeH = 30
			}
			var shapeActive s.Attr
			shapeTip := "图形吸附（已关闭）：点击开启自动规整直线与几何图形"
			if !d.shapeOff {
				shapeActive = s.Of(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent))
				shapeTip = "图形吸附（已开启）：画完停顿自动规整直线与几何图形"
			}
			toggleShape := func() {
				d.shapeOff = !d.shapeOff
				a.notify()
			}
			var shape ui.Element
			if tight {
				shape = designToolbarButton(p, icSnapShapes, "图形吸附", shapeH, false, false, toggleShape).
					Style(touchHitSlop(touch, shapeH, shapeH))
			} else {
				shape = settingButtonWithHeight(p, shapeH, "图形吸附", icSnapShapes, false, false, toggleShape).
					Style(touchHitSlop(touch, 44, shapeH))
			}
			shape.Style(shapeActive).Selected(!d.shapeOff).Tooltip(shapeTip)
		}
		if touch {
			btnH := float32(24)
			if !stack {
				btnH = 30
			}
			penOnlyBtn(btnH)
		}
	}
	ui.Row().Key("pen-options").Style(
		direction, s.Height(barH), s.Padding(0, padX), s.Radius(min(20, barH/2)), s.Gap(gap), s.Align(s.Center), s.Justify(s.Center),
		s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
		s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 12, Spread: -2, Color: p.shadow}),
		trFloatingBarStatic,
	).Children(func() {
		ui.Row().Style(s.Gap(gap), s.Align(s.Center)).Children(swatches)
		if !stack {
			ui.Box().Style(s.Width(1), s.Height(18), s.Background(p.rule))
		}
		ui.Row().Style(s.Gap(gap), s.Align(s.Center)).Children(weights)
	})
}

type excerptParentOption struct {
	id    string
	title string
	depth int
}

const excerptTopLevelLabel = "顶层（无上级）"

func (a *workspace) defaultExcerptParentID() string {
	parentID := a.selected
	if parentID == a.tree.root {
		parentID = ""
	}
	if parentID != "" {
		if _, ok := a.tree.notes[parentID]; !ok {
			parentID = ""
		}
	}
	if parentID == "" && a.scope != "" && a.scope != a.tree.root {
		if _, ok := a.tree.notes[a.scope]; ok {
			parentID = a.scope
		}
	}
	return parentID
}

func (a *workspace) initExcerptTarget() {
	a.drawing.excerptTargetParent = a.defaultExcerptParentID()
	a.drawing.excerptTargetSet = true
	a.drawing.excerptLastNoteID = ""
}

func (a *workspace) resolvedExcerptParentID() string {
	if !a.drawing.excerptTargetSet {
		return a.defaultExcerptParentID()
	}
	id := a.drawing.excerptTargetParent
	if id == "" || id == a.tree.root {
		return ""
	}
	if _, ok := a.tree.notes[id]; !ok {
		return ""
	}
	return id
}

func (a *workspace) setExcerptTargetParent(id string) {
	if id == a.tree.root {
		id = ""
	}
	if id != "" {
		if _, ok := a.tree.notes[id]; !ok {
			id = ""
		}
	}
	a.drawing.excerptTargetParent = id
	a.drawing.excerptTargetSet = true
}

func (a *workspace) setExcerptChildMode(child bool) {
	if a.editing() || a.drawing.excerptChildMode == child {
		return
	}
	a.drawing.excerptChildMode = child
	if child {
		candidate := a.drawing.excerptLastNoteID
		if candidate == "" || candidate == a.tree.root {
			candidate = a.selected
		}
		if candidate != "" && candidate != a.tree.root {
			if _, ok := a.tree.notes[candidate]; ok {
				a.drawing.excerptTargetParent = candidate
				a.drawing.excerptTargetSet = true
			}
		}
	}
	hapticSelection()
	a.notify()
}

func (a *workspace) excerptTargetStrip(p palette, widthFn func() float32) {
	showStripMemo := ui.NewMemo(func() bool {
		a.trackInk()
		a.trackUI()
		return a.drawing.tool == excerptTool
	})

	ui.Show(func() bool { return showStripMemo.Get() }, func() {
		parentOpenSig := ui.NewSignal(false)
		parentQuerySig := ui.NewSignal("")

		curParentMemo := ui.NewMemo(func() string {
			a.trackInk()
			a.trackUI()
			return a.resolvedExcerptParentID()
		})
		isParentSelected := ui.NewSelector(curParentMemo)

		targetTitleMemo := ui.NewMemo(func() string {
			a.trackInk()
			a.trackUI()
			id := a.resolvedExcerptParentID()
			if id != "" && id != a.tree.root {
				if n, ok := a.tree.notes[id]; ok {
					return noteTitle(n)
				}
			}
			return excerptTopLevelLabel
		})

		childModeMemo := ui.NewMemo(func() bool {
			a.trackInk()
			a.trackUI()
			return a.drawing.excerptChildMode
		})

		editingMemo := ui.NewMemo(func() bool {
			a.trackUI()
			return a.editing()
		})

		ui.Watch(func() bool { return editingMemo.Get() }, func(editing, _ bool) {
			if editing && parentOpenSig.Peek() {
				parentOpenSig.Set(false)
			}
		})

		type stripLayout struct {
			touch      bool
			stack      bool
			showPrefix bool
			titleMaxW  float32
			popW       float32
		}
		layoutMemo := ui.NewMemo(func() stripLayout {
			a.trackUI()
			paneWidth := max(1, widthFn())
			touch := a.touchUI()
			stack := paneWidth < 340 || (touch && paneWidth < 400)
			showPrefix := paneWidth >= 420 && !stack
			titleMaxW := clamp(paneWidth-260, 72, 180)
			if stack {
				titleMaxW = clamp(paneWidth-96, 80, 220)
			}
			popW := min(float32(280), max(float32(200), paneWidth-24))
			return stripLayout{
				touch:      touch,
				stack:      stack,
				showPrefix: showPrefix,
				titleMaxW:  titleMaxW,
				popW:       popW,
			}
		})

		var allParents []excerptParentOption
		var parentsLoaded bool
		var loadedTreeID uint64
		loadParents := func() []excerptParentOption {
			if parentsLoaded && loadedTreeID == a.tree.id {
				return allParents
			}
			depths := a.noteDepths()
			allParents = make([]excerptParentOption, 0, len(a.tree.order)+1)
			allParents = append(allParents, excerptParentOption{id: "", title: excerptTopLevelLabel, depth: 0})
			for _, cid := range a.tree.order {
				if cid == "" || cid == a.tree.root {
					continue
				}
				allParents = append(allParents, excerptParentOption{
					id:    cid,
					title: noteTitle(a.tree.notes[cid]),
					depth: depths[cid],
				})
			}
			parentsLoaded = true
			loadedTreeID = a.tree.id
			return allParents
		}

		filteredMemo := ui.NewMemoFunc(func() []excerptParentOption {
			if !parentOpenSig.Get() {
				return nil
			}
			a.trackUI()
			opts := loadParents()
			q := strings.ToLower(strings.TrimSpace(parentQuerySig.Get()))
			if q == "" {
				return opts
			}
			var out []excerptParentOption
			for _, opt := range opts {
				if strings.Contains(strings.ToLower(opt.title), q) {
					out = append(out, opt)
				}
			}
			return out
		}, slices.Equal)

		modePill := func(key, title, tip string, activeFn func() bool, onClick func()) {
			ui.ButtonBase().Key(key).Style(
				s.Radius(99),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Dynamic(func() s.Attr {
					lo := layoutMemo.Get()
					pillH := float32(26)
					if lo.touch {
						pillH = 32
					}
					active := activeFn()
					disabled := editingMemo.Get()
					var stateAttr s.Attr
					fg := p.secondary
					if active {
						fg = p.accent
						stateAttr = s.Of(
							s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
							s.Checked(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
						)
					} else if !disabled {
						stateAttr = s.Of(
							s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
							s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
						)
					}
					return s.Of(
						s.Height(pillH), s.Padding(0, 10),
						s.TextColor(fg), stateAttr,
						touchHitSlop(lo.touch, 44, pillH), pressPoseAttr(disabled),
					)
				}),
			).Label(title).Tooltip(tip).FocusRingColor(p.accent).Selected(activeFn).Disabled(editingMemo).OnClick(func() {
				if a.editing() {
					return
				}
				onClick()
			}).Children(func() {
				ui.Text(title).Style(
					s.SingleLine(true),
					s.Dynamic(func() s.Attr {
						lo := layoutMemo.Get()
						fs := float32(12)
						if lo.touch {
							fs = 12.5
						}
						weight := 500
						if activeFn() {
							weight = 550
						}
						return s.Of(s.FontSize(fs), s.FontWeight(weight))
					}),
				)
			})
		}

		ui.Row().Key("excerpt-target-strip").Style(
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
			s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 12, Spread: -2, Color: p.shadow}),
			trFloatingBarStatic,
			s.Dynamic(func() s.Attr {
				lo := layoutMemo.Get()
				stripH, padX, gap := float32(38), float32(10), float32(8)
				if lo.touch {
					stripH, padX, gap = 44, 12, 8
				}
				if lo.stack {
					return s.Of(
						s.Direction(s.Vertical),
						s.MinHeight(stripH),
						s.Padding(6, 10),
						s.Radius(14),
						s.Gap(6),
					)
				}
				return s.Of(
					s.Direction(s.Horizontal),
					s.Height(stripH),
					s.Padding(0, padX),
					s.Radius(99),
					s.Gap(gap),
				)
			}),
		).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Icon(icFolder).Style(s.Width(15), s.Height(15), s.TextColor(p.secondary), s.NoShrink(true))
				ui.Show(func() bool { return layoutMemo.Get().showPrefix }, func() {
					ui.Text("摘录至").Style(
						s.FontWeight(500), s.TextColor(p.secondary), s.SingleLine(true),
						s.Dynamic(func() s.Attr {
							if layoutMemo.Get().touch {
								return s.FontSize(12.5)
							}
							return s.FontSize(12)
						}),
					)
				})
				targetBtn := ui.ButtonBase().Key("excerpt-target-btn").Style(
					s.Padding(0, 10), s.Radius(99),
					s.Background(p.tint), s.TextColor(p.accent),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Dynamic(func() s.Attr {
						lo := layoutMemo.Get()
						pillH := float32(26)
						if lo.touch {
							pillH = 32
						}
						disabled := editingMemo.Get()
						var hoverAttr s.Attr
						if !disabled {
							hoverAttr = s.Of(
								s.Hover(s.Background(p.tintBorder.Alpha(.45))),
								s.Pressed(s.Background(p.tintBorder.Alpha(.65))),
							)
						}
						return s.Of(
							s.Height(pillH), hoverAttr,
							touchHitSlop(lo.touch, 44, pillH), pressPoseAttr(disabled),
						)
					}),
				).Label("选择摘录目标分组").Tooltip("切换摘录归属分组").FocusRingColor(p.accent).Disabled(editingMemo).OnClick(func() {
					if a.editing() {
						return
					}
					next := !parentOpenSig.Peek()
					if next {
						parentQuerySig.Set("")
					}
					parentOpenSig.Set(next)
				})
				targetBtn.Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
						ui.Text(func() string {
							return targetTitleMemo.Get()
						}).Style(
							s.FontWeight(550), s.TextColor(p.accent), s.SingleLine(true), s.Ellipsis("…"),
							s.Dynamic(func() s.Attr {
								lo := layoutMemo.Get()
								fs := float32(12)
								if lo.touch {
									fs = 12.5
								}
								return s.Of(s.FontSize(fs), s.MaxWidth(lo.titleMaxW))
							}),
						)
						ui.Icon(icChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(p.accent), s.NoShrink(true))
					})
				})
				ui.PopoverBase(targetBtn, parentOpenSig, func(panel ui.Element) {
					panel.Key("excerpt-target-popover").Style(
						s.MaxHeight(300), s.Radius(10), s.Overflow(s.Clip),
						s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
						s.Shadow(
							s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
							s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -6, Color: p.shadow},
						),
						trPopover,
						s.Dynamic(func() s.Attr {
							return s.Width(layoutMemo.Get().popW)
						}),
					)
					rowH := float32(32)
					if a.touchUI() {
						rowH = 40
					}
					ui.Column().Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
						ui.Box().Style(s.Width(s.Fill), s.Padding(8), s.NoShrink(true)).Children(func() {
							ui.SearchField(parentQuerySig).Placeholder("搜索目标分组…").Label("搜索目标分组").
								Style(s.Width(s.Fill), s.Height(32), s.Radius(7), s.FontSize(12.5),
									s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink))
						})
						horizontalRule(p)
						ui.Show(func() bool { return len(filteredMemo.Get()) == 0 }, func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Text("无匹配分组").Style(s.FontSize(12.5), s.TextColor(p.quiet))
							})
						})
						list := ui.List(filteredMemo, func(opt excerptParentOption) string { return opt.id }, func(opt excerptParentOption, _ ui.ListRow) {
							padLeft := float32(10 + min(opt.depth, 5)*14)
							ui.ButtonBase().Key("ex-parent-"+opt.id).Label(opt.title).Style(
								s.Width(s.Fill), s.Height(rowH), s.Padding(0, 10, 0, padLeft), s.Align(s.Center), s.Gap(6),
								s.Hover(s.Background(p.hover)),
								s.Pressed(s.Background(p.pressed)),
								s.Dynamic(func() s.Attr {
									if isParentSelected.Is(opt.id) {
										return s.Of(s.Background(p.tint), s.TextColor(p.accent))
									}
									return s.Of(s.TextColor(p.ink))
								}),
							).FocusRingColor(p.accent).OnClick(func() {
								if a.editing() {
									parentOpenSig.Set(false)
									return
								}
								a.setExcerptTargetParent(opt.id)
								parentOpenSig.Set(false)
								hapticSelection()
								a.notify()
							}).Children(func() {
								ui.Icon(icFolder).Style(s.Width(14), s.Height(14), s.NoShrink(true))
								ui.Text(opt.title).Style(s.FontSize(12.5), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
								ui.Show(func() bool { return isParentSelected.Is(opt.id) }, func() {
									ui.Icon(icCheck).Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
								})
							})
						})
						list.RowHeight(rowH).Key("excerpt-parent-list").Label("摘录目标分组列表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(240))
					})
				})
			})
			ui.Show(func() bool { return !layoutMemo.Get().stack }, func() {
				ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.rule))
			})
			ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				modePill("excerpt-mode-sibling", "同级追加", "连续摘录追加为当前目标分组的同级子卡片", func() bool { return !childModeMemo.Get() }, func() {
					a.setExcerptChildMode(false)
				})
				modePill("excerpt-mode-child", "缩进子级", "连续摘录逐级缩进为上一条的子级", func() bool { return childModeMemo.Get() }, func() {
					a.setExcerptChildMode(true)
				})
			})
		})
	})
}
