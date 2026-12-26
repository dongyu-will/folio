package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

func TestThumbnailCacheEvictsLeastRecentlyUsedByBytes(t *testing.T) {
	var cache mediaThumbnailCache
	bitmap := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 10, 10)))
	keys := []mediaThumbnailKey{{"a", 256}, {"b", 256}, {"c", 256}}
	const budget = 1100
	cache.put(keys[0], bitmap, budget)
	cache.put(keys[1], bitmap, budget)
	cache.getEntry(keys[0])
	cache.put(keys[2], bitmap, budget)
	if _, ok := cache.getEntry(keys[1]); ok {
		t.Fatal("least recently used thumbnail was kept")
	}
	for _, key := range []mediaThumbnailKey{keys[0], keys[2]} {
		if got, ok := cache.getEntry(key); !ok || got.bitmap != bitmap {
			t.Fatalf("recent thumbnail %v was evicted", key)
		}
	}
	if cache.bytes > budget {
		t.Fatalf("cache uses %d bytes, budget is %d", cache.bytes, budget)
	}
}

func TestMediaThumbnailAndOriginalUseSeparateSizes(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	ref := strings.Repeat("a", 64) + ".png"
	path := app.store.MediaPath(ref)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, image.NewRGBA(image.Rect(0, 0, 1200, 600))); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	thumbnail, _, _ := app.mediaThumbnailState(ref, 0)
	if thumbnail == nil {
		t.Fatal("thumbnail failed to load")
	}
	if w, h := thumbnail.Size(); w != 256 || h != 128 {
		t.Fatalf("thumbnail dimensions = %dx%d", w, h)
	}
	original, ready := app.originalMedia(ref)
	if !ready || original == nil {
		t.Fatal("original failed to load")
	}
	if w, h := original.Size(); w != 1200 || h != 600 {
		t.Fatalf("original dimensions = %dx%d", w, h)
	}
	if got, _, _ := app.mediaThumbnailState(ref, 0); got != thumbnail {
		t.Fatal("opening the original replaced the thumbnail")
	}
}

func writeTestPNG(t *testing.T, path string, w, h int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAsyncMediaNotifyMidFlightStepAndOrientation(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	refA := strings.Repeat("a", 64) + ".png"
	refB := strings.Repeat("b", 64) + ".png"
	writeTestPNG(t, store.MediaPath(refA), 400, 200)
	writeTestPNG(t, store.MediaPath(refB), 300, 150)

	uiCh := make(chan func(), 16)
	app := &workspace{
		store:     store,
		rev:       ui.NewSignal[uint64](0),
		canvasRev: ui.NewSignal[uint64](0),
	}
	app.postUI = func(fn func()) { uiCh <- fn }
	book := notebook.Book{
		ID:    "media-book",
		Title: "图片测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:     "n1",
			Title:  "附图笔记",
			Clip:   refA,
			Blocks: []notebook.ContentBlock{{Image: refB}},
		}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"

	// 1. Mid-flight preview step: start decoding refA, switch to refB before refA completes.
	app.preview = refA
	if bmp, ready := app.originalMedia(refA); bmp != nil || ready {
		t.Fatalf("expected async decode pending for refA, bmp=%v ready=%v", bmp, ready)
	}
	app.stepPreviewImage(1)
	if app.preview != refB {
		t.Fatalf("expected preview stepped to refB, got %q", app.preview)
	}
	revBefore := app.rev.Peek()
	(<-uiCh)() // finish refA -> must queue refB and bump rev
	(<-uiCh)() // finish refB -> must store refB and bump rev
	if app.rev.Peek() <= revBefore {
		t.Fatal("expected async original decode to bump UI rev")
	}
	bmpB, readyB := app.originalMedia(refB)
	if !readyB || bmpB == nil {
		t.Fatalf("expected queued refB decoded, ready=%v bmp=%v", readyB, bmpB)
	}
	if w, h := bmpB.Size(); w != 300 || h != 150 {
		t.Fatalf("expected refB size 300x150, got %dx%d", w, h)
	}

	// 2. Thumbnail settle notifies rev and EXIF orientation flip notifies canvasRev.
	app.mediaDims = map[string]image.Point{refA: {X: 200, Y: 400}} // transposed vs actual 400x200
	revBefore = app.rev.Peek()
	canvasBefore := app.canvasRev.Peek()
	if bmp, _, settled := app.mediaThumbnailState(refA, 0); bmp != nil || settled {
		t.Fatalf("expected thumbnail decode pending, bmp=%v settled=%v", bmp, settled)
	}
	(<-uiCh)()
	if app.rev.Peek() <= revBefore {
		t.Fatal("expected thumbnail completion to notify UI rev")
	}
	if app.canvasRev.Peek() <= canvasBefore {
		t.Fatal("expected orientation flip to notify canvasRev")
	}
	if dim := app.mediaDims[refA]; dim.X != 400 || dim.Y != 200 {
		t.Fatalf("expected orientation flipped to 400x200, got %+v", dim)
	}
}

func TestBrokenMediaPlaceholdersRetryAndMindmapClick(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	missingRef := strings.Repeat("1", 64) + ".png"
	corruptRef := strings.Repeat("2", 64) + ".png"
	validRef := strings.Repeat("3", 64) + ".png"
	if err := os.MkdirAll(filepath.Dir(store.MediaPath(corruptRef)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.MediaPath(corruptRef), []byte("not-a-png"), 0600); err != nil {
		t.Fatal(err)
	}
	writeTestPNG(t, store.MediaPath(validRef), 120, 80)

	app := &workspace{store: store}
	if got := app.mediaFailureReason(missingRef); !strings.Contains(got, "找不到图片") {
		t.Fatalf("unexpected missing failure reason: %q", got)
	}
	if got := app.mediaFailureReason(corruptRef); !strings.Contains(got, "不受支持") {
		t.Fatalf("unexpected corrupt failure reason: %q", got)
	}

	book := notebook.Book{
		ID:    "broken-media",
		Title: "破图测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:     "n1",
			Title:  "破图卡片",
			Blocks: []notebook.ContentBlock{{Image: missingRef}},
		}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	// Lightbox broken image shows error card & working 重试 button after file is restored.
	app.preview = missingRef
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if !tester.HasText("无法加载原图") || !tester.HasText("找不到图片文件，可能尚未同步或已被移除") {
		t.Fatalf("expected Lightbox error card, texts=%v", tester.Texts())
	}
	writeTestPNG(t, store.MediaPath(missingRef), 160, 120)
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click Lightbox 重试: %v", err)
	}
	tester.Frame()
	if app.media.original.bitmap == nil {
		t.Fatal("expected Lightbox retry to decode restored image")
	}

	// Reader placeholder appears when a missing block image fails, and retry refreshes in-place.
	// Use a distinct note ID because readerKey intentionally keys on selected/editMode rather than tree.id.
	app.preview = ""
	app.media.original = mediaOriginal{}
	broken2 := strings.Repeat("d", 64) + ".png"
	book.Roots = []string{"n2"}
	book.Notes = []notebook.Note{{
		ID:     "n2",
		Title:  "破图卡片",
		Blocks: []notebook.ContentBlock{{Image: broken2}},
	}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n2"
	app.page = detail
	app.notify()
	tester.Frame()
	if !tester.HasText("重试") {
		t.Fatalf("expected Reader broken-media placeholder with 重试, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大破图卡片的笔记图片"); ok {
		t.Fatal("expected Reader image button absent while missing")
	}
	writeTestPNG(t, store.MediaPath(broken2), 160, 100)
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click Reader 重试: %v", err)
	}
	tester.Frame()
	if tester.HasText("重试") {
		t.Fatalf("expected Reader retry to replace placeholder, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大破图卡片的笔记图片"); !ok {
		t.Fatal("expected Reader image button after retry")
	}

	// Outline stream shows placeholder instead of dropping image-only card body, and retry refreshes in-place.
	broken3 := strings.Repeat("e", 64) + ".png"
	book.Roots = []string{"n3"}
	book.Notes = []notebook.Note{{
		ID:     "n3",
		Title:  "破图卡片",
		Blocks: []notebook.ContentBlock{{Image: broken3}},
	}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n3"
	app.page = browse
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notify()
	tester.Frame()
	if !tester.HasText("重试") {
		t.Fatalf("expected Outline broken-media placeholder with 重试, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大破图卡片的附图"); ok {
		t.Fatal("expected Outline image button absent while missing")
	}
	writeTestPNG(t, store.MediaPath(broken3), 180, 120)
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click Outline 重试: %v", err)
	}
	tester.Frame()
	if tester.HasText("重试") {
		t.Fatalf("expected Outline retry to replace placeholder, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大破图卡片的附图"); !ok {
		t.Fatal("expected Outline image button after retry")
	}

	// Mindmap card thumbnail supports drag-pan and stylus ink without opening Lightbox, and opens Lightbox on clean click.
	book.Roots = []string{"n1"}
	book.Notes = []notebook.Note{{
		ID:     "n1",
		Title:  "破图卡片",
		Blocks: []notebook.ContentBlock{{Image: validRef}},
	}}
	app.settings.GraphLayout = notebook.LayoutCards
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = browse
	app.notify()
	tester.Frame()
	thumbRect, ok := tester.Find("放大破图卡片的附图")
	if !ok {
		t.Fatal("expected mindmap card thumbnail button")
	}
	panBefore := app.panX
	cx, cy := thumbRect.X+thumbRect.W/2, thumbRect.Y+thumbRect.H/2
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx + 60, Y: cy + 20})
	tester.Release(ui.Point{X: cx + 60, Y: cy + 20})
	tester.Frame()
	if app.panX < panBefore+50 {
		t.Fatalf("dragging starting on mindmap thumbnail did not pan canvas: %v -> %v", panBefore, app.panX)
	}
	if app.preview != "" {
		t.Fatalf("dragging on mindmap thumbnail should not open Lightbox, got %q", app.preview)
	}

	thumbRect, ok = tester.Find("放大破图卡片的附图")
	if !ok {
		t.Fatal("expected mindmap card thumbnail button after pan")
	}
	cx, cy = thumbRect.X+thumbRect.W/2, thumbRect.Y+thumbRect.H/2
	tester.UsePointer(ui.PointerPen, 0.5)
	tester.Press(ui.Point{X: cx, Y: cy}, 0)
	tester.MoveTo(ui.Point{X: cx + 24, Y: cy + 6})
	tester.Release(ui.Point{X: cx + 24, Y: cy + 6})
	tester.UsePointer(ui.PointerMouse, 0)
	tester.Frame()
	if len(app.drawing.data.Ink) == 0 {
		t.Fatal("stylus stroke starting on mindmap thumbnail did not draw ink")
	}
	if app.preview != "" {
		t.Fatalf("stylus stroke on mindmap thumbnail should not open Lightbox, got %q", app.preview)
	}

	app.drawing.tool = panTool
	app.drawing.dockOpen = false
	app.notifyInk()
	tester.Frame()
	if err := tester.Click("放大破图卡片的附图"); err != nil {
		t.Fatalf("click mindmap card thumbnail: %v", err)
	}
	tester.Frame()
	if app.preview != validRef {
		t.Fatalf("expected Lightbox opened for %q, got %q", validRef, app.preview)
	}

	// No hardcoded s.RGBA placeholder colors remain in media_view.go.
	src, err := os.ReadFile("media_view.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "s.RGBA(") {
		t.Fatal("media_view.go must not contain hardcoded s.RGBA( colors")
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("media view untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("media view owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("media view static effects: %v", se)
	}
}
