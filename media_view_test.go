package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
	cache.get(keys[0])
	cache.put(keys[2], bitmap, budget)
	if _, ok := cache.get(keys[1]); ok {
		t.Fatal("least recently used thumbnail was kept")
	}
	for _, key := range []mediaThumbnailKey{keys[0], keys[2]} {
		if got, ok := cache.get(key); !ok || got != bitmap {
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
	thumbnail := app.mediaThumbnail(ref, 0)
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
	if got := app.mediaThumbnail(ref, 0); got != thumbnail {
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
	t.Cleanup(func() { _ = app.flushPendingWrites() })
	(<-uiCh)() // finish async loadDrawing from setLibrary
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

func makeImageHeavyBook(t testing.TB, store *notebook.Store, count int) (notebook.Book, []string) {
	t.Helper()
	notes := make([]notebook.Note, 0, count+1)
	kids := make([]string, 0, count)
	refs := make([]string, 0, count)
	for i := range count {
		hex := strings.Repeat("0", 60) + string([]byte{
			"0123456789abcdef"[(i>>12)&0xf],
			"0123456789abcdef"[(i>>8)&0xf],
			"0123456789abcdef"[(i>>4)&0xf],
			"0123456789abcdef"[i&0xf],
		})
		ref := hex + ".png"
		refs = append(refs, ref)
		path := store.MediaPath(ref)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, image.NewRGBA(image.Rect(0, 0, 120+(i%5)*20, 80+(i%3)*20))); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		id := "img-" + hex[60:]
		kids = append(kids, id)
		notes = append(notes, notebook.Note{
			ID:     id,
			Title:  "图片卡片 " + hex[60:],
			Blocks: []notebook.ContentBlock{{Image: ref}},
		})
	}
	notes = append([]notebook.Note{{
		ID:       "root",
		Title:    "图片笔记本",
		Children: kids,
	}}, notes...)
	return notebook.Book{
		ID:    "bench-images",
		Title: "图片性能测试",
		Roots: []string{"root"},
		Notes: notes,
	}, refs
}

func waitMediaDimsProberIdle(t testing.TB, app *workspace) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		p := &app.media.dimsProber
		p.mu.Lock()
		idle := len(p.queue) == 0 && p.busy == 0 && p.workers == 0
		p.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for mediaDimsProber workers to become idle")
		}
		time.Sleep(time.Millisecond)
	}
}

func drainUIQueue(t testing.TB, uiCh chan func(), done func() bool) int {
	t.Helper()
	flushes := 0
	deadline := time.After(5 * time.Second)
	for !done() {
		select {
		case fn := <-uiCh:
			fn()
			flushes++
		case <-deadline:
			t.Fatal("timed out draining UI callbacks")
		}
	}
	for {
		select {
		case fn := <-uiCh:
			fn()
			flushes++
		default:
			return flushes
		}
	}
}

func TestAsyncImageDimsNonBlockingBatchedAndMeasureCacheStable(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	book, refs := makeImageHeavyBook(t, store, 100)
	lib := notebook.Library{Books: []notebook.Book{book}}

	uiCh := make(chan func(), 256)
	allowBg := make(chan struct{})
	var totalProbes atomic.Int64
	var activeWorkers atomic.Int64
	var maxConcurrent atomic.Int64

	app := &workspace{
		store:     store,
		rev:       ui.NewSignal[uint64](0),
		canvasRev: ui.NewSignal[uint64](0),
	}
	app.postUI = func(fn func()) { uiCh <- fn }
	app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
		<-allowBg
		cur := activeWorkers.Add(1)
		for {
			prev := maxConcurrent.Load()
			if cur <= prev || maxConcurrent.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer activeWorkers.Add(-1)
		totalProbes.Add(1)
		return probeImageDims(path)
	}
	app.setLibrary(lib, book.ID)

	revBefore := app.mediaDimsRev
	// mapLayout must complete immediately while allowBg is still closed, proving zero UI-thread probes.
	nodes, _, _ := app.mapLayout()
	if totalProbes.Load() != 0 {
		t.Fatalf("expected 0 UI-thread probes during mapLayout, got %d", totalProbes.Load())
	}
	if app.mediaDimsRev != revBefore {
		t.Fatalf("expected mediaDimsRev unchanged during cold mapLayout, got %d -> %d", revBefore, app.mediaDimsRev)
	}
	if len(nodes) != len(refs)+1 {
		t.Fatalf("expected %d laid-out nodes, got %d", len(refs)+1, len(nodes))
	}
	if len(app.measureCache) != len(refs)+1 {
		t.Fatalf("expected measureCache to retain all %d cards without per-card invalidation, got %d", len(refs)+1, len(app.measureCache))
	}
	for _, nd := range nodes {
		if nd.id == "root" {
			continue
		}
		if len(nd.imageHeight) != 1 || nd.imageHeight[0] != 64 {
			t.Fatalf("expected pending card %q to use 64px fallback height, got %v", nd.id, nd.imageHeight)
		}
	}

	close(allowBg)
	flushes := drainUIQueue(t, uiCh, func() bool {
		return len(app.mediaDims) == len(refs)
	})
	waitMediaDimsProberIdle(t, app)

	if totalProbes.Load() != int64(len(refs)) {
		t.Fatalf("expected %d background probes, got %d", len(refs), totalProbes.Load())
	}
	if maxConcurrent.Load() > mediaDimMaxWorkers {
		t.Fatalf("expected bounded concurrency <= %d, got %d", mediaDimMaxWorkers, maxConcurrent.Load())
	}
	revDelta := app.mediaDimsRev - revBefore
	if revDelta == 0 || revDelta >= uint64(len(refs))/2 {
		t.Fatalf("expected batched mediaDimsRev updates (flushes=%d), got delta=%d for %d images", flushes, revDelta, len(refs))
	}
	for i, ref := range refs {
		want := image.Pt(120+(i%5)*20, 80+(i%3)*20)
		if got := app.mediaDims[ref]; got != want {
			t.Fatalf("dim[%d] = %v, want %v", i, got, want)
		}
	}

	// Subsequent mapLayout uses cached dimensions with zero additional probes.
	probesBefore := totalProbes.Load()
	nodes2, _, _ := app.mapLayout()
	if totalProbes.Load() != probesBefore {
		t.Fatalf("expected 0 probes on cached mapLayout, got %d", totalProbes.Load()-probesBefore)
	}
	changedHeight := false
	for _, nd := range nodes2 {
		if nd.id != "root" && len(nd.imageHeight) == 1 && nd.imageHeight[0] != 64 {
			changedHeight = true
			break
		}
	}
	if !changedHeight {
		t.Fatal("expected resolved image dimensions to update mindmap card heights")
	}
}

func TestMediaDimsRetainedAcrossBookSwitchAndMemoryWarningResetOnRestoreAndStoreChange(t *testing.T) {
	store1 := notebook.NewStore(t.TempDir())
	bookA, refs := makeImageHeavyBook(t, store1, 12)
	bookB := notebook.Book{
		ID:    "book-b",
		Title: "纯文字书",
		Roots: []string{"b1"},
		Notes: []notebook.Note{{ID: "b1", Title: "标题", Body: "正文"}},
	}
	lib := notebook.Library{Books: []notebook.Book{bookA, bookB}}

	uiCh := make(chan func(), 64)
	var probes atomic.Int64
	app := &workspace{
		store:     store1,
		rev:       ui.NewSignal[uint64](0),
		canvasRev: ui.NewSignal[uint64](0),
	}
	app.postUI = func(fn func()) { uiCh <- fn }
	app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
		probes.Add(1)
		return probeImageDims(path)
	}
	app.setLibrary(lib, bookA.ID)
	app.mapLayout()
	drainUIQueue(t, uiCh, func() bool { return len(app.mediaDims) == len(refs) })
	waitMediaDimsProberIdle(t, app)
	if probes.Load() != int64(len(refs)) {
		t.Fatalf("expected %d initial probes, got %d", len(refs), probes.Load())
	}

	// Switch to bookB and back to bookA: thumbnails clear, mediaDims retained, zero new probes.
	app.media.thumbnails.put(mediaThumbnailKey{refs[0], 256}, ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 10, 10))), thumbnailBudget)
	app.setLibrary(lib, bookB.ID)
	if len(app.media.thumbnails.entries) != 0 {
		t.Fatal("expected book switch to clear thumbnail bitmaps")
	}
	if len(app.mediaDims) != len(refs) {
		t.Fatalf("expected book switch to retain mediaDims, got %d", len(app.mediaDims))
	}
	app.setLibrary(lib, bookA.ID)
	app.mapLayout()
	if probes.Load() != int64(len(refs)) {
		t.Fatalf("expected 0 repeated probes after switching back to bookA, got %d", probes.Load()-int64(len(refs)))
	}

	// OS memory warning (releaseMemoryCaches): retains mediaDims, zero new probes.
	app.media.thumbnails.put(mediaThumbnailKey{refs[0], 256}, ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 10, 10))), thumbnailBudget)
	app.releaseMemoryCaches()
	if len(app.media.thumbnails.entries) != 0 {
		t.Fatal("expected releaseMemoryCaches to clear thumbnail bitmaps")
	}
	if len(app.mediaDims) != len(refs) {
		t.Fatalf("expected releaseMemoryCaches to retain mediaDims, got %d", len(app.mediaDims))
	}
	app.mapLayout()
	if probes.Load() != int64(len(refs)) {
		t.Fatalf("expected 0 repeated probes after releaseMemoryCaches, got %d", probes.Load()-int64(len(refs)))
	}

	// Backup restore (applyRestoredLibrary): full reset clears mediaDims.
	app.applyRestoredLibrary(lib, app.settings)
	if app.mediaDims != nil {
		t.Fatalf("expected applyRestoredLibrary to clear mediaDims, got %d entries", len(app.mediaDims))
	}

	// Store change automatically resets mediaDims.
	app.setMediaDim(refs[0], image.Pt(100, 100))
	store2 := notebook.NewStore(t.TempDir())
	app.store = store2
	if w, h, settled := app.imageDimsState(refs[0]); settled || w != 0 || h != 0 {
		t.Fatalf("expected store change to reset mediaDims and start fresh async probe, got %dx%d settled=%v", w, h, settled)
	}
	drainUIQueue(t, uiCh, func() bool { _, ok := app.mediaDims[refs[0]]; return ok })
	waitMediaDimsProberIdle(t, app)
}

func TestAsyncPendingBrokenRetryAndStaleDiscardInOutlineAndReader(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	missingRef := strings.Repeat("a", 64) + ".png"

	uiCh := make(chan func(), 64)
	var mu sync.Mutex
	var gate chan struct{}
	var onEnter chan struct{}
	var probeCount atomic.Int64

	setGate := func(ch chan struct{}) {
		mu.Lock()
		gate = ch
		mu.Unlock()
	}
	setOnEnter := func(ch chan struct{}) {
		mu.Lock()
		onEnter = ch
		mu.Unlock()
	}

	app := &workspace{store: store}
	app.postUI = func(fn func()) { uiCh <- fn }
	app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
		mu.Lock()
		g := gate
		enter := onEnter
		mu.Unlock()
		if enter != nil {
			select {
			case enter <- struct{}{}:
			default:
			}
		}
		if g != nil {
			<-g
		}
		probeCount.Add(1)
		return probeImageDims(path)
	}

	book := notebook.Book{
		ID:    "async-broken",
		Title: "异步破图测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:      "n1",
			Title:   "异步卡片",
			Excerpt: "保留的摘录文本",
			Body:    "正文说明",
			Clip:    missingRef,
		}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	// 1. Reader view: while probe is in-flight, show loading placeholder (no error, no 重试, no sync open).
	gate1 := make(chan struct{})
	setGate(gate1)
	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if probeCount.Load() != 0 {
		t.Fatalf("expected 0 sync probes in Reader while gate1 is closed, got %d", probeCount.Load())
	}
	if tester.HasText("重试") || tester.HasText("找不到图片") {
		t.Fatalf("in-flight probe must not show broken placeholder in Reader, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大异步卡片的原始摘录"); ok {
		t.Fatal("in-flight probe must not show image button in Reader")
	}

	// Release probe for missing file -> settles to brokenMediaPlaceholder with 重试 and keeps excerpt text.
	close(gate1)
	drainUIQueue(t, uiCh, func() bool { _, ok := app.mediaDims[missingRef]; return ok })
	waitMediaDimsProberIdle(t, app)
	tester.Frame()
	if !tester.HasText("重试") || !tester.HasText("找不到图片文件，可能尚未同步或已被移除") {
		t.Fatalf("expected Reader broken placeholder after missing probe settles, texts=%v", tester.Texts())
	}
	if !tester.HasText("保留的摘录文本") {
		t.Fatalf("expected Reader fallback excerpt text preserved, texts=%v", tester.Texts())
	}
	// No per-frame retry loop when settled.
	probesAfterSettle := probeCount.Load()
	tester.Frame()
	if probeCount.Load() != probesAfterSettle {
		t.Fatalf("settled missing file must not trigger per-frame retries: %d -> %d", probesAfterSettle, probeCount.Load())
	}

	// 2. Stale result discard across retryMedia: start gated probe, call retryMedia, release stale probe -> discarded.
	gateStale := make(chan struct{})
	staleEntered := make(chan struct{}, 1)
	setGate(gateStale)
	setOnEnter(staleEntered)
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click Reader 重试: %v", err)
	}
	tester.Frame() // enqueues probe with refGen=1, blocked on gateStale
	<-staleEntered
	setOnEnter(nil)
	// Restore file and issue another retry before gateStale finishes.
	writeTestPNG(t, store.MediaPath(missingRef), 200, 120)
	gateFresh := make(chan struct{})
	setGate(gateFresh)
	app.retryMedia(missingRef) // bumps refGen=2
	for {
		select {
		case fn := <-uiCh:
			fn()
		default:
			goto drainedBeforeStale
		}
	}
drainedBeforeStale:
	close(gateStale) // stale probe finishes first
	flushed := 0
	deadline := time.After(5 * time.Second)
	for {
		p := &app.media.dimsProber
		p.mu.Lock()
		pending := len(p.results) > 0 || p.flushScheduled
		p.mu.Unlock()
		if probeCount.Load() >= probesAfterSettle+1 && flushed > 0 && !pending {
			break
		}
		select {
		case fn := <-uiCh:
			fn()
			flushed++
		case <-deadline:
			t.Fatal("timed out draining stale probe UI callback")
		}
	}
	if _, ok := app.mediaDims[missingRef]; ok {
		t.Fatal("expected stale pre-retry probe result to be discarded")
	}

	// Now let fresh probe run and settle -> replaces error with image button in place.
	close(gateFresh)
	tester.Frame() // dispatches fresh probe with refGen=2
	drainUIQueue(t, uiCh, func() bool { dim, ok := app.mediaDims[missingRef]; return ok && dim.X == 200 && dim.Y == 120 })
	waitMediaDimsProberIdle(t, app)
	tester.Frame()
	if tester.HasText("重试") {
		t.Fatalf("expected Reader retry to replace broken placeholder, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大异步卡片的原始摘录"); !ok {
		t.Fatal("expected Reader image button after retry")
	}

	// 3. Outline view: pending -> loading placeholder, missing -> broken placeholder, retry -> image button.
	missingOutline := strings.Repeat("b", 64) + ".png"
	book.Roots = []string{"n2"}
	book.Notes = []notebook.Note{{
		ID:     "n2",
		Title:  "大纲异步卡片",
		Blocks: []notebook.ContentBlock{{Image: missingOutline}},
	}}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n2"
	app.page = browse
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notify()

	gateOutline := make(chan struct{})
	setGate(gateOutline)
	probesBeforeOutline := probeCount.Load()
	tester.Frame()
	if probeCount.Load() != probesBeforeOutline {
		t.Fatalf("expected 0 sync probes in Outline while gateOutline is closed, got %d", probeCount.Load()-probesBeforeOutline)
	}
	if tester.HasText("重试") || tester.HasText("找不到图片") {
		t.Fatalf("in-flight probe must not show broken placeholder in Outline, texts=%v", tester.Texts())
	}
	close(gateOutline)
	drainUIQueue(t, uiCh, func() bool { _, ok := app.mediaDims[missingOutline]; return ok })
	waitMediaDimsProberIdle(t, app)
	tester.Frame()
	if !tester.HasText("重试") {
		t.Fatalf("expected Outline broken placeholder after missing probe settles, texts=%v", tester.Texts())
	}
	writeTestPNG(t, store.MediaPath(missingOutline), 180, 120)
	setGate(nil)
	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click Outline 重试: %v", err)
	}
	tester.Frame()
	drainUIQueue(t, uiCh, func() bool { dim, ok := app.mediaDims[missingOutline]; return ok && dim.X == 180 && dim.Y == 120 })
	waitMediaDimsProberIdle(t, app)
	tester.Frame()
	if tester.HasText("重试") {
		t.Fatalf("expected Outline retry to replace broken placeholder, texts=%v", tester.Texts())
	}
	if _, ok := tester.Find("放大大纲异步卡片的附图"); !ok {
		t.Fatal("expected Outline image button after retry")
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("async media view untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("async media view owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("async media view static effects: %v", se)
	}
}

func TestMediaDimsCacheBounded(t *testing.T) {
	app := &workspace{}
	total := mediaDimsMaxEntries + 128
	for i := range total {
		app.setMediaDim(fmt.Sprintf("ref-%05d.png", i), image.Pt(100+i, 80))
	}
	if len(app.mediaDims) != mediaDimsMaxEntries {
		t.Fatalf("expected mediaDims capped at %d entries, got %d", mediaDimsMaxEntries, len(app.mediaDims))
	}
	if _, ok := app.mediaDims["ref-00000.png"]; ok {
		t.Fatal("expected oldest entry to be evicted")
	}
	last := fmt.Sprintf("ref-%05d.png", total-1)
	if _, ok := app.mediaDims[last]; !ok {
		t.Fatalf("expected newest entry %q to be retained", last)
	}
}

func makeDistinctMediaRefBook(count int) (notebook.Book, []string) {
	refs := make([]string, count)
	kids := make([]string, count)
	notes := make([]notebook.Note, 0, count+1)
	for i := range count {
		ref := fmt.Sprintf("%064x.png", i+1)
		refs[i] = ref
		id := fmt.Sprintf("img-%05d", i)
		kids[i] = id
		notes = append(notes, notebook.Note{
			ID:    id,
			Title: fmt.Sprintf("图卡 %d", i),
			Clip:  ref,
		})
	}
	notes = append([]notebook.Note{{
		ID:       "root",
		Title:    "大图谱根节点",
		Children: kids,
	}}, notes...)
	return notebook.Book{
		ID:    fmt.Sprintf("large-media-%d", count),
		Title: fmt.Sprintf("大图谱 %d", count),
		Roots: []string{"root"},
		Notes: notes,
	}, refs
}

func drainAllMediaDimsCallbacks(t *testing.T, app *workspace, uiCh chan func()) int {
	t.Helper()
	total := 0
	deadline := time.Now().Add(10 * time.Second)
	for {
		drained := 0
		for {
			select {
			case fn := <-uiCh:
				fn()
				drained++
				total++
			default:
				goto checkIdle
			}
		}
	checkIdle:
		p := &app.media.dimsProber
		p.mu.Lock()
		idle := len(p.queue) == 0 && p.busy == 0 && p.workers == 0 && len(p.results) == 0 && !p.flushScheduled
		p.mu.Unlock()
		if idle && app.media.decoding == 0 && drained == 0 && len(uiCh) == 0 {
			return total
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out draining async media dims callbacks")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestAsyncImageDimsConvergesAboveMediaDimsCacheLimit(t *testing.T) {
	counts := []int{mediaDimsMaxEntries, mediaDimsMaxEntries + 1, 5000}

	for _, count := range counts {
		t.Run(fmt.Sprintf("mapLayout_%d", count), func(t *testing.T) {
			store := notebook.NewStore(t.TempDir())
			book, refs := makeDistinctMediaRefBook(count)
			otherBook := notebook.Book{
				ID:    "other-book",
				Title: "切换书籍",
				Roots: []string{"o1"},
				Notes: []notebook.Note{{ID: "o1", Title: "纯文字"}},
			}
			lib := notebook.Library{Books: []notebook.Book{book, otherBook}}

			uiCh := make(chan func(), 1024)
			var probes atomic.Int64
			app := &workspace{
				store:     store,
				rev:       ui.NewSignal[uint64](0),
				canvasRev: ui.NewSignal[uint64](0),
			}
			app.postUI = func(fn func()) { uiCh <- fn }
			t.Cleanup(func() { _ = app.flushPendingWrites() })
			app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
				probes.Add(1)
				return image.Pt(240, 120), mediaFailNone
			}
			app.setLibrary(lib, book.ID)

			// First layout schedules all distinct image refs without blocking.
			app.mapLayout()
			drainAllMediaDimsCallbacks(t, app, uiCh)

			// First settled layout uses all resolved 240x120 dimensions.
			nodes, _, _ := app.mapLayout()
			drainAllMediaDimsCallbacks(t, app, uiCh)
			if len(nodes) != count+1 {
				t.Fatalf("expected %d nodes, got %d", count+1, len(nodes))
			}
			if got := probes.Load(); got != int64(count) {
				t.Fatalf("expected exactly %d probes after initial settle, got %d", count, got)
			}
			if len(app.mediaDims) > mediaDimsMaxEntries {
				t.Fatalf("expected cross-book mediaDims bounded <= %d, got %d", mediaDimsMaxEntries, len(app.mediaDims))
			}
			for _, nd := range nodes {
				if nd.id == "root" {
					continue
				}
				if len(nd.imageHeight) != 1 || nd.imageHeight[0] == 64 {
					t.Fatalf("expected settled image height for %q (not 64px fallback), got %v", nd.id, nd.imageHeight)
				}
			}

			// Five consecutive idle cycles must enqueue zero probes and trigger zero layout invalidations.
			stableProbes := probes.Load()
			stableDimsRev := app.mediaDimsRev
			stableLayoutGen := app.layoutCache.gen
			for cycle := range 5 {
				app.mapLayout()
				flushed := drainAllMediaDimsCallbacks(t, app, uiCh)
				if flushed != 0 {
					t.Fatalf("cycle %d: expected 0 callbacks while idle, got %d", cycle, flushed)
				}
				if probes.Load() != stableProbes {
					t.Fatalf("cycle %d: expected 0 new probes while idle, got %d", cycle, probes.Load()-stableProbes)
				}
				if app.mediaDimsRev != stableDimsRev {
					t.Fatalf("cycle %d: expected mediaDimsRev unchanged (%d), got %d", cycle, stableDimsRev, app.mediaDimsRev)
				}
				if app.layoutCache.gen != stableLayoutGen {
					t.Fatalf("cycle %d: expected layoutCache.gen unchanged (%d), got %d", cycle, stableLayoutGen, app.layoutCache.gen)
				}
			}

			// Selective invalidation: retrying one ref invalidates only that card in measureCache, not all cards.
			measureBefore := len(app.measureCache)
			app.retryMedia(refs[0])
			if len(app.measureCache) != measureBefore-1 {
				t.Fatalf("expected retryMedia to invalidate only 1 card from measureCache (%d -> %d), got %d", measureBefore, measureBefore-1, len(app.measureCache))
			}
			app.mapLayout()
			drainAllMediaDimsCallbacks(t, app, uiCh)
			app.mapLayout()
			drainAllMediaDimsCallbacks(t, app, uiCh)
			if got := probes.Load(); got != stableProbes+1 {
				t.Fatalf("expected retryMedia of 1 ref to trigger exactly 1 probe, got %d", got-stableProbes)
			}

			// Switching books releases active-layout dims while keeping cross-book cache bounded.
			app.setLibrary(lib, otherBook.ID)
			if len(app.media.activeDims) != 0 {
				t.Fatalf("expected book switch to clear activeDims, got %d", len(app.media.activeDims))
			}
			if len(app.mediaDims) > mediaDimsMaxEntries {
				t.Fatalf("expected cross-book mediaDims bounded <= %d after switch, got %d", mediaDimsMaxEntries, len(app.mediaDims))
			}
		})
	}

	for _, count := range counts {
		t.Run(fmt.Sprintf("window_1280x760_%d", count), func(t *testing.T) {
			store := notebook.NewStore(t.TempDir())
			book, _ := makeDistinctMediaRefBook(count)
			lib := notebook.Library{Books: []notebook.Book{book}}

			uiCh := make(chan func(), 1024)
			var probes atomic.Int64
			app := &workspace{store: store}
			app.postUI = func(fn func()) { uiCh <- fn }
			app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
				probes.Add(1)
				return image.Pt(240, 120), mediaFailNone
			}
			app.setLibrary(lib, book.ID)
			app.page = browse
			app.settings.GraphLayout = notebook.LayoutCards

			tester := ui.NewTester(app.view, 1280, 760)
			tester.Frame()
			drainAllMediaDimsCallbacks(t, app, uiCh)
			tester.Frame()
			drainAllMediaDimsCallbacks(t, app, uiCh)

			if got := probes.Load(); got != int64(count) {
				t.Fatalf("expected %d probes to settle initial render, got %d", count, got)
			}
			if len(app.mediaDims) > mediaDimsMaxEntries {
				t.Fatalf("expected cross-book mediaDims bounded <= %d, got %d", mediaDimsMaxEntries, len(app.mediaDims))
			}

			stableProbes := probes.Load()
			stableDimsRev := app.mediaDimsRev
			stableLayoutGen := app.layoutCache.gen
			for cycle := range 5 {
				tester.Advance(16 * time.Millisecond)
				tester.Frame()
				drainAllMediaDimsCallbacks(t, app, uiCh)
				if probes.Load() != stableProbes {
					t.Fatalf("cycle %d: expected 0 new probes while idle, got %d", cycle, probes.Load()-stableProbes)
				}
				if app.mediaDimsRev != stableDimsRev {
					t.Fatalf("cycle %d: expected mediaDimsRev unchanged (%d), got %d", cycle, stableDimsRev, app.mediaDimsRev)
				}
				if app.layoutCache.gen != stableLayoutGen {
					t.Fatalf("cycle %d: expected layoutCache.gen unchanged (%d), got %d", cycle, stableLayoutGen, app.layoutCache.gen)
				}
			}

			if u := tester.Untracked(); len(u) > 0 {
				t.Fatalf("idle large mindmap untracked reads: %v", u)
			}
			if ow := tester.OwnedWrites(); len(ow) > 0 {
				t.Fatalf("idle large mindmap owned writes: %v", ow)
			}
			if se := tester.StaticEffects(); len(se) > 0 {
				t.Fatalf("idle large mindmap static effects: %v", se)
			}
		})
	}
}

func BenchmarkMapLayoutImageDims200(b *testing.B) {
	store := notebook.NewStore(b.TempDir())
	book, refs := makeImageHeavyBook(b, store, 200)
	lib := notebook.Library{Books: []notebook.Book{book}}

	b.Run("cold_mapLayout_with_UI", func(b *testing.B) {
		var totalSyncOpens int64
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			uiCh := make(chan func(), 64)
			allowBg := make(chan struct{})
			var syncOpens atomic.Int64
			app := &workspace{
				store:     store,
				rev:       ui.NewSignal[uint64](0),
				canvasRev: ui.NewSignal[uint64](0),
			}
			app.postUI = func(fn func()) {
				select {
				case uiCh <- fn:
				default:
				}
			}
			app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
				<-allowBg
				return probeImageDims(path)
			}
			app.setLibrary(lib, book.ID)
			b.StartTimer()
			nodes, _, _ := app.mapLayout()
			b.StopTimer()
			totalSyncOpens += syncOpens.Load()
			close(allowBg)
			waitMediaDimsProberIdle(b, app)
			if len(nodes) != len(refs)+1 {
				b.Fatalf("expected %d nodes, got %d", len(refs)+1, len(nodes))
			}
		}
		b.ReportMetric(float64(totalSyncOpens)/float64(b.N), "sync-opens/op")
	})

	b.Run("cold_imageDims_200_with_UI", func(b *testing.B) {
		var totalSyncOpens int64
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			uiCh := make(chan func(), 64)
			allowBg := make(chan struct{})
			var syncOpens atomic.Int64
			app := &workspace{
				store:     store,
				rev:       ui.NewSignal[uint64](0),
				canvasRev: ui.NewSignal[uint64](0),
			}
			app.postUI = func(fn func()) {
				select {
				case uiCh <- fn:
				default:
				}
			}
			app.media.probeDimsFn = func(path string) (image.Point, mediaFailKind) {
				<-allowBg
				return probeImageDims(path)
			}
			b.StartTimer()
			for _, ref := range refs {
				_, _ = app.imageDims(ref)
			}
			b.StopTimer()
			totalSyncOpens += syncOpens.Load()
			close(allowBg)
			waitMediaDimsProberIdle(b, app)
		}
		b.ReportMetric(float64(totalSyncOpens)/float64(b.N), "sync-opens/op")
	})
}
