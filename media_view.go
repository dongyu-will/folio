package main

import (
	"bytes"
	"container/list"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"sync"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
)

const (
	thumbnailBudget     = 64 << 20
	mediaDimsMaxEntries = 4096
	mediaDimMaxWorkers  = 4
	mediaDimBatchSize   = 32
)

var mediaThumbnailSizes = [...]int{256, 512, 1024}

type mediaThumbnailKey struct {
	ref  string
	side int
}

type mediaThumbnailEntry struct {
	key        mediaThumbnailKey
	bitmap     *ui.Bitmap
	size       int64
	decodedAt  time.Time
	path       string
	canRelease bool
	released   bool
}

type mediaThumbnailCache struct {
	entries map[mediaThumbnailKey]*list.Element
	recent  list.List
	bytes   int64
}

func (c *mediaThumbnailCache) getEntry(key mediaThumbnailKey) (mediaThumbnailEntry, bool) {
	entry := c.entries[key]
	if entry == nil {
		return mediaThumbnailEntry{}, false
	}
	c.recent.MoveToFront(entry)
	return entry.Value.(mediaThumbnailEntry), true
}

func (c *mediaThumbnailCache) get(key mediaThumbnailKey) (*ui.Bitmap, bool) {
	e, ok := c.getEntry(key)
	if !ok {
		return nil, false
	}
	return e.bitmap, true
}

func (c *mediaThumbnailCache) put(key mediaThumbnailKey, bitmap *ui.Bitmap, budget int64) {
	c.putWithTime(key, bitmap, budget, time.Time{})
}

func (c *mediaThumbnailCache) putWithTime(key mediaThumbnailKey, bitmap *ui.Bitmap, budget int64, decodedAt time.Time) {
	c.putMeta(key, bitmap, budget, decodedAt, "", false)
}

func (c *mediaThumbnailCache) putMeta(key mediaThumbnailKey, bitmap *ui.Bitmap, budget int64, decodedAt time.Time, path string, canRelease bool) {
	// Bound failed entries too, so missing images do not restart background work
	// on every frame or grow the cache without limit.
	size := int64(128 + len(key.ref))
	if bitmap != nil {
		w, h := bitmap.Size()
		size += int64(w) * int64(h) * 4
	}
	if old := c.entries[key]; old != nil {
		c.remove(old)
	}
	if size > budget {
		return
	}
	if c.entries == nil {
		c.entries = make(map[mediaThumbnailKey]*list.Element)
	}
	c.entries[key] = c.recent.PushFront(mediaThumbnailEntry{
		key:        key,
		bitmap:     bitmap,
		size:       size,
		decodedAt:  decodedAt,
		path:       path,
		canRelease: canRelease,
	})
	c.bytes += size
	for c.bytes > budget {
		c.remove(c.recent.Back())
	}
}

func (c *mediaThumbnailCache) markReleased(key mediaThumbnailKey) {
	if el := c.entries[key]; el != nil {
		entry := el.Value.(mediaThumbnailEntry)
		entry.released = true
		el.Value = entry
	}
}

func (c *mediaThumbnailCache) remove(element *list.Element) {
	entry := element.Value.(mediaThumbnailEntry)
	delete(c.entries, entry.key)
	c.recent.Remove(element)
	c.bytes -= entry.size
}

func (c *mediaThumbnailCache) removeRef(ref string) {
	for _, side := range mediaThumbnailSizes {
		if el := c.entries[mediaThumbnailKey{ref, side}]; el != nil {
			c.remove(el)
		}
	}
}

type mediaFailKind uint8

const (
	mediaFailNone mediaFailKind = iota
	mediaFailMissing
	mediaFailDecode
)

func (k mediaFailKind) message() string {
	switch k {
	case mediaFailMissing:
		return "找不到图片文件，可能尚未同步或已被移除"
	case mediaFailDecode:
		return "图片格式不受支持或文件已损坏"
	default:
		return "无法加载图片"
	}
}

type mediaOriginal struct {
	ref    string
	bitmap *ui.Bitmap
	ready  bool
	fail   mediaFailKind
}

type mediaDimJob struct {
	ref       string
	path      string
	gen       uint64
	activeGen uint64
	refGen    uint64
	probeFn   func(string) (image.Point, mediaFailKind)
}

type mediaDimResult struct {
	ref       string
	dim       image.Point
	fail      mediaFailKind
	gen       uint64
	activeGen uint64
	refGen    uint64
}

type mediaDimsProber struct {
	mu             sync.Mutex
	queue          []mediaDimJob
	results        []mediaDimResult
	workers        int
	busy           int
	flushScheduled bool
}

type mediaViewState struct {
	thumbnails      mediaThumbnailCache
	pending         map[mediaThumbnailKey]bool
	failByRef       map[string]mediaFailKind
	decoding        int
	generation      uint64
	rev             uint64
	original        mediaOriginal
	readingOriginal bool

	dimsStore     *notebook.Store
	activeDims    map[string]image.Point
	dimsPending   map[string]bool
	dimsRetryGen  map[string]uint64
	dimsOrder     []string
	dimsGen       uint64
	dimsActiveGen uint64
	dimsResetRev  uint64
	dimsProber    mediaDimsProber
	probeDimsFn   func(path string) (image.Point, mediaFailKind)
}

// clearMediaCache evicts heavy thumbnail and original bitmaps while retaining
// lightweight cached image dimensions across book switches and memory warnings.
func (a *workspace) clearMediaCache() {
	m := &a.media
	m.generation++
	m.thumbnails = mediaThumbnailCache{}
	m.pending = nil
	m.failByRef = nil
	m.original = mediaOriginal{}
	m.rev++
}

// clearActiveMediaDims drops settled dimensions pinned to the previously open
// book while retaining the bounded cross-book a.mediaDims cache.
func (a *workspace) clearActiveMediaDims() {
	m := &a.media
	m.dimsActiveGen++
	m.activeDims = nil
}

// resetMediaDims clears cached image dimensions and discards in-flight probes.
// Only called when the backing store changes or a backup restore replaces the library.
func (a *workspace) resetMediaDims() {
	m := &a.media
	m.dimsGen++
	m.dimsActiveGen++
	m.dimsResetRev++
	m.activeDims = nil
	m.dimsPending = nil
	m.dimsRetryGen = nil
	m.dimsOrder = nil
	m.dimsStore = a.store
	m.dimsProber.mu.Lock()
	m.dimsProber.queue = nil
	m.dimsProber.results = nil
	m.dimsProber.mu.Unlock()
	a.mediaDims = nil
	a.mediaDimsRev++
	m.rev++
}

func (a *workspace) syncMediaDimsStore() {
	m := &a.media
	if m.dimsStore != nil && m.dimsStore != a.store {
		a.resetMediaDims()
		return
	}
	if m.dimsStore == nil && a.store != nil {
		m.dimsStore = a.store
	}
}

func (a *workspace) setMediaDim(ref string, dim image.Point) {
	if a.mediaDims == nil {
		a.mediaDims = make(map[string]image.Point)
	}
	if _, exists := a.mediaDims[ref]; !exists {
		for len(a.mediaDims) >= mediaDimsMaxEntries {
			if !a.evictOldestMediaDim() {
				break
			}
		}
		a.media.dimsOrder = append(a.media.dimsOrder, ref)
	}
	a.mediaDims[ref] = dim
}

func (a *workspace) setActiveMediaDim(ref string, dim image.Point) {
	if ref == "" || a.tree.id == 0 {
		return
	}
	if a.media.activeDims == nil {
		a.media.activeDims = make(map[string]image.Point)
	}
	a.media.activeDims[ref] = dim
}

func (a *workspace) lookupMediaDim(ref string) (image.Point, bool) {
	if dim, ok := a.mediaDims[ref]; ok {
		return dim, true
	}
	if dim, ok := a.media.activeDims[ref]; ok {
		return dim, true
	}
	return image.Point{}, false
}

func (a *workspace) evictOldestMediaDim() bool {
	m := &a.media
	for len(m.dimsOrder) > 0 {
		oldest := m.dimsOrder[0]
		m.dimsOrder[0] = ""
		m.dimsOrder = m.dimsOrder[1:]
		if len(m.dimsOrder) == 0 {
			m.dimsOrder = nil
		}
		if _, ok := a.mediaDims[oldest]; ok {
			delete(a.mediaDims, oldest)
			return true
		}
	}
	for k := range a.mediaDims {
		delete(a.mediaDims, k)
		return true
	}
	return false
}

func (a *workspace) hasAsyncMediaUI() bool {
	a.importMu.Lock()
	ok := a.win != nil || a.postUI != nil
	a.importMu.Unlock()
	return ok
}

func (a *workspace) postMediaUI(fn func()) bool {
	a.importMu.Lock()
	win := a.win
	post := a.postUI
	a.importMu.Unlock()
	if win != nil {
		win.Update(fn)
		return true
	}
	if post != nil {
		post(fn)
		return true
	}
	return false
}

func (a *workspace) setMediaFail(ref string, fail mediaFailKind) {
	m := &a.media
	if fail == mediaFailNone {
		delete(m.failByRef, ref)
		return
	}
	if m.failByRef == nil {
		m.failByRef = make(map[string]mediaFailKind)
	}
	m.failByRef[ref] = fail
}

func (a *workspace) mediaFailureReason(ref string) string {
	m := &a.media
	if m.original.ref == ref && m.original.fail != mediaFailNone {
		return m.original.fail.message()
	}
	if fail, ok := m.failByRef[ref]; ok && fail != mediaFailNone {
		return fail.message()
	}
	if a.store == nil || ref == "" {
		return mediaFailMissing.message()
	}
	path := a.store.MediaPath(ref)
	if path == "" {
		a.setMediaFail(ref, mediaFailMissing)
		return mediaFailMissing.message()
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			a.setMediaFail(ref, mediaFailMissing)
			return mediaFailMissing.message()
		}
		a.setMediaFail(ref, mediaFailDecode)
		return mediaFailDecode.message()
	}
	a.setMediaFail(ref, mediaFailDecode)
	return mediaFailDecode.message()
}

func (a *workspace) retryMedia(ref string) {
	if ref == "" {
		return
	}
	a.syncMediaDimsStore()
	delete(a.mediaDims, ref)
	delete(a.media.activeDims, ref)
	delete(a.media.dimsPending, ref)
	if a.media.dimsRetryGen == nil {
		a.media.dimsRetryGen = make(map[string]uint64)
	}
	a.media.dimsRetryGen[ref]++
	a.invalidateMeasureCacheForRef(ref)
	a.mediaDimsRev++
	a.media.rev++
	delete(a.media.failByRef, ref)
	a.media.thumbnails.removeRef(ref)
	if a.media.original.ref == ref {
		a.media.original = mediaOriginal{}
	}
	a.notify()
	a.notifyCanvas()
}

func probeImageDims(path string) (image.Point, mediaFailKind) {
	if path == "" {
		return image.Point{}, mediaFailMissing
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return image.Point{}, mediaFailMissing
		}
		return image.Point{}, mediaFailDecode
	}
	cfg, _, err := image.DecodeConfig(file)
	_ = file.Close()
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return image.Point{}, mediaFailDecode
	}
	return image.Pt(cfg.Width, cfg.Height), mediaFailNone
}

func (a *workspace) enqueueMediaDimsProbe(job mediaDimJob) {
	p := &a.media.dimsProber
	p.mu.Lock()
	p.queue = append(p.queue, job)
	spawn := p.workers < mediaDimMaxWorkers
	if spawn {
		p.workers++
	}
	p.mu.Unlock()
	if spawn {
		go a.runMediaDimsWorker()
	}
}

func (a *workspace) runMediaDimsWorker() {
	p := &a.media.dimsProber
	for {
		p.mu.Lock()
		if len(p.queue) == 0 {
			p.workers--
			p.mu.Unlock()
			return
		}
		job := p.queue[0]
		p.queue[0] = mediaDimJob{}
		p.queue = p.queue[1:]
		if len(p.queue) == 0 {
			p.queue = nil
		}
		flushPending := len(p.queue) == 0 && len(p.results) > 0 && !p.flushScheduled
		if flushPending {
			p.flushScheduled = true
		}
		p.busy++
		p.mu.Unlock()

		if flushPending {
			if !a.postMediaUI(a.flushMediaDimsBatch) {
				p.mu.Lock()
				p.flushScheduled = false
				p.results = nil
				p.mu.Unlock()
			}
		}

		probe := job.probeFn
		if probe == nil {
			probe = probeImageDims
		}
		dim, fail := probe(job.path)

		p.mu.Lock()
		p.busy--
		p.results = append(p.results, mediaDimResult{
			ref:       job.ref,
			dim:       dim,
			fail:      fail,
			gen:       job.gen,
			activeGen: job.activeGen,
			refGen:    job.refGen,
		})
		shouldFlush := !p.flushScheduled && (len(p.results) >= mediaDimBatchSize || len(p.queue) == 0)
		if shouldFlush {
			p.flushScheduled = true
		}
		p.mu.Unlock()

		if shouldFlush {
			if !a.postMediaUI(a.flushMediaDimsBatch) {
				p.mu.Lock()
				p.flushScheduled = false
				p.results = nil
				p.mu.Unlock()
			}
		}
	}
}

func (a *workspace) flushMediaDimsBatch() {
	p := &a.media.dimsProber
	p.mu.Lock()
	batch := p.results
	p.results = nil
	p.flushScheduled = false
	p.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	a.syncMediaDimsStore()
	m := &a.media
	applied := 0
	for _, res := range batch {
		if res.gen != m.dimsGen || res.refGen != m.dimsRetryGen[res.ref] {
			continue
		}
		delete(m.dimsPending, res.ref)
		dim := res.dim
		if dim.X > 0 && dim.Y > 0 {
			for _, side := range mediaThumbnailSizes {
				if el := m.thumbnails.entries[mediaThumbnailKey{res.ref, side}]; el != nil {
					if bmp := el.Value.(mediaThumbnailEntry).bitmap; bmp != nil {
						bw, bh := bmp.Size()
						if (bw > bh && dim.X < dim.Y) || (bw < bh && dim.X > dim.Y) {
							dim = image.Pt(dim.Y, dim.X)
						}
						break
					}
				}
			}
		}
		a.setMediaDim(res.ref, dim)
		if res.activeGen == m.dimsActiveGen {
			a.setActiveMediaDim(res.ref, dim)
		}
		a.setMediaFail(res.ref, res.fail)
		a.invalidateMeasureCacheForRef(res.ref)
		applied++
	}
	if applied > 0 {
		a.mediaDimsRev++
		m.rev++
		a.notify()
		a.notifyCanvas()
	}
}

func (a *workspace) imageDimsState(ref string) (int, int, bool) {
	if ref == "" || a.store == nil {
		return 0, 0, true
	}
	a.syncMediaDimsStore()
	if dim, ok := a.mediaDims[ref]; ok {
		if a.tree.id != 0 {
			if _, inActive := a.media.activeDims[ref]; !inActive {
				a.setActiveMediaDim(ref, dim)
			}
		}
		return dim.X, dim.Y, true
	}
	if dim, ok := a.media.activeDims[ref]; ok {
		return dim.X, dim.Y, true
	}
	m := &a.media
	if m.dimsPending[ref] {
		return 0, 0, false
	}
	path := a.store.MediaPath(ref)
	if path == "" {
		a.setMediaDim(ref, image.Point{})
		a.setActiveMediaDim(ref, image.Point{})
		a.setMediaFail(ref, mediaFailMissing)
		a.invalidateMeasureCacheForRef(ref)
		a.mediaDimsRev++
		m.rev++
		return 0, 0, true
	}
	if !a.hasAsyncMediaUI() {
		probe := m.probeDimsFn
		if probe == nil {
			probe = probeImageDims
		}
		dim, fail := probe(path)
		a.setMediaDim(ref, dim)
		a.setActiveMediaDim(ref, dim)
		a.setMediaFail(ref, fail)
		a.invalidateMeasureCacheForRef(ref)
		a.mediaDimsRev++
		m.rev++
		return dim.X, dim.Y, true
	}
	if m.dimsPending == nil {
		m.dimsPending = make(map[string]bool)
	}
	m.dimsPending[ref] = true
	a.enqueueMediaDimsProbe(mediaDimJob{
		ref:       ref,
		path:      path,
		gen:       m.dimsGen,
		activeGen: m.dimsActiveGen,
		refGen:    m.dimsRetryGen[ref],
		probeFn:   m.probeDimsFn,
	})
	return 0, 0, false
}

func (a *workspace) imageDims(ref string) (int, int) {
	w, h, _ := a.imageDimsState(ref)
	return w, h
}

func (a *workspace) paintMediaThumbnail(p *ui.Painter, rect ui.Rect, ref string, pal palette) {
	visible := intersect(rect, p.Visible())
	if visible.W <= 0 || visible.H <= 0 {
		return
	}
	pixels := max(rect.W, rect.H) * p.Scale()
	tier := len(mediaThumbnailSizes) - 1
	for i, side := range mediaThumbnailSizes[:len(mediaThumbnailSizes)-1] {
		if pixels <= float32(side) {
			tier = i
			break
		}
	}
	entry, settled := a.mediaThumbnailEntryState(ref, tier)
	bitmap, decodedAt := entry.bitmap, entry.decodedAt
	if bitmap != nil {
		if a.window() != nil && a.uiCtx != nil && entry.canRelease && !entry.released && entry.path != "" {
			a.media.thumbnails.markReleased(entry.key)
			bmp, pth := bitmap, entry.path
			a.uiCtx.Post(func() { releaseMediaThumbnailPixels(bmp, pth) })
		}
		if !decodedAt.IsZero() && !p.Preferences().ReduceMotion {
			fadeDur := animFade.Duration
			elapsed := p.Now().Sub(decodedAt)
			if elapsed >= 0 && elapsed < fadeDur {
				alpha := ui.EaseOut(clamp(float32(elapsed)/float32(fadeDur), 0, 1))
				if alpha < 1 {
					p.AnimationFrame()
					bw, bh := bitmap.Size()
					if bw > 0 && bh > 0 {
						scale := min(rect.W/float32(bw), rect.H/float32(bh))
						dw, dh := float32(bw)*scale, float32(bh)*scale
						dst := ui.Rect{X: rect.X + (rect.W-dw)/2, Y: rect.Y + (rect.H-dh)/2, W: dw, H: dh}
						p.ImageRegion(bitmap, ui.Rect{}, dst, ui.ImageOptions{Tint: pal.onAccent.Alpha(alpha)})
						return
					}
				}
			}
		}
		p.Image(bitmap, rect, ui.Contain)
		return
	}
	if settled {
		p.Fill(rect, pal.inputBg, 6)
		pad := clamp(min(rect.W, rect.H)*.28, 6, 18)
		cx, cy := rect.X+rect.W/2, rect.Y+rect.H/2
		col := pal.quiet.Alpha(.55)
		p.Line(cx-pad/2, cy-pad/2, cx+pad/2, cy+pad/2, 1.5, col)
		p.Line(cx-pad/2, cy+pad/2, cx+pad/2, cy-pad/2, 1.5, col)
	} else {
		alpha := float32(0.08)
		if !p.Preferences().ReduceMotion {
			sec := float64(p.Now().UnixNano()) / 1e9
			wave := 0.5 - 0.5*math.Cos(sec*(2*math.Pi/1.4))
			alpha = float32(0.06 + 0.05*wave)
			p.AnimationFrame()
		}
		p.Fill(rect, pal.quiet.Alpha(alpha), 6)
	}
}

func (a *workspace) mediaThumbnail(ref string, tier int) *ui.Bitmap {
	bitmap, _, _ := a.mediaThumbnailState(ref, tier)
	return bitmap
}

func (a *workspace) mediaThumbnailState(ref string, tier int) (*ui.Bitmap, time.Time, bool) {
	entry, settled := a.mediaThumbnailEntryState(ref, tier)
	return entry.bitmap, entry.decodedAt, settled
}

func (a *workspace) mediaThumbnailEntryState(ref string, tier int) (mediaThumbnailEntry, bool) {
	m := &a.media
	// A sharper cached thumbnail can also serve a smaller view.
	for _, side := range mediaThumbnailSizes[tier:] {
		if entry, ok := m.thumbnails.getEntry(mediaThumbnailKey{ref, side}); ok {
			return entry, true
		}
	}
	key := mediaThumbnailKey{ref, mediaThumbnailSizes[tier]}
	if !m.pending[key] && m.decoding < 2 && a.store != nil {
		path := a.store.MediaPath(ref)
		if path == "" {
			a.setMediaFail(ref, mediaFailMissing)
			return mediaThumbnailEntry{}, true
		}
		if !a.hasAsyncMediaUI() {
			bitmap, fail, canRelease := decodeMediaBitmapMeta(path, key.side)
			a.setMediaFail(ref, fail)
			a.updateMediaOrientation(ref, bitmap)
			m.thumbnails.putMeta(key, bitmap, thumbnailBudget, time.Time{}, path, canRelease)
			return mediaThumbnailEntry{key: key, bitmap: bitmap, path: path, canRelease: canRelease}, true
		}
		if m.pending == nil {
			m.pending = make(map[mediaThumbnailKey]bool)
		}
		m.pending[key] = true
		m.decoding++
		generation := m.generation
		go func() {
			bitmap, fail, canRelease := decodeMediaBitmapMeta(path, key.side)
			a.postMediaUI(func() {
				m.decoding--
				if m.generation == generation {
					delete(m.pending, key)
					a.setMediaFail(ref, fail)
					orientChanged := a.updateMediaOrientation(ref, bitmap)
					m.thumbnails.putMeta(key, bitmap, thumbnailBudget, time.Now(), path, canRelease)
					a.notify()
					if orientChanged {
						a.notifyCanvas()
					}
				}
			})
		}()
	}
	for i := tier - 1; i >= 0; i-- {
		if entry, _ := m.thumbnails.getEntry(mediaThumbnailKey{ref, mediaThumbnailSizes[i]}); entry.bitmap != nil {
			return entry, true
		}
	}
	return mediaThumbnailEntry{}, false
}

func (a *workspace) updateMediaOrientation(ref string, bitmap *ui.Bitmap) bool {
	dim, ok := a.lookupMediaDim(ref)
	if bitmap != nil && ok && dim.X > 0 && dim.Y > 0 {
		w, h := bitmap.Size()
		if (w > h && dim.X < dim.Y) || (w < h && dim.X > dim.Y) {
			swapped := image.Pt(dim.Y, dim.X)
			a.setMediaDim(ref, swapped)
			a.setActiveMediaDim(ref, swapped)
			a.invalidateMeasureCacheForRef(ref)
			a.mediaDimsRev++
			a.media.rev++
			return true
		}
	}
	return false
}

func (a *workspace) originalMedia(ref string) (*ui.Bitmap, bool) {
	m := &a.media
	if m.original.ref != ref {
		m.original = mediaOriginal{ref: ref}
	}
	if m.original.ready || m.readingOriginal {
		return m.original.bitmap, m.original.ready
	}
	if a.store == nil || ref == "" {
		a.setMediaFail(ref, mediaFailMissing)
		return nil, true
	}
	path := a.store.MediaPath(ref)
	if !a.hasAsyncMediaUI() {
		bitmap, fail := decodeMediaBitmapWithKind(path, 0)
		a.setMediaFail(ref, fail)
		m.original = mediaOriginal{ref: ref, bitmap: bitmap, ready: true, fail: fail}
		return m.original.bitmap, true
	}
	m.readingOriginal = true
	generation := m.generation
	go func() {
		bitmap, fail := decodeMediaBitmapWithKind(path, 0)
		a.postMediaUI(func() {
			m.readingOriginal = false
			if m.generation != generation {
				return
			}
			if a.preview == ref {
				a.setMediaFail(ref, fail)
				m.original = mediaOriginal{ref: ref, bitmap: bitmap, ready: true, fail: fail}
				a.notify()
				return
			}
			// User stepped to another image mid-flight; start decoding the latest selection.
			if a.preview != "" {
				_, _ = a.originalMedia(a.preview)
				a.notify()
			}
		})
	}()
	return nil, false
}

func isSafeReleaseMediaFormat(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) ||
		bytes.HasPrefix(data, []byte("GIF8"))
}

func releaseMediaThumbnailPixels(bitmap *ui.Bitmap, path string) {
	if bitmap == nil || path == "" {
		return
	}
	bitmap.ReleasePixelsWith(func() (image.Image, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		return img, err
	})
}

func decodeMediaBitmapMeta(path string, maxSide int) (*ui.Bitmap, mediaFailKind, bool) {
	if path == "" {
		return nil, mediaFailMissing, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, mediaFailMissing, false
		}
		return nil, mediaFailDecode, false
	}
	if maxSide > 0 {
		bitmap, err := ui.DecodeBitmapScaled(data, maxSide)
		if err != nil || bitmap == nil {
			return nil, mediaFailDecode, false
		}
		return bitmap, mediaFailNone, isSafeReleaseMediaFormat(data)
	}
	bitmap, err := ui.DecodeBitmap(data)
	if err != nil || bitmap == nil {
		return nil, mediaFailDecode, false
	}
	return bitmap, mediaFailNone, false
}

func decodeMediaBitmapWithKind(path string, maxSide int) (*ui.Bitmap, mediaFailKind) {
	bitmap, fail, _ := decodeMediaBitmapMeta(path, maxSide)
	return bitmap, fail
}

func decodeMediaBitmap(path string, maxSide int) *ui.Bitmap {
	bitmap, _ := decodeMediaBitmapWithKind(path, maxSide)
	return bitmap
}
