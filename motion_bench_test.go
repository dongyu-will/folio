package main

import (
	"fmt"
	"image"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func newBenchWorkspace(b *testing.B, noteCount int) *workspace {
	b.Helper()
	const branches = 10
	roots := make([]string, 0, branches)
	notes := make([]notebook.Note, 0, noteCount)
	perBranch := max(1, noteCount/branches)
	idx := 0
	for br := 0; br < branches && idx < noteCount; br++ {
		rootID := fmt.Sprintf("root-%d", br)
		roots = append(roots, rootID)
		idx++
		var kids []string
		for c := 1; c < perBranch && idx < noteCount; c++ {
			cid := fmt.Sprintf("note-%d", idx)
			idx++
			kids = append(kids, cid)
			color := idx % 8
			notes = append(notes, notebook.Note{
				ID:    cid,
				Title: fmt.Sprintf("笔记节点 %d", idx),
				Body:  "用于基准测试的示例笔记正文内容",
				Color: &color,
			})
		}
		color := br % 8
		notes = append(notes, notebook.Note{
			ID:       rootID,
			Title:    fmt.Sprintf("主题分支 %d", br),
			Body:     "主题分支摘要",
			Color:    &color,
			Children: kids,
		})
	}
	book := notebook.Book{
		ID:    "bench/book",
		Title: "性能基准测试笔记本",
		Roots: roots,
		Notes: notes,
	}
	app := &workspace{store: notebook.NewStore(b.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	return app
}

func BenchmarkMindmap200Notes(b *testing.B) {
	app := newBenchWorkspace(b, 200)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.panX = float32(i % 20)
		app.notifyCanvas()
		tt.Frame()
	}
}

func BenchmarkOutline200Notes(b *testing.B) {
	app := newBenchWorkspace(b, 200)
	app.settings.GraphLayout = notebook.LayoutOutline
	app.setAllExpanded(true)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.selected = app.tree.order[i%len(app.tree.order)]
		app.notify()
		tt.Frame()
	}
}

func BenchmarkMindmap1000NotesPan(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	baseX := app.panX
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.panX = baseX - float32(i%40)
		app.notifyCanvas()
		tt.Frame()
	}
}

func BenchmarkMindmap1000NotesZoom(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s := float32(0.55) + float32(i%12)*0.02
		app.zoomAt(s, 640, 400)
		app.cancelCameraAnim()
		tt.Frame()
	}
}

func BenchmarkMindmap1000NotesSelect(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := app.tree.order[i%min(20, len(app.tree.order))]
		app.setNoteAt(id, app.tree.trail(id), false)
		app.notify()
		tt.Frame()
	}
}

func BenchmarkMindmap1000NotesOverview(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	app.zoomAt(0.15, 640, 400)
	app.cancelCameraAnim()
	tt.Frame()
	baseX := app.panX
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.panX = baseX - float32(i%40)
		app.notifyCanvas()
		tt.Frame()
	}
}

func BenchmarkOutline1000NotesSelect(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	app.settings.GraphLayout = notebook.LayoutOutline
	app.setAllExpanded(true)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.selected = app.tree.order[i%len(app.tree.order)]
		app.notify()
		tt.Frame()
	}
}

func BenchmarkModalOpenClose(b *testing.B) {
	app := newBenchWorkspace(b, 20)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.preferencesOpen = true
		tt.Frame()
		tt.Advance(350 * time.Millisecond)
		app.preferencesOpen = false
		tt.Frame()
		tt.Advance(350 * time.Millisecond)
	}
}

func BenchmarkIdleFrameCost(b *testing.B) {
	app := newBenchWorkspace(b, 50)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkSidebarSearch1000NotesTyping(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	queries := []string{"示例", "笔记", "示例 1", "笔记 5"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.sigQuery.Set(queries[i%len(queries)])
		tt.Frame()
	}
}

func BenchmarkSidebarSearch1000NotesSelect(b *testing.B) {
	app := newBenchWorkspace(b, 1000)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	app.sigQuery.Set("示例")
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := app.tree.order[i%len(app.tree.order)]
		app.setNoteAt(id, app.tree.trail(id), false)
		app.notify()
		tt.Frame()
	}
}

func newReciteBenchWorkspace(b *testing.B, noteCount int) *workspace {
	b.Helper()
	const branches = 10
	roots := make([]string, 0, branches)
	notes := make([]notebook.Note, 0, noteCount)
	perBranch := max(1, noteCount/branches)
	idx := 0
	for br := 0; br < branches && idx < noteCount; br++ {
		rootID := fmt.Sprintf("root-%d", br)
		roots = append(roots, rootID)
		idx++
		var kids []string
		for c := 1; c < perBranch && idx < noteCount; c++ {
			cid := fmt.Sprintf("note-%d", idx)
			idx++
			kids = append(kids, cid)
			color := idx % 8
			page := int64((idx % 50) + 1)
			notes = append(notes, notebook.Note{
				ID:    cid,
				Title: fmt.Sprintf("背诵卡片 %d", idx),
				Body:  "第一行：用于背诵基准测试的多行正文内容\n第二行：包含公式与要点归纳\n第三行：验证单卡揭晓性能",
				Color: &color,
				Page:  &page,
				MaskRects: []notebook.HighlightRect{
					{Page: int(page), X: 0.1, Y: 0.2, W: 0.35, H: 0.08},
				},
			})
		}
		color := br % 8
		notes = append(notes, notebook.Note{
			ID:       rootID,
			Title:    fmt.Sprintf("背诵主题 %d", br),
			Body:     "主题分支摘要\n包含多行复习提示",
			Color:    &color,
			Children: kids,
		})
	}
	book := notebook.Book{
		ID:        "bench/recite-book",
		Title:     "背诵性能基准笔记本",
		Documents: []notebook.Document{{ID: "doc-1", Title: "示例教材.pdf"}},
		Roots:     roots,
		Notes:     notes,
	}
	app := &workspace{store: notebook.NewStore(b.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.reciteMode = true
	return app
}

func BenchmarkReciteProgressReveal1000Notes(b *testing.B) {
	app := newReciteBenchWorkspace(b, 1000)
	app.mode = splitMode
	app.pdf.document = "doc-1"
	targetID := app.tree.order[1]
	// Warm up cache and revealedNotes map bucket so toggling measures steady-state reveal cost.
	app.setNoteRevealed(targetID, true)
	app.setNoteRevealed(targetID, false)
	_, _ = app.reciteProgress()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.setNoteRevealed(targetID, i%2 == 0)
		_, _ = app.reciteProgress()
	}
}

func BenchmarkOutlineReciteReveal1000Notes(b *testing.B) {
	app := newReciteBenchWorkspace(b, 1000)
	app.settings.GraphLayout = notebook.LayoutOutline
	app.setAllExpanded(true)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	targetID := app.tree.order[1]
	app.setNoteRevealed(targetID, true)
	app.setNoteRevealed(targetID, false)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.setNoteRevealed(targetID, i%2 == 0)
		app.notify()
		tt.Frame()
	}
}

func newBenchSplitWorkspace(b *testing.B, noteCount int, layout string) *workspace {
	b.Helper()
	src := newBenchWorkspace(b, noteCount)
	book := src.tree.book
	book.Documents = []notebook.Document{{ID: "doc1", Title: "基准测试教材"}}
	app := &workspace{store: notebook.NewStore(b.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.settings.GraphLayout = layout
	if layout == notebook.LayoutOutline {
		app.setAllExpanded(true)
	}
	pageImg := image.NewRGBA(image.Rect(0, 0, 450, 600))
	bmp := ui.NewBitmap(pageImg)
	app.pdf.cache = map[pageRef]renderedPDFPage{
		{"doc1", 0}: {light: bmp, night: bmp, count: 2},
	}
	app.setMode(splitMode)
	return app
}

func BenchmarkMindmapSelectedPan(b *testing.B) {
	app := newBenchWorkspace(b, 200)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	if len(app.tree.order) > 0 {
		id := app.tree.order[0]
		app.selectGraphNodeAt(id, app.tree.trail(id), time.Now())
		app.cancelCameraAnim()
	}
	tt.Frame()
	baseX := app.panX
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		app.panX = baseX - float32(i%20)
		app.notifyCanvas()
		tt.Frame()
	}
}

func BenchmarkSplitDragMindmap(b *testing.B) {
	app := newBenchSplitWorkspace(b, 200, notebook.LayoutCards)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	grip, ok := tt.Find("Divider")
	if !ok {
		b.Fatal("expected Divider in split mode")
	}
	gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
	tt.Press(ui.Point{X: gx, Y: gy}, 0)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dx := float32((i%16)-8) * 6
		tt.MoveTo(ui.Point{X: gx + dx, Y: gy})
		tt.Frame()
	}
	b.StopTimer()
	tt.Release(ui.Point{X: gx, Y: gy})
}

func BenchmarkSplitDragOutline(b *testing.B) {
	app := newBenchSplitWorkspace(b, 200, notebook.LayoutOutline)
	tt := ui.NewTester(app.view, 1280, 800)
	tt.Frame()
	grip, ok := tt.Find("Divider")
	if !ok {
		b.Fatal("expected Divider in split mode")
	}
	gx, gy := grip.X+grip.W/2, grip.Y+grip.H/2
	tt.Press(ui.Point{X: gx, Y: gy}, 0)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dx := float32((i%16)-8) * 6
		tt.MoveTo(ui.Point{X: gx + dx, Y: gy})
		tt.Frame()
	}
	b.StopTimer()
	tt.Release(ui.Point{X: gx, Y: gy})
}
