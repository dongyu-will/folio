package main

import (
	"fmt"
	"testing"

	"github.com/dongyu-will/folio/internal/notebook"
)

func makePackInputs(n int) ([]float32, []float32) {
	ws := make([]float32, n)
	hs := make([]float32, n)
	for i := range n {
		ws[i] = float32(220 + (i%5)*24)
		hs[i] = float32(64 + ((i*37)%11)*22)
	}
	return ws, hs
}

func BenchmarkPackBalancedColumns(b *testing.B) {
	cases := []struct {
		name string
		n    int
		cols int
	}{
		{name: "n=50_cols=5", n: 50, cols: 5},
		{name: "n=500_cols=5", n: 500, cols: 5},
		{name: "n=2000_cols=5", n: 2000, cols: 5},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			ws, hs := makePackInputs(tc.n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				cells, _, _ := packBalancedColumns(ws, hs, tc.cols, 12, 12)
				if len(cells) != tc.n {
					b.Fatalf("expected %d cells, got %d", tc.n, len(cells))
				}
			}
		})
	}
}

func newLeafRunWorkspace(tb testing.TB, leafCount int) *workspace {
	tb.Helper()
	kids := make([]string, 0, leafCount)
	notes := make([]notebook.Note, 0, leafCount+1)
	for i := range leafCount {
		id := fmt.Sprintf("leaf-%d", i)
		kids = append(kids, id)
		color := i % 8
		notes = append(notes, notebook.Note{
			ID:    id,
			Title: fmt.Sprintf("Leaf Card %d", i),
			Body:  fmt.Sprintf("Sample body content for leaf card %d with varied length %s", i, "text text text"[:(i%3)*5]),
			Color: &color,
		})
	}
	notes = append(notes, notebook.Note{
		ID:       "root",
		Title:    "Root Topic",
		Children: kids,
	})
	book := notebook.Book{
		ID:    "bench/leaf-run",
		Title: "Leaf Run Benchmark",
		Roots: []string{"root"},
		Notes: notes,
	}
	app := &workspace{store: notebook.NewStore(tb.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = notebook.LayoutCards
	app.setExpanded("root", true)
	return app
}

func BenchmarkCardMapNodesLeafRun(b *testing.B) {
	for _, leafCount := range []int{200, 1000} {
		b.Run(fmt.Sprintf("leaves=%d", leafCount), func(b *testing.B) {
			app := newLeafRunWorkspace(b, leafCount)
			// Warm measure cache once like steady-state reflows.
			nodes, _, _ := app.cardMapNodes()
			if len(nodes) == 0 {
				b.Fatal("expected non-empty card layout")
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				nodes, _, _ = app.cardMapNodes()
				if len(nodes) != leafCount+1 {
					b.Fatalf("expected %d nodes, got %d", leafCount+1, len(nodes))
				}
			}
		})
	}
}

func newBoardSkylineWorkspace(tb testing.TB, topFrameCount int) *workspace {
	tb.Helper()
	topIDs := make([]string, 0, topFrameCount)
	notes := make([]notebook.Note, 0, topFrameCount*4+1)
	for i := range topFrameCount {
		frameID := fmt.Sprintf("frame-%d", i)
		topIDs = append(topIDs, frameID)
		childCount := 2 + (i % 5)
		childIDs := make([]string, 0, childCount)
		for c := range childCount {
			cid := fmt.Sprintf("frame-%d-card-%d", i, c)
			childIDs = append(childIDs, cid)
			color := (i + c) % 8
			notes = append(notes, notebook.Note{
				ID:    cid,
				Title: fmt.Sprintf("Card %d.%d", i, c),
				Body:  fmt.Sprintf("Content line for card %d.%d", i, c),
				Color: &color,
			})
		}
		color := i % 8
		notes = append(notes, notebook.Note{
			ID:       frameID,
			Title:    fmt.Sprintf("Topic Framework %d", i),
			Children: childIDs,
			Color:    &color,
		})
	}
	notes = append(notes, notebook.Note{
		ID:       "board-root",
		Title:    "Board Root",
		Children: topIDs,
	})
	book := notebook.Book{
		ID:    "bench/board-skyline",
		Title: "Board Skyline Benchmark",
		Roots: []string{"board-root"},
		Notes: notes,
	}
	app := &workspace{store: notebook.NewStore(tb.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = notebook.LayoutBoard
	app.setAllExpanded(true)
	return app
}

func BenchmarkBoardMapNodesSkyline(b *testing.B) {
	for _, topFrames := range []int{50, 400} {
		b.Run(fmt.Sprintf("topFrames=%d", topFrames), func(b *testing.B) {
			app := newBoardSkylineWorkspace(b, topFrames)
			// Warm measure cache once like steady-state reflows.
			_, sections, _ := app.boardMapNodes()
			if len(sections) != topFrames {
				b.Fatalf("expected %d sections, got %d", topFrames, len(sections))
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_, sections, _ = app.boardMapNodes()
				if len(sections) != topFrames {
					b.Fatalf("expected %d sections, got %d", topFrames, len(sections))
				}
			}
		})
	}
}
