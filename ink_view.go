package main

import (
	"fmt"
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
	stroke      inkStroke
	lastMove    time.Time
	scale       float32
	shapeTried  bool
	regularized []inkPoint
}

type inkFrame struct {
	key           string
	revision      uint64
	ox, oy, scale float32
	dpi           float32
	width, height int
	dark          bool
}

type inkLayers struct {
	markers, pens *ui.Canvas
	frame         inkFrame
	bounds        strokeBoundsCache
	hadLiveMarker bool
}

type drawingState struct {
	data             notebook.Drawing
	loadErr          error
	saveFailed       bool
	undo             []notebook.Drawing
	redo             []notebook.Drawing
	gesture          inkGesture
	lasso            []inkPoint
	selected         []int
	tool             inkTool
	color            int
	penWidth         float32
	shapeOff         bool
	dockOpen         bool
	pdfDockCollapsed bool
	toolPrefs        bool
	penBrowseMode    bool
	strokeConsumed   bool
	canvas           inkLayers
	pdf              inkLayers
	shapeSnapAt      time.Time
	shapeSnapKey     string
	shapeSnapPoints  []inkPoint
	shapeSnapWidth   float32
	shapeCancel      func()
}

func (d *drawingState) canvasToolActive() bool {
	switch d.tool {
	case penTool, markerTool, strokeEraser, partialEraser, lassoTool:
		return true
	}
	return false
}

var penColors = [...]string{"", "#0A66FF", "#DF343B", "#149B79"}
var markerColors = [...]string{"#F4C545", "#56B4FF", "#FF7D97", "#36BF97"}
var penColorLabels = [...]string{"默认色", "钴蓝", "红色", "绿色"}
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
	a.drawing = drawingState{}
	a.shapeSnapAt = time.Time{}
	a.shapeSnapKey = ""
	if a.store == nil || bookID == "" {
		return
	}
	data, pending := a.drawingWrites.latest(bookID)
	var rec notebook.DrawingRecovery
	if !pending {
		var err error
		data, rec, err = a.store.ReadDrawingWithRecovery(bookID)
		if err != nil {
			a.drawing.loadErr = err
			a.showError(err)
			return
		}
	}
	a.drawing.data = data
	a.drawing.saveFailed = false
	a.drawing.loadErr = nil
	if rec.Recovered {
		a.showMessage("检测到受损的手写记录，已自动恢复有效笔迹", false)
	}
}

func (d *drawingState) strokes(key string) []inkStroke {
	if key == "" {
		return d.data.Ink
	}
	return d.data.Pages[key]
}

func (a *workspace) drawingSyncBlocked() bool {
	if !a.webdavBusy {
		return false
	}
	a.showMessage("正在同步云端笔记，请稍候再修改手写批注", false)
	return true
}

func (a *workspace) saveDrawing(next notebook.Drawing) bool {
	if a.drawingSyncBlocked() || a.busy {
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
	if win := a.window(); win != nil {
		a.drawing.saveFailed = false
		a.drawingWrites.enqueue(a.store, drawingSave{bookID: a.bookID, before: before, after: next}, func(err error) {
			win.Update(func() {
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
	if a.drawingSyncBlocked() || a.busy || a.bookID == "" {
		return false
	}
	if !a.saveDrawing(next) {
		return false
	}
	d := &a.drawing
	d.undo = pushDrawing(d.undo, d.data)
	d.data, d.redo = next, nil
	d.lasso, d.selected = nil, nil
	return true
}

func (a *workspace) commitStrokes(key string, next []inkStroke) {
	data := a.drawing.data
	if key == "" {
		data.Ink = next
	} else {
		pages := make(map[string][]inkStroke, len(data.Pages)+1)
		for page, ink := range data.Pages {
			pages[page] = ink
		}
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
	if a.drawingSyncBlocked() || a.busy {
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
	d.lasso, d.selected = nil, nil
	d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
	a.shapeSnapAt = time.Time{}
	if key := diffDrawingPageKey(prevData.Pages, next.Pages); key != "" {
		if colon := strings.LastIndex(key, ":"); colon > 0 {
			docID := key[:colon]
			if pageIdx, err := strconv.Atoi(key[colon+1:]); err == nil && pageIdx >= 0 {
				if docID == a.pdf.document && pageIdx != a.pdf.page && a.mode != canvasMode {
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
	if ev.Pointer == ui.PointerTouch && len(gesture.stroke.Points) > 0 && gesture.tool != excerptTool && gesture.tool != lassoTool {
		return true
	}
	switch ev.Kind {
	case ui.PointerPress:
		isPenEraser := ev.Pointer == ui.PointerPen && ev.Button == 1
		if !accept || (ev.Button != 0 && !isPenEraser) || a.editing() || a.busy {
			return false
		}
		tool := d.tool
		autoPen := false
		if isPenEraser {
			if tool != partialEraser {
				tool = strokeEraser
			}
		} else if tool == panTool && ev.Pointer == ui.PointerPen && a.stylusAutoDraw() {
			tool = penTool
			autoPen = true
		}
		if tool == panTool || ev.Pointer == ui.PointerTouch && tool != excerptTool && tool != lassoTool ||
			key != "" && tool == lassoTool || key == "" && tool == excerptTool {
			return false
		}
		if a.webdavBusy {
			a.drawingSyncBlocked()
			a.notify()
			return false
		}
		if autoPen {
			d.tool = penTool
		}
		width := d.penWidth
		if width == 0 {
			width = 3.5
		}
		marker := tool == markerTool
		color := penColors[d.color]
		if marker {
			width *= 4
			color = markerColors[d.color]
		}
		d.dockOpen = d.dockOpen || key == ""
		d.lasso, d.selected = nil, nil
		if key == "" {
			a.cardMenuOpen = false
			d.strokeConsumed = true
		}
		width /= scale
		a.cancelShapeCheck()
		*gesture = inkGesture{key: key, tool: tool, lastMove: now, scale: scale,
			stroke: inkStroke{Points: []inkPoint{point}, Width: width, Color: color, Marker: marker}}
		return true
	case ui.PointerMove, ui.PointerRelease, ui.PointerCancel:
		if len(gesture.stroke.Points) == 0 || gesture.key != key {
			return false
		}
		if ev.Kind == ui.PointerCancel {
			a.cancelShapeCheck()
			*gesture = inkGesture{}
			d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
			a.shapeSnapAt = time.Time{}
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
				a.shapeSnapAt = time.Time{}
				if !d.shapeOff && gesture.tool == penTool && len(gesture.stroke.Points) >= 4 {
					a.scheduleShapeCheck(470 * time.Millisecond)
				} else {
					a.cancelShapeCheck()
				}
			}
			return true
		}
		a.cancelShapeCheck()
		if distance(point, last)*scale > 4 {
			gesture.regularized = nil
			d.shapeSnapAt, d.shapeSnapPoints = time.Time{}, nil
			a.shapeSnapAt = time.Time{}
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
	if len(g.regularized) > 1 && !instant && !reduceMotion {
		a.shapeSnapAt = now
		a.shapeSnapKey = g.key
		d.shapeSnapAt = now
		d.shapeSnapKey = g.key
		d.shapeSnapPoints = slices.Clone(g.regularized)
		d.shapeSnapWidth = g.stroke.Width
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

func (a *workspace) editLasso(action string) {
	d := &a.drawing
	if len(d.selected) == 0 {
		return
	}
	if action == "color" {
		d.color = (d.color + 1) % len(penColors)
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
		if action == "color" {
			stroke.Color = penColors[d.color]
			if stroke.Marker {
				stroke.Color = markerColors[d.color]
			}
			next.Ink = append(next.Ink, stroke)
		}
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

func paintStrokes(paint *ui.Painter, rect ui.Rect, p palette, strokes []inkStroke, active inkStroke, liveMarker bool, key string, ox, oy, scale float32, layers *inkLayers) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	dpi := min(paint.Scale(), 2, 3000/max(rect.W, rect.H))
	x, y := (ox-rect.X)*dpi, (oy-rect.Y)*dpi
	frame := inkFrame{key: key, revision: layers.bounds.revision, ox: x, oy: y, scale: scale * dpi, dpi: dpi, dark: p.dark,
		width: int(math.Ceil(float64(rect.W * dpi))), height: int(math.Ceil(float64(rect.H * dpi)))}
	updated := frame != layers.frame
	hasMarker, hasPen := liveMarker, false
	if updated {
		for _, stroke := range strokes {
			hasMarker = hasMarker || stroke.Marker
			hasPen = hasPen || !stroke.Marker
		}
		if !hasMarker {
			layers.markers = nil
		}
		if !hasPen {
			layers.pens = nil
		}
	} else {
		hasMarker, hasPen = liveMarker || layers.markers != nil, layers.pens != nil
	}
	drawLayer := func(layer **ui.Canvas, marker, live bool) {
		repaint := updated || live
		if *layer == nil {
			*layer = ui.NewCanvas(frame.width, frame.height)
			repaint = true
		} else if w, h := (*layer).Size(); w != frame.width || h != frame.height {
			*layer = ui.NewCanvas(frame.width, frame.height)
			repaint = true
		}
		if repaint {
			(*layer).Draw(paint, func(cp *ui.Painter) {
				for i, stroke := range strokes {
					if stroke.Marker == marker {
						paintBoundedStroke(cp, stroke, layers.bounds.boxes[i], x, y, frame.scale, strokeColor(stroke, p))
					}
				}
				if marker && liveMarker {
					paintStroke(cp, active, x, y, frame.scale, strokeColor(active, p))
				}
			})
		}
		options := ui.ImageOptions{}
		if marker {
			// Composite the opaque marker layer once so overlaps keep their opacity.
			options.Tint = p.mediaPaper.Alpha(.37)
		}
		paint.ImageRegion((*layer).Bitmap(), ui.Rect{}, rect, options)
	}
	if hasMarker {
		drawLayer(&layers.markers, true, liveMarker || layers.hadLiveMarker)
	}
	if hasPen {
		drawLayer(&layers.pens, false, false)
	}
	layers.frame, layers.hadLiveMarker = frame, liveMarker
}

func (a *workspace) inkDock(p palette, mode workspaceMode, width float32) {
	ui.Dynamic(func() {
		a.trackInk()
		a.trackUI()
		d := &a.drawing
		icons := dockIcons[0]
		if p.dark {
			icons = dockIcons[1]
		}
		if mode != canvasMode && d.pdfDockCollapsed && d.tool == panTool {
			dockBtnSize := float32(38)
			if a.touchUI() {
				dockBtnSize = 44
			}
			ui.Box().Key("ink-fab").Style(
				s.Position(s.Absolute), s.Left(16), s.Bottom(16), s.ZIndex(4), s.Radius(99),
				s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
				s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 12, Spread: -2, Color: p.shadow}),
				trFloatingBarStatic,
			).Children(func() {
				designToolbarButton(p, icons[dockPen], "打开笔盒", dockBtnSize, false, a.editing(), func() {
					d.pdfDockCollapsed = false
					a.notify()
				})
			})
			return
		}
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
		var wrapStyle s.Attr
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
			wrapStyle = s.Of(s.Width(frame+cols*size), s.Wrap(true), s.Justify(s.Center))
		} else if avail := width - 24 - 2*padH - 12; avail > 0 && maxButtons*(size+gap) > avail {
			gap = 2
			if width < 360 {
				gap = 1
			}
			size = clamp((avail-maxButtons*gap)/maxButtons, 20, size)
			btnH = min(btnH, max(30, size))
			closeSize = min(closeSize, size)
		}
		ui.Column().Key("ink-dock").Style(
			s.Position(s.Absolute), s.Bottom(16), s.Left(0), s.Right(0), s.ZIndex(4),
			s.Align(s.Center), s.Gap(10), trFloatingBarStatic,
		).Children(func() {
			if d.loadErr != nil {
				inkRetryPill(p, "ink-load-retry", "手写读取异常 · 重试", func() {
					if a.drawingSyncBlocked() || a.busy {
						a.notify()
						return
					}
					a.loadDrawing(a.bookID)
					a.notifyAll()
				})
			} else if d.saveFailed {
				inkRetryPill(p, "ink-save-retry", "有未保存笔迹 · 重试", func() { a.saveDrawing(d.data); a.notify() })
			}
			if d.toolPrefs {
				a.penOptions(p, width)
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
				toolButton := func(tool inkTool, icon *ui.SVG, label string) {
					configurable := tool == penTool || tool == markerTool
					active := d.tool == tool
					tip := func() string {
						if active && configurable {
							return label + " · 再次点击调整选项"
						}
						return label
					}
					var cue inkButtonCue
					if active && configurable {
						cue.chevron = true
						cue.expanded = d.toolPrefs
						cue.color, cue.hasColor = activeInkSwatchColor(tool, d.color, p)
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
						}
						a.notify()
					})
				}
				if mode != pdfMode {
					toolButton(lassoTool, icons[dockLasso], "套索")
				}
				toolButton(penTool, icons[dockPen], "钢笔")
				toolButton(markerTool, icons[dockHighlighter], "荧光笔")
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
						d.tool, d.toolPrefs = strokeEraser, false
					} else {
						d.toolPrefs = !d.toolPrefs
					}
					a.notify()
				})
				if mode != canvasMode {
					toolButton(excerptTool, icons[dockExcerpt], "框选摘录")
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
	if active {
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
	if d.tool == strokeEraser || d.tool == partialEraser {
		ui.Row().Key("pen-options").Style(trFloatingBarStatic).Children(func() {
			segmentsWithLayout(p, touch, segmentLayout{stackIcons: tight}, []segment[inkTool]{
				{"整笔橡皮", strokeEraser, icEraseStroke}, {"局部橡皮", partialEraser, icErasePart},
			}, d.tool, func(value inkTool) {
				d.tool = value
				a.notify()
			})
		})
		return
	}
	if d.tool != penTool && d.tool != markerTool {
		return
	}
	colors := penColors
	labels := penColorLabels
	if d.tool == markerTool {
		colors = markerColors
		labels = markerColorLabels
	}
	barH, swBtnW, swBtnH, swDot, wBtnW, wBtnH := float32(30), float32(20), float32(24), float32(14), float32(22), float32(24)
	if touch {
		barH, swBtnW, swBtnH, swDot, wBtnW, wBtnH = 40, 30, 32, 18, 32, 32
	}
	padX, gap := float32(10), float32(5)
	direction := s.Direction(s.Horizontal)
	stack := paneWidth < 300
	if paneWidth < 380 {
		padX, gap = 6, 2
		swBtnW, wBtnW = min(swBtnW, 24), min(wBtnW, 24)
	}
	if stack {
		// Keep colors and line weights together, inside the stylus exclusion zone.
		direction = s.Direction(s.Vertical)
		barH, swBtnH, wBtnH = 58, 24, 24
	}
	swatches := func() {
		for i, label := range labels {
			color := strokeColor(inkStroke{Color: colors[i]}, p)
			selected := d.color == i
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
		activeW := d.penWidth
		if activeW == 0 {
			activeW = 3.5
		}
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
			if !d.shapeOff {
				shapeActive = s.Of(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder))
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
			shape.Style(shapeActive).Selected(!d.shapeOff).Tooltip("画完停顿自动规整直线与几何图形")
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
