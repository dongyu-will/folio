package main

import (
	"container/list"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var registerMathFontsOnce sync.Once

func ensureMathFontsRegistered() {
	registerMathFontsOnce.Do(func() {
		for _, asset := range mathfmt.Fonts() {
			_ = ui.RegisterFont(asset.Data, asset.Family)
		}
	})
}

type mathGlyphKey struct {
	family string
	text   string
	sizeQ  int32
}

type mathGlyphEntry struct {
	key    mathGlyphKey
	glyphs []ui.Glyph
}

var mathGlyphCache = struct {
	mu      sync.Mutex
	entries map[mathGlyphKey]*list.Element
	order   list.List
}{
	entries: make(map[mathGlyphKey]*list.Element, 512),
}

const mathGlyphCacheCap = 2048

func clearMathGlyphCache() {
	mathGlyphCache.mu.Lock()
	defer mathGlyphCache.mu.Unlock()
	mathGlyphCache.entries = make(map[mathGlyphKey]*list.Element, 512)
	mathGlyphCache.order.Init()
}

func shapeMathGlyph(family, text string, size float32) []ui.Glyph {
	if text == "" || size <= 0 {
		return nil
	}
	q := int32(math.Round(float64(size) * 10))
	if q < 10 {
		q = 10
	}
	key := mathGlyphKey{family: family, text: text, sizeQ: q}

	mathGlyphCache.mu.Lock()
	if el, ok := mathGlyphCache.entries[key]; ok {
		mathGlyphCache.order.MoveToFront(el)
		gs := el.Value.(mathGlyphEntry).glyphs
		mathGlyphCache.mu.Unlock()
		return gs
	}
	mathGlyphCache.mu.Unlock()

	font := ui.Font{Family: family, Size: float32(q) / 10.0}
	gs := ui.Shape(text, font)

	mathGlyphCache.mu.Lock()
	defer mathGlyphCache.mu.Unlock()
	if el, ok := mathGlyphCache.entries[key]; ok {
		mathGlyphCache.order.MoveToFront(el)
		return el.Value.(mathGlyphEntry).glyphs
	}
	el := mathGlyphCache.order.PushFront(mathGlyphEntry{key: key, glyphs: gs})
	mathGlyphCache.entries[key] = el
	for mathGlyphCache.order.Len() > mathGlyphCacheCap {
		back := mathGlyphCache.order.Back()
		if back == nil {
			break
		}
		mathGlyphCache.order.Remove(back)
		delete(mathGlyphCache.entries, back.Value.(mathGlyphEntry).key)
	}
	return gs
}

func decodeHexColor(hex string, fallback style.Color) style.Color {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if s == "" {
		return fallback
	}
	parseNibble := func(ch byte) (uint8, bool) {
		v, err := strconv.ParseUint(string(ch), 16, 8)
		if err != nil {
			return 0, false
		}
		return uint8(v * 17), true
	}
	parseByte := func(pair string) (uint8, bool) {
		v, err := strconv.ParseUint(pair, 16, 8)
		if err != nil {
			return 0, false
		}
		return uint8(v), true
	}
	switch len(s) {
	case 3, 4:
		r, okR := parseNibble(s[0])
		g, okG := parseNibble(s[1])
		b, okB := parseNibble(s[2])
		if !okR || !okG || !okB {
			return fallback
		}
		a := uint8(255)
		if len(s) == 4 {
			var okA bool
			a, okA = parseNibble(s[3])
			if !okA {
				return fallback
			}
		}
		return style.RGBA(r, g, b, float32(a)/255.0)
	case 6, 8:
		r, okR := parseByte(s[0:2])
		g, okG := parseByte(s[2:4])
		b, okB := parseByte(s[4:6])
		if !okR || !okG || !okB {
			return fallback
		}
		a := uint8(255)
		if len(s) == 8 {
			var okA bool
			a, okA = parseByte(s[6:8])
			if !okA {
				return fallback
			}
		}
		return style.RGBA(r, g, b, float32(a)/255.0)
	default:
		return fallback
	}
}

func buildScaledUIPath(cmds []mathfmt.PathCommand, ox, oy, scale float32) *ui.Path {
	if len(cmds) == 0 {
		return nil
	}
	var path ui.Path
	for _, cmd := range cmds {
		switch cmd.Op {
		case "move_to":
			path.MoveTo(ox+float32(cmd.X)*scale, oy+float32(cmd.Y)*scale)
		case "line_to":
			path.LineTo(ox+float32(cmd.X)*scale, oy+float32(cmd.Y)*scale)
		case "quad_to":
			path.QuadTo(
				ox+float32(cmd.CX)*scale, oy+float32(cmd.CY)*scale,
				ox+float32(cmd.X)*scale, oy+float32(cmd.Y)*scale,
			)
		case "cubic_to":
			path.CubeTo(
				ox+float32(cmd.C1X)*scale, oy+float32(cmd.C1Y)*scale,
				ox+float32(cmd.C2X)*scale, oy+float32(cmd.C2Y)*scale,
				ox+float32(cmd.X)*scale, oy+float32(cmd.Y)*scale,
			)
		case "close":
			path.Close()
		}
	}
	return &path
}

// paintMathLayout renders a RaTeX MathLayout with baseline at (originX, baselineY).
func paintMathLayout(p *ui.Painter, originX, baselineY float32, layout mathfmt.MathLayout, defaultColor style.Color, scale float32) {
	if !layout.OK || scale <= 0 {
		return
	}
	ensureMathFontsRegistered()

	baseFontSize := float32(layout.FontSize)
	if baseFontSize <= 0 {
		baseFontSize = 14
	}

	for _, item := range layout.Items {
		col := defaultColor
		if item.Color != "" {
			col = decodeHexColor(item.Color, defaultColor)
		}
		switch item.Kind {
		case "glyph":
			if item.Text == "" {
				continue
			}
			family := mathfmt.MapRatexFont(item.Font)
			itemScale := float32(item.Scale)
			if itemScale <= 0 {
				itemScale = 1
			}
			gs := shapeMathGlyph(family, item.Text, baseFontSize*itemScale*scale)
			if len(gs) > 0 {
				p.Glyphs(gs, originX+float32(item.X)*scale, baselineY+float32(item.Y)*scale, col)
			}
		case "line":
			w := float32(item.Width) * scale
			if w <= 0 {
				continue
			}
			th := max(0.75, float32(item.Thickness)*scale)
			x := originX + float32(item.X)*scale
			cy := baselineY + float32(item.Y)*scale
			if item.Dashed {
				var lp ui.Path
				lp.MoveTo(x, cy).LineTo(x+w, cy).Dash(0, 3*scale, 2.5*scale)
				p.StrokePath(&lp, th, col)
			} else {
				p.Fill(ui.Rect{X: x, Y: cy - th/2, W: w, H: th}, col, 0)
			}
		case "rect":
			w := float32(item.Width) * scale
			h := float32(item.Height) * scale
			if w <= 0 || h <= 0 {
				continue
			}
			p.Fill(ui.Rect{
				X: originX + float32(item.X)*scale,
				Y: baselineY + float32(item.Y)*scale,
				W: w,
				H: h,
			}, col, 0)
		case "path":
			path := buildScaledUIPath(
				item.Commands,
				originX+float32(item.X)*scale,
				baselineY+float32(item.Y)*scale,
				scale,
			)
			if path == nil {
				continue
			}
			if item.Fill {
				p.FillPath(path, col)
			} else {
				path.Cap(ui.RoundCap).Join(ui.RoundJoin)
				p.StrokePath(path, max(0.75, 0.04*baseFontSize*scale), col)
			}
		}
	}
}

func figraFittedRect(rect ui.Rect, fig mathfmt.FigraRender) (ox, oy, sc, drawW, drawH float32) {
	if rect.W <= 0 || rect.H <= 0 || fig.Width <= 0 || fig.Height <= 0 {
		return rect.X, rect.Y, 0, 0, 0
	}
	sc = min(rect.W/float32(fig.Width), rect.H/float32(fig.Height))
	drawW = float32(fig.Width) * sc
	drawH = float32(fig.Height) * sc
	ox = rect.X + (rect.W-drawW)/2
	oy = rect.Y + (rect.H-drawH)/2
	return ox, oy, sc, drawW, drawH
}

func clampPatternBounds(raw, clip ui.Rect) ui.Rect {
	if raw.Empty() || clip.Empty() {
		return ui.Rect{}
	}
	b := raw.Intersect(clip)
	if b.Empty() ||
		math.IsNaN(float64(b.X)) || math.IsNaN(float64(b.Y)) ||
		math.IsNaN(float64(b.W)) || math.IsNaN(float64(b.H)) ||
		math.IsInf(float64(b.X), 0) || math.IsInf(float64(b.Y), 0) ||
		math.IsInf(float64(b.W), 0) || math.IsInf(float64(b.H), 0) {
		return ui.Rect{}
	}
	return b
}

func patternGridStart(rawMin, clipMin, margin, spacing float32) float32 {
	base := float64(rawMin) + float64(spacing)/2
	limit := float64(clipMin - margin)
	if limit <= base {
		return float32(base)
	}
	sp := float64(spacing)
	if math.IsNaN(base) || math.IsInf(base, 0) || (limit-base)/sp > 1e12 {
		return clipMin
	}
	k := math.Floor((limit - base) / sp)
	return float32(base + k*sp)
}

func buildDotPatternPath(raw, bounds ui.Rect, spacing, radius float32) (ui.Path, int) {
	var dots ui.Path
	if bounds.Empty() || spacing <= 0 || radius <= 0 ||
		math.IsNaN(float64(spacing)) || math.IsInf(float64(spacing), 0) ||
		math.IsNaN(float64(radius)) || math.IsInf(float64(radius), 0) {
		return dots, 0
	}
	// Cap the boundary search margin by spacing: any dot with radius >= spacing*sqrt(2)/2
	// already covers the entire cell, so scanning farther than 1 spacing adds only redundant circles.
	margin := min(radius, spacing)
	startX := patternGridStart(raw.X, bounds.X, margin, spacing)
	startY := patternGridStart(raw.Y, bounds.Y, margin, spacing)
	endX := bounds.X + bounds.W + margin
	endY := bounds.Y + bounds.H + margin
	if bounds.X+bounds.W == raw.X+raw.W {
		endX = max(endX, bounds.X+bounds.W+spacing)
	}
	if bounds.Y+bounds.H == raw.Y+raw.H {
		endY = max(endY, bounds.Y+bounds.H+spacing)
	}
	count := 0
	for yi := 0; ; yi++ {
		y := startY + float32(yi)*spacing
		if y > endY {
			break
		}
		for xi := 0; ; xi++ {
			x := startX + float32(xi)*spacing
			if x > endX {
				break
			}
			dots.Circle(x, y, radius)
			count++
		}
	}
	return dots, count
}

func buildHatchLinesPath(raw, bounds ui.Rect, angleDeg, spacing, strokeW float32) (ui.Path, int) {
	var lines ui.Path
	if bounds.Empty() || spacing <= 0 ||
		math.IsNaN(float64(spacing)) || math.IsInf(float64(spacing), 0) ||
		math.IsNaN(float64(angleDeg)) || math.IsInf(float64(angleDeg), 0) {
		return lines, 0
	}
	rad := float64(angleDeg) * math.Pi / 180.0
	dx := math.Cos(rad)
	dy := math.Sin(rad)
	nx, ny := -dy, dx

	corners := [4][2]float64{
		{float64(bounds.X), float64(bounds.Y)},
		{float64(bounds.X + bounds.W), float64(bounds.Y)},
		{float64(bounds.X), float64(bounds.Y + bounds.H)},
		{float64(bounds.X + bounds.W), float64(bounds.Y + bounds.H)},
	}
	pMin, pMax := math.Inf(1), math.Inf(-1)
	tMin, tMax := math.Inf(1), math.Inf(-1)
	for _, c := range corners {
		p := c[0]*nx + c[1]*ny
		t := c[0]*dx + c[1]*dy
		pMin = min(pMin, p)
		pMax = max(pMax, p)
		tMin = min(tMin, t)
		tMax = max(tMax, t)
	}
	sp := float64(spacing)
	pad := 0.0
	if strokeW > 0 && !math.IsNaN(float64(strokeW)) && !math.IsInf(float64(strokeW), 0) {
		pad = min(float64(strokeW)/2, sp)
	}
	pLo := pMin - pad
	pHi := pMax + pad

	// Anchor phase to raw bounds center so clipping never shifts visible hatch lines.
	rawCx := float64(raw.X) + float64(raw.W)/2
	rawCy := float64(raw.Y) + float64(raw.H)/2
	p0 := rawCx*nx + rawCy*ny
	if math.IsNaN(p0) || math.IsInf(p0, 0) || math.Abs(pLo-p0)/sp > 1e12 {
		p0 = pLo
	}

	kStart := int64(math.Ceil((pLo - p0) / sp))
	kEnd := int64(math.Floor((pHi - p0) / sp))
	if kEnd < kStart {
		return lines, 0
	}
	count := 0
	for k := kStart; k <= kEnd; k++ {
		p := p0 + float64(k)*sp
		x0 := float32(p*nx + tMin*dx)
		y0 := float32(p*ny + tMin*dy)
		x1 := float32(p*nx + tMax*dx)
		y1 := float32(p*ny + tMax*dy)
		lines.MoveTo(x0, y0).LineTo(x1, y1)
		count++
	}
	return lines, count
}

func paintFigraPatternFill(p *ui.Painter, path *ui.Path, clip ui.Rect, fill *mathfmt.FigraFill, fillColor style.Color, sc float32) {
	rawBounds := path.Bounds()
	bounds := clampPatternBounds(rawBounds, clip)
	if bounds.Empty() {
		return
	}
	if fill.BackgroundOpacity > 0 {
		p.FillPath(path, fillColor.Alpha(clamp(float32(fill.BackgroundOpacity), 0, 1)))
	}
	patColor := fillColor.Alpha(clamp(float32(fill.Opacity), 0, 1))
	spacing := float32(fill.Pattern.SpacingPx) * sc
	if math.IsNaN(float64(spacing)) || math.IsInf(float64(spacing), 0) || spacing < 3 {
		spacing = 3
	}

	p.ClipPath(path, func() {
		switch fill.Pattern.Kind {
		case "dots":
			r := float32(fill.Pattern.RadiusPx) * sc
			if math.IsNaN(float64(r)) || r < 0.8 {
				r = 0.8
			}
			// A square grid of spacing s is completely covered when r >= s*sqrt(2)/2.
			if math.IsInf(float64(r), 1) || float64(r) >= float64(spacing)*math.Sqrt2/2 {
				p.FillPath(path, patColor)
				return
			}
			dots, count := buildDotPatternPath(rawBounds, bounds, spacing, r)
			if count > 0 {
				p.FillPath(&dots, patColor)
			}
		case "hatch", "crosshatch":
			sw := float32(fill.Pattern.StrokeWidth) * sc
			if math.IsNaN(float64(sw)) || math.IsInf(float64(sw), 0) || sw < 0.8 {
				sw = 0.8
			}
			paintHatchLines(p, rawBounds, bounds, float32(fill.Pattern.AngleDeg), spacing, sw, patColor)
			if fill.Pattern.Kind == "crosshatch" {
				paintHatchLines(p, rawBounds, bounds, float32(fill.Pattern.AngleDeg)+90, spacing, sw, patColor)
			}
		default:
			p.FillPath(path, patColor)
		}
	})
}

func paintHatchLines(p *ui.Painter, raw, bounds ui.Rect, angleDeg, spacing, strokeW float32, col style.Color) {
	lines, count := buildHatchLinesPath(raw, bounds, angleDeg, spacing, strokeW)
	if count == 0 {
		return
	}
	p.StrokePath(&lines, strokeW, col)
}

func applyDash(path *ui.Path, dash mathfmt.FigraDash, sc float32) {
	switch dash.Kind {
	case "dashed":
		path.Dash(0, 6*sc, 4*sc)
	case "dotted":
		path.Dash(0, 2*sc, 3*sc)
	case "custom":
		if len(dash.Custom) > 0 {
			lengths := make([]float32, len(dash.Custom))
			for i, v := range dash.Custom {
				lengths[i] = max(float32(0.5), float32(v)*sc)
			}
			path.Dash(0, lengths...)
		}
	}
}

func paintFigraItem(p *ui.Painter, ox, oy, sc float32, clip ui.Rect, bgHex string, defaultInk style.Color, item mathfmt.FigraItem) {
	switch item.Kind {
	case "fill":
		if item.FillSpec == nil {
			return
		}
		path := buildScaledUIPath(item.Commands, ox, oy, sc)
		if path == nil {
			return
		}
		path.FillRule(ui.EvenOdd)
		col := decodeHexColor(item.FillSpec.Color, defaultInk)
		if item.FillSpec.Pattern.Kind == "" || item.FillSpec.Pattern.Kind == "solid" {
			p.FillPath(path, col.Alpha(clamp(float32(item.FillSpec.Opacity), 0, 1)))
		} else {
			paintFigraPatternFill(p, path, clip, item.FillSpec, col, sc)
		}
	case "path":
		if item.Stroke == nil {
			return
		}
		path := buildScaledUIPath(item.Commands, ox, oy, sc)
		if path == nil {
			return
		}
		path.Cap(ui.RoundCap).Join(ui.RoundJoin)
		applyDash(path, item.Stroke.Dash, sc)
		col := decodeHexColor(item.Stroke.Color, defaultInk).Alpha(clamp(float32(item.Stroke.Opacity), 0, 1))
		p.StrokePath(path, max(0.6, float32(item.Stroke.Width)*sc), col)
	case "point_marker":
		if item.Shape == "none" {
			return
		}
		cx := ox + float32(item.X)*sc
		cy := oy + float32(item.Y)*sc
		r := max(float32(1.5), float32(item.RadiusPx)*sc)
		op := clamp(float32(item.Opacity), 0, 1)
		fillCol := decodeHexColor(item.FillColor, defaultInk).Alpha(op)
		var strokeCol style.Color
		strokeW := float32(1.8 * sc)
		hasStroke := false
		if item.Stroke != nil {
			strokeCol = decodeHexColor(item.Stroke.Color, defaultInk).Alpha(clamp(float32(item.Stroke.Opacity)*op, 0, 1))
			strokeW = max(0.8, float32(item.Stroke.Width)*sc)
			hasStroke = true
		}
		bgCol := decodeHexColor(bgHex, defaultInk)
		symCol := fillCol
		if hasStroke {
			symCol = strokeCol
		}

		switch item.Shape {
		case "hollow":
			var circle ui.Path
			circle.Circle(cx, cy, r)
			if bgHex != "" {
				p.FillPath(&circle, bgCol)
			}
			if !hasStroke {
				strokeCol = fillCol
			}
			p.StrokePath(&circle, strokeW, strokeCol)
		case "square":
			half := r * 0.88
			sq := ui.Rect{X: cx - half, Y: cy - half, W: half * 2, H: half * 2}
			p.Fill(sq, fillCol, 0)
			if hasStroke {
				p.Border(sq, strokeCol, strokeW, 0)
			}
		case "cross":
			d := r * 0.85
			sw := clamp(r*0.42, 1.2, 2.8)
			var xp ui.Path
			xp.MoveTo(cx-d, cy-d).LineTo(cx+d, cy+d).MoveTo(cx-d, cy+d).LineTo(cx+d, cy-d).Cap(ui.RoundCap)
			p.StrokePath(&xp, sw, symCol)
		case "plus":
			d := r * 0.9
			sw := clamp(r*0.42, 1.2, 2.8)
			var pp ui.Path
			pp.MoveTo(cx-d, cy).LineTo(cx+d, cy).MoveTo(cx, cy-d).LineTo(cx, cy+d).Cap(ui.RoundCap)
			p.StrokePath(&pp, sw, symCol)
		case "circle_cross":
			var circle ui.Path
			circle.Circle(cx, cy, r)
			if bgHex != "" {
				p.FillPath(&circle, bgCol)
			}
			p.StrokePath(&circle, strokeW, symCol)
			d := r * 0.62
			var xp ui.Path
			xp.MoveTo(cx-d, cy-d).LineTo(cx+d, cy+d).MoveTo(cx-d, cy+d).LineTo(cx+d, cy-d).Cap(ui.RoundCap)
			p.StrokePath(&xp, max(1.0, strokeW*0.85), symCol)
		case "circle_dot":
			var outer ui.Path
			outer.Circle(cx, cy, r)
			if bgHex != "" {
				p.FillPath(&outer, bgCol)
			}
			p.StrokePath(&outer, strokeW, symCol)
			var inner ui.Path
			inner.Circle(cx, cy, max(1.2, r*0.36))
			p.FillPath(&inner, symCol)
		default: // "solid"
			var circle ui.Path
			circle.Circle(cx, cy, r)
			p.FillPath(&circle, fillCol)
			if hasStroke {
				p.StrokePath(&circle, strokeW, strokeCol)
			}
		}
	case "arrow_head":
		ux, uy := float32(item.Dir[0]), float32(item.Dir[1])
		px, py := -uy, ux
		sz := float32(item.SizePx) * sc
		length := sz * 1.15
		halfW := sz * 0.42
		tipX := ox + float32(item.TipX)*sc
		tipY := oy + float32(item.TipY)*sc
		bx := tipX - ux*length
		by := tipY - uy*length
		nx := tipX - ux*(length*0.76)
		ny := tipY - uy*(length*0.76)
		var poly ui.Path
		poly.MoveTo(tipX, tipY).
			LineTo(bx+px*halfW, by+py*halfW).
			LineTo(nx, ny).
			LineTo(bx-px*halfW, by-py*halfW).
			Close()
		col := decodeHexColor(item.Color, defaultInk).Alpha(clamp(float32(item.Opacity), 0, 1))
		p.FillPath(&poly, col)
	case "math_label":
		if item.BoxRect == nil {
			return
		}
		col := decodeHexColor(item.Color, defaultInk).Alpha(clamp(float32(item.Opacity), 0, 1))
		lx := ox + float32(item.BoxRect.X)*sc
		ly := oy + float32(item.BaselineY)*sc
		if item.Math != nil && item.Math.OK {
			paintMathLayout(p, lx, ly, *item.Math, col, sc)
			return
		}
		if item.FallbackText != "" {
			gs := shapeMathGlyph("", item.FallbackText, max(8, float32(item.FontSize)*sc))
			if len(gs) > 0 {
				p.Glyphs(gs, lx, ly, col)
			}
		}
	}
}

// paintFigraDiagram paints a compiled Figra vector diagram centered and uniformly scaled inside rect.
func paintFigraDiagram(p *ui.Painter, rect ui.Rect, fig mathfmt.FigraRender, defaultInk style.Color) {
	if !fig.OK {
		return
	}
	ox, oy, sc, drawW, drawH := figraFittedRect(rect, fig)
	if sc <= 0 {
		return
	}
	diagramRect := ui.Rect{X: ox, Y: oy, W: drawW, H: drawH}
	if fig.Background != "" {
		bg := decodeHexColor(fig.Background, defaultInk)
		p.Fill(diagramRect, bg, 0)
	}

	var clipRect ui.Rect
	hasClip := fig.PlotClipRect != nil && fig.PlotClipRect.Width > 0 && fig.PlotClipRect.Height > 0
	if hasClip {
		clipRect = ui.Rect{
			X: ox + float32(fig.PlotClipRect.X)*sc,
			Y: oy + float32(fig.PlotClipRect.Y)*sc,
			W: float32(fig.PlotClipRect.Width) * sc,
			H: float32(fig.PlotClipRect.Height) * sc,
		}
	}

	// Batch consecutive clipped items inside one Clip scope to minimize state pushes.
	i := 0
	for i < len(fig.Items) {
		if fig.Items[i].Clipped && hasClip {
			start := i
			for i < len(fig.Items) && fig.Items[i].Clipped {
				i++
			}
			clippedVisible := diagramRect.Intersect(clipRect)
			p.Clip(clipRect, 0, func() {
				for j := start; j < i; j++ {
					paintFigraItem(p, ox, oy, sc, clippedVisible, fig.Background, defaultInk, fig.Items[j])
				}
			})
			continue
		}
		paintFigraItem(p, ox, oy, sc, diagramRect, fig.Background, defaultInk, fig.Items[i])
		i++
	}
}
