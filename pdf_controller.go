package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
	"image"
	"image/png"
	"io"
	"log"
	"math"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type workspaceMode uint8

const (
	canvasMode workspaceMode = iota
	pdfMode
	splitMode
)

const (
	defaultSplitPctH float32 = 42.5
	defaultSplitPctV float32 = 48
)

type pdfState struct {
	document         string
	page             int
	displayed        pdfDisplay
	cache            map[pageRef]renderedPDFPage
	recent           []pageRef
	thumbs           map[pageRef]renderedPDFPage
	thumbRecent      []pageRef
	foreground       *pageRef
	foregroundSeq    uint64
	foregroundCancel context.CancelFunc
	background       map[pdfBackgroundKey]struct{}
	nightWork        bool
	prefetchRef      pageRef
	prefetchAt       time.Time
	prefetchCancel   func()
	qualityRef       pageRef
	qualitySide      int
	qualityAt        time.Time
	qualityCancel    func()
	counts           map[string]int
	serial           int

	scroll                   *ui.ScrollState
	zoom                     float32
	lastZoomVPX, lastZoomVPY float32
	lastZoomAt               time.Time
	margin                   float32
	marginOpen               bool
	aspect                   float32
	jumpPageText             string
	pagePts                  map[string][2]float32
	focusedHighlightNoteID   string
	highlightSelectedAt      string

	thumbsOpen      bool
	thumbScroll     *ui.ScrollState
	thumbNeedScroll bool
	tocNeedScroll   bool
	searchOpen      bool
	focusSearch     bool
	searchQuery     string
	searchHits      []pdfSearchHit
	searchTruncated bool
	searchIndex     int
	searchBusy      bool
	searchDone      bool
	searchErr       string
	searchSeq       uint64
	searchCancel    context.CancelFunc
	searchScroll    *ui.ScrollState
	now             time.Time
}

type pdfDisplay struct {
	ref    pageRef
	page   renderedPDFPage
	scroll *ui.ScrollState
}

func ensurePDFScroll(sp **ui.ScrollState) *ui.ScrollState {
	if *sp == nil {
		*sp = ui.NewScrollState()
	}
	return *sp
}

func (a *workspace) syncPDFJump(text string) {
	a.pdf.jumpPageText = text
	if a.sigPDFJump != nil {
		a.sigPDFJump.Set(text)
	}
}

func (a *workspace) setPDFTOC(open bool) {
	if open && !a.pdfTOCOpen {
		a.pdf.tocNeedScroll = true
	}
	a.pdfTOCOpen = open
	if a.sigPDFTOC != nil {
		a.sigPDFTOC.Set(open)
	}
}

func (a *workspace) cancelPDFForeground() {
	if a.pdf.foregroundCancel != nil {
		a.pdf.foregroundCancel()
		a.pdf.foregroundCancel = nil
	}
	a.pdf.foreground = nil
	a.pdf.foregroundSeq++
}

func (a *workspace) resetPDF(documents []notebook.Document) {
	a.cancelPDFSearch()
	a.cancelPDFForeground()
	if a.pdf.prefetchCancel != nil {
		a.pdf.prefetchCancel()
	}
	if a.pdf.qualityCancel != nil {
		a.pdf.qualityCancel()
	}
	a.pdf = pdfState{
		serial:        a.pdf.serial + 1,
		foregroundSeq: a.pdf.foregroundSeq,
		searchSeq:     a.pdf.searchSeq,
		marginOpen:    a.settings.PDFMarginOpen,
		margin:        a.settings.PDFMargin,
		scroll:        ui.NewScrollState(),
		thumbScroll:   ui.NewScrollState(),
		searchScroll:  ui.NewScrollState(),
		displayed:     pdfDisplay{scroll: ui.NewScrollState()},
	}
	a.maskFades.clear()
	a.pdfHighlightNoteID = ""
	a.setPDFTOC(false)
	a.mode = canvasMode
	a.sidebarHiddenForSplit = false
	if len(documents) > 0 {
		a.pdf.document = documents[0].ID
		if documents[0].LastPage > 0 {
			a.pdf.page = documents[0].LastPage - 1
			a.pdf.jumpPageText = strconv.Itoa(documents[0].LastPage)
		} else {
			a.pdf.jumpPageText = "1"
		}
		if a.settings.WorkspaceMode != "" {
			restoredMode := workspaceModeFromString(a.settings.WorkspaceMode)
			if restoredMode == splitMode {
				a.enterSplitMode()
			} else {
				a.mode = restoredMode
				a.sidebarHiddenForSplit = false
			}
		} else if len(a.tree.book.Notes) == 0 {
			a.mode = pdfMode
		}
	}
	if a.sigPDFJump != nil {
		a.sigPDFJump.Set(a.pdf.jumpPageText)
	}
	if a.sigPDFSearch != nil {
		a.sigPDFSearch.Set("")
	}
	a.notify()
}

// releaseMemoryCaches drops in-memory PDF bitmaps, renderer handles, ink layers,
// and image thumbnails without touching on-disk files or showing a toast.
func (a *workspace) releaseMemoryCaches() {
	a.cancelPDFSearch()
	a.cancelPDFForeground()
	a.pdf.searchBusy = false
	a.pdf.searchSeq++
	closePDFRendererCache()
	if a.pdf.prefetchCancel != nil {
		a.pdf.prefetchCancel()
		a.pdf.prefetchCancel = nil
	}
	if a.pdf.qualityCancel != nil {
		a.pdf.qualityCancel()
		a.pdf.qualityCancel = nil
	}
	a.pdf.cache, a.pdf.recent = nil, nil
	a.pdf.displayed = pdfDisplay{scroll: ui.NewScrollState()}
	a.pdf.thumbs, a.pdf.thumbRecent = nil, nil
	a.pdf.serial++
	a.pdf.foreground, a.pdf.background, a.pdf.nightWork = nil, nil, false
	a.pdf.prefetchAt = time.Time{}
	a.drawing.pdf, a.drawing.canvas = inkLayers{}, inkLayers{}
	a.layoutCache = mindmapLayoutCache{gen: a.layoutCache.gen}
	a.measureCache = nil
	a.measureCacheByRef = nil
	a.measureCacheTreeID = 0
	a.secTitleCache = nil
	a.secTitleCacheGen = 0
	a.outlineCache = outlineRowCache{}
	a.branchCache = branchStateCache{}
	a.clearMediaCache()
	mathfmt.ClearCaches()
	clearMathGlyphCache()
}

type pdfRequest uint8

const (
	pdfVisible pdfRequest = iota
	pdfPrefetch
	pdfThumbnail
	pdfUpgrade
)

type pdfBackgroundKey struct {
	ref     pageRef
	request pdfRequest
}

func (a *workspace) requestPDF(ref pageRef, request pdfRequest, dark bool, side int) (renderedPDFPage, bool) {
	p := &a.pdf
	if item, ok := p.cache[ref]; ok {
		if request != pdfPrefetch {
			p.recent = touchPDFPage(p.recent, ref)
		}
		if request == pdfVisible && item.side > 0 && side > max(item.side, item.failedSide) {
			// Sharpening an existing page must leave the foreground renderer free
			// to handle a turn to a different page.
			_ = a.loadPDFPage(ref, pdfUpgrade, dark, side)
		}
		return a.requirePDFNight(ref, item, p.cache, dark)
	}
	if request == pdfThumbnail {
		if item, ok := p.thumbs[ref]; ok {
			p.thumbRecent = touchPDFPage(p.thumbRecent, ref)
			return a.requirePDFNight(ref, item, p.thumbs, dark)
		}
	}
	if err := a.loadPDFPage(ref, request, dark, side); err != nil {
		return renderedPDFPage{err: err}, true
	}
	return renderedPDFPage{}, false
}

func (a *workspace) loadPDFPage(ref pageRef, request pdfRequest, dark bool, side int) error {
	p := &a.pdf
	if (a.window() == nil && a.renderPDFFn == nil) || !a.hasUI() || a.store == nil {
		return nil
	}
	background := request != pdfVisible
	bgKey := pdfBackgroundKey{ref: ref, request: request}
	if background {
		if request == pdfPrefetch && p.foreground != nil && *p.foreground == ref {
			return nil
		}
		if _, ok := p.background[bgKey]; ok {
			return nil
		}
		if len(p.background) >= pdfBackgroundPoolSize {
			return nil
		}
		if request != pdfUpgrade {
			nonUpgrade := 0
			for k := range p.background {
				if k.request != pdfUpgrade {
					nonUpgrade++
				}
			}
			if nonUpgrade >= max(1, pdfBackgroundPoolSize-1) {
				return nil
			}
		}
	} else {
		if p.foreground != nil {
			if *p.foreground == ref {
				return nil
			}
			a.cancelPDFForeground()
		}
		if _, ok := p.background[pdfBackgroundKey{ref: ref, request: pdfPrefetch}]; ok {
			return nil
		}
	}
	path := a.store.DocumentPath(ref.document)
	if path == "" {
		return fmt.Errorf("找不到所选 PDF")
	}
	ctx := context.Background()
	var cancel context.CancelFunc
	var fgSeq uint64
	if background {
		if p.background == nil {
			p.background = make(map[pdfBackgroundKey]struct{}, pdfBackgroundPoolSize)
		}
		p.background[bgKey] = struct{}{}
	} else {
		p.foregroundSeq++
		fgSeq = p.foregroundSeq
		ctx, cancel = context.WithCancel(context.Background())
		refCopy := ref
		p.foreground = &refCopy
		p.foregroundCancel = cancel
	}
	serial := p.serial
	renderFn := a.renderPDFFn
	if renderFn == nil {
		renderFn = renderPDFWithContext
	}
	go func() {
		if cancel != nil {
			defer cancel()
		}
		item, err := renderFn(ctx, path, ref.page, side, background)
		item.err = err
		if err == nil && ctx.Err() == nil && dark && (request == pdfVisible || request == pdfUpgrade) {
			item.night = ui.NewBitmap(nightPDF(item.raster))
		}
		a.postUIUpdate(func() {
			if serial != a.pdf.serial {
				return
			}
			p := &a.pdf
			if !background && fgSeq != p.foregroundSeq {
				return
			}
			if background {
				delete(p.background, bgKey)
			} else {
				if p.foreground != nil && *p.foreground == ref {
					p.foreground = nil
				}
				p.foregroundCancel = nil
			}
			if !background && errors.Is(err, context.Canceled) {
				return
			}
			if item.count > 0 {
				if p.counts == nil {
					p.counts = make(map[string]int)
				}
				p.counts[ref.document] = item.count
				if ref.document == p.document && p.page >= item.count {
					a.setPDFPage(item.count - 1)
					return
				}
			}
			if request == pdfThumbnail && ref.document != p.document {
				a.notifyPDF()
				return
			}
			cache, recent, limit := &p.cache, &p.recent, 3
			if request == pdfThumbnail {
				cache, recent, limit = &p.thumbs, &p.thumbRecent, 24
			}
			if *cache == nil {
				*cache = make(map[pageRef]renderedPDFPage)
			}
			if old := (*cache)[ref]; old.light != nil {
				if err != nil {
					old.failedSide = max(old.failedSide, side)
					(*cache)[ref] = old
					if background {
						a.notifyPDF()
					}
					return
				}
				if old.side >= item.side {
					if background {
						a.notifyPDF()
					}
					return
				}
			}
			(*cache)[ref] = item
			*recent = touchPDFPage(*recent, ref)
			if request != pdfThumbnail && len(*recent) > limit {
				// A late prefetch must not evict the reader's current page.
				current := pageRef{p.document, p.page}
				if _, ok := (*cache)[current]; ok && current != ref {
					*recent = touchPDFPage(*recent, current)
				}
			}
			if len(*recent) > limit {
				delete(*cache, (*recent)[0])
				*recent = (*recent)[1:]
			}
			a.notifyPDF()
		})
	}()
	return nil
}

func touchPDFPage(recent []pageRef, ref pageRef) []pageRef {
	if i := slices.Index(recent, ref); i >= 0 {
		copy(recent[i:], recent[i+1:])
		recent[len(recent)-1] = ref
		return recent
	}
	return append(recent, ref)
}

func (a *workspace) requirePDFNight(ref pageRef, item renderedPDFPage, cache map[pageRef]renderedPDFPage, dark bool) (renderedPDFPage, bool) {
	if !dark || item.err != nil || item.night != nil || item.raster == nil {
		return item, true
	}
	if win := a.window(); win != nil && !a.pdf.nightWork {
		a.pdf.nightWork = true
		serial := a.pdf.serial
		go func() {
			bitmap := ui.NewBitmap(nightPDF(item.raster))
			win.Update(func() {
				if a.pdf.serial != serial {
					return
				}
				a.pdf.nightWork = false
				if current := cache[ref]; current.light == item.light {
					current.night = bitmap
					cache[ref] = current
					a.notifyPDF()
				}
			})
		}()
	}
	return item, false
}

func (a *workspace) prefetchPDF(ref pageRef, count, side int) {
	c := a.uiCtx
	if count < 2 || a.drawing.gesture.stroke.Points != nil || a.splitDragging || a.marginDragging {
		return
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	p := &a.pdf
	if p.prefetchRef != ref || p.prefetchAt.IsZero() {
		if p.prefetchCancel != nil {
			p.prefetchCancel()
			p.prefetchCancel = nil
		}
		p.prefetchRef = ref
		p.prefetchAt = now.Add(150 * time.Millisecond)
	}
	if remaining := p.prefetchAt.Sub(now); remaining > 0 {
		if c != nil && p.prefetchCancel == nil {
			p.prefetchCancel = c.After(remaining, func() {
				p.prefetchCancel = nil
				a.notifyPDF()
			})
		}
		return
	}
	next := ref.page + 1
	if next >= count {
		next = ref.page - 1
	}
	a.requestPDF(pageRef{ref.document, next}, pdfPrefetch, false, side)
}

func (a *workspace) setPDFPage(page int) {
	if a.pdf.displayed.ref == (pageRef{a.pdf.document, a.pdf.page}) && a.pdf.scroll != nil {
		ds := ensurePDFScroll(&a.pdf.displayed.scroll)
		sx := ui.Untrack(func() float32 { return a.pdf.scroll.X() })
		sy := ui.Untrack(func() float32 { return a.pdf.scroll.Y() })
		ds.ScrollTo(sx, sy)
	}
	nextPage := max(0, page)
	if count := a.pdf.counts[a.pdf.document]; count > 0 && nextPage >= count {
		nextPage = count - 1
	}
	a.pdf.page = nextPage
	if a.pdf.foreground != nil && *a.pdf.foreground != (pageRef{a.pdf.document, nextPage}) {
		a.cancelPDFForeground()
	}
	a.androidInk.pdf = penZone{}
	ensurePDFScroll(&a.pdf.scroll).ScrollTo(0, 0)
	a.pdf.focusedHighlightNoteID = ""
	a.pdfHighlightNoteID = ""
	a.syncPDFJump(strconv.Itoa(a.pdf.page + 1))
	a.recordDocumentPage(a.bookID, a.pdf.document, nextPage+1)
	a.notifyPDF()
}

func (a *workspace) recordDocumentPage(bookID, docID string, pageNo int) {
	if bookID == "" || docID == "" || pageNo < 1 {
		return
	}
	for i := range a.tree.book.Documents {
		if a.tree.book.Documents[i].ID == docID {
			if a.tree.book.Documents[i].LastPage == pageNo {
				return
			}
			a.tree.book.Documents[i].LastPage = pageNo
			break
		}
	}
	for bi := range a.books {
		if a.books[bi].ID == bookID {
			for di := range a.books[bi].Documents {
				if a.books[bi].Documents[di].ID == docID {
					a.books[bi].Documents[di].LastPage = pageNo
					break
				}
			}
			break
		}
	}
	if a.store == nil {
		return
	}
	epoch := a.pdfPageWrites.currentEpoch()
	a.pdfPageSaveMu.Lock()
	a.pendingPDFSave = pdfPageSave{
		bookID: bookID,
		docID:  docID,
		page:   pageNo,
		epoch:  epoch,
	}
	if a.pdfPageSaveTimer != nil {
		a.pdfPageSaveTimer.Stop()
	}
	if !a.hasUI() {
		a.pdfPageSaveMu.Unlock()
		a.enqueuePendingPDFPageSave()
		return
	}
	a.pdfPageSaveTimer = time.AfterFunc(600*time.Millisecond, func() {
		a.enqueuePendingPDFPageSaveForEpoch(epoch)
	})
	a.pdfPageSaveMu.Unlock()
}

func (a *workspace) takePendingPDFPageSave(expectedEpoch uint64) pdfPageSave {
	a.pdfPageSaveMu.Lock()
	if expectedEpoch != 0 && a.pendingPDFSave.epoch != expectedEpoch {
		a.pdfPageSaveMu.Unlock()
		return pdfPageSave{}
	}
	if a.pdfPageSaveTimer != nil {
		a.pdfPageSaveTimer.Stop()
		a.pdfPageSaveTimer = nil
	}
	pending := a.pendingPDFSave
	a.pendingPDFSave = pdfPageSave{}
	a.pdfPageSaveMu.Unlock()
	return pending
}

func (a *workspace) enqueuePendingPDFPageSave() {
	a.enqueuePendingPDFPageSaveForEpoch(0)
}

func (a *workspace) enqueuePendingPDFPageSaveForEpoch(expectedEpoch uint64) {
	if a.restoreInFlight.Load() {
		return
	}
	pending := a.takePendingPDFPageSave(expectedEpoch)
	if a.store == nil || pending.bookID == "" || pending.docID == "" || pending.page < 1 {
		return
	}
	if pending.epoch != 0 && a.pdfPageWrites.isStaleEpoch(pending.epoch) {
		return
	}
	if !a.hasUI() {
		if a.restoreInFlight.Load() {
			return
		}
		if err := a.store.SaveDocumentPage(pending.bookID, pending.docID, pending.page); err != nil {
			log.Printf("folio warning: save document page %s/%s (%d): %v", pending.bookID, pending.docID, pending.page, err)
		}
		return
	}
	a.pdfPageWrites.enqueue(a.store, pending, func(job pdfPageSave, err error) {
		log.Printf("folio warning: save document page %s/%s (%d): %v", job.bookID, job.docID, job.page, err)
	})
}

func (a *workspace) flushPendingPDFPageSave() {
	if a.restoreInFlight.Load() {
		return
	}
	a.enqueuePendingPDFPageSave()
	if a.store == nil {
		return
	}
	if err := a.pdfPageWrites.flush(a.store); err != nil {
		log.Printf("folio warning: flush document pages: %v", err)
	}
}

func (a *workspace) flushPendingSplitSave() bool {
	if a.restoreInFlight.Load() {
		return true
	}
	a.splitSaveMu.Lock()
	if !a.pendingSplitSave.valid {
		a.splitSaveMu.Unlock()
		return true
	}
	pending := a.pendingSplitSave
	a.pendingSplitSave.valid = false
	a.splitSaveMu.Unlock()
	next := a.settings
	if pending.vertical {
		if next.SplitRatioV == pending.ratio {
			return true
		}
		next.SplitRatioV = pending.ratio
	} else {
		if next.SplitRatioH == pending.ratio {
			return true
		}
		next.SplitRatioH = pending.ratio
	}
	return a.saveSettings(next)
}

func (a *workspace) setPDFDocument(id string) {
	a.enqueuePendingPDFPageSave()
	if a.pdf.document != id {
		a.cancelPDFForeground()
		a.pdf.displayed = pdfDisplay{scroll: ui.NewScrollState()}
		a.pdf.thumbsOpen = false
		ensurePDFScroll(&a.pdf.thumbScroll).ScrollTo(0, 0)
		a.clearPDFSearch()
	}
	a.pdf.document = id
	a.setPDFTOC(false)
	initialPage := 0
	for _, doc := range a.tree.book.Documents {
		if doc.ID == id && doc.LastPage > 0 {
			initialPage = doc.LastPage - 1
			break
		}
	}
	a.setPDFPage(initialPage)
}

func (a *workspace) pdfPageCount() int {
	if a.pdf.document == "" {
		return 0
	}
	cnt := a.pdf.counts[a.pdf.document]
	if pg, ok := a.pdf.cache[pageRef{a.pdf.document, a.pdf.page}]; ok && pg.count > cnt {
		cnt = pg.count
	}
	return cnt
}

func (a *workspace) togglePDFThumbs() {
	if a.editing() || a.mode == canvasMode || a.pdf.document == "" || a.pdfPageCount() == 0 {
		return
	}
	a.pdf.thumbsOpen = !a.pdf.thumbsOpen
	if a.pdf.thumbsOpen {
		a.pdf.thumbNeedScroll = true
	}
	a.notifyPDF()
}

func (a *workspace) setPDFThumbsOpen(open bool) {
	if a.pdf.thumbsOpen == open {
		return
	}
	a.pdf.thumbsOpen = open
	if open {
		a.pdf.thumbNeedScroll = true
	}
	a.notifyPDF()
}

func (a *workspace) activePDFDocument() (notebook.Document, bool) {
	for _, doc := range a.tree.book.Documents {
		if doc.ID == a.pdf.document {
			return doc, true
		}
	}
	return notebook.Document{}, false
}

func workspaceModeString(m workspaceMode) string {
	switch m {
	case pdfMode:
		return notebook.WorkspacePDF
	case splitMode:
		return notebook.WorkspaceSplit
	default:
		return notebook.WorkspaceCanvas
	}
}

func workspaceModeFromString(raw string) workspaceMode {
	switch raw {
	case notebook.WorkspacePDF:
		return pdfMode
	case notebook.WorkspaceSplit:
		return splitMode
	default:
		return canvasMode
	}
}

func (a *workspace) setMode(mode workspaceMode) {
	if mode != canvasMode && a.pdf.document == "" {
		return
	}
	prev := a.mode
	if prev == splitMode && mode != splitMode {
		a.splitDragging = false
		a.flushPendingSplitSave()
	}
	if mode == splitMode {
		a.enterSplitMode()
	} else {
		a.mode = mode
		a.sidebarHiddenForSplit = false
	}
	want := workspaceModeString(mode)
	if a.settings.WorkspaceMode != want {
		next := a.settings
		next.WorkspaceMode = want
		a.persistSettingsQuiet(next, fmt.Sprintf("save workspaceMode %q", want))
	}
	if prev != mode {
		a.drawing.gesture = inkGesture{}
		a.canvasPointer = canvasPointer{}
		a.recenter = prev == pdfMode || mode == splitMode
		a.notify()
	}
}

func (a *workspace) togglePDFMargin() {
	if a.editing() || a.mode == canvasMode {
		return
	}
	a.pdf.marginOpen = !a.pdf.marginOpen
	next := a.settings
	next.PDFMarginOpen = a.pdf.marginOpen
	if a.pdf.margin > 0 {
		next.PDFMargin = a.pdf.margin
	} else if next.PDFMargin <= 0 {
		next.PDFMargin = .32
	}
	a.saveSettings(next)
	a.notifyPDF()
}

func (a *workspace) togglePDFNight() {
	if a.editing() || a.mode == canvasMode {
		return
	}
	next := a.settings
	next.PDFNight = !next.PDFNight
	a.saveSettings(next)
	a.notifyPDF()
}

func (a *workspace) setLayoutMode(mode string) {
	if a.editing() || a.bookID == "" {
		return
	}
	next := a.settings
	next.GraphLayout = mode
	if a.saveSettings(next) {
		a.canvasReady = false
		a.focusSelected = true
		a.cardMenuOpen = false
		if mode == notebook.LayoutOutline {
			if a.selected != "" {
				a.outlineFocusID = a.selected
				a.outlineFocusRev++
			} else if a.outlineScroll != nil {
				a.outlineScroll.ScrollTo(0, 0)
			}
		} else if a.outlineScroll != nil {
			a.outlineScroll.ScrollTo(0, 0)
		}
		a.notify()
	}
}

func (a *workspace) defaultSplitRatio(vertical bool) float32 {
	if vertical {
		if a.settings.SplitRatioV >= .2 && a.settings.SplitRatioV <= .8 {
			return a.settings.SplitRatioV
		}
		return .48
	}
	if a.settings.SplitRatioH >= .2 && a.settings.SplitRatioH <= .8 {
		return a.settings.SplitRatioH
	}
	return .425
}

func (a *workspace) setPDFZoom(zoom float32) {
	a.pdf.lastZoomAt = time.Time{}
	a.pdf.qualityAt = time.Time{}
	a.pdf.zoom = clamp(zoom, 1, 4)
	a.notifyPDF()
}

func (a *workspace) zoomPDF(factor float32) {
	a.pdf.lastZoomAt = time.Time{}
	a.pdf.qualityAt = time.Time{}
	if factor <= 0 {
		a.pdf.zoom = 1
		ensurePDFScroll(&a.pdf.scroll).ScrollTo(0, 0)
		a.notifyPDF()
		return
	}
	a.pdf.zoom = clamp(max(1, a.pdf.zoom)*factor, 1, 4)
	a.notifyPDF()
}

// zoomPDFAt scales the PDF page while locking the pinched point (localX, localY on the sheet)
// under the user's fingers and applying simultaneous two-finger midpoint panning.
func (a *workspace) zoomPDFAt(factor, localX, localY, viewW, pad, baseFit, ratio float32, evTime time.Time) {
	d := &a.pdf
	if factor <= 0 || baseFit <= 0 {
		a.zoomPDF(factor)
		return
	}
	sc := ensurePDFScroll(&d.scroll)
	oldSX := ui.Untrack(func() float32 { return sc.X() })
	oldSY := ui.Untrack(func() float32 { return sc.Y() })
	oldZoom := max(1, d.zoom)
	oldPaperW := baseFit * oldZoom
	oldPadX := max(pad, (viewW-oldPaperW*(1+ratio))/2)
	vpX := oldPadX + localX - oldSX
	vpY := pad + localY - oldSY

	var panDX, panDY float32
	if !d.lastZoomAt.IsZero() && !evTime.IsZero() {
		dt := evTime.Sub(d.lastZoomAt)
		if dt >= 0 && dt < 150*time.Millisecond {
			dx, dy := vpX-d.lastZoomVPX, vpY-d.lastZoomVPY
			if abs(dx) < 160 && abs(dy) < 160 {
				panDX, panDY = dx, dy
			}
		}
	}

	u := localX / oldPaperW
	v := localY / oldPaperW
	newZoom := clamp(oldZoom*factor, 1, 4)
	if newZoom != oldZoom {
		d.qualityAt = time.Time{}
	}
	newPaperW := baseFit * newZoom
	newPadX := max(pad, (viewW-newPaperW*(1+ratio))/2)

	d.zoom = newZoom
	sc.ScrollTo(max(0, newPadX+u*newPaperW-vpX-panDX), max(0, pad+v*newPaperW-vpY-panDY))
	d.lastZoomVPX, d.lastZoomVPY, d.lastZoomAt = vpX, vpY, evTime
	a.notifyPDF()
}

const pdfPaperPadding = float32(16)

func (d *pdfState) marginRatio() float32 {
	if !d.marginOpen {
		return 0
	}
	if d.margin == 0 {
		d.margin = .32
	}
	return d.margin
}

func pdfFitWidth(width, height, aspect, margin float32) float32 {
	fitWidth := max(72, width-2*pdfPaperPadding) / (1 + margin)
	fitHeight := max(72, height-2*pdfPaperPadding-24) / aspect
	return min(fitWidth, fitHeight)
}

func pdfRasterSide(width, height, aspect, margin, zoom, density float32) int {
	pixels := pdfFitWidth(width, height, aspect, margin) * max(1, aspect) * max(1, zoom) * max(1, density)
	const step = 128
	return clampInt(int(math.Ceil(float64(pixels)/step))*step, 512, 2400)
}

func (a *workspace) pdfResolution(ref pageRef, width, height float32) (fitSide, renderSide int) {
	c := a.uiCtx
	d := &a.pdf
	page := d.cache[ref]
	aspect := page.aspectRatio()
	if page.light == nil && d.displayed.ref.document == ref.document {
		aspect = d.displayed.page.aspectRatio()
	}
	margin := d.marginRatio()
	fitSide = pdfRasterSide(width, height, aspect, margin, 1, a.pdfDensity)
	if page.light == nil || page.side == 0 {
		return fitSide, fitSide
	}
	side := pdfRasterSide(width, height, aspect, margin, d.zoom, a.pdfDensity)
	if side <= max(page.side, page.failedSide) {
		d.qualityAt = time.Time{}
		return fitSide, page.side
	}
	now := time.Now()
	if c != nil {
		now = c.Now()
	}
	interacting := a.splitDragging || a.marginDragging || len(a.drawing.gesture.stroke.Points) > 0
	if d.qualityRef != ref || d.qualitySide != side || d.qualityAt.IsZero() || interacting {
		if d.qualityCancel != nil {
			d.qualityCancel()
			d.qualityCancel = nil
		}
		d.qualityRef, d.qualitySide = ref, side
		d.qualityAt = now.Add(180 * time.Millisecond)
	}
	if interacting {
		return fitSide, page.side
	}
	if remaining := d.qualityAt.Sub(now); remaining > 0 {
		if c != nil && d.qualityCancel == nil {
			d.qualityCancel = c.After(remaining, func() {
				d.qualityCancel = nil
				a.notifyPDF()
			})
		}
		return fitSide, page.side
	}
	return fitSide, side
}

func (a *workspace) cancelPDFSearch() {
	if a.pdf.searchCancel != nil {
		a.pdf.searchCancel()
		a.pdf.searchCancel = nil
	}
}

func (a *workspace) clearPDFSearch() {
	a.cancelPDFSearch()
	a.pdf.searchSeq++
	a.pdf.searchHits = nil
	a.pdf.searchTruncated = false
	a.pdf.searchIndex = 0
	a.pdf.searchBusy = false
	a.pdf.searchDone = false
	a.pdf.searchErr = ""
	ensurePDFScroll(&a.pdf.searchScroll).ScrollTo(0, 0)
	a.notifyPDF()
}

func (a *workspace) openPDFSearchAndFocus() {
	if a.editing() || a.mode == canvasMode || a.pdf.document == "" {
		return
	}
	a.pdf.searchOpen = true
	a.pdf.focusSearch = true
	a.notifyPDF()
}

func (a *workspace) togglePDFSearch() {
	a.pdf.searchOpen = !a.pdf.searchOpen
	if a.pdf.searchOpen {
		a.pdf.focusSearch = true
	} else {
		a.pdf.focusSearch = false
		a.cancelPDFSearch()
		a.pdf.searchBusy = false
		a.pdf.searchSeq++
	}
	a.notifyPDF()
}

func (a *workspace) startPDFSearch() {
	a.cancelPDFSearch()
	query := a.pdf.searchQuery
	if a.sigPDFSearch != nil {
		query = a.sigPDFSearch.Get()
		a.pdf.searchQuery = query
	}
	query = strings.TrimSpace(query)
	if query == "" {
		a.clearPDFSearch()
		return
	}
	if a.store == nil || a.pdf.document == "" {
		return
	}
	docID := a.pdf.document
	docPath := a.store.DocumentPath(docID)
	if docPath == "" {
		a.pdf.searchSeq++
		a.pdf.searchBusy = false
		a.pdf.searchDone = true
		a.pdf.searchHits = nil
		a.pdf.searchTruncated = false
		a.pdf.searchIndex = 0
		a.pdf.searchErr = friendlyError(os.ErrNotExist)
		a.notifyPDF()
		return
	}
	a.pdf.searchSeq++
	seq := a.pdf.searchSeq
	serial := a.pdf.serial
	ctx, cancel := context.WithCancel(context.Background())
	a.pdf.searchCancel = cancel
	a.pdf.searchBusy = true
	a.pdf.searchDone = false
	a.pdf.searchErr = ""
	a.pdf.searchHits = nil
	a.pdf.searchTruncated = false
	a.pdf.searchIndex = 0
	ensurePDFScroll(&a.pdf.searchScroll).ScrollTo(0, 0)
	a.notifyPDF()

	searchFn := a.searchPDFFn
	if searchFn == nil {
		searchFn = searchPDFTextContext
	}
	if (a.window() == nil && a.searchPDFFn == nil) || !a.hasUI() {
		hits, truncated, err := searchFn(ctx, docPath, query, 200)
		cancel()
		if a.pdf.searchSeq == seq {
			a.pdf.searchCancel = nil
		}
		a.applyPDFSearchResult(seq, docID, hits, truncated, err)
		return
	}
	go func() {
		hits, truncated, err := searchFn(ctx, docPath, query, 200)
		cancel()
		a.postUIUpdate(func() {
			if serial != a.pdf.serial || a.pdf.searchSeq != seq {
				return
			}
			a.pdf.searchCancel = nil
			a.applyPDFSearchResult(seq, docID, hits, truncated, err)
		})
	}()
}

func (a *workspace) applyPDFSearchResult(seq uint64, docID string, hits []pdfSearchHit, truncated bool, err error) {
	if seq != a.pdf.searchSeq || a.pdf.document != docID {
		return
	}
	a.pdf.searchBusy = false
	a.pdf.searchDone = true
	if err != nil {
		a.pdf.searchErr = friendlyError(err)
		a.pdf.searchHits = nil
		a.pdf.searchTruncated = false
		a.notifyPDF()
		return
	}
	a.pdf.searchErr = ""
	a.pdf.searchHits = hits
	a.pdf.searchTruncated = truncated
	a.pdf.searchIndex = 0
	if len(hits) > 0 {
		a.jumpPDFSearchHit(0)
		return
	}
	a.notifyPDF()
}

func (a *workspace) jumpPDFSearchHit(idx int) {
	if len(a.pdf.searchHits) == 0 {
		return
	}
	n := len(a.pdf.searchHits)
	idx = ((idx % n) + n) % n
	a.pdf.searchIndex = idx
	hit := a.pdf.searchHits[idx]
	if hit.Page >= 0 {
		a.setPDFPage(hit.Page)
		return
	}
	a.notifyPDF()
}

func intersect(a, b ui.Rect) ui.Rect {
	x, y := max(a.X, b.X), max(a.Y, b.Y)
	return ui.Rect{X: x, Y: y, W: max(0, min(a.X+a.W, b.X+b.W)-x), H: max(0, min(a.Y+a.H, b.Y+b.H)-y)}
}

func noteHasPageHighlight(n notebook.Note, pageNo int) bool {
	for _, hr := range n.HighlightRects {
		if hr.Page == pageNo {
			return true
		}
	}
	for _, mr := range n.MaskRects {
		if mr.Page == pageNo {
			return true
		}
	}
	return false
}

var pdfBoxPattern = regexp.MustCompile(`/(CropBox|MediaBox)\s*\[\s*([+-]?\d*\.?\d+)\s+([+-]?\d*\.?\d+)\s+([+-]?\d*\.?\d+)\s+([+-]?\d*\.?\d+)\s*\]`)

func scanPDFPageBox(path string, aspect float32) (float32, float32, bool) {
	if path == "" {
		return 0, 0, false
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 {
		return 0, 0, false
	}
	const headLimit = 2 << 20
	const tailLimit = 512 << 10
	var chunks [][]byte
	if info.Size() <= headLimit+tailLimit {
		data, err := io.ReadAll(io.LimitReader(f, headLimit+tailLimit))
		if err != nil {
			return 0, 0, false
		}
		chunks = append(chunks, data)
	} else {
		head := make([]byte, headLimit)
		if n, _ := io.ReadFull(f, head); n > 0 {
			chunks = append(chunks, head[:n])
		}
		tail := make([]byte, tailLimit)
		if n, _ := f.ReadAt(tail, info.Size()-tailLimit); n > 0 {
			chunks = append(chunks, tail[:n])
		}
	}
	var bestW, bestH float32
	bestScore := float32(math.MaxFloat32)
	for _, chunk := range chunks {
		if !bytes.Contains(chunk, []byte("Box")) {
			continue
		}
		matches := pdfBoxPattern.FindAllSubmatch(chunk, 32)
		for _, m := range matches {
			x0, err0 := strconv.ParseFloat(string(m[2]), 32)
			y0, err1 := strconv.ParseFloat(string(m[3]), 32)
			x1, err2 := strconv.ParseFloat(string(m[4]), 32)
			y1, err3 := strconv.ParseFloat(string(m[5]), 32)
			if err0 != nil || err1 != nil || err2 != nil || err3 != nil {
				continue
			}
			w := float32(math.Abs(x1 - x0))
			h := float32(math.Abs(y1 - y0))
			if w < 36 || h < 36 {
				continue
			}
			if aspect > 0 && (h > w) != (aspect > 1) {
				w, h = h, w
			}
			score := float32(0)
			if aspect > 0 {
				score = float32(math.Abs(float64(h/w - aspect)))
			}
			if string(m[1]) == "MediaBox" {
				score += 0.01
			}
			if score < bestScore {
				bestScore = score
				bestW, bestH = w, h
			}
		}
	}
	if bestW > 0 && bestH > 0 {
		return bestW, bestH, true
	}
	return 0, 0, false
}

func (a *workspace) pdfPagePoints(docID string, aspect float32) (float32, float32) {
	if pt, ok := a.pdf.pagePts[docID]; ok && pt[0] > 0 && pt[1] > 0 {
		w, h := pt[0], pt[1]
		if aspect > 0 && (h > w) != (aspect > 1) {
			w, h = h, w
		}
		return w, h
	}
	if a.store != nil && docID != "" {
		if w, h, ok := scanPDFPageBox(a.store.DocumentPath(docID), aspect); ok {
			if a.pdf.pagePts == nil {
				a.pdf.pagePts = make(map[string][2]float32)
			}
			a.pdf.pagePts[docID] = [2]float32{w, h}
			return w, h
		}
	}
	// Fallback to standard ISO A4 / US Letter point dimensions matching rendered aspect ratio.
	w := float32(595.32)
	if aspect > 0 && aspect < 1.354 {
		w = 612
	}
	h := float32(841.92)
	if aspect > 0 {
		h = w * aspect
	}
	if docID != "" {
		if a.pdf.pagePts == nil {
			a.pdf.pagePts = make(map[string][2]float32)
		}
		a.pdf.pagePts[docID] = [2]float32{w, h}
	}
	return w, h
}

func (a *workspace) mapHighlightRect(hr notebook.HighlightRect, original ui.Rect, docID string) (ui.Rect, bool) {
	if hr.W <= 0 || hr.H <= 0 || original.W <= 0 || original.H <= 0 {
		return ui.Rect{}, false
	}
	var nx, ny, nw, nh float32
	if hr.X >= 0 && hr.Y >= 0 && hr.X+hr.W <= 1.01 && hr.Y+hr.H <= 1.01 {
		nx, ny, nw, nh = hr.X, hr.Y, hr.W, hr.H
	} else {
		// MarginNote ZHIGHLIGHT_PIC.selLst[].rect uses Quartz PDF points (bottom-left origin).
		ptW, ptH := a.pdfPagePoints(docID, a.pdf.aspect)
		if hr.X+hr.W > ptW {
			ptW = hr.X + hr.W
		}
		if hr.Y+hr.H > ptH {
			ptH = hr.Y + hr.H
		}
		nx = hr.X / ptW
		ny = 1 - (hr.Y+hr.H)/ptH
		nw = hr.W / ptW
		nh = hr.H / ptH
	}
	x0 := clamp(nx, 0, 1)
	y0 := clamp(ny, 0, 1)
	x1 := clamp(nx+nw, 0, 1)
	y1 := clamp(ny+nh, 0, 1)
	if x1 <= x0 || y1 <= y0 {
		return ui.Rect{}, false
	}
	return ui.Rect{
		X: original.X + x0*original.W,
		Y: original.Y + y0*original.H,
		W: (x1 - x0) * original.W,
		H: (y1 - y0) * original.H,
	}, true
}

func (a *workspace) toggleMaskAt(docID string, pageZeroBased int, original ui.Rect, x, y float32) bool {
	pageNo := pageZeroBased + 1
	for _, n := range a.tree.book.Notes {
		if !a.noteMatchesPDFDoc(n, docID) {
			continue
		}
		for mi, mr := range n.MaskRects {
			if mr.Page != pageNo {
				continue
			}
			r, valid := a.mapHighlightRect(mr, original, docID)
			if !valid {
				continue
			}
			if x >= r.X && x <= r.X+r.W && y >= r.Y && y <= r.Y+r.H {
				key := fmt.Sprintf("%s:%d:%d", n.ID, mr.Page, mi)
				a.setMaskRevealed(key, !a.revealedMasks[key])
				if !a.pdf.now.IsZero() {
					a.maskFades.start(key, a.pdf.now)
				}
				hapticLight()
				return true
			}
		}
	}
	return false
}

func (a *workspace) regionFromPoints(box ui.Rect) notebook.HighlightRect {
	x, y := clamp(box.X, 0, 1), clamp(box.Y/a.pdf.aspect, 0, 1)
	right := clamp(box.X+box.W, 0, 1)
	bottom := clamp((box.Y+box.H)/a.pdf.aspect, 0, 1)
	return notebook.HighlightRect{Page: a.pdf.page + 1, X: x, Y: y, W: right - x, H: bottom - y}
}

func cropPDFRegionPNG(src *image.RGBA, rect notebook.HighlightRect) []byte {
	if src == nil || rect.W <= 0 || rect.H <= 0 {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	x0 := b.Min.X + clampInt(int(math.Floor(float64(rect.X)*float64(w))), 0, w-1)
	y0 := b.Min.Y + clampInt(int(math.Floor(float64(rect.Y)*float64(h))), 0, h-1)
	x1 := b.Min.X + clampInt(int(math.Ceil(float64(rect.X+rect.W)*float64(w))), x0-b.Min.X+1, w)
	y1 := b.Min.Y + clampInt(int(math.Ceil(float64(rect.Y+rect.H)*float64(h))), y0-b.Min.Y+1, h)
	var buf bytes.Buffer
	if err := png.Encode(&buf, src.SubImage(image.Rect(x0, y0, x1, y1))); err != nil {
		return nil
	}
	return buf.Bytes()
}

func (a *workspace) createExcerpt(box ui.Rect) {
	rect := a.regionFromPoints(box)
	if rect.W < .012 || rect.H < .008 {
		a.showMessage("框选区域过小，请拖动框选完整内容", false)
		a.notify()
		return
	}
	if a.store == nil || a.bookID == "" || a.busy {
		return
	}
	bookID := a.bookID
	docID := a.pdf.document
	pageIdx := a.pdf.page
	var docTitle string
	if doc, ok := a.activePDFDocument(); ok {
		docTitle = doc.Title
	}
	parentID := a.resolvedExcerptParentID()
	if !a.drawing.excerptTargetSet {
		a.drawing.excerptTargetParent = parentID
		a.drawing.excerptTargetSet = true
	}
	parentTitle := ""
	if parentID != "" {
		if pn, ok := a.tree.notes[parentID]; ok {
			parentTitle = noteTitle(pn)
		}
	}

	ref := pageRef{docID, pageIdx}
	var raster *image.RGBA
	if pg, ok := a.pdf.cache[ref]; ok && pg.raster != nil {
		raster = pg.raster
	} else if a.pdf.displayed.ref == ref && a.pdf.displayed.page.raster != nil {
		raster = a.pdf.displayed.page.raster
	}

	run := func() (notebook.Book, string, error) {
		if raster == nil {
			if docPath := a.store.DocumentPath(docID); docPath != "" {
				if pg, err := renderPDF(docPath, pageIdx, 1600, true); err == nil {
					raster = pg.raster
				}
			}
		}
		clipPNG := cropPDFRegionPNG(raster, rect)
		return a.store.AddExcerptNote(bookID, notebook.ExcerptNoteInput{
			ParentID:  parentID,
			BookMD5:   docID,
			BookTitle: docTitle,
			Page:      int64(pageIdx + 1),
			Rect:      rect,
			ClipPNG:   clipPNG,
		})
	}
	finish := func(book notebook.Book, newID string, err error) {
		if err != nil {
			a.showError(err)
			a.notify()
			return
		}
		a.replaceBook(book)
		if parentID != "" {
			a.setExpanded(parentID, true)
		}
		a.setNoteAt(newID, nil, false)
		a.drawing.excerptLastNoteID = newID
		if a.drawing.excerptChildMode {
			a.drawing.excerptTargetParent = newID
			a.drawing.excerptTargetSet = true
		}
		a.focusSelected = true
		a.pdfHighlightNoteID = newID
		hapticSuccess()
		toastMsg := "已摘录为笔记卡片"
		if parentTitle != "" {
			toastMsg = fmt.Sprintf("已摘录至「%s」", parentTitle)
		}
		if a.mode == pdfMode {
			a.showActionMessage(toastMsg, "分屏查看", func() {
				a.setMode(splitMode)
				a.focusSelected = true
				a.notify()
			})
		} else {
			a.showMessage(toastMsg, false)
		}
		a.notifyAll()
	}
	if a.hasUI() {
		a.work(func() func() {
			book, newID, err := run()
			return func() { finish(book, newID, err) }
		})
		return
	}
	book, newID, err := run()
	finish(book, newID, err)
}
