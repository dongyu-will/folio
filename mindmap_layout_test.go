package main

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

// referencePackBalancedColumnsDP is the exact O(cols * n^2) Painter's Partition DP
// oracle used to verify optimal max-column-height parity against packBalancedColumns.
func referencePackBalancedColumnsDP(heights []float32, cols int, gapY float32) float32 {
	n := len(heights)
	if n == 0 {
		return 0
	}
	cols = clampInt(cols, 1, n)

	prefix := make([]float64, n+1)
	for i := range n {
		prefix[i+1] = prefix[i] + float64(heights[i])
	}
	spanHeight := func(l, r int) float64 {
		if r <= l {
			return 0
		}
		return (prefix[r] - prefix[l]) + float64(r-l-1)*float64(gapY)
	}

	const inf = 1e18
	dp := make([][]float64, cols+1)
	for c := 0; c <= cols; c++ {
		dp[c] = make([]float64, n+1)
		for i := range dp[c] {
			dp[c][i] = inf
		}
	}
	for i := 1; i <= n; i++ {
		dp[1][i] = spanHeight(0, i)
	}
	for c := 2; c <= cols; c++ {
		for i := c; i <= n; i++ {
			best := inf
			for k := c - 1; k < i; k++ {
				cost := max(dp[c-1][k], spanHeight(k, i))
				if cost < best {
					best = cost
				}
			}
			dp[c][i] = best
		}
	}
	return float32(dp[cols][n])
}

func assertPackedCellInvariants(t *testing.T, widths, heights []float32, cols int, gapX, gapY float32, cells []packedCell, totalW, maxH float32) {
	t.Helper()
	n := len(heights)
	if n == 0 {
		if len(cells) != 0 || totalW != 0 || maxH != 0 {
			t.Fatalf("n=0: got cells=%d totalW=%v maxH=%v, want 0", len(cells), totalW, maxH)
		}
		return
	}
	if len(cells) != n {
		t.Fatalf("len(cells) = %d, want %d", len(cells), n)
	}
	wantCols := clampInt(cols, 1, n)

	// Verify sequential item order 0..n-1, column grouping, non-negative coordinates,
	// exact gapX/gapY spacing, and exact totalW/maxH.
	colCount := 1
	var colX, colW, curY, computedMaxH float32
	for i, cell := range cells {
		if cell.idx != i {
			t.Fatalf("cells[%d].idx = %d, want %d (sequential order violated)", i, cell.idx, i)
		}
		if cell.x < 0 || cell.y < 0 {
			t.Fatalf("cells[%d] has negative coordinate: (%v, %v)", i, cell.x, cell.y)
		}
		if i == 0 {
			if cell.x != 0 || cell.y != 0 {
				t.Fatalf("cells[0] = (%v, %v), want (0, 0)", cell.x, cell.y)
			}
			colX = 0
			colW = widths[0]
			curY = heights[0]
			continue
		}
		if cell.y == 0 && cell.x >= colX {
			// Started a new column.
			expectedX := colX + colW
			if expectedX > 0 {
				expectedX += gapX
			}
			if math.Abs(float64(cell.x-expectedX)) > 1e-3 {
				t.Fatalf("cells[%d].x = %v, want %v", i, cell.x, expectedX)
			}
			computedMaxH = max(computedMaxH, curY)
			colCount++
			colX = cell.x
			colW = widths[i]
			curY = heights[i]
		} else {
			// Continuation of current column.
			if math.Abs(float64(cell.x-colX)) > 1e-3 {
				t.Fatalf("cells[%d].x = %v, want current colX %v", i, cell.x, colX)
			}
			expectedY := curY + gapY
			if math.Abs(float64(cell.y-expectedY)) > 1e-3 {
				t.Fatalf("cells[%d].y = %v, want %v", i, cell.y, expectedY)
			}
			curY = cell.y + heights[i]
			colW = max(colW, widths[i])
		}
	}
	computedMaxH = max(computedMaxH, curY)
	computedTotalW := colX + colW

	if colCount != wantCols {
		t.Fatalf("got %d non-empty columns, want %d (n=%d, cols=%d)", colCount, wantCols, n, cols)
	}
	if math.Abs(float64(computedTotalW-totalW)) > 1e-3 {
		t.Fatalf("totalW = %v, computed %v", totalW, computedTotalW)
	}
	if math.Abs(float64(computedMaxH-maxH)) > 1e-3 {
		t.Fatalf("maxH = %v, computed %v", maxH, computedMaxH)
	}
}

func TestPackBalancedColumnsMatchesDPOracle(t *testing.T) {
	rng := rand.New(rand.NewSource(42))

	cases := []struct {
		name    string
		widths  []float32
		heights []float32
		cols    int
		gapX    float32
		gapY    float32
	}{
		{
			name:    "small_even",
			widths:  []float32{200, 200, 200, 200, 200, 200},
			heights: []float32{100, 100, 100, 100, 100, 100},
			cols:    3,
			gapX:    12,
			gapY:    12,
		},
		{
			name:    "skewed_front_outlier",
			widths:  []float32{240, 220, 220, 220, 220, 220},
			heights: []float32{1200, 40, 45, 50, 35, 60},
			cols:    4,
			gapX:    12,
			gapY:    10,
		},
		{
			name:    "skewed_back_outlier",
			widths:  []float32{220, 220, 220, 220, 220, 240},
			heights: []float32{40, 45, 50, 35, 60, 1200},
			cols:    4,
			gapX:    12,
			gapY:    10,
		},
		{
			name:    "skewed_middle_outliers",
			widths:  []float32{200, 240, 220, 260, 200, 210, 230, 250, 200},
			heights: []float32{50, 500, 60, 60, 520, 55, 45, 480, 70},
			cols:    5,
			gapX:    14,
			gapY:    12,
		},
		{
			name:    "zero_gap",
			widths:  []float32{180, 200, 220, 190, 210, 230, 180},
			heights: []float32{80, 150, 60, 210, 90, 130, 70},
			cols:    3,
			gapX:    0,
			gapY:    0,
		},
		{
			name:    "fractional_heights",
			widths:  []float32{200.5, 210.25, 195.75, 220.5, 205.0, 215.5, 200.0, 225.25},
			heights: []float32{73.3, 141.7, 58.2, 203.9, 99.1, 162.4, 84.6, 117.8},
			cols:    3,
			gapX:    12.5,
			gapY:    8.25,
		},
	}

	// Add randomized stress cases across varying n and cols.
	for trial := range 25 {
		n := 4 + rng.Intn(80)
		cols := 1 + rng.Intn(6)
		ws := make([]float32, n)
		hs := make([]float32, n)
		for i := range n {
			ws[i] = float32(180 + rng.Intn(140))
			if rng.Intn(12) == 0 {
				hs[i] = float32(400 + rng.Intn(800))
			} else {
				hs[i] = float32(40 + rng.Intn(180))
			}
		}
		cases = append(cases, struct {
			name    string
			widths  []float32
			heights []float32
			cols    int
			gapX    float32
			gapY    float32
		}{
			name:    fmt.Sprintf("random_%d_n=%d_cols=%d", trial, n, cols),
			widths:  ws,
			heights: hs,
			cols:    cols,
			gapX:    12,
			gapY:    12,
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cells, totalW, maxH := packBalancedColumns(tc.widths, tc.heights, tc.cols, tc.gapX, tc.gapY)
			assertPackedCellInvariants(t, tc.widths, tc.heights, tc.cols, tc.gapX, tc.gapY, cells, totalW, maxH)

			wantMaxH := referencePackBalancedColumnsDP(tc.heights, tc.cols, tc.gapY)
			if diff := math.Abs(float64(maxH - wantMaxH)); diff > 1e-3 {
				t.Fatalf("maxH = %v, DP oracle = %v (diff = %v > 1e-3)", maxH, wantMaxH, diff)
			}
		})
	}
}

func TestPackBalancedColumnsEdgeCases(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		cells, w, h := packBalancedColumns(nil, nil, 3, 12, 12)
		assertPackedCellInvariants(t, nil, nil, 3, 12, 12, cells, w, h)
	})

	t.Run("single_item", func(t *testing.T) {
		ws := []float32{240}
		hs := []float32{96}
		cells, w, h := packBalancedColumns(ws, hs, 5, 12, 12)
		assertPackedCellInvariants(t, ws, hs, 5, 12, 12, cells, w, h)
		if w != 240 || h != 96 {
			t.Fatalf("got (%v, %v), want (240, 96)", w, h)
		}
	})

	t.Run("cols_one", func(t *testing.T) {
		ws := []float32{200, 240, 220, 210}
		hs := []float32{60, 80, 70, 90}
		cells, w, h := packBalancedColumns(ws, hs, 1, 12, 10)
		assertPackedCellInvariants(t, ws, hs, 1, 12, 10, cells, w, h)
		wantH := float32(60 + 80 + 70 + 90 + 3*10)
		if w != 240 || math.Abs(float64(h-wantH)) > 1e-3 {
			t.Fatalf("got (%v, %v), want (240, %v)", w, h, wantH)
		}
	})

	t.Run("cols_zero_clamps_to_one", func(t *testing.T) {
		ws := []float32{200, 210, 220}
		hs := []float32{50, 60, 70}
		cells, w, h := packBalancedColumns(ws, hs, 0, 12, 10)
		assertPackedCellInvariants(t, ws, hs, 0, 12, 10, cells, w, h)
	})

	t.Run("cols_equal_n", func(t *testing.T) {
		ws := []float32{180, 200, 220, 240}
		hs := []float32{60, 140, 80, 100}
		cells, w, h := packBalancedColumns(ws, hs, 4, 12, 10)
		assertPackedCellInvariants(t, ws, hs, 4, 12, 10, cells, w, h)
		if h != 140 {
			t.Fatalf("maxH = %v, want 140", h)
		}
	})

	t.Run("cols_greater_than_n", func(t *testing.T) {
		ws := []float32{180, 200, 220}
		hs := []float32{90, 50, 110}
		cells, w, h := packBalancedColumns(ws, hs, 10, 12, 10)
		assertPackedCellInvariants(t, ws, hs, 10, 12, 10, cells, w, h)
		if h != 110 {
			t.Fatalf("maxH = %v, want 110", h)
		}
	})

	t.Run("uniform_heights", func(t *testing.T) {
		ws := make([]float32, 25)
		hs := make([]float32, 25)
		for i := range 25 {
			ws[i] = 220
			hs[i] = 80
		}
		cells, w, h := packBalancedColumns(ws, hs, 5, 12, 12)
		assertPackedCellInvariants(t, ws, hs, 5, 12, 12, cells, w, h)
		wantH := float32(5*80 + 4*12)
		if math.Abs(float64(h-wantH)) > 1e-3 {
			t.Fatalf("maxH = %v, want %v", h, wantH)
		}
	})

	t.Run("extreme_outlier", func(t *testing.T) {
		ws := []float32{220, 220, 220, 220, 220, 220}
		hs := []float32{5000, 10, 10, 10, 10, 10}
		cells, w, h := packBalancedColumns(ws, hs, 5, 12, 12)
		assertPackedCellInvariants(t, ws, hs, 5, 12, 12, cells, w, h)
		if math.Abs(float64(h-5000)) > 1e-3 {
			t.Fatalf("maxH = %v, want 5000", h)
		}
	})
}

func TestBoardMapNodesSkylineInvariants(t *testing.T) {
	for _, topFrameCount := range []int{1, 2, 3, 4, 6, 25, 100, 400} {
		t.Run(fmt.Sprintf("topFrames=%d", topFrameCount), func(t *testing.T) {
			app := newBoardSkylineWorkspace(t, topFrameCount)
			_, sections, _ := app.boardMapNodes()

			var topSections []boardSection
			for _, s := range sections {
				if s.depth == 0 {
					topSections = append(topSections, s)
				}
			}
			if len(topSections) != topFrameCount {
				t.Fatalf("got %d top sections, want %d", len(topSections), topFrameCount)
			}

			maxW := float32(boardTopMaxW)
			if topFrameCount >= 6 {
				maxW = 3560
			}
			for _, s := range topSections {
				maxW = max(maxW, s.w)
			}
			gap := float32(boardFrameGap + 6)
			if topFrameCount < 4 {
				gap = float32(boardFrameGap + 4)
			}

			for i, a := range topSections {
				if a.x < 0 || a.y < 0 {
					t.Fatalf("section %d (%s) has negative coords: (%v, %v)", i, a.id, a.x, a.y)
				}
				if a.x+a.w > maxW+1.001 {
					t.Fatalf("section %d (%s) exceeds maxW+1: x=%v w=%v right=%v maxW=%v", i, a.id, a.x, a.w, a.x+a.w, maxW)
				}
				for j := i + 1; j < len(topSections); j++ {
					b := topSections[j]
					// Strict zero-overlap check on frame rectangles.
					overlapX := a.x < b.x+b.w && b.x < a.x+a.w
					overlapY := a.y < b.y+b.h && b.y < a.y+a.h
					if overlapX && overlapY {
						t.Fatalf("sections %d (%s: [%.1f,%.1f,%.1f,%.1f]) and %d (%s: [%.1f,%.1f,%.1f,%.1f]) overlap",
							i, a.id, a.x, a.y, a.w, a.h, j, b.id, b.x, b.y, b.w, b.h)
					}
					// Gap clearance check (honoring the 1px tolerance used in overlap/tie-break checks).
					gapOverlapX := a.x < b.x+b.w+gap-1.01 && b.x < a.x+a.w+gap-1.01
					gapOverlapY := a.y < b.y+b.h+gap-1.01 && b.y < a.y+a.h+gap-1.01
					if gapOverlapX && gapOverlapY {
						t.Fatalf("sections %d (%s: [%.1f,%.1f,%.1f,%.1f]) and %d (%s: [%.1f,%.1f,%.1f,%.1f]) violate gap=%v clearance",
							i, a.id, a.x, a.y, a.w, a.h, j, b.id, b.x, b.y, b.w, b.h, gap)
					}
				}
			}
		})
	}
}

func TestCardMapNodesLeafRunInvariants(t *testing.T) {
	app := newLeafRunWorkspace(t, 250)
	nodes, _, _ := app.cardMapNodes()
	if len(nodes) != 251 {
		t.Fatalf("got %d nodes, want 251", len(nodes))
	}
	for i, n := range nodes {
		if n.w <= 0 || n.h <= 0 {
			t.Fatalf("node %d (%s) has non-positive size: (%v, %v)", i, n.id, n.w, n.h)
		}
	}
}

func TestPackBalancedColumnsScaling(t *testing.T) {
	ws, hs := makePackInputs(2000)

	allocs := testing.AllocsPerRun(20, func() {
		cells, _, _ := packBalancedColumns(ws, hs, 5, 12, 12)
		if len(cells) != 2000 {
			t.Fatalf("expected 2000 cells, got %d", len(cells))
		}
	})
	if allocs > 2 {
		t.Fatalf("packBalancedColumns(n=2000, cols=5) allocated %.0f objects/op, want <= 2 (no dp/split matrices)", allocs)
	}

	const iters = 10
	start := time.Now()
	for range iters {
		packBalancedColumns(ws, hs, 5, 12, 12)
	}
	avg := time.Since(start) / iters
	if avg > 5*time.Millisecond {
		t.Fatalf("packBalancedColumns(n=2000, cols=5) avg runtime = %v, want < 5ms", avg)
	}
}

func TestBoardMapNodesSkylineScaling(t *testing.T) {
	app50 := newBoardSkylineWorkspace(t, 50)
	app400 := newBoardSkylineWorkspace(t, 400)
	// Warm measure caches.
	app50.boardMapNodes()
	app400.boardMapNodes()

	allocs50 := testing.AllocsPerRun(5, func() {
		app50.boardMapNodes()
	})
	allocs400 := testing.AllocsPerRun(5, func() {
		app400.boardMapNodes()
	})
	// 400 is 8x larger than 50. With O(M) skyline allocations, allocs400 should scale
	// roughly linearly (~8x), far below O(M^2) (~64x).
	ratio := allocs400 / max(allocs50, 1)
	if ratio > 12 {
		t.Fatalf("boardMapNodes allocation scaling regressed: allocs(50)=%.0f, allocs(400)=%.0f, ratio=%.2f (want <= 12)", allocs50, allocs400, ratio)
	}

	const iters = 5
	start := time.Now()
	for range iters {
		_, sections, _ := app400.boardMapNodes()
		if len(sections) != 400 {
			t.Fatalf("expected 400 sections, got %d", len(sections))
		}
	}
	avg := time.Since(start) / iters
	if avg > 20*time.Millisecond {
		t.Fatalf("boardMapNodes(topFrames=400) avg runtime = %v, want < 20ms", avg)
	}
}
