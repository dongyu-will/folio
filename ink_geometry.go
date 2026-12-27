package main

import (
	"math"
	"slices"

	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type inkPoint = notebook.InkPoint
type inkStroke = notebook.Stroke

func distance(a, b inkPoint) float32 {
	return float32(math.Hypot(float64(a.X-b.X), float64(a.Y-b.Y)))
}

func pointOn(a, b inkPoint, t float32) inkPoint {
	return inkPoint{X: a.X + t*(b.X-a.X), Y: a.Y + t*(b.Y-a.Y), Pressure: a.Pressure + t*(b.Pressure-a.Pressure)}
}

func distanceToSegment(p, a, b inkPoint) float32 {
	dx, dy := b.X-a.X, b.Y-a.Y
	if dx == 0 && dy == 0 {
		return distance(p, a)
	}
	t := clamp(((p.X-a.X)*dx+(p.Y-a.Y)*dy)/(dx*dx+dy*dy), 0, 1)
	return distance(p, pointOn(a, b, t))
}

func inkBounds(points []inkPoint) ui.Rect {
	if len(points) == 0 {
		return ui.Rect{}
	}
	left, top, right, bottom := points[0].X, points[0].Y, points[0].X, points[0].Y
	for _, point := range points[1:] {
		left, top = min(left, point.X), min(top, point.Y)
		right, bottom = max(right, point.X), max(bottom, point.Y)
	}
	return ui.Rect{X: left, Y: top, W: right - left, H: bottom - top}
}

type strokeBoundsCache struct {
	strokes        []inkStroke
	boxes          []ui.Rect
	extent         ui.Rect
	revision       uint64
	markerRev      uint64
	penRev         uint64
	markerResetRev uint64
	penResetRev    uint64
	sliceResetRev  uint64
	markerCount    int
	penCount       int
	markerAppended bool
	penAppended    bool
}

func sameStrokePoints(a, b []inkPoint) bool {
	if len(a) != len(b) {
		return false
	}
	return len(a) == 0 || &a[0] == &b[0]
}

func sameStrokeIdentity(a, b inkStroke) bool {
	return a.Marker == b.Marker && a.Color == b.Color && a.Width == b.Width && sameStrokePoints(a.Points, b.Points)
}

func (c *strokeBoundsCache) update(strokes []inkStroke) {
	if len(c.strokes) == len(strokes) && (len(strokes) == 0 || &c.strokes[0] == &strokes[0]) {
		return
	}
	prevLen := len(c.strokes)
	shared := min(prevLen, len(strokes))
	markerPrefixSame := true
	penPrefixSame := true
	for i := range shared {
		prev, cur := c.strokes[i], strokes[i]
		if prev.Marker != cur.Marker {
			markerPrefixSame = false
			penPrefixSame = false
		} else if !sameStrokeIdentity(prev, cur) {
			if cur.Marker {
				markerPrefixSame = false
			} else {
				penPrefixSame = false
			}
		}
	}
	for i := shared; i < prevLen; i++ {
		if c.strokes[i].Marker {
			markerPrefixSame = false
		} else {
			penPrefixSame = false
		}
	}
	var addedMarkers, addedPens int
	for i := shared; i < len(strokes); i++ {
		if strokes[i].Marker {
			addedMarkers++
		} else {
			addedPens++
		}
	}

	c.boxes = slices.Grow(c.boxes, max(0, len(strokes)-len(c.boxes)))[:len(strokes)]
	c.extent = ui.Rect{}
	markerCount, penCount := 0, 0
	for i, stroke := range strokes {
		if stroke.Marker {
			markerCount++
		} else {
			penCount++
		}
		points := stroke.Points
		same := i < prevLen && sameStrokePoints(c.strokes[i].Points, points)
		if !same {
			c.boxes[i] = inkBounds(points)
		}
		if i == 0 {
			c.extent = c.boxes[i]
		} else {
			c.extent = unionRect(c.extent, c.boxes[i])
		}
	}
	c.strokes = strokes
	c.revision++
	c.markerCount = markerCount
	c.penCount = penCount
	pureTailAppend := len(strokes) >= prevLen && markerPrefixSame && penPrefixSame
	if !pureTailAppend {
		c.sliceResetRev++
	}
	c.markerAppended = pureTailAppend && addedMarkers > 0
	c.penAppended = pureTailAppend && addedPens > 0
	if !markerPrefixSame {
		c.markerResetRev++
		c.markerRev++
	} else if addedMarkers > 0 {
		c.markerRev++
	}
	if !penPrefixSame {
		c.penResetRev++
		c.penRev++
	} else if addedPens > 0 {
		c.penRev++
	}
}

func unionRect(a, b ui.Rect) ui.Rect {
	x, y := min(a.X, b.X), min(a.Y, b.Y)
	return ui.Rect{X: x, Y: y, W: max(a.X+a.W, b.X+b.W) - x, H: max(a.Y+a.H, b.Y+b.H) - y}
}

func recognizeShape(points []inkPoint) []inkPoint {
	if len(points) < 4 {
		return nil
	}
	first, last := points[0], points[len(points)-1]
	bounds := inkBounds(points)
	size := max(bounds.W, bounds.H)
	endDistance := distance(first, last)
	if size < 24 {
		return nil
	}
	pressure := float32(0)
	var pathLen, maxDeviation float32
	for i, p := range points {
		pressure += p.Pressure
		maxDeviation = max(maxDeviation, distanceToSegment(p, first, last))
		if i != 0 {
			pathLen += distance(p, points[i-1])
		}
	}
	pressure /= float32(len(points))
	if endDistance >= size*.8 && pathLen < endDistance*1.23 && maxDeviation < size*.13 {
		first.Pressure, last.Pressure = pressure, pressure
		return []inkPoint{first, last}
	}

	if endDistance > size*.28 || min(bounds.W, bounds.H) < 18 || pathLen < (bounds.W+bounds.H)*1.15 {
		return nil
	}
	cx, cy := bounds.X+bounds.W/2, bounds.Y+bounds.H/2
	rx, ry := bounds.W/2, bounds.H/2
	var circleError, boxError float32
	for _, p := range points {
		x, y := (p.X-cx)/rx, (p.Y-cy)/ry
		circleError += abs(float32(math.Hypot(float64(x), float64(y))) - 1)
		boxError += abs(max(abs(x), abs(y)) - 1)
	}
	tolerance := float32(len(points)) * .24
	if min(circleError, boxError) > tolerance {
		return nil
	}
	if boxError < circleError*.92 {
		return []inkPoint{
			{X: bounds.X, Y: bounds.Y, Pressure: pressure}, {X: bounds.X + bounds.W, Y: bounds.Y, Pressure: pressure},
			{X: bounds.X + bounds.W, Y: bounds.Y + bounds.H, Pressure: pressure}, {X: bounds.X, Y: bounds.Y + bounds.H, Pressure: pressure},
			{X: bounds.X, Y: bounds.Y, Pressure: pressure},
		}
	}
	ellipse := make([]inkPoint, 65)
	for i := range ellipse {
		t := 2 * math.Pi * float64(i) / float64(len(ellipse)-1)
		ellipse[i] = inkPoint{X: cx + rx*float32(math.Cos(t)), Y: cy + ry*float32(math.Sin(t)), Pressure: pressure}
	}
	return ellipse
}

func abs(x float32) float32 { return max(x, -x) }

func inkPath(points []inkPoint, ox, oy, scale float32) *ui.Path {
	path := &ui.Path{}
	if len(points) > 0 {
		path.MoveTo(ox+points[0].X*scale, oy+points[0].Y*scale)
		for _, p := range points[1:] {
			path.LineTo(ox+p.X*scale, oy+p.Y*scale)
		}
	}
	return path
}

func strokeColor(stroke inkStroke, p palette) s.Color {
	if stroke.Color == "" {
		return p.ink
	}
	if len(stroke.Color) != 7 || stroke.Color[0] != '#' {
		return p.ink
	}
	return s.Hex(stroke.Color)
}

func paintStroke(paint *ui.Painter, stroke inkStroke, ox, oy, scale float32, color s.Color) {
	paintBoundedStroke(paint, stroke, inkBounds(stroke.Points), ox, oy, scale, color)
}

func strokeOverlapsRect(stroke inkStroke, b ui.Rect, ox, oy, scale float32, r ui.Rect) bool {
	if len(stroke.Points) == 0 || r.W <= 0 || r.H <= 0 {
		return false
	}
	margin := stroke.Width * scale
	return !(ox+(b.X+b.W)*scale+margin < r.X || ox+b.X*scale-margin > r.X+r.W ||
		oy+(b.Y+b.H)*scale+margin < r.Y || oy+b.Y*scale-margin > r.Y+r.H)
}

func paintBoundedStroke(paint *ui.Painter, stroke inkStroke, b ui.Rect, ox, oy, scale float32, color s.Color) {
	if !strokeOverlapsRect(stroke, b, ox, oy, scale, paint.Visible()) {
		return
	}
	radius := func(p inkPoint) float32 {
		if stroke.Marker {
			return stroke.Width * scale / 2
		}
		return stroke.Width * scale * (.13 + .37*float32(math.Sqrt(float64(clamp(p.Pressure, 0, 1)))))
	}
	if len(stroke.Points) == 1 {
		p := stroke.Points[0]
		r := radius(p)
		paint.Fill(ui.Rect{X: ox + p.X*scale - r, Y: oy + p.Y*scale - r, W: 2 * r, H: 2 * r}, color, r)
		return
	}
	if stroke.Marker {
		paint.StrokePath(inkPath(stroke.Points, ox, oy, scale), stroke.Width*scale, color)
		return
	}
	geometry := &ui.Path{}
	// Each tapered segment and join is a contour with the same winding.
	// Filling their union gives a continuous, pressure-dependent nib.
	for i, pt := range stroke.Points {
		x, y, r := ox+pt.X*scale, oy+pt.Y*scale, radius(pt)
		geometry.Circle(x, y, r)
		if i == 0 {
			continue
		}
		prev := stroke.Points[i-1]
		length := distance(prev, pt)
		if length <= .001 {
			continue
		}
		nx, ny := -(pt.Y-prev.Y)/length, (pt.X-prev.X)/length
		ax, ay, ar := ox+prev.X*scale, oy+prev.Y*scale, radius(prev)
		geometry.MoveTo(ax+nx*ar, ay+ny*ar).LineTo(ax-nx*ar, ay-ny*ar).
			LineTo(x-nx*r, y-ny*r).LineTo(x+nx*r, y+ny*r).Close()
	}
	paint.FillPath(geometry, color)
}

func pointInLasso(point inkPoint, polygon []inkPoint) bool {
	inside := false
	prev := polygon[len(polygon)-1]
	for _, cur := range polygon {
		if (cur.Y > point.Y) != (prev.Y > point.Y) &&
			point.X < (prev.X-cur.X)*(point.Y-cur.Y)/(prev.Y-cur.Y)+cur.X {
			inside = !inside
		}
		prev = cur
	}
	return inside
}

type inkBox struct {
	minX, minY, maxX, maxY float32
}

func isFinite(v float32) bool {
	return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0)
}

func isFinitePoint(p inkPoint) bool {
	return isFinite(p.X) && isFinite(p.Y)
}

func rectToBox(r ui.Rect) inkBox {
	return inkBox{minX: r.X, minY: r.Y, maxX: r.X + r.W, maxY: r.Y + r.H}
}

func segBox(a, b inkPoint) inkBox {
	return inkBox{
		minX: min(a.X, b.X),
		minY: min(a.Y, b.Y),
		maxX: max(a.X, b.X),
		maxY: max(a.Y, b.Y),
	}
}

func boxesOverlap(a, b inkBox) bool {
	return a.maxX >= b.minX && a.minX <= b.maxX && a.maxY >= b.minY && a.minY <= b.maxY
}

func boxesOverlapExpanded(a, b inkBox, pad float32) bool {
	return a.maxX >= b.minX-pad && a.minX <= b.maxX+pad && a.maxY >= b.minY-pad && a.minY <= b.maxY+pad
}

func pointInBox(p inkPoint, b inkBox) bool {
	return p.X >= b.minX && p.X <= b.maxX && p.Y >= b.minY && p.Y <= b.maxY
}

func pointToSegmentDistSq(p, a, b inkPoint) float64 {
	px, py := float64(p.X), float64(p.Y)
	ax, ay := float64(a.X), float64(a.Y)
	dx, dy := float64(b.X)-ax, float64(b.Y)-ay
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		ex, ey := px-ax, py-ay
		return ex*ex + ey*ey
	}
	t := ((px-ax)*dx + (py-ay)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	cx, cy := ax+t*dx, ay+t*dy
	ex, ey := px-cx, py-cy
	return ex*ex + ey*ey
}

func cross2D(ax, ay, bx, by, cx, cy float64) float64 {
	return (bx-ax)*(cy-ay) - (by-ay)*(cx-ax)
}

func onSegment2D(ax, ay, bx, by, px, py float64) bool {
	return px >= min(ax, bx) && px <= max(ax, bx) && py >= min(ay, by) && py <= max(ay, by)
}

func segmentsIntersect(a0, a1, b0, b1 inkPoint) bool {
	a0x, a0y := float64(a0.X), float64(a0.Y)
	a1x, a1y := float64(a1.X), float64(a1.Y)
	b0x, b0y := float64(b0.X), float64(b0.Y)
	b1x, b1y := float64(b1.X), float64(b1.Y)
	d1 := cross2D(a0x, a0y, a1x, a1y, b0x, b0y)
	d2 := cross2D(a0x, a0y, a1x, a1y, b1x, b1y)
	d3 := cross2D(b0x, b0y, b1x, b1y, a0x, a0y)
	d4 := cross2D(b0x, b0y, b1x, b1y, a1x, a1y)
	if ((d1 > 0 && d2 < 0) || (d1 < 0 && d2 > 0)) && ((d3 > 0 && d4 < 0) || (d3 < 0 && d4 > 0)) {
		return true
	}
	if d1 == 0 && onSegment2D(a0x, a0y, a1x, a1y, b0x, b0y) {
		return true
	}
	if d2 == 0 && onSegment2D(a0x, a0y, a1x, a1y, b1x, b1y) {
		return true
	}
	if d3 == 0 && onSegment2D(b0x, b0y, b1x, b1y, a0x, a0y) {
		return true
	}
	if d4 == 0 && onSegment2D(b0x, b0y, b1x, b1y, a1x, a1y) {
		return true
	}
	return false
}

func segmentToSegmentDistSq(a0, a1, b0, b1 inkPoint) float64 {
	if segmentsIntersect(a0, a1, b0, b1) {
		return 0
	}
	d := pointToSegmentDistSq(a0, b0, b1)
	if v := pointToSegmentDistSq(a1, b0, b1); v < d {
		d = v
	}
	if v := pointToSegmentDistSq(b0, a0, a1); v < d {
		d = v
	}
	if v := pointToSegmentDistSq(b1, a0, a1); v < d {
		d = v
	}
	return d
}

type paramInterval struct {
	t0, t1 float64
}

type trailSeg struct {
	a, b   inkPoint
	box    inkBox
	segLen float64
	ux, uy float64
}

func clipSegmentDisk(ax, ay, dx, dy, cx, cy, rSq float64) (float64, float64, bool) {
	fx, fy := ax-cx, ay-cy
	a := dx*dx + dy*dy
	c := fx*fx + fy*fy - rSq
	if a == 0 {
		if c <= 0 {
			return 0, 1, true
		}
		return 0, 0, false
	}
	b := fx*dx + fy*dy
	disc := b*b - a*c
	if disc < 0 {
		return 0, 0, false
	}
	sqrtDisc := math.Sqrt(disc)
	t0 := (-b - sqrtDisc) / a
	t1 := (-b + sqrtDisc) / a
	if t1 < 0 || t0 > 1 {
		return 0, 0, false
	}
	if t0 < 0 {
		t0 = 0
	}
	if t1 > 1 {
		t1 = 1
	}
	return t0, t1, true
}

func clipLinearRange(t0, t1, val0, dval, lo, hi float64) (float64, float64, bool) {
	if dval == 0 {
		if val0 < lo || val0 > hi {
			return 0, 0, false
		}
		return t0, t1, true
	}
	s0 := (lo - val0) / dval
	s1 := (hi - val0) / dval
	if dval < 0 {
		s0, s1 = s1, s0
	}
	if s0 > t0 {
		t0 = s0
	}
	if s1 < t1 {
		t1 = s1
	}
	if t0 > t1 {
		return 0, 0, false
	}
	return t0, t1, true
}

// segmentCapsuleClip returns the exact parametric interval [t0, t1] ⊆ [0, 1]
// where segment AB lies within radius r of trail segment ts.
func segmentCapsuleClip(a, b inkPoint, ts trailSeg, r float64) (float64, float64, bool) {
	ax, ay := float64(a.X), float64(a.Y)
	dx, dy := float64(b.X)-ax, float64(b.Y)-ay
	cx, cy := float64(ts.a.X), float64(ts.a.Y)
	rSq := r * r

	var tMin, tMax float64
	hit := false
	include := func(s0, s1 float64, ok bool) {
		if !ok {
			return
		}
		if !hit {
			tMin, tMax, hit = s0, s1, true
			return
		}
		if s0 < tMin {
			tMin = s0
		}
		if s1 > tMax {
			tMax = s1
		}
	}

	s0, s1, ok := clipSegmentDisk(ax, ay, dx, dy, cx, cy, rSq)
	include(s0, s1, ok)

	if ts.segLen == 0 {
		return tMin, tMax, hit
	}

	s0, s1, ok = clipSegmentDisk(ax, ay, dx, dy, float64(ts.b.X), float64(ts.b.Y), rSq)
	include(s0, s1, ok)

	// Oriented rectangle along ts.a -> ts.b of half-width r.
	nx, ny := -ts.uy, ts.ux
	fx, fy := ax-cx, ay-cy
	u0 := fx*ts.ux + fy*ts.uy
	du := dx*ts.ux + dy*ts.uy
	v0 := fx*nx + fy*ny
	dv := dx*nx + dy*ny

	rt0, rt1, rok := clipLinearRange(0, 1, u0, du, 0, ts.segLen)
	if rok {
		rt0, rt1, rok = clipLinearRange(rt0, rt1, v0, dv, -r, r)
	}
	include(rt0, rt1, rok)

	return tMin, tMax, hit
}

func buildTrailSegs(trail []inkPoint) ([]trailSeg, inkBox, bool) {
	if len(trail) == 0 {
		return nil, inkBox{}, false
	}
	var segs []trailSeg
	var sweep inkBox
	hasSweep := false
	addBox := func(b inkBox) {
		if !hasSweep {
			sweep = b
			hasSweep = true
			return
		}
		sweep.minX = min(sweep.minX, b.minX)
		sweep.minY = min(sweep.minY, b.minY)
		sweep.maxX = max(sweep.maxX, b.maxX)
		sweep.maxY = max(sweep.maxY, b.maxY)
	}
	if len(trail) == 1 {
		p := trail[0]
		if !isFinitePoint(p) {
			return nil, inkBox{}, false
		}
		b := inkBox{minX: p.X, minY: p.Y, maxX: p.X, maxY: p.Y}
		return []trailSeg{{a: p, b: p, box: b}}, b, true
	}
	segs = make([]trailSeg, 0, len(trail)-1)
	for i := 0; i < len(trail)-1; i++ {
		a, b := trail[i], trail[i+1]
		if !isFinitePoint(a) || !isFinitePoint(b) {
			continue
		}
		box := segBox(a, b)
		ex, ey := float64(b.X)-float64(a.X), float64(b.Y)-float64(a.Y)
		segLen := math.Hypot(ex, ey)
		var ux, uy float64
		if segLen > 0 {
			ux, uy = ex/segLen, ey/segLen
		}
		segs = append(segs, trailSeg{a: a, b: b, box: box, segLen: segLen, ux: ux, uy: uy})
		addBox(box)
	}
	if len(segs) == 0 {
		// Fall back if isolated finite point(s) exist among non-finite entries.
		for _, p := range trail {
			if isFinitePoint(p) {
				b := inkBox{minX: p.X, minY: p.Y, maxX: p.X, maxY: p.Y}
				segs = append(segs, trailSeg{a: p, b: p, box: b})
				addBox(b)
			}
		}
	}
	return segs, sweep, len(segs) > 0
}

func pointHitsTrail(p inkPoint, segs []trailSeg, r float32, rSq float64) bool {
	if !isFinitePoint(p) {
		return false
	}
	pb := inkBox{minX: p.X, minY: p.Y, maxX: p.X, maxY: p.Y}
	for _, ts := range segs {
		if !boxesOverlapExpanded(pb, ts.box, r) {
			continue
		}
		if pointToSegmentDistSq(p, ts.a, ts.b) <= rSq {
			return true
		}
	}
	return false
}

func strokeHitsTrail(pts []inkPoint, segs []trailSeg, sweep inkBox, r float32, rSq float64) bool {
	if len(pts) == 0 {
		return false
	}
	if len(pts) == 1 {
		return pointHitsTrail(pts[0], segs, r, rSq)
	}
	for i := 0; i < len(pts)-1; i++ {
		a, b := pts[i], pts[i+1]
		if !isFinitePoint(a) || !isFinitePoint(b) {
			continue
		}
		sb := segBox(a, b)
		if !boxesOverlapExpanded(sb, sweep, r) {
			continue
		}
		for _, ts := range segs {
			if !boxesOverlapExpanded(sb, ts.box, r) {
				continue
			}
			if segmentToSegmentDistSq(a, b, ts.a, ts.b) <= rSq {
				return true
			}
		}
	}
	return false
}

func pointNearEndpoint(p, end inkPoint) bool {
	if p == end {
		return true
	}
	scale := max(abs(end.X), max(abs(end.Y), 1))
	tol := float64(scale) * 2.5e-7
	return math.Abs(float64(p.X-end.X)) <= tol && math.Abs(float64(p.Y-end.Y)) <= tol
}

func eraseStrokes(strokes []inkStroke, trail []inkPoint, radius float32, whole bool) ([]inkStroke, bool) {
	return eraseStrokesWithBounds(strokes, nil, trail, radius, whole)
}

func eraseStrokesWithBounds(strokes []inkStroke, boxes []ui.Rect, trail []inkPoint, radius float32, whole bool) ([]inkStroke, bool) {
	if len(trail) == 0 || !isFinite(radius) || radius < 0 {
		return strokes, false
	}
	trailSegs, sweep, ok := buildTrailSegs(trail)
	if !ok {
		return strokes, false
	}
	useBoxes := len(boxes) == len(strokes)
	result := make([]inkStroke, 0, len(strokes))
	changed := false
	var excluded []paramInterval

	for i, stroke := range strokes {
		pts := stroke.Points
		if len(pts) == 0 {
			result = append(result, stroke)
			continue
		}
		r := radius
		if isFinite(stroke.Width) && stroke.Width > 0 {
			r += stroke.Width / 2
		}
		var sb inkBox
		if useBoxes {
			sb = rectToBox(boxes[i])
		} else {
			sb = rectToBox(inkBounds(pts))
		}
		if !boxesOverlapExpanded(sb, sweep, r) {
			result = append(result, stroke)
			continue
		}
		r64 := float64(r)
		rSq := r64 * r64

		if len(pts) == 1 {
			if pointHitsTrail(pts[0], trailSegs, r, rSq) {
				changed = true
				continue
			}
			result = append(result, stroke)
			continue
		}

		if whole {
			if strokeHitsTrail(pts, trailSegs, sweep, r, rSq) {
				changed = true
				continue
			}
			result = append(result, stroke)
			continue
		}

		// Partial erase: single-pass analytic segment clipping with lazy allocation.
		var fragment []inkPoint
		flush := func() {
			if len(fragment) > 0 {
				piece := stroke
				piece.Points = fragment
				result = append(result, piece)
				fragment = nil
			}
		}
		strokeHit := false
		for j := 0; j < len(pts)-1; j++ {
			a, b := pts[j], pts[j+1]
			if !isFinitePoint(a) || !isFinitePoint(b) {
				if strokeHit {
					if len(fragment) == 0 {
						fragment = append(fragment, a, b)
					} else {
						fragment = append(fragment, b)
					}
				}
				continue
			}
			segB := segBox(a, b)
			excluded = excluded[:0]
			if boxesOverlapExpanded(segB, sweep, r) {
				for _, ts := range trailSegs {
					if !boxesOverlapExpanded(segB, ts.box, r) {
						continue
					}
					if t0, t1, hit := segmentCapsuleClip(a, b, ts, r64); hit {
						excluded = append(excluded, paramInterval{t0: t0, t1: t1})
					}
				}
			}
			if len(excluded) == 0 {
				if strokeHit {
					if len(fragment) == 0 {
						fragment = append(fragment, a, b)
					} else {
						fragment = append(fragment, b)
					}
				}
				continue
			}
			// Sort excluded intervals by t0 (insertion sort for small slices).
			for k := 1; k < len(excluded); k++ {
				cur := excluded[k]
				m := k - 1
				for m >= 0 && excluded[m].t0 > cur.t0 {
					excluded[m+1] = excluded[m]
					m--
				}
				excluded[m+1] = cur
			}
			// Merge overlapping/touching intervals.
			const eps = 1e-7
			merged := excluded[:1]
			for _, iv := range excluded[1:] {
				last := &merged[len(merged)-1]
				if iv.t0 <= last.t1+eps {
					if iv.t1 > last.t1 {
						last.t1 = iv.t1
					}
				} else {
					merged = append(merged, iv)
				}
			}
			// Drop zero-width/tangent touches and sub-ULP endpoint touches
			// that would leave the segment geometry unchanged.
			active := merged[:0]
			for _, iv := range merged {
				if iv.t1-iv.t0 <= eps {
					continue
				}
				if iv.t0 <= eps && iv.t1 < 1-eps && pointNearEndpoint(pointOn(a, b, float32(iv.t1)), a) {
					continue
				}
				if iv.t0 > eps && iv.t1 >= 1-eps && pointNearEndpoint(pointOn(a, b, float32(iv.t0)), b) {
					continue
				}
				active = append(active, iv)
			}
			if len(active) == 0 {
				if strokeHit {
					if len(fragment) == 0 {
						fragment = append(fragment, a, b)
					} else {
						fragment = append(fragment, b)
					}
				}
				continue
			}
			if !strokeHit {
				strokeHit = true
				changed = true
				if j > 0 {
					fragment = slices.Clone(pts[:j+1])
				}
			}
			if active[0].t0 <= eps {
				flush()
			}
			cursor := 0.0
			for _, iv := range active {
				if iv.t0 > cursor+eps {
					startPt := a
					if cursor > 0 {
						startPt = pointOn(a, b, float32(cursor))
					}
					endPt := b
					if iv.t0 < 1 {
						endPt = pointOn(a, b, float32(iv.t0))
					}
					if len(fragment) == 0 {
						fragment = append(fragment, startPt, endPt)
					} else {
						fragment = append(fragment, endPt)
					}
					flush()
				}
				if iv.t1 > cursor {
					cursor = iv.t1
				}
			}
			if cursor < 1-eps {
				startPt := a
				if cursor > 0 {
					startPt = pointOn(a, b, float32(cursor))
				}
				if len(fragment) == 0 {
					fragment = append(fragment, startPt, b)
				} else {
					fragment = append(fragment, b)
				}
			}
		}
		if !strokeHit {
			result = append(result, stroke)
		} else {
			flush()
		}
	}
	if !changed {
		return strokes, false
	}
	return result, true
}

type polyEdge struct {
	a, b inkPoint
	box  inkBox
}

func selectStrokesWithBounds(strokes []inkStroke, boxes []ui.Rect, polygon []inkPoint) []int {
	if len(polygon) < 3 || len(strokes) == 0 {
		return nil
	}
	for _, p := range polygon {
		if !isFinitePoint(p) {
			return nil
		}
	}
	polyBox := rectToBox(inkBounds(polygon))
	edges := make([]polyEdge, len(polygon))
	prev := polygon[len(polygon)-1]
	for i, cur := range polygon {
		edges[i] = polyEdge{a: prev, b: cur, box: segBox(prev, cur)}
		prev = cur
	}
	useBoxes := len(boxes) == len(strokes)
	var selected []int
	for i, stroke := range strokes {
		pts := stroke.Points
		if len(pts) == 0 {
			continue
		}
		var sb inkBox
		if useBoxes {
			sb = rectToBox(boxes[i])
		} else {
			sb = rectToBox(inkBounds(pts))
		}
		if !boxesOverlap(sb, polyBox) {
			continue
		}
		if strokeIntersectsLasso(pts, polyBox, polygon, edges) {
			selected = append(selected, i)
		}
	}
	return selected
}

func strokeIntersectsLasso(pts []inkPoint, polyBox inkBox, polygon []inkPoint, edges []polyEdge) bool {
	for _, p := range pts {
		if isFinitePoint(p) && pointInBox(p, polyBox) && pointInLasso(p, polygon) {
			return true
		}
	}
	for i := 0; i < len(pts)-1; i++ {
		a, b := pts[i], pts[i+1]
		if !isFinitePoint(a) || !isFinitePoint(b) {
			continue
		}
		sb := segBox(a, b)
		if !boxesOverlap(sb, polyBox) {
			continue
		}
		for _, e := range edges {
			if !boxesOverlap(sb, e.box) {
				continue
			}
			if segmentsIntersect(a, b, e.a, e.b) {
				return true
			}
		}
	}
	return false
}
