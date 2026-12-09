package main

import (
	"bytes"
	"fmt"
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

	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type workspaceMode uint8

const (
	canvasMode workspaceMode = iota
	pdfMode
	splitMode
)

type pdfState struct {
	document       string
	page           int
	displayed      pdfDisplay
	cache          map[pageRef]renderedPDFPage
	recent         []pageRef
	thumbs         map[pageRef]renderedPDFPage
	thumbRecent    []pageRef
	foreground     *pageRef
	background     *pdfBackground
	nightWork      bool
	prefetchRef    pageRef
	prefetchAt     time.Time
	prefetchCancel func()
	qualityRef     pageRef
	qualitySide    int
	qualityAt      time.Time
	qualityCancel  func()
	counts         map[string]int
	serial         int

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

	thumbsOpen   bool
	thumbScroll  *ui.ScrollState
	searchOpen   bool
	searchQuery  string
	searchHits   []pdfSearchHit
	searchIndex  int
	searchBusy   bool
	searchDoc    string
	searchDone   bool
	searchErr    string
	searchSeq    uint64
	searchScroll *ui.ScrollState
	now          time.Time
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
	a.pdfTOCOpen = open
	if a.sigPDFTOC != nil {
		a.sigPDFTOC.Set(open)
	}
}

func (a *workspace) resetPDF(documents []notebook.Document) {
	if a.pdf.prefetchCancel != nil {
		a.pdf.prefetchCancel()
	}
	if a.pdf.qualityCancel != nil {
		a.pdf.qualityCancel()
	}
	a.pdf = pdfState{
		serial:       a.pdf.serial + 1,
		marginOpen:   a.settings.PDFMarginOpen,
		margin:       a.settings.PDFMargin,
		scroll:       ui.NewScrollState(),
		thumbScroll:  ui.NewScrollState(),
		searchScroll: ui.NewScrollState(),
		displayed:    pdfDisplay{scroll: ui.NewScrollState()},
	}
	a.maskFades.clear()
	a.pdfHighlightNoteID = ""
	a.setPDFTOC(false)
	a.mode = canvasMode
	if len(documents) > 0 {
		a.pdf.document = documents[0].ID
		if documents[0].LastPage > 0 {
			a.pdf.page = documents[0].LastPage - 1
			a.pdf.jumpPageText = strconv.Itoa(documents[0].LastPage)
		} else {
			a.pdf.jumpPageText = "1"
		}
		if len(a.tree.book.Notes) == 0 {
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
	a.measureCacheTreeID = 0
	a.secTitleCache = nil
	a.secTitleCacheGen = 0
	a.outlineCache = outlineRowCache{}
	a.clearMediaCache()
}

type pdfRequest uint8

const (
	pdfVisible pdfRequest = iota
	pdfPrefetch
	pdfThumbnail
	pdfUpgrade
)

type pdfBackground struct {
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
	win := a.window()
	if win == nil || a.store == nil || p.foreground != nil {
		return nil
	}
	if p.background != nil && (request != pdfVisible || p.background.ref == ref && p.background.request == pdfPrefetch) {
		return nil
	}
	path := a.store.DocumentPath(ref.document)
	if path == "" {
		return fmt.Errorf("找不到所选 PDF")
	}
	background := request != pdfVisible
	if background {
		p.background = &pdfBackground{ref: ref, request: request}
	} else {
		p.foreground = &ref
	}
	serial := p.serial
	go func() {
		item, err := renderPDF(path, ref.page, side, background)
		item.err = err
		if err == nil && dark && (request == pdfVisible || request == pdfUpgrade) {
			item.night = ui.NewBitmap(nightPDF(item.raster))
		}
		win.Update(func() {
			if serial != a.pdf.serial {
				return
			}
			p := &a.pdf
			if background {
				p.background = nil
			} else {
				p.foreground = nil
			}
			if item.count > 0 {
				if p.counts == nil {
					p.counts = make(map[string]int)
				}
				p.counts[ref.document] = item.count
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
					return
				}
				if old.side >= item.side {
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
	a.pdf.page = nextPage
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
	a.pdfPageSaveMu.Lock()
	a.pendingPDFSave.bookID = bookID
	a.pendingPDFSave.docID = docID
	a.pendingPDFSave.page = pageNo
	if a.pdfPageSaveTimer != nil {
		a.pdfPageSaveTimer.Stop()
	}
	if a.window() == nil {
		a.pdfPageSaveMu.Unlock()
		a.flushPendingPDFPageSave()
		return
	}
	a.pdfPageSaveTimer = time.AfterFunc(600*time.Millisecond, a.flushPendingPDFPageSave)
	a.pdfPageSaveMu.Unlock()
}

func (a *workspace) flushPendingPDFPageSave() {
	a.pdfPageSaveMu.Lock()
	if a.pdfPageSaveTimer != nil {
		a.pdfPageSaveTimer.Stop()
		a.pdfPageSaveTimer = nil
	}
	pending := a.pendingPDFSave
	a.pendingPDFSave = struct {
		bookID string
		docID  string
		page   int
	}{}
	a.pdfPageSaveMu.Unlock()
	if a.store == nil || pending.bookID == "" || pending.docID == "" || pending.page < 1 {
		return
	}
	if err := a.store.SaveDocumentPage(pending.bookID, pending.docID, pending.page); err != nil {
		log.Printf("folio warning: save document page %s/%s (%d): %v", pending.bookID, pending.docID, pending.page, err)
	}
}

func (a *workspace) setPDFDocument(id string) {
	a.flushPendingPDFPageSave()
	if a.pdf.document != id {
		a.pdf.displayed = pdfDisplay{scroll: ui.NewScrollState()}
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

func (a *workspace) activePDFDocument() (notebook.Document, bool) {
	for _, doc := range a.tree.book.Documents {
		if doc.ID == a.pdf.document {
			return doc, true
		}
	}
	return notebook.Document{}, false
}

func (a *workspace) setMode(mode workspaceMode) {
	if mode != canvasMode && a.pdf.document == "" {
		return
	}
	prev := a.mode
	if mode == splitMode {
		a.enterSplitMode()
	} else {
		a.mode = mode
		a.sidebarHiddenForSplit = false
	}
	if prev != mode {
		a.drawing.gesture = inkGesture{}
		a.canvasPointer = canvasPointer{}
		a.recenter = prev == pdfMode || mode == splitMode
		a.notify()
	}
}

func (a *workspace) documentWorkspace(p palette, width, height float32) {
	barH := float32(48)
	if a.touchUI() {
		barH = 52
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		a.workspaceToolbar(p, width, barH)
		horizontalRule(p)
		bodyHeight := max(1, height-barH-1)
		showNotesPane := func(w, h float32) {
			if a.settings.LayoutMode() == notebook.LayoutOutline {
				a.outlineView(p, w, h)
				return
			}
			a.graph(p, w, h)
		}
		gripSize := float32(7)
		if a.touchUI() {
			gripSize = 16
		}
		verticalSplit := width < 480 || (height > width*1.12 && width < 900)
		type docBodyKey struct {
			mode     workspaceMode
			layout   string
			vertical bool
		}
		bodyKey := ui.NewMemo(func() docBodyKey {
			a.trackUI()
			return docBodyKey{
				mode:     a.mode,
				layout:   a.settings.LayoutMode(),
				vertical: a.mode == splitMode && verticalSplit,
			}
		})
		splitSig := ui.NewSignal(a.splitRatio)
		ui.Dynamic(func() {
			k := bodyKey.Get()
			if k.mode == canvasMode {
				showNotesPane(width, bodyHeight)
				return
			}
			if k.vertical {
				minPane := min(float32(180), max(90, (bodyHeight-gripSize)*.3))
				calcPDFH := func() float32 {
					r := splitSig.Get()
					if r == 0 {
						r = a.defaultSplitRatio(true)
					}
					return clamp((bodyHeight-gripSize)*r, minPane, max(minPane, bodyHeight-gripSize-minPane))
				}
				ui.Box().Style(
					s.Width(s.Fill),
					s.NoShrink(true),
					s.Height(func() s.Length { return s.Px(calcPDFH()) }),
				).Children(func() {
					a.pdfPane(p, func() float32 { return width }, calcPDFH)
				})
				a.splitGrip(p, true, bodyHeight, gripSize, splitSig)
				ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(func() {
					ui.Dynamic(func() {
						showNotesPane(width, max(1, bodyHeight-calcPDFH()-gripSize))
					})
				})
				return
			}
			minPane := min(float32(195), max(120, (width-gripSize)*.3))
			calcPDFW := func() float32 {
				if k.mode != splitMode {
					return width
				}
				r := splitSig.Get()
				if r == 0 {
					r = a.defaultSplitRatio(false)
				}
				return clamp((width-gripSize)*r, minPane, max(minPane, width-gripSize-minPane))
			}
			ui.Row().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Box().Style(
					s.Height(s.Fill),
					s.NoShrink(true),
					s.Width(func() s.Length { return s.Px(calcPDFW()) }),
				).Children(func() {
					a.pdfPane(p, calcPDFW, func() float32 { return bodyHeight })
				})
				if k.mode == splitMode {
					a.splitGrip(p, false, width, gripSize, splitSig)
					ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
						ui.Dynamic(func() {
							showNotesPane(max(1, width-calcPDFW()-gripSize), bodyHeight)
						})
					})
				}
			})
		})
	})
}

func (a *workspace) workspaceToolbar(p palette, width, barH float32) {
	compact := width < 660
	touch := a.touchUI()
	btnSize := float32(30)
	if touch {
		btnSize = 36
	}
	type toolbarLeftKey struct {
		showExpand bool
		editing    bool
	}
	leftKey := ui.NewMemo(func() toolbarLeftKey {
		a.trackUI()
		return toolbarLeftKey{
			showExpand: a.lastViewWide && (a.settings.SidebarCollapsed || a.sidebarHiddenForSplit || !a.lastViewSidebar),
			editing:    a.editing(),
		}
	})
	noteCount := ui.NewMemo(func() int {
		a.trackUI()
		return len(a.tree.order)
	})
	type scopeKey struct {
		show    bool
		editing bool
	}
	backKey := ui.NewMemo(func() scopeKey {
		a.trackUI()
		return scopeKey{
			show:    a.scope != "" && a.mode != pdfMode,
			editing: a.editing(),
		}
	})
	type segKey struct {
		hasDoc bool
		mode   workspaceMode
	}
	modeSegKey := ui.NewMemo(func() segKey {
		a.trackUI()
		a.trackPDF()
		return segKey{hasDoc: a.pdf.document != "", mode: a.mode}
	})
	type rightKey struct {
		mode         workspaceMode
		layout       string
		hasNotes     bool
		recite       bool
		editing      bool
		marginOpen   bool
		hasExpand    bool
		hasCollapsed bool
		showPrefs    bool
		hasBadge     bool
	}
	rtKey := ui.NewMemo(func() rightKey {
		a.trackUI()
		a.trackPDF()
		return rightKey{
			mode:         a.mode,
			layout:       a.settings.LayoutMode(),
			hasNotes:     len(a.tree.order) > 0,
			recite:       a.reciteMode,
			editing:      a.editing(),
			marginOpen:   a.pdf.marginOpen,
			hasExpand:    a.hasExpandableBranches(),
			hasCollapsed: a.hasCollapsedBranches(),
			showPrefs:    a.lastViewWide && (a.settings.SidebarCollapsed || a.sidebarHiddenForSplit || !a.lastViewSidebar),
			hasBadge:     a.hasUpdateBadge(),
		}
	})
	bookTitleSig := ui.NewSignal(a.tree.book.Title)
	ui.Watch(func() string {
		a.trackUI()
		return a.tree.book.Title
	}, func(title, _ string) {
		if bookTitleSig.Peek() != title {
			bookTitleSig.Set(title)
		}
	})
	ui.Watch(bookTitleSig.Get, func(next, _ string) {
		trimmed := strings.TrimSpace(next)
		if trimmed == "" {
			if cur := a.tree.book.Title; cur != "" && bookTitleSig.Peek() != cur {
				bookTitleSig.Set(cur)
			}
			return
		}
		if trimmed == a.tree.book.Title || a.bookID == "" || a.busy || a.editing() {
			return
		}
		a.renameBook(trimmed)
	})
	ui.Row().Style(s.Height(barH), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 12, 0, 12), s.Gap(8), s.Align(s.Center), s.Background(p.surface)).Children(func() {
		ui.Dynamic(func() {
			k := leftKey.Get()
			if k.showExpand {
				designToolbarButton(p, icExpand, "展开侧边栏", btnSize, true, k.editing, a.toggleSidebar)
				ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.rule))
			}
		})
		ui.Show(func() bool {
			a.trackUI()
			return a.mode == canvasMode && a.scope != ""
		}, func() {
			ui.Text(func() string {
				a.trackUI()
				return noteTitle(a.tree.notes[a.scope])
			}).Style(s.FontSize(14), s.FontWeight(650), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1)).
				ContentTransition(ctText)
		}, func() {
			ui.EditableText(bookTitleSig).Style(
				s.FontSize(14), s.FontWeight(650), s.TextColor(p.ink), s.MinWidth(0), s.Shrink(1),
			).Disabled(func() bool {
				a.trackUI()
				return a.editing() || a.busy || a.bookID == ""
			}).Tooltip("双击重命名笔记本")
		})
		if !compact {
			ui.Dynamic(func() {
				badgePill(p, fmt.Sprintf("%d 条笔记", noteCount.Get()))
			})
		}
		ui.Dynamic(func() {
			k := backKey.Get()
			if k.show {
				pillButton(p, "返回全部", icArrowLeft, false, k.editing, func() { a.selectScope("") }).Style(s.Height(btnSize))
			}
		})
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		ui.Dynamic(func() {
			k := modeSegKey.Get()
			if k.hasDoc {
				segmentsSized(p, touch, []segment[workspaceMode]{{"PDF", pdfMode}, {"分屏", splitMode}, {"画布", canvasMode}}, k.mode, a.setMode)
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
			}
		})
		ui.Dynamic(func() {
			k := rtKey.Get()
			if k.mode != pdfMode {
				a.layoutSwitcher(p, btnSize)
			}
			if k.hasNotes {
				if compact {
					designToolbarButton(p, icBook, "背诵", btnSize, k.recite, k.editing, a.toggleReciteMode).
						Tooltip("开启或退出背诵遮罩模式")
				} else {
					pillButton(p, "背诵", icBook, k.recite, k.editing, a.toggleReciteMode).
						Style(s.Height(btnSize)).Tooltip("开启或退出背诵遮罩模式")
				}
			}
			if k.mode != canvasMode {
				marginAction := func() {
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
				if compact || (touch && width < 860) {
					designToolbarButton(p, icMargin, "批注留白", btnSize, k.marginOpen, false, marginAction)
				} else {
					pillButton(p, "批注留白", icMargin, k.marginOpen, false, marginAction).Style(s.Height(btnSize))
				}
			}
			if (!compact || k.mode == canvasMode || k.layout == notebook.LayoutOutline) && k.mode != pdfMode {
				showFoldAll := (!compact || k.layout == notebook.LayoutOutline) && (!touch || k.mode == canvasMode || width >= 960)
				if showFoldAll && k.hasExpand {
					collapsed := k.hasCollapsed
					label := "全部收起"
					if collapsed {
						label = "全部展开"
					}
					pillButton(p, label, icLayers, false, k.editing, func() {
						a.setAllExpanded(collapsed)
						a.notify()
					}).Style(s.Height(btnSize))
				}
				if k.layout != notebook.LayoutOutline {
					a.zoomControl(p, func() float32 {
						a.trackCanvas()
						a.trackUI()
						return max(.10, a.scale)
					}, func(factor float32) {
						switch factor {
						case 0:
							a.zoom(0)
						case -1:
							a.zoomAt(1, a.canvasWidth/2, a.canvasHeight/2)
						default:
							a.zoomAt(a.scale*factor, a.canvasWidth/2, a.canvasHeight/2)
						}
					}, func(scale float32) {
						a.zoomAt(scale, a.canvasWidth/2, a.canvasHeight/2)
					})
				}
			}
			if k.showPrefs {
				ui.Box().Style(s.NoShrink(true)).Children(func() {
					designToolbarButton(p, icSettings, "设置", btnSize, true, k.editing, a.openPreferences)
					if k.hasBadge {
						ui.Box().Key("toolbar-update-dot").Style(
							s.Position(s.Absolute), s.Top(4), s.Right(4),
							s.Width(6), s.Height(6),
							s.Radius(99), s.Background(p.accent),
						).IgnoreInput(true)
					}
				})
			}
		})
	})
}

func (a *workspace) layoutLabel(mode string) string {
	switch mode {
	case notebook.LayoutBoard:
		return "专题框架"
	case notebook.LayoutOutline:
		return "大纲流"
	default:
		return "卡片树"
	}
}

func (a *workspace) layoutSwitcher(p palette, btnSize float32) {
	mode := a.settings.LayoutMode()
	label := a.layoutLabel(mode)
	fg := p.ink
	if a.editing() {
		fg = p.quiet.Alpha(.55)
	}
	b := ui.ButtonBase().Key("layout-switcher").Style(
		s.Height(btnSize), s.Padding(0, 10), s.Gap(5), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(8), s.NoShrink(true),
		s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft}),
		s.Hover(s.Background(p.hover)),
		s.Pressed(s.Background(p.pressed)),
		pressPoseAttr(a.editing()),
	).Label("视图样式：" + label).Tooltip("切换视图样式").Disabled(a.editing()).FocusRingColor(p.accent)
	b.Children(func() {
		ui.Icon(icLayers).Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(12), s.FontWeight(550), s.TextColor(fg), s.SingleLine(true)).ContentTransition(ctText)
		ui.Icon(icChevronDown).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
	})
	options := []segment[string]{
		{"卡片树", notebook.LayoutCards},
		{"专题框架", notebook.LayoutBoard},
		{"大纲流", notebook.LayoutOutline},
	}
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, opt := range options {
			opt := opt
			m.Item(opt.title).ID("layout-" + opt.value).Radio(opt.value == mode).OnClick(func() {
				next := a.settings
				next.GraphLayout = opt.value
				if a.saveSettings(next) {
					a.canvasReady = false
					a.focusSelected = true
					a.cardMenuOpen = false
					if a.outlineScroll != nil {
						a.outlineScroll.ScrollTo(0, 0)
					}
					a.notify()
				}
			})
		}
	})
}

func hoverPressBgAttrs(p palette, active bool, baseFg, activeFg s.Color) s.Attr {
	if active {
		return s.Of(s.TextColor(activeFg), pressPoseAttr(false))
	}
	return s.Of(
		s.TextColor(baseFg),
		s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
		s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
		pressPoseAttr(false),
	)
}

func hoverPressSurfaceAttrs(p palette, active bool, baseBg, baseBorder, activeBg, activeBorder s.Color) s.Attr {
	if active {
		return s.Of(
			s.Background(activeBg),
			s.BorderColor(activeBorder),
			s.Hover(s.Background(activeBg), s.BorderColor(activeBorder)),
			s.Pressed(s.Background(p.pressed), s.BorderColor(activeBorder)),
			pressPoseAttr(false),
		)
	}
	return s.Of(
		s.Background(baseBg),
		s.BorderColor(baseBorder),
		s.Hover(s.Background(p.hover)),
		s.Pressed(s.Background(p.pressed)),
		pressPoseAttr(false),
	)
}

func (a *workspace) zoomControl(p palette, scaleFn func() float32, action func(float32), setAbs func(float32)) {
	a.zoomControlWithLabels(p, scaleFn, "", "", 25, 300, action, setAbs)
}

func (a *workspace) zoomControlWithLabels(p palette, scaleFn func() float32, keyPrefix, suffix string, minPct, maxPct float64, action func(float32), setAbs func(float32)) {
	touch := a.touchUI()
	rowH, btnSz, pctW, icSz, fontSz := float32(32), float32(26), float32(46), float32(13.5), float32(11.5)
	if touch {
		rowH, btnSz, pctW, icSz, fontSz = 36, 30, 52, 15, 12
	}
	scrubPct := ui.NewSignal(100.0)
	scrubbing := ui.NewSignal(false)
	ui.Watch(func() float64 {
		return float64(int(scaleFn()*100 + .5))
	}, func(v, _ float64) {
		if !scrubbing.Peek() && scrubPct.Peek() != v {
			scrubPct.Set(v)
		}
	})
	ui.Watch(scrubPct.Get, func(pct, _ float64) {
		if scrubbing.Peek() && setAbs != nil {
			setAbs(float32(pct / 100))
		}
	})
	ui.Row().Style(
		s.Height(rowH), s.Padding(2), s.Gap(1), s.Radius(9), s.Align(s.Center), s.NoShrink(true),
		s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true}, s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft}),
	).Children(func() {
		zoomBtn := func(key string, icon *ui.SVG, label string, tip func() string, onClick func()) {
			ui.ButtonBase().Key(keyPrefix+key).Style(
				s.Width(btnSz), s.Height(btnSz), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
				hoverPressBgAttrs(p, false, p.secondary, p.ink),
			).Label(label).Tooltip(tip).FocusRingColor(p.accent).OnClick(onClick).Children(func() {
				ui.Icon(icon).Style(s.Width(icSz), s.Height(icSz))
			})
		}

		zoomBtn("zoom-out", icMinus, "缩小"+suffix, a.tooltipFuncWithShortcutID("缩小"+suffix, scZoomOut), func() { action(1 / 1.18) })
		resetLabel := "重置为 100%" + suffix
		resetTip := func() string {
			if suffix == "" {
				return a.tooltipFuncWithShortcutID(resetLabel, scZoomReset)() + " · 左右拖动调节"
			}
			return resetLabel + " · 左右拖动调节"
		}
		ui.ButtonBase().Key(keyPrefix+"zoom-reset").Style(
			s.Height(btnSz), s.MinWidth(pctW), s.Padding(0, 5, 0, 5), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
			hoverPressBgAttrs(p, false, p.secondary, p.ink),
		).Label(resetLabel).Tooltip(resetTip).FocusRingColor(p.accent).
			Scrub(scrubPct, minPct, maxPct, 5, ui.ScrubOptions{Pixels: 3, Scrubbing: scrubbing}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 {
					scrubPct.Set(float64(int(scaleFn()*100 + .5)))
				}
			}).
			OnClick(func() { action(-1) }).Children(func() {
			ui.Text(func() string {
				return fmt.Sprintf("%d%%", int(scaleFn()*100+.5))
			}).Style(s.FontSize(fontSz), s.FontWeight(600), s.FontFeatures("tnum"), s.SingleLine(true)).ContentTransition(ctNumeric(false))
		})
		zoomBtn("zoom-in", icPlus, "放大"+suffix, a.tooltipFuncWithShortcutID("放大"+suffix, scZoomIn), func() { action(1.18) })
		ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.rule), s.Margin(0, 2))
		zoomBtn("zoom-fit", icFit, "适应视图"+suffix, a.tooltipFuncWithShortcutID("适应视图"+suffix, scZoomFit), func() { action(0) })
	})
}

// defaultSplitRatio returns the initial or persisted PDF split fraction for vertical or horizontal layouts.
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

func (a *workspace) splitGrip(p palette, vertical bool, total, gripSize float32, splitSig *ui.Signal[float32]) {
	avail := max(1, total-gripSize)
	maxMin, floorMin := float32(195), float32(120)
	key, pillKey, label, axis := "split-grip", "split-grip-pill", "拖动调整分屏宽度", s.Horizontal
	handleW, handleH := float32(3), float32(38)
	if a.touchUI() {
		handleW, handleH = 4, 44
	}
	if vertical {
		maxMin, floorMin = 180, 90
		key, pillKey, label, axis = "split-grip-v", "split-grip-v-pill", "拖动调整分屏高度", s.Vertical
		handleW, handleH = 44, 4
	}
	minPane := min(maxMin, max(floorMin, avail*.3))
	minR, maxR := minPane/avail, max(minPane, avail-minPane)/avail

	hovered := ui.NewSignal(false)
	dragging := ui.NewSignal(false)

	sizeAttr := s.Of(s.Width(gripSize), s.Height(s.Fill))
	if vertical {
		sizeAttr = s.Of(s.Width(s.Fill), s.Height(gripSize))
	}

	grip := ui.Box().Key(key).Style(sizeAttr, s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Background(p.shell)).
		Label(label).Role(ui.RoleSeparator).
		Draggable(nil, ui.DraggableOptions{Axis: axis, Bounds: &ui.Rect{}, Rigid: true}).
		OnHover(hovered.Set).
		OnPointer(func(ev ui.PointerEvent) {
			coord := ev.Window.X
			if vertical {
				coord = ev.Window.Y
			}
			switch ev.Kind {
			case ui.PointerPress:
				if ev.Button == 0 {
					a.splitDragging = true
					if a.splitRatio == 0 {
						a.splitRatio = a.defaultSplitRatio(vertical)
					}
					a.splitStart, a.splitPointerX = a.splitRatio, coord
					dragging.Set(true)
				}
			case ui.PointerMove:
				if a.splitDragging {
					a.splitRatio = clamp(a.splitStart+(coord-a.splitPointerX)/avail, minR, maxR)
					splitSig.Set(a.splitRatio)
				}
			case ui.PointerRelease, ui.PointerCancel:
				if a.splitDragging {
					a.splitDragging = false
					dragging.Set(false)
					if ev.Kind == ui.PointerCancel {
						a.splitRatio = a.splitStart
						splitSig.Set(a.splitRatio)
					} else {
						next := a.settings
						if vertical {
							next.SplitRatioV = a.splitRatio
						} else {
							next.SplitRatioH = a.splitRatio
						}
						a.saveSettings(next)
					}
				}
			}
		})
	grip.Children(func() {
		ui.Box().Key(pillKey).Style(
			s.Width(handleW), s.Height(handleH), s.Radius(min(handleW, handleH)/2),
			s.Background(func() s.Color {
				if dragging.Get() {
					return p.accent
				}
				if hovered.Get() {
					return p.secondary
				}
				return p.border
			}),
			s.Dynamic(func() s.Attr {
				if dragging.Get() {
					return s.Scale(1.35)
				}
				if hovered.Get() {
					return s.Scale(1.15)
				}
				return s.Scale(1)
			}),
			ui.Animate(&ui.Transition{Animation: animControl, Colors: true, Pose: true}),
		)
	})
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

func (a *workspace) clearPDFSearch() {
	a.pdf.searchSeq++
	a.pdf.searchHits = nil
	a.pdf.searchIndex = 0
	a.pdf.searchBusy = false
	a.pdf.searchDoc = ""
	a.pdf.searchDone = false
	a.pdf.searchErr = ""
	ensurePDFScroll(&a.pdf.searchScroll).ScrollTo(0, 0)
	a.notifyPDF()
}

func (a *workspace) togglePDFSearch() {
	a.pdf.searchOpen = !a.pdf.searchOpen
	if !a.pdf.searchOpen {
		a.pdf.searchBusy = false
		a.pdf.searchSeq++
	}
	a.notifyPDF()
}

func (a *workspace) startPDFSearch() {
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
		return
	}
	a.pdf.searchSeq++
	seq := a.pdf.searchSeq
	a.pdf.searchBusy = true
	a.pdf.searchDone = false
	a.pdf.searchErr = ""
	a.pdf.searchDoc = docID
	a.pdf.searchHits = nil
	a.pdf.searchIndex = 0
	ensurePDFScroll(&a.pdf.searchScroll).ScrollTo(0, 0)
	a.notifyPDF()

	win := a.window()
	if win == nil {
		hits, err := searchPDFText(docPath, query, 200)
		a.applyPDFSearchResult(seq, docID, hits, err)
		return
	}
	go func() {
		hits, err := searchPDFText(docPath, query, 200)
		win.Update(func() {
			a.applyPDFSearchResult(seq, docID, hits, err)
		})
	}()
}

func (a *workspace) applyPDFSearchResult(seq uint64, docID string, hits []pdfSearchHit, err error) {
	if seq != a.pdf.searchSeq || a.pdf.document != docID {
		return
	}
	a.pdf.searchBusy = false
	a.pdf.searchDone = true
	if err != nil {
		a.pdf.searchErr = err.Error()
		a.pdf.searchHits = nil
		a.notifyPDF()
		return
	}
	a.pdf.searchErr = ""
	a.pdf.searchHits = hits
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

func (a *workspace) pdfPane(p palette, widthFn, heightFn func() float32) {
	a.ensureReactive()
	navH := float32(38)
	if a.touchUI() {
		navH = 46
	}
	calcSearchH := func() float32 {
		a.trackPDF()
		if !a.pdf.searchOpen {
			return 0
		}
		h := float32(42)
		if len(a.pdf.searchHits) > 0 || a.pdf.searchDone || a.pdf.searchErr != "" {
			if len(a.pdf.searchHits) > 0 {
				h += min(116, float32(len(a.pdf.searchHits))*32+8)
			} else {
				h += 30
			}
		}
		return h
	}
	calcThumbW := func() float32 {
		a.trackPDF()
		w := widthFn()
		knownCount := a.pdf.counts[a.pdf.document]
		if a.pdf.thumbsOpen && w >= 360 && (knownCount == 0 || knownCount > 0) {
			return 108
		}
		return 0
	}
	calcSheetW := func() float32 {
		return max(1, widthFn()-calcThumbW())
	}
	calcSheetH := func() float32 {
		return max(1, heightFn()-navH-calcSearchH())
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.shell)).Children(func() {
		a.pdfNavigation(p, navH, widthFn)
		ui.Show(func() bool {
			a.trackPDF()
			return a.pdf.searchOpen
		}, func() {
			a.pdfSearchPanel(p, widthFn)
		})
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Show(func() bool {
				a.trackPDF()
				thumbW := calcThumbW()
				count := a.pdf.counts[a.pdf.document]
				return thumbW > 0 && count > 0
			}, func() {
				a.pdfThumbRail(p, calcThumbW, calcSheetH)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				type sheetState struct {
					doc        string
					page       int
					side       int
					light      *ui.Bitmap
					night      *ui.Bitmap
					ready      bool
					hasErr     bool
					nightReady bool
					shownDoc   string
					shownPage  int
					shownLight bool
					nightMode  bool
				}
				var curPage renderedPDFPage
				var curReady bool
				var curRef pageRef
				sheetKey := ui.NewMemo(func() sheetState {
					a.trackPDF()
					a.trackUI()
					sw, sh := calcSheetW(), calcSheetH()
					ref := pageRef{a.pdf.document, a.pdf.page}
					fitSide, renderSide := a.pdfResolution(ref, sw, sh)
					dark := p.dark && a.settings.PDFNight
					pg, rdy := a.requestPDF(ref, pdfVisible, dark, renderSide)
					count := max(pg.count, a.pdf.counts[ref.document])
					if pg.count > 0 && a.pdf.counts[ref.document] < pg.count {
						if a.pdf.counts == nil {
							a.pdf.counts = make(map[string]int)
						}
						a.pdf.counts[ref.document] = pg.count
					}
					if rdy && pg.err == nil {
						a.pdf.displayed.ref, a.pdf.displayed.page = ref, pg
						a.prefetchPDF(ref, count, fitSide)
					} else {
						a.androidInk.pdf = penZone{}
						a.publishPenZones()
					}
					curRef, curPage, curReady = ref, pg, rdy
					shown := &a.pdf.displayed
					return sheetState{
						doc:        ref.document,
						page:       ref.page,
						side:       pg.side,
						light:      pg.light,
						night:      pg.night,
						ready:      rdy,
						hasErr:     pg.err != nil,
						nightReady: pg.night != nil,
						shownDoc:   shown.ref.document,
						shownPage:  shown.ref.page,
						shownLight: shown.page.light != nil,
						nightMode:  dark,
					}
				})
				ui.Dynamic(func() {
					_ = sheetKey.Get()
					ref, page, ready := curRef, curPage, curReady
					sw, sh := calcSheetW(), calcSheetH()
					renderSide := 0
					_, renderSide = a.pdfResolution(ref, sw, sh)
					if ready && page.err == nil {
						a.pdfSheet(p, calcSheetW, calcSheetH, ref, page, false)
						return
					}
					shown := &a.pdf.displayed
					if !ready && shown.ref.document == ref.document && shown.page.light != nil {
						a.pdfSheet(p, calcSheetW, calcSheetH, shown.ref, shown.page, true)
						return
					}
					ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						if page.err != nil {
							msg := friendlyError(page.err)
							if msg == "" {
								msg = "这一页暂时无法显示"
							}
							ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(10), s.Padding(16)).Children(func() {
								ui.Text(msg).Style(s.TextColor(p.danger), s.FontSize(13), s.LineHeight(1.5), s.Align(s.Center), s.Justify(s.Center))
								pillButton(p, "重新加载", icUpdateRefresh, true, false, func() {
									delete(a.pdf.cache, ref)
									if a.pdf.foreground != nil && *a.pdf.foreground == ref {
										a.pdf.foreground = nil
									}
									_ = a.loadPDFPage(ref, pdfVisible, p.dark && a.settings.PDFNight, renderSide)
									a.notifyPDF()
								})
							})
						} else {
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Spinner().Style(s.Width(18), s.Height(18), s.TextColor(p.quiet))
								ui.Text("正在渲染 PDF…").Style(s.TextColor(p.quiet), s.FontSize(13))
							})
						}
					})
				})
			})
		})
	})
}

func (a *workspace) pdfNavigation(p palette, navH float32, widthFn func() float32) {
	touch := a.touchUI()
	btnH, navBtnSz, inputW, inputH, tocRowH := float32(26), float32(24), float32(44), float32(23), float32(30)
	inputFont := float32(11)
	if touch {
		btnH, navBtnSz, inputW, inputH, tocRowH = 34, 36, 54, 32, 38
		inputFont = 13
	}
	getCount := func() int {
		a.trackPDF()
		cnt := a.pdf.counts[a.pdf.document]
		if pg, ok := a.pdf.cache[pageRef{a.pdf.document, a.pdf.page}]; ok && pg.count > cnt {
			cnt = pg.count
		}
		return cnt
	}
	type tocNavKey struct {
		hasTOC bool
		doc    string
		page   int
	}
	tocKey := ui.NewMemo(func() tocNavKey {
		a.trackUI()
		a.trackPDF()
		activeDoc, hasDoc := a.activePDFDocument()
		return tocNavKey{
			hasTOC: hasDoc && len(activeDoc.TOC) > 0,
			doc:    a.pdf.document,
			page:   a.pdf.page,
		}
	})
	docsKey := ui.NewMemo(func() struct {
		count int
		doc   string
	} {
		a.trackUI()
		a.trackPDF()
		return struct {
			count int
			doc   string
		}{len(a.tree.book.Documents), a.pdf.document}
	})
	type navRightKey struct {
		page       int
		count      int
		thumbsOpen bool
		searchOpen bool
		hasDoc     bool
		pdfNight   bool
		widthTier  int
	}
	widthTier := func(w float32) int {
		t := 0
		if w >= 300 {
			t |= 1
		}
		if w >= 320 {
			t |= 2
		}
		if w >= 360 {
			t |= 8
		}
		if w >= 380 {
			t |= 16
		}
		return t
	}
	rightKey := ui.NewMemo(func() navRightKey {
		a.trackUI()
		a.trackPDF()
		return navRightKey{
			page:       a.pdf.page,
			count:      getCount(),
			thumbsOpen: a.pdf.thumbsOpen,
			searchOpen: a.pdf.searchOpen,
			hasDoc:     a.pdf.document != "",
			pdfNight:   a.settings.PDFNight,
			widthTier:  widthTier(widthFn()),
		}
	})

	ui.Row().Style(s.Height(navH), s.Padding(0, 8, 0, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Width(s.Fill), s.Background(p.surface), s.BorderColor(p.rule), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		ui.Dynamic(func() {
			k := tocKey.Get()
			if !k.hasTOC {
				return
			}
			activeDoc, _ := a.activePDFDocument()
			tocBtn := ui.ButtonBase().Key("pdf-toc-btn").Style(
				s.Height(btnH), s.Padding(0, 10, 0, 10), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.NoShrink(true),
				s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					if a.sigPDFTOC.Get() {
						return s.Of(s.Background(p.tint), s.BorderColor(p.tintBorder), s.TextColor(p.accent))
					}
					return s.Of(s.Background(p.elevated), s.BorderColor(p.rule), s.TextColor(p.secondary))
				}),
				s.Hover(s.Background(p.hover), s.BorderColor(p.border), s.TextColor(p.ink)),
				s.Pressed(s.Background(p.pressed), s.BorderColor(p.border), s.TextColor(p.ink)),
				s.Checked(s.Background(p.tint), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
				pressPoseAttr(false),
			).Label("目录").Selected(a.sigPDFTOC.Get).FocusRingColor(p.accent).
				OnClick(func() { a.setPDFTOC(!a.pdfTOCOpen) })
			tocBtn.Children(func() {
				ui.Icon(icLayers).Style(s.Width(12.5), s.Height(12.5))
				ui.Text("目录").Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true))
			})
			tocW := min(300, max(180, widthFn()-24))
			ui.PopoverBase(tocBtn, a.sigPDFTOC, func(panel ui.Element) {
				panel.Key("pdf-toc-popover").Style(
					s.Width(tocW), s.MaxHeight(400), s.Radius(10), s.Overflow(s.Clip),
					s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
					s.Shadow(
						s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
						s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -6, Color: p.shadow},
					),
					trPopover,
				)
				ui.Column().Style(s.Width(s.Fill), s.MaxHeight(400)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.Height(36), s.Padding(0, 12, 0, 12), s.Align(s.Center), s.Background(p.shell), s.BorderColor(p.rule), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0)).Children(func() {
						ui.Text("文档目录").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary), s.Grow(1), s.SingleLine(true))
						ui.Textf("%d 项", len(activeDoc.TOC)).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.SingleLine(true))
					})
					ui.ScrollView().Key("pdf-toc-scroll").Style(s.Width(s.Fill), s.Shrink(1), s.Padding(6), s.Gap(2)).Children(func() {
						curPage := k.page + 1
						for idx, entry := range activeDoc.TOC {
							entry := entry
							indent := float32(min(max(0, entry.Level), 4)) * 14
							active := entry.Page > 0 && entry.Page == curPage
							fg, weight := p.secondary, 500
							if entry.Level == 0 {
								fg, weight = p.ink, 600
							}
							var activeBgAttr s.Attr
							if active {
								activeBgAttr = s.Background(p.tint)
								weight = 600
							}
							ui.ButtonBase().Key(fmt.Sprintf("toc-%d", idx)).Style(
								s.Width(s.Fill), s.MinHeight(tocRowH), s.Padding(4, 8, 4, 8+indent), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Radius(6),
								activeBgAttr,
								hoverPressBgAttrs(p, active, fg, p.accent),
							).Label(entry.Title).FocusRingColor(p.accent).OnClick(func() {
								if entry.Page > 0 {
									a.setPDFPage(entry.Page - 1)
								}
								a.setPDFTOC(false)
							}).Children(func() {
								ui.Text(entry.Title).Style(s.FontSize(12.5), s.FontWeight(s.Weight(weight)), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
								if entry.Page > 0 {
									ui.Textf("P.%d", entry.Page).Style(s.FontSize(11), s.FontWeight(550), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.NoShrink(true))
								}
							})
						}
					})
				})
			})
		})
		ui.Dynamic(func() {
			_ = docsKey.Get()
			docs := a.tree.book.Documents
			if len(docs) > 1 {
				title := "PDF"
				for _, doc := range docs {
					if doc.ID == a.pdf.document {
						title = doc.Title
					}
				}
				b := ui.ButtonBase().Style(s.Height(btnH), s.Padding(0, 8, 0, 8), s.Align(s.Center), s.Justify(s.Center), s.MinWidth(0), s.Shrink(1)).Label("切换 PDF")
				b.Children(func() {
					ui.Text(title+" ▾").Style(s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(160), s.FontSize(12), s.TextColor(p.secondary))
				})
				b.PopoverMenuButton(func(m *ui.Menu) {
					for _, doc := range docs {
						doc := doc
						m.Item(doc.Title).ID(doc.ID).Radio(doc.ID == a.pdf.document).OnClick(func() {
							a.setPDFDocument(doc.ID)
						})
					}
				})
			} else {
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
			}
		})
		ui.Dynamic(func() {
			a.trackPDF()
			designToolbarButton(p, icChevronLeft, "上一页", navBtnSz, false, a.pdf.page == 0, func() { a.setPDFPage(a.pdf.page - 1) }).
				Tooltip(a.tooltipFuncWithShortcutID("上一页", scPrevPage))
		})
		if a.pdf.jumpPageText == "" {
			jump := strconv.Itoa(a.pdf.page + 1)
			a.pdf.jumpPageText = jump
			ui.Current().Post(func() { a.syncPDFJump(jump) })
		}
		ui.TextInput(a.sigPDFJump).OnSubmit(func() {
			raw := a.sigPDFJump.Get()
			a.pdf.jumpPageText = raw
			c := getCount()
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && c > 0 {
				clamped := max(1, min(c, n))
				a.setPDFPage(clamped - 1)
			} else {
				a.syncPDFJump(strconv.Itoa(a.pdf.page + 1))
				a.pdfPageShakeRun++
				a.notifyPDF()
			}
		}).Key("pdf-page-number").Style(
			s.Width(inputW), s.Height(inputH), s.Padding(0, 6, 0, 6), s.Radius(6), s.FontSize(inputFont),
			errorShakeAttr(func() uint64 { a.trackPDF(); return a.pdfPageShakeRun }),
		).Label("页码")
		ui.Text(func() string {
			return fmt.Sprintf("/ %d", getCount())
		}).Style(s.SingleLine(true), s.FontSize(inputFont), s.TextColor(p.quiet), s.NoShrink(true)).
			ContentTransition(ctNumeric(false))
		ui.Dynamic(func() {
			k := rightKey.Get()
			designToolbarButton(p, icChevronRight, "下一页", navBtnSz, false, k.count == 0 || k.page+1 >= k.count, func() { a.setPDFPage(a.pdf.page + 1) }).
				Tooltip(a.tooltipFuncWithShortcutID("下一页", scNextPage))
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			if k.widthTier&1 != 0 {
				designToolbarButton(p, icSidebar, "缩略图", navBtnSz, k.thumbsOpen, k.count == 0, func() {
					a.pdf.thumbsOpen = !a.pdf.thumbsOpen
					a.notifyPDF()
				})
			}
			if k.widthTier&2 != 0 {
				designToolbarButton(p, icPDFSearch, "搜全文", navBtnSz, k.searchOpen, !k.hasDoc, a.togglePDFSearch)
			}
			if p.dark && k.widthTier&8 != 0 {
				nightLabel := "原色"
				if k.pdfNight {
					nightLabel = "反色"
				}
				pillButton(p, nightLabel, nil, k.pdfNight, false, func() {
					next := a.settings
					next.PDFNight = !next.PDFNight
					a.saveSettings(next)
					a.notifyPDF()
				}).Style(s.Height(btnH)).Tooltip("切换深色模式下 PDF 反色显示")
			}
			if k.widthTier&16 != 0 {
				a.zoomControlWithLabels(p, func() float32 {
					a.trackPDF()
					return max(1, a.pdf.zoom)
				}, "pdf-", " PDF", 100, 400, a.zoomPDF, a.setPDFZoom)
			}
		})
	})
}

func (a *workspace) pdfSearchPanel(p palette, widthFn func() float32) {
	type searchRowKey struct {
		busy     bool
		canStart bool
		hitCount int
		hitIdx   int
	}
	rowKey := ui.NewMemo(func() searchRowKey {
		a.trackPDF()
		q := a.sigPDFSearch.Get()
		a.pdf.searchQuery = q
		return searchRowKey{
			busy:     a.pdf.searchBusy,
			canStart: strings.TrimSpace(q) != "",
			hitCount: len(a.pdf.searchHits),
			hitIdx:   a.pdf.searchIndex,
		}
	})
	type resultsKey struct {
		err      string
		done     bool
		hitCount int
		seq      uint64
	}
	resKey := ui.NewMemo(func() resultsKey {
		a.trackPDF()
		return resultsKey{
			err:      a.pdf.searchErr,
			done:     a.pdf.searchDone,
			hitCount: len(a.pdf.searchHits),
			seq:      a.pdf.searchSeq,
		}
	})
	type pdfHitRow struct {
		idx     int
		page    int
		snippet string
	}
	hitsMemo := ui.NewMemoFunc(func() []pdfHitRow {
		k := resKey.Get()
		if k.hitCount == 0 {
			return nil
		}
		rows := make([]pdfHitRow, 0, len(a.pdf.searchHits))
		for idx, hit := range a.pdf.searchHits {
			rows = append(rows, pdfHitRow{idx: idx, page: hit.Page, snippet: hit.Snippet})
		}
		return rows
	}, func(x, y []pdfHitRow) bool { return slices.Equal(x, y) })
	activeHitMemo := ui.NewMemo(func() int {
		a.trackPDF()
		return a.pdf.searchIndex
	})
	isActiveHit := ui.NewSelector(activeHitMemo)

	ui.Column().Key("pdf-search-panel").Style(
		s.Width(s.Fill), s.NoShrink(true),
		s.Background(p.surface), s.BorderColor(p.rule), s.BorderWidth(0, 0, 1, 0),
		trPanelSlideV,
	).Children(func() {
		ui.Row().Style(s.Height(42), s.Padding(0, 10, 0, 10), s.Gap(6), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.TextInput(a.sigPDFSearch).
				Placeholder("搜索 PDF 全文关键词…").
				OnSubmit(func() { a.startPDFSearch() }).
				Key("pdf-search-input").
				Style(s.Grow(1), s.MinWidth(80), s.Height(28), s.Padding(0, 8, 0, 8), s.Radius(7), s.FontSize(12.5), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink)).
				Label("搜索 PDF 全文")
			ui.Dynamic(func() {
				k := rowKey.Get()
				searchLabel := "搜索"
				if k.busy {
					searchLabel = "搜索中…"
					ui.Spinner().Style(s.Width(13), s.Height(13), s.TextColor(p.accent))
				}
				pillButton(p, searchLabel, nil, false, k.busy || !k.canStart, a.startPDFSearch).Style(s.Height(26))
				if k.hitCount > 0 {
					ui.Textf("%d/%d", k.hitIdx+1, k.hitCount).
						Style(s.FontSize(11.5), s.TextColor(p.quiet), s.SingleLine(true), s.NoShrink(true)).
						ContentTransition(ctNumeric(false))
					designToolbarButton(p, icChevronLeft, "上一处", 24, false, false, func() { a.jumpPDFSearchHit(a.pdf.searchIndex - 1) })
					designToolbarButton(p, icChevronRight, "下一处", 24, false, false, func() { a.jumpPDFSearchHit(a.pdf.searchIndex + 1) })
				}
			})
			designToolbarButton(p, icClose, "关闭全文搜索", 24, false, false, a.togglePDFSearch)
		})
		ui.Dynamic(func() {
			k := resKey.Get()
			if k.err != "" {
				ui.Text(k.err).Style(s.Padding(4, 12, 8), s.FontSize(11.5), s.TextColor(p.danger))
			} else if k.done && k.hitCount == 0 {
				ui.Text("未找到匹配内容（纯图片扫描版 PDF 暂不支持全文检索）").
					Style(s.Padding(4, 12, 8), s.FontSize(11.5), s.TextColor(p.quiet))
			} else if k.hitCount > 0 {
				listH := min(116, float32(k.hitCount)*32+8)
				var hitList *ui.ListElement[pdfHitRow, int]
				hitList = ui.List(hitsMemo, func(h pdfHitRow) int { return h.idx }, func(h pdfHitRow, _ ui.ListRow) {
					activeFn := func() bool { return isActiveHit.Is(h.idx) }
					ui.ButtonBase().Key(fmt.Sprintf("pdf-hit-%d", h.idx)).Style(
						s.Width(s.Fill), s.Height(28), s.Padding(0, 8, 0, 8), s.Radius(6), s.Gap(8), s.Align(s.Center),
						s.BorderWidth(1),
						s.Dynamic(func() s.Attr {
							if activeFn() {
								return hoverPressSurfaceAttrs(p, true, p.canvas, p.rule, p.selectedBg, p.accent.Alpha(.45))
							}
							return hoverPressSurfaceAttrs(p, false, p.canvas, p.rule, p.selectedBg, p.accent.Alpha(.45))
						}),
						s.Checked(s.Background(p.selectedBg), s.BorderColor(p.accent.Alpha(.45))),
					).Selected(activeFn).OnClick(func() { a.jumpPDFSearchHit(h.idx) }).Children(func() {
						ui.Textf("P.%d", h.page+1).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.accent), s.SingleLine(true), s.NoShrink(true))
						ui.Text(h.snippet).Style(s.FontSize(11.5), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					})
				}).
					RowHeight(32).
					Overscan(4).
					RowStyle(s.Padding(0, 10, 4, 10)).
					Style(s.Width(s.Fill), s.Height(listH))
				hitList.Key("pdf-search-hits").TrackScroll(ensurePDFScroll(&a.pdf.searchScroll))
				ui.Watch(activeHitMemo.Get, func(idx, _ int) {
					if hitList != nil && idx >= 0 && idx < len(a.pdf.searchHits) {
						hitList.ScrollTo(idx, 0)
					}
				})
			}
		})
	})
}

func (a *workspace) pdfThumbRail(p palette, railWFn, railHFn func() float32) {
	const (
		itemH   = float32(132)
		itemGap = float32(6)
		stride  = itemH + itemGap
	)
	ts := ensurePDFScroll(&a.pdf.thumbScroll)
	type thumbWindowKey struct {
		start int
		end   int
		count int
		page  int
		doc   string
		dark  bool
		rev   uint64
	}
	winKey := ui.NewMemo(func() thumbWindowKey {
		rev := a.trackPDF()
		a.trackUI()
		count := a.pdf.counts[a.pdf.document]
		railH := railHFn()
		start := max(0, int(ts.Y()/stride)-2)
		visibleCount := max(6, int(railH/stride)+4)
		end := min(count, start+visibleCount)
		return thumbWindowKey{
			start: start,
			end:   end,
			count: count,
			page:  a.pdf.page,
			doc:   a.pdf.document,
			dark:  p.dark && a.settings.PDFNight,
			rev:   rev,
		}
	})
	ui.ScrollView().Key("pdf-thumb-rail").Style(
		s.Width(func() s.Length { return s.Px(railWFn()) }),
		s.Height(func() s.Length { return s.Px(railHFn()) }),
		s.NoShrink(true),
		s.Background(p.surface), s.BorderColor(p.rule), s.Padding(6, 6), s.Gap(itemGap), s.BorderWidth(0, 1, 0, 0),
		trPanelSlideH,
	).TrackScroll(ts).Label("PDF 缩略图").Children(func() {
		ui.Dynamic(func() {
			k := winKey.Get()
			if k.start > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(float32(k.start)*stride-itemGap), s.NoShrink(true))
			}
			for idx := k.start; idx < k.end; idx++ {
				pageIdx := idx
				ref := pageRef{k.doc, pageIdx}
				thumb, ready := a.requestPDF(ref, pdfThumbnail, k.dark, 160)
				active := pageIdx == k.page
				numColor := p.quiet
				if active {
					numColor = p.accent
				}
				ui.ButtonBase().Key(fmt.Sprintf("thumb-%d", pageIdx)).Style(
					s.Width(s.Fill), s.Height(itemH), s.NoShrink(true), s.Padding(4), s.Radius(8),
					s.BorderWidth(1.5),
					hoverPressSurfaceAttrs(p, active, p.canvas, p.rule, p.selectedBg, p.accent),
				).Label(fmt.Sprintf("第 %d 页", pageIdx+1)).OnClick(func() { a.setPDFPage(pageIdx) }).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(3)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Radius(5), s.Overflow(s.Clip), s.Background(p.mediaPaper), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							if ready && thumb.err == nil && thumb.light != nil {
								img := thumb.light
								if k.dark && thumb.night != nil {
									img = thumb.night
								}
								ui.Image(img).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
							} else {
								ui.Textf("%d", pageIdx+1).Style(s.FontSize(12), s.TextColor(p.quiet))
							}
						})
						ui.Textf("%d", pageIdx+1).Style(s.FontSize(10.5), s.FontWeight(600), s.TextColor(numColor), s.SingleLine(true))
					})
				})
			}
			if tail := k.count - k.end; tail > 0 {
				ui.Box().Style(s.Width(s.Fill), s.Height(float32(tail)*stride-itemGap), s.NoShrink(true))
			}
		})
	})
}

func (a *workspace) pdfSheet(p palette, widthFn, heightFn func() float32, ref pageRef, page renderedPDFPage, pending bool) {
	c := ui.Current()
	d := &a.pdf
	d.now = c.Now()
	image := page.light
	paper, marginPaper := p.mediaPaper, p.pdfMargin
	if p.dark && a.settings.PDFNight && page.night != nil {
		image = page.night
		paper, marginPaper = p.pdfNightPaper, p.elevated
	}
	aspect := page.aspectRatio()
	marginAnim := ui.NewAnimated(d.marginRatio(), animLayout)
	ui.Watch(func() float32 {
		a.trackPDF()
		return d.marginRatio()
	}, func(target, _ float32) {
		if a.marginDragging || c.Instant() {
			marginAnim.Jump(target)
		} else {
			marginAnim.Set(target)
		}
	})
	const pad = pdfPaperPadding
	geom := func() (w, h, ratio, baseFit, paperW, paperH, addedW, hPad float32) {
		a.trackPDF()
		w, h = widthFn(), heightFn()
		ratio = marginAnim.Get()
		baseFit = pdfFitWidth(w, h, aspect, ratio)
		paperW = baseFit * max(1, d.zoom)
		paperH = paperW * aspect
		addedW = paperW * ratio
		hPad = max(pad, (w-paperW-addedW)/2)
		return
	}
	_, _, _, initFit, initPaperW, initPaperH, _, _ := geom()
	key := ref.document + ":" + strconv.Itoa(ref.page)
	scroll := ensurePDFScroll(&d.scroll)
	if pending {
		scroll = ensurePDFScroll(&d.displayed.scroll)
	} else {
		d.aspect = aspect
		a.checkShape()
		a.focusPDFSheet(ref, initPaperW, initPaperH)
	}
	bottomPad := float32(70)
	if a.touchUI() && a.mode == pdfMode {
		bottomPad = 92
	}

	ui.Box().Key("pdf-sheet-host").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
		sv := ui.ScrollView().Style(
			s.Overflow(s.ScrollBoth), s.Width(s.Fill), s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				_, _, _, _, _, _, _, hPad := geom()
				return s.Padding(pad, hPad, bottomPad)
			}),
		).Key("pdf-scroll").TrackScroll(scroll).Label("PDF 页面").IgnoreInput(pending)
		if !pending {
			sv.OnPinch(func(ev ui.Pinch) {
				if ev.Scale > 0 {
					w, _, r, bf, pw, ph, aw, hPad := geom()
					sx := ui.Untrack(func() float32 { return scroll.X() })
					sy := ui.Untrack(func() float32 { return scroll.Y() })
					lx := clamp(ev.X+sx-hPad, 0, pw+aw)
					ly := clamp(ev.Y+sy-pad, 0, ph)
					a.zoomPDFAt(ev.Scale, lx, ly, w, pad, bf, r, c.Now())
				}
			}).OnScroll(func(ev ui.ScrollEvent) bool {
				if a.wheelZoomModMatches(ev.Mods) {
					w, _, r, bf, pw, ph, aw, hPad := geom()
					sx := ui.Untrack(func() float32 { return scroll.X() })
					sy := ui.Untrack(func() float32 { return scroll.Y() })
					lx := clamp(ev.X+sx-hPad, 0, pw+aw)
					ly := clamp(ev.Y+sy-pad, 0, ph)
					a.pdf.lastZoomAt = time.Time{}
					a.zoomPDFAt(float32(math.Exp(float64(-ev.DY)/300)), lx, ly, w, pad, bf, r, c.Now())
					return true
				}
				if ev.DX == 0 && ev.DY != 0 {
					panMod := a.wheelPanMod()
					if panMod != wheelModShift && a.wheelPanModMatches(ev.Mods) {
						sx := ui.Untrack(func() float32 { return scroll.X() })
						sy := ui.Untrack(func() float32 { return scroll.Y() })
						scroll.ScrollTo(clamp(sx+ev.DY, 0, scroll.MaxX()), sy)
						return true
					}
					if panMod != wheelModShift && ev.Mods&ui.Shift != 0 {
						sx := ui.Untrack(func() float32 { return scroll.X() })
						sy := ui.Untrack(func() float32 { return scroll.Y() })
						scroll.ScrollTo(sx, clamp(sy+ev.DY, 0, scroll.MaxY()))
						return true
					}
				}
				return false
			})
		}
		sv.Children(func() {
			var sheetEl ui.Element
			sheet := ui.Box().Key(key).Ref(&sheetEl).Style(
				s.NoShrink(true), s.Radius(9), s.Overflow(s.Clip),
				s.Background(paper), s.BorderWidth(1), s.BorderColor(p.rule),
				s.Shadow(s.BoxShadow{X: 0, Y: 6, Blur: 16, Spread: -5, Color: p.shadow}),
				s.Width(func() s.Length {
					_, _, _, _, pw, _, aw, _ := geom()
					return s.Px(pw + aw)
				}),
				s.Height(func() s.Length {
					_, _, _, _, _, ph, _, _ := geom()
					return s.Px(ph)
				}),
				s.Dynamic(func() s.Attr {
					a.trackInk()
					if a.drawing.tool != panTool && a.drawing.tool != lassoTool {
						return s.Cursor(s.CursorCrosshair)
					}
					return s.Of()
				}),
			).Label("PDF 原页与留白").IgnoreInput(pending)

			ui.Effect(func() {
				a.trackInk()
				a.trackPDF()
				a.trackUI()
				if sheetEl.Valid() {
					sheetEl.Repaint()
				}
			})

			if !pending {
				sheet.OnPinch(func(ev ui.Pinch) {
					if ev.Scale > 0 {
						w, _, r, bf, _, _, _, _ := geom()
						a.zoomPDFAt(ev.Scale, ev.X, ev.Y, w, pad, bf, r, c.Now())
					}
				}).OnScroll(func(ev ui.ScrollEvent) bool {
					if a.wheelZoomModMatches(ev.Mods) {
						w, _, r, bf, _, _, _, _ := geom()
						a.pdf.lastZoomAt = time.Time{}
						a.zoomPDFAt(float32(math.Exp(float64(-ev.DY)/300)), ev.X, ev.Y, w, pad, bf, r, c.Now())
						return true
					}
					return false
				}).OnPointer(func(ev ui.PointerEvent) {
					_, _, _, _, pw, ph, _, _ := geom()
					if ev.Kind == ui.PointerPress {
						d.lastZoomAt = time.Time{}
						d.now = c.Now()
						if ev.Button == 0 && a.drawing.tool == panTool && a.reciteMode && a.toggleMaskAt(ref.document, ref.page, ui.Rect{W: pw, H: ph}, ev.X, ev.Y) {
							a.notifyPDF()
							if sheetEl.Valid() {
								sheetEl.Repaint()
							}
							return
						}
					}
					point := inkPoint{X: ev.X / pw, Y: ev.Y / pw, Pressure: ev.Pressure}
					accept := a.drawing.tool != excerptTool || ev.X <= pw
					if a.inkInput(ev, c.Now(), key, point, pw, accept) {
						a.notifyInk()
						if sheetEl.Valid() {
							sheetEl.Repaint()
						}
					}
				})
				if a.drawing.tool == excerptTool && !a.splitDragging && !a.marginDragging {
					// A touch drag selects a region; keep the sheet fixed within the scroll view.
					sheet.Draggable(nil, ui.DraggableOptions{Bounds: &ui.Rect{}, Rigid: true})
				}
			}
			_ = initFit

			sheet.Draw(func(paint *ui.Painter, rect ui.Rect) {
				ph := rect.H
				pw := ph / max(.1, aspect)
				aw := max(0, rect.W-pw)
				original := ui.Rect{X: rect.X, Y: rect.Y, W: pw, H: ph}
				paint.Image(image, original, ui.Cover)
				if aw > 0 {
					gutter := ui.Rect{X: rect.X + pw, Y: rect.Y, W: aw, H: rect.H}
					paint.Fill(gutter, marginPaper, 0)
					paint.Line(gutter.X, gutter.Y, gutter.X, gutter.Y+gutter.H, 1, p.edge)
					if aw >= 56 {
						l := paint.ShapeText("留白批注区", s.FontSize(11), aw-16)
						paint.Text(l, gutter.X+8, gutter.Y+14, p.quiet)
					}
				}
				// Keep the ink render target to the visible portion at high page zoom.
				vp := paint.Visible()
				vis := intersect(rect, vp)
				if !pending {
					a.pdfPenZone(key, vis, rect.X, rect.Y, pw, vp.Y+vp.H)
				}
				a.drawing.drawInk(paint, vis, p, key, rect.X, rect.Y, pw, &a.drawing.pdf)
				a.pdfHighlights(paint, p, original, ref, key)
			})
			if !pending {
				ui.Show(func() bool {
					_, _, r, _, _, _, aw, _ := geom()
					return aw > 0 || (r > 0 && d.marginOpen) || d.marginOpen
				}, func() {
					marginGripW := float32(7)
					if a.touchUI() {
						marginGripW = 20
					}
					hovered := ui.NewSignal(false)
					dragging := ui.NewSignal(false)
					startWinX := float32(0)
					grip := ui.Box().Key("pdf-margin-grip").Style(
						s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Width(marginGripW),
						s.Align(s.Center), s.Justify(s.Center),
						s.Left(func() s.Length {
							_, _, _, _, pw, _, aw, _ := geom()
							return s.Px(min(pw-marginGripW/2, max(0, pw+aw-2-marginGripW)))
						}),
					).Label("拖动调整留白宽度").Role(ui.RoleSeparator).
						Draggable(nil, ui.DraggableOptions{Axis: s.Horizontal, Bounds: &ui.Rect{}, Rigid: true}).
						OnHover(hovered.Set).
						OnPointer(func(ev ui.PointerEvent) {
							if ev.Pointer == ui.PointerPen && a.drawing.tool != panTool {
								return
							}
							_, _, _, _, pw, _, _, _ := geom()
							switch ev.Kind {
							case ui.PointerPress:
								if ev.Button != 0 {
									return
								}
								a.marginDragging, a.marginStart = true, d.margin
								startWinX = ev.Window.X
								dragging.Set(true)
							case ui.PointerMove:
								if !a.marginDragging {
									return
								}
								d.margin = clamp(a.marginStart-(ev.Window.X-startWinX)/max(120, pw), .18, .85)
								a.notifyPDF()
							case ui.PointerRelease, ui.PointerCancel:
								if !a.marginDragging {
									return
								}
								a.marginDragging = false
								dragging.Set(false)
								if ev.Kind == ui.PointerCancel {
									d.margin = a.marginStart
								} else {
									next := a.settings
									next.PDFMargin = d.margin
									next.PDFMarginOpen = true
									a.saveSettings(next)
								}
								a.notifyPDF()
							}
						})
					grip.Children(func() {
						ui.Show(func() bool {
							return a.touchUI() || dragging.Get() || hovered.Get()
						}, func() {
							ui.Box().Key("pdf-margin-grip-pill").Style(
								s.Width(3.5), s.Height(36), s.Radius(2),
								s.Background(func() s.Color {
									if dragging.Get() {
										return p.accent
									}
									if hovered.Get() {
										return p.secondary
									}
									return p.border
								}),
								s.Dynamic(func() s.Attr {
									if dragging.Get() {
										return s.Scale(1.35)
									}
									if hovered.Get() {
										return s.Scale(1.15)
									}
									return s.Scale(1)
								}),
								ui.Animate(&ui.Transition{Animation: animControl, Colors: true, Pose: true}),
							)
						})
					})
				})
			}
		})
		ui.Dynamic(func() {
			a.trackUI()
			a.trackPDF()
			w := widthFn()
			if a.mode == pdfMode || (a.mode == splitMode && a.settings.LayoutMode() == notebook.LayoutOutline) {
				a.inkDock(p, pdfMode, w)
			} else if !pending && w > 235 && a.touchUI() {
				hint := "手指导航 · 触控笔书写"
				if !a.stylusDrawsOnPDF() {
					hint = "手指导航 · 触控笔选择"
				}
				ui.Row().Style(s.Position(s.Absolute), s.Bottom(16), s.Left(16), s.Height(26), s.Padding(0, 10, 0, 10), s.Align(s.Center), s.Radius(13), s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.rule)).Children(func() {
					ui.Text(hint).Style(s.FontSize(11), s.TextColor(p.quiet), s.SingleLine(true))
				})
			}
		})
		if pending {
			ui.Row().Key("pdf-loading").Style(s.Position(s.Absolute), s.Top(8), s.Left(0), s.Right(0), s.Align(s.Center), s.Justify(s.Center), s.ZIndex(3), trFloatingBarStatic).IgnoreInput(true).Children(func() {
				ui.Row().Style(s.Padding(6, 12), s.Radius(12), s.Gap(6), s.Align(s.Center), s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.rule), s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.shadowSoft})).Children(func() {
					ui.Spinner().Style(s.Width(13), s.Height(13), s.TextColor(p.secondary))
					ui.Textf("正在加载第 %d 页…", d.page+1).Style(s.TextColor(p.secondary), s.FontSize(12))
				})
			})
		} else {
			ui.Dynamic(func() {
				a.trackUI()
				a.trackPDF()
				if a.pdfHighlightNoteID == "" {
					return
				}
				hlNote, ok := a.tree.notes[a.pdfHighlightNoteID]
				if !ok || !noteHasPageHighlight(hlNote, ref.page+1) {
					return
				}
				clearH := float32(26)
				if a.touchUI() {
					clearH = 34
				}
				ui.ButtonBase().Key("pdf-clear-hl").Style(
					s.Position(s.Absolute), s.Top(10), s.Right(14), s.Height(clearH), s.Padding(0, 10), s.Radius(99), s.Align(s.Center), s.Gap(5),
					s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.tintBorder),
					s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.shadowSoft}),
					s.Hover(s.Background(p.tint)),
					s.Pressed(s.Background(p.pressed)),
					trFloatingBarStatic,
				).Label("清除高亮定位").FocusRingColor(p.accent).
					OnClick(func() {
						a.pdfHighlightNoteID = ""
						d.focusedHighlightNoteID = ""
						a.notifyPDF()
					}).Children(func() {
					ui.Box().Style(s.Width(6.5), s.Height(6.5), s.Radius(99), s.Background(p.accent), s.NoShrink(true))
					ui.Text(noteTitle(hlNote)).Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(150))
					ui.Icon(icClose).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
				})
			})
		}
	})
}

func (a *workspace) focusPDFSheet(ref pageRef, paperW, paperH float32) {
	c := a.uiCtx
	instant := c == nil || c.Instant()
	d := &a.pdf
	sc := ensurePDFScroll(&d.scroll)
	scrollTo := func(tx, ty float32) {
		hasMax := ui.Untrack(func() bool { return sc.MaxX() > 0 || sc.MaxY() > 0 })
		if !instant && hasMax {
			sc.ScrollTo(tx, ty, animCamera)
		} else {
			sc.ScrollTo(tx, ty)
		}
	}
	if a.pdfHighlightNoteID == "" {
		d.focusedHighlightNoteID = ""
		d.highlightSelectedAt = ""
	} else {
		if d.focusedHighlightNoteID == a.pdfHighlightNoteID && a.selected != d.highlightSelectedAt && a.selected != a.pdfHighlightNoteID {
			// User switched to a different note on the canvas/outline; clear stale PDF highlight.
			a.pdfHighlightNoteID = ""
			d.focusedHighlightNoteID = ""
			d.highlightSelectedAt = ""
		} else if d.focusedHighlightNoteID == a.pdfHighlightNoteID && a.selected == a.pdfHighlightNoteID {
			d.highlightSelectedAt = a.selected
		} else if d.focusedHighlightNoteID != a.pdfHighlightNoteID {
			d.focusedHighlightNoteID = a.pdfHighlightNoteID
			d.highlightSelectedAt = a.selected
			if hlNote, ok := a.tree.notes[a.pdfHighlightNoteID]; ok {
				unit := ui.Rect{W: paperW, H: paperH}
				for _, hr := range hlNote.HighlightRects {
					if hr.Page == ref.page+1 {
						if r, valid := a.mapHighlightRect(hr, unit, ref.document); valid {
							scrollTo(max(0, r.X-32), max(0, r.Y-48))
							break
						}
					}
				}
			}
		}
	}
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

func (a *workspace) pdfHighlights(paint *ui.Painter, p palette, original ui.Rect, ref pageRef, key string) {
	amber := p.reciteMask
	if a.reciteMode {
		pageNo := ref.page + 1
		for _, n := range a.tree.book.Notes {
			for mi, mr := range n.MaskRects {
				if mr.Page != pageNo {
					continue
				}
				r, valid := a.mapHighlightRect(mr, original, ref.document)
				if !valid {
					continue
				}
				maskKey := fmt.Sprintf("%s:%d:%d", n.ID, mr.Page, mi)
				revealed := a.revealedMasks[maskKey]
				prog, active := a.maskFades.progress(maskKey, paint.Now(), animFade.Duration)
				if active {
					paint.RepaintNext()
				}
				fillAlpha := float32(1)
				if revealed {
					fillAlpha = 1 + (0.12-1)*prog
				} else if active {
					fillAlpha = 0.12 + (1-0.12)*prog
				}
				if revealed && !active {
					paint.Fill(r, amber.Alpha(.12), 4)
					paint.StrokePath(rectPath(r).Dash(0, 4, 3), 1.25, amber.Alpha(.7))
				} else if !revealed && !active {
					paint.Fill(r, amber, 4)
					paint.StrokePath(rectPath(r), 1.25, amber.Alpha(.9))
					if r.W >= 54 && r.H >= 18 {
						l := paint.ShapeText("点击揭晓", s.FontSize(10), max(0, r.W-12))
						paint.Text(l, r.X+6, r.Y+4, p.onAccent)
					}
				} else {
					paint.Fill(r, amber.Alpha(fillAlpha), 4)
					t := (fillAlpha - 0.12) / (1 - 0.12)
					borderAlpha := float32(0.7) + (0.9-0.7)*t
					if revealed {
						paint.StrokePath(rectPath(r).Dash(0, 4, 3), 1.25, amber.Alpha(borderAlpha))
					} else {
						paint.StrokePath(rectPath(r), 1.25, amber.Alpha(borderAlpha))
					}
					if r.W >= 54 && r.H >= 18 && t > 0.05 {
						l := paint.ShapeText("点击揭晓", s.FontSize(10), max(0, r.W-12))
						paint.Text(l, r.X+6, r.Y+4, p.onAccent.Alpha(t))
					}
				}
			}
		}
	}
	if a.pdfHighlightNoteID != "" {
		if hlNote, ok := a.tree.notes[a.pdfHighlightNoteID]; ok {
			pageNo := ref.page + 1
			hlColor := p.accent
			if hlNote.Color != nil {
				if ct := cardThemeFor(p, hlNote); ct.tinted {
					hlColor = ct.accent
				}
			}
			for _, hr := range hlNote.HighlightRects {
				if hr.Page != pageNo {
					continue
				}
				if r, valid := a.mapHighlightRect(hr, original, ref.document); valid {
					paint.Fill(r, hlColor.Alpha(.20), 4)
					paint.StrokePath(rectPath(r), 1.75, hlColor.Alpha(.88))
				}
			}
			if !a.reciteMode {
				for _, mr := range hlNote.MaskRects {
					if mr.Page != pageNo {
						continue
					}
					if r, valid := a.mapHighlightRect(mr, original, ref.document); valid {
						paint.Fill(r, amber.Alpha(.24), 3)
						paint.StrokePath(rectPath(r).Dash(0, 4, 3), 1.5, amber.Alpha(.88))
					}
				}
			}
		}
	}
	g := a.drawing.gesture
	if g.tool == excerptTool && g.key == key {
		hr := a.regionFromPoints(inkBounds(g.stroke.Points))
		r := ui.Rect{
			X: original.X + hr.X*original.W,
			Y: original.Y + hr.Y*original.H,
			W: hr.W * original.W,
			H: hr.H * original.H,
		}
		paint.Fill(r, p.accent.Alpha(.18), 3)
		paint.StrokePath(rectPath(r).Dash(0, 5, 4), 1.5, p.accent)
	}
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
	if rect.W < .012 || rect.H < .008 || a.store == nil || a.bookID == "" || a.busy {
		return
	}
	bookID := a.bookID
	docID := a.pdf.document
	pageIdx := a.pdf.page
	var docTitle string
	if doc, ok := a.activePDFDocument(); ok {
		docTitle = doc.Title
	}
	parentID := a.selected
	if parentID == a.tree.root {
		parentID = ""
	}
	if parentID == "" && a.scope != "" && a.scope != a.tree.root {
		parentID = a.scope
	}

	ref := pageRef{docID, pageIdx}
	var raster *image.RGBA
	if pg, ok := a.pdf.cache[ref]; ok && pg.raster != nil {
		raster = pg.raster
	} else if a.pdf.displayed.ref == ref && a.pdf.displayed.page.raster != nil {
		raster = a.pdf.displayed.page.raster
	}

	run := func() (notebook.Library, string, error) {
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
	finish := func(lib notebook.Library, newID string, err error) {
		if err != nil {
			a.showError(err)
			a.notify()
			return
		}
		a.setLibrary(lib, bookID)
		a.invalidateSearch()
		if parentID != "" {
			if a.expanded == nil {
				a.expanded = map[string]bool{}
			}
			a.expanded[parentID] = true
		}
		a.setNoteAt(newID, nil, false)
		a.focusSelected = true
		a.pdfHighlightNoteID = newID
		hapticSuccess()
		if a.mode == pdfMode {
			a.showActionMessage("已摘录为笔记卡片", "分屏查看", func() {
				a.setMode(splitMode)
				a.focusSelected = true
				a.notify()
			})
		} else {
			a.showMessage("已摘录为笔记卡片", false)
		}
		a.notifyAll()
	}
	if a.hasUI() {
		a.work(func() func() {
			lib, newID, err := run()
			return func() { finish(lib, newID, err) }
		})
		return
	}
	lib, newID, err := run()
	finish(lib, newID, err)
}
