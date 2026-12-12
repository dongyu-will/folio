package main

import (
	"math"
	"testing"

	"github.com/dongyu-will/folio/internal/mathfmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestClampPatternBoundsAndPatternBuilders(t *testing.T) {
	viewport := ui.Rect{X: 0, Y: 0, W: 400, H: 300}
	huge := ui.Rect{X: -1e6, Y: -1e6, W: 2e6, H: 2e6}

	clamped := clampPatternBounds(huge, viewport)
	if clamped != viewport {
		t.Fatalf("clampPatternBounds(huge, viewport) = %+v, want %+v", clamped, viewport)
	}

	if empty := clampPatternBounds(ui.Rect{X: 500, Y: 500, W: 200, H: 200}, viewport); !empty.Empty() {
		t.Fatalf("expected disjoint raw bounds to clamp empty, got %+v", empty)
	}
	if empty := clampPatternBounds(huge, ui.Rect{}); !empty.Empty() {
		t.Fatalf("expected empty clip rect to clamp empty, got %+v", empty)
	}
	if empty := clampPatternBounds(ui.Rect{X: float32(math.NaN()), Y: 0, W: 100, H: 100}, viewport); !empty.Empty() {
		t.Fatalf("expected NaN bounds to clamp empty, got %+v", empty)
	}

	const spacing = float32(8)
	const radius = float32(1.5)

	dots, dotCount := buildDotPatternPath(huge, clamped, spacing, radius)
	maxDots := (int(math.Ceil(float64(viewport.W)/float64(spacing))) + 3) *
		(int(math.Ceil(float64(viewport.H)/float64(spacing))) + 3)
	if dotCount == 0 || dotCount > maxDots {
		t.Fatalf("dotCount = %d, want in (0, %d]", dotCount, maxDots)
	}
	dotBounds := dots.Bounds()
	margin := spacing + radius
	if dotBounds.X < viewport.X-margin || dotBounds.Y < viewport.Y-margin ||
		dotBounds.X+dotBounds.W > viewport.X+viewport.W+margin ||
		dotBounds.Y+dotBounds.H > viewport.Y+viewport.H+margin {
		t.Fatalf("dot pattern bounds %+v exceeded viewport %+v (+%v margin)", dotBounds, viewport, margin)
	}

	lines, lineCount := buildHatchLinesPath(huge, clamped, 45, spacing, 1)
	maxLines := int(math.Ceil(math.Hypot(float64(viewport.W), float64(viewport.H))/float64(spacing))) + 3
	if lineCount == 0 || lineCount > maxLines {
		t.Fatalf("lineCount = %d, want in (0, %d]", lineCount, maxLines)
	}
	if lines.Bounds().Empty() {
		t.Fatalf("expected non-empty hatch lines path")
	}

	// Huge dot radius must remain bounded by viewport/spacing, never O(radius^2).
	_, hugeRadiusDots := buildDotPatternPath(viewport, viewport, 6, 100000)
	maxHugeRadiusDots := (int(math.Ceil(float64(viewport.W)/6)) + 4) * (int(math.Ceil(float64(viewport.H)/6)) + 4)
	if hugeRadiusDots == 0 || hugeRadiusDots > maxHugeRadiusDots {
		t.Fatalf("hugeRadiusDots = %d, want in (0, %d]", hugeRadiusDots, maxHugeRadiusDots)
	}

	// Horizontal clipping must not shift vertical line phase of 0-degree hatch lines.
	unclippedHatch, unclippedCount := buildHatchLinesPath(viewport, viewport, 0, 8, 1)
	leftClipped := ui.Rect{X: 100, Y: 0, W: 300, H: 300}
	clippedHatch, clippedCount := buildHatchLinesPath(viewport, leftClipped, 0, 8, 1)
	if unclippedCount != clippedCount {
		t.Fatalf("horizontal clip changed 0-deg hatch line count: %d vs %d", unclippedCount, clippedCount)
	}
	ub := unclippedHatch.Bounds()
	cb := clippedHatch.Bounds()
	if math.Abs(float64(ub.Y-cb.Y)) > 1e-4 || math.Abs(float64(ub.H-cb.H)) > 1e-4 {
		t.Fatalf("horizontal clip shifted 0-deg hatch Y range: unclipped=%+v clipped=%+v", ub, cb)
	}

	if _, n := buildDotPatternPath(huge, ui.Rect{}, spacing, radius); n != 0 {
		t.Fatalf("expected 0 dots for empty clamped bounds, got %d", n)
	}
	if _, n := buildHatchLinesPath(huge, ui.Rect{}, 45, spacing, 1); n != 0 {
		t.Fatalf("expected 0 hatch lines for empty clamped bounds, got %d", n)
	}
}

func TestPaintFigraDiagramClampsHugeZoomedPatterns(t *testing.T) {
	hugeRect := []mathfmt.PathCommand{
		{Op: "move_to", X: -1e6, Y: -1e6},
		{Op: "line_to", X: 1e6, Y: -1e6},
		{Op: "line_to", X: 1e6, Y: 1e6},
		{Op: "line_to", X: -1e6, Y: 1e6},
		{Op: "close"},
	}
	offscreenRect := []mathfmt.PathCommand{
		{Op: "move_to", X: 5e5, Y: 5e5},
		{Op: "line_to", X: 6e5, Y: 5e5},
		{Op: "line_to", X: 6e5, Y: 6e5},
		{Op: "line_to", X: 5e5, Y: 6e5},
		{Op: "close"},
	}

	fig := mathfmt.FigraRender{
		OK:         true,
		Width:      400,
		Height:     300,
		Background: "#ffffff",
		PlotClipRect: &mathfmt.FigraRect{
			X:      40,
			Y:      20,
			Width:  320,
			Height: 240,
		},
		Items: []mathfmt.FigraItem{
			{
				Kind:     "fill",
				Clipped:  true,
				Commands: hugeRect,
				FillSpec: &mathfmt.FigraFill{
					Color:             "#0a66ff",
					Opacity:           0.5,
					BackgroundOpacity: 0.1,
					Pattern: mathfmt.FigraPattern{
						Kind:      "dots",
						SpacingPx: 6,
						RadiusPx:  1.2,
					},
				},
			},
			{
				Kind:     "fill",
				Clipped:  true,
				Commands: hugeRect,
				FillSpec: &mathfmt.FigraFill{
					Color:   "#0f766e",
					Opacity: 0.4,
					Pattern: mathfmt.FigraPattern{
						Kind:        "crosshatch",
						AngleDeg:    45,
						SpacingPx:   6,
						StrokeWidth: 1,
					},
				},
			},
			{
				Kind:     "fill",
				Clipped:  false,
				Commands: hugeRect,
				FillSpec: &mathfmt.FigraFill{
					Color:   "#d9383a",
					Opacity: 0.3,
					Pattern: mathfmt.FigraPattern{
						Kind:        "hatch",
						AngleDeg:    30,
						SpacingPx:   8,
						StrokeWidth: 1,
					},
				},
			},
			{
				Kind:     "fill",
				Clipped:  true,
				Commands: hugeRect,
				FillSpec: &mathfmt.FigraFill{
					Color:   "#0a66ff",
					Opacity: 0.4,
					Pattern: mathfmt.FigraPattern{
						Kind:      "dots",
						SpacingPx: 6,
						RadiusPx:  100000,
					},
				},
			},
			{
				Kind:     "fill",
				Clipped:  true,
				Commands: offscreenRect,
				FillSpec: &mathfmt.FigraFill{
					Color:   "#7c3aed",
					Opacity: 0.5,
					Pattern: mathfmt.FigraPattern{
						Kind:      "dots",
						SpacingPx: 4,
						RadiusPx:  1,
					},
				},
			},
		},
	}

	painted := false
	tester := ui.NewTester(func() {
		ui.Box().Style(s.Width(400), s.Height(300)).Draw(func(pr *ui.Painter, rect ui.Rect) {
			paintFigraDiagram(pr, rect, fig, light.ink)
			painted = true
		})
	}, 400, 300)
	tester.Frame()

	if !painted {
		t.Fatalf("expected Draw callback to run paintFigraDiagram")
	}
}
