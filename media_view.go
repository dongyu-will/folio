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
	"time"

	"github.com/egoist/mygo/ui"
)

const thumbnailBudget = 64 << 20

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

type mediaViewState struct {
	thumbnails      mediaThumbnailCache
	pending         map[mediaThumbnailKey]bool
	failByRef       map[string]mediaFailKind
	decoding        int
	generation      uint64
	rev             uint64
	original        mediaOriginal
	readingOriginal bool
}

func (a *workspace) clearMediaCache() {
	m := &a.media
	m.generation++
	m.thumbnails = mediaThumbnailCache{}
	m.pending = nil
	m.failByRef = nil
	m.original = mediaOriginal{}
	a.mediaDims = nil
	a.mediaDimsRev++
	m.rev++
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
	delete(a.mediaDims, ref)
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

func (a *workspace) imageDims(ref string) (int, int) {
	if ref == "" || a.store == nil {
		return 0, 0
	}
	if dim, ok := a.mediaDims[ref]; ok {
		return dim.X, dim.Y
	}
	var dim image.Point
	if path := a.store.MediaPath(ref); path != "" {
		if file, err := os.Open(path); err == nil {
			cfg, _, err := image.DecodeConfig(file)
			_ = file.Close()
			if err == nil {
				dim = image.Pt(cfg.Width, cfg.Height)
			}
		}
	}
	if a.mediaDims == nil {
		a.mediaDims = make(map[string]image.Point)
	}
	a.mediaDims[ref] = dim
	a.mediaDimsRev++
	return dim.X, dim.Y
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
		if !decodedAt.IsZero() {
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
	dim := a.mediaDims[ref]
	if bitmap != nil && dim.X > 0 && dim.Y > 0 {
		w, h := bitmap.Size()
		if (w > h && dim.X < dim.Y) || (w < h && dim.X > dim.Y) {
			a.mediaDims[ref] = image.Pt(dim.Y, dim.X)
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
