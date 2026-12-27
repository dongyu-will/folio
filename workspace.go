package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"log"
	"maps"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type screen uint8

const (
	browse screen = iota
	detail
	libraryScreen
)

type editorMode uint8

type exitIntent uint8

const (
	exitNone exitIntent = iota
	exitCloseWindow
	exitQuitApp
)

const (
	editNone editorMode = iota
	editNote
	editNewChild
)

type workspace struct {
	store              *notebook.Store
	win                *mygo.Window
	books              []notebook.BookSummary
	loadedBooks        map[string]notebook.Book
	tree               noteTree
	settings           notebook.Settings
	preferencesOpen    bool
	commandPaletteOpen bool
	activeOverlayDepth int
	storageBytes       int64

	bookID, scope, selected, query string
	bookChoice                     string
	bookLoadGen                    uint64
	loadBookFn                     func(string) (notebook.Book, error)
	activeTrail                    []string
	page                           screen
	editMode                       editorMode
	editReturnPage                 screen
	draftTitle, draftBody          string
	origTitle, origBody            string
	draftColorSet, origColorSet    bool
	draftColor, origColor          int
	draftTags, origTags            string
	draftTagQuery                  string
	draftParent, origParent        string
	draftLinks, origLinks          []string
	discardPrompt                  bool
	pendingExit                    exitIntent
	pendingCloseDetail             bool
	settingsLoadFailed             bool
	restoreInFlight                atomic.Bool
	docEditedSet                   bool
	docEditedVal                   bool
	closeWindowFn                  func()
	quitAppFn                      func()
	preview                        string
	previewZoom                    float32
	figraPreview                   string
	focusSearch                    bool
	filterColorSet                 bool
	filterColor                    int
	filterTag                      string
	filterHasImage                 bool
	filterHasPage                  bool
	filterPopoverOpen              bool
	reciteMode                     bool
	revealRev                      uint64
	revealedMasks                  map[string]bool
	revealedNotes                  map[string]bool
	reciteCache                    reciteProgressCache
	media                          mediaViewState
	mediaDims                      map[string]image.Point
	mediaDimsRev                   uint64
	layoutCache                    mindmapLayoutCache
	minimapBuilds                  uint64
	cardActionBarMounts            uint64
	lassoMenuMounts                uint64
	graphMounts                    uint64
	outlineViewMounts              uint64
	measureCache                   map[cardMeasureKey]cardMeasure
	measureCacheByRef              map[string][]cardMeasureKey
	measureCacheTreeID             uint64
	measureCacheResetRev           uint64
	measureCacheHasDocs            bool
	secTitleCache                  map[secTitleKey]func(*ui.Painter, float32, float32, style.Color)
	secTitleCacheGen               uint64
	outlineCache                   outlineRowCache
	branchCache                    branchStateCache
	cardMenuOpen                   bool
	lastCardClickID                string
	lastCardClickTrail             []string
	lastCardClickAt                time.Time

	cachedQuery      string
	cachedFilterSig  string
	cachedQueryReady bool
	cachedHits       []string
	cachedHitSet     map[string]bool
	cachedSearchGen  uint64

	readerScroll           *ui.ScrollState
	outlineScroll          *ui.ScrollState
	settingsScroll         *ui.ScrollState
	settingsStorageReq     int
	settingsStorageHandled int
	settingsBookReq        int
	settingsBookHandled    int
	settingsUpdateReq      int
	settingsUpdateHandled  int

	uiCtx                                          *ui.Context
	rev                                            *ui.Signal[uint64]
	canvasRev                                      *ui.Signal[uint64]
	pdfRev                                         *ui.Signal[uint64]
	inkRev                                         *ui.Signal[uint64]
	sigBookChoice                                  *ui.Signal[string]
	sigQuery                                       *ui.Signal[string]
	sigFilterPopover                               *ui.Signal[bool]
	sigDraftTitle                                  *ui.Signal[string]
	sigDraftBody                                   *ui.Signal[string]
	sigDraftTagList                                *ui.Signal[[]string]
	sigDraftTagQuery                               *ui.Signal[string]
	sigPDFTOC                                      *ui.Signal[bool]
	sigPDFJump                                     *ui.Signal[string]
	sigPDFSearch                                   *ui.Signal[string]
	sigShortcuts                                   map[string]*ui.Signal[ui.KeyShortcut]
	shortcutRev                                    uint64
	expanded                                       map[string]bool
	expandedRev                                    uint64
	scale, panX, panY                              float32
	lastZoomX, lastZoomY                           float32
	lastZoomAt                                     time.Time
	recenter, focusSelected, canvasReady           bool
	canvasPointer                                  canvasPointer
	drawing                                        drawingState
	drawingWrites                                  drawingWriter
	pdf                                            pdfState
	pdfDensity                                     float32
	mode                                           workspaceMode
	splitRatioH, splitRatioV, marginStart          float32
	splitDragging, marginDragging, minimapDragging bool
	canvasWidth, canvasHeight                      float32
	lastViewW                                      float32
	lastViewWide, lastViewSidebar                  bool
	sidebarHiddenForSplit                          bool
	forceTouchUI                                   bool

	pdfHighlightNoteID string
	pdfTOCOpen         bool

	androidInk          androidInk
	androidFramePending atomic.Bool
	androidFrameReadyFn func()

	busy bool

	importMu              sync.Mutex
	postUI                func(func())
	downloadsPending      bool
	downloadsPolling      bool
	importPaths           []queuedImport
	importingPath         string
	importCancel          context.CancelFunc
	importCanceled        bool
	importBatchActive     bool
	importBatchTotal      int
	importBatchDone       int
	importBatchFailed     int
	importBatchBooks      int
	importBatchFirstErr   error
	takeDownloadFn        func(context.Context) (*pendingAndroidDownload, error)
	importFileFn          func(string, func(notebook.ImportResult)) (notebook.ImportResult, error)
	openImportDialogFn    func(mygo.OpenDialogOptions) ([]string, error)
	saveBackupDialogFn    func(string, string) (string, error)
	openBackupDialogFn    func(mygo.OpenDialogOptions) ([]string, error)
	messageBackupDialogFn func(mygo.MessageOptions) (mygo.MessageResult, error)
	writeClipboardFn      func(string)
	onSearchSubtitle      func(id string)
	onParentCandidates    func(noteID string)
	onLinkCandidates      func(excludeID string)
	renderPDFFn           func(ctx context.Context, path string, page, maxSide int, background bool) (renderedPDFPage, error)
	searchPDFFn           func(ctx context.Context, docPath, query string, maxHits int) ([]pdfSearchHit, bool, error)

	updateMu                    sync.Mutex
	update                      updateUIState
	updateBannerDismissed       bool
	updateCancel                context.CancelFunc
	updateDownloadGen           uint64
	updateCanceledGen           uint64
	autoCheckRunning            bool
	checkUpdateFn               func(context.Context) (*updateInfo, error)
	installUpdateFn             func(context.Context, *updateInfo, func(downloaded, total int64)) (updateInstallResult, error)
	relaunchFn                  func()
	checkPendingAndroidUpdateFn func() (*updateInfo, bool)
	canInstallAndroidAPKFn      func(context.Context) (bool, error)
	androidPermCheckActive      atomic.Bool
	isOnlineFn                  func() bool

	message          string
	messageError     bool
	messagePending   bool
	messageUntil     time.Time
	toastActionLabel string
	toastActionFn    func()
	toastGen         uint64

	camAnim          cameraSpring
	previewDir       int8
	outlineFocusID   string
	outlineFocusRev  uint64
	appMenu          *appMenuRefs
	appMenuState     appMenuState
	appMenuStateInit bool
	taskProgress     taskProgressState
	toastShakeRun    uint64
	discardShakeRun  uint64
	pdfPageShakeRun  uint64
	maskFades        fadeTracker

	pdfPageSaveMu    sync.Mutex
	pdfPageSaveTimer *time.Timer
	pendingPDFSave   struct {
		bookID string
		docID  string
		page   int
	}
	splitSaveMu      sync.Mutex
	pendingSplitSave struct {
		valid    bool
		vertical bool
		ratio    float32
	}
}

var nextTreeID atomic.Uint64

type noteTree struct {
	id        uint64
	book      notebook.Book
	root      string
	notes     map[string]notebook.Note
	kids      map[string][]string
	parent    map[string]string
	backlinks map[string][]string
	search    map[string]string
	order     []string
}

func buildTree(book notebook.Book) noteTree {
	tree := noteTree{
		id:        nextTreeID.Add(1),
		book:      book,
		notes:     map[string]notebook.Note{},
		kids:      map[string][]string{},
		parent:    map[string]string{},
		backlinks: map[string][]string{},
		search:    map[string]string{},
	}
	for _, n := range book.Notes {
		tree.notes[n.ID] = n
		tree.kids[n.ID] = n.Children
		tree.search[n.ID] = buildSearchText(n)
	}
	tree.notes[""] = notebook.Note{Title: book.Title}
	tree.kids[""] = book.Roots
	if len(book.Roots) == 1 {
		n := tree.notes[book.Roots[0]]
		if len(n.Children) > 0 {
			tree.root = n.ID
			if strings.TrimSpace(n.Title) == "" {
				n.Title = book.Title
				tree.notes[n.ID] = n
			}
			tree.kids[n.ID] = slices.Clone(n.Children)
		}
	} else if len(book.Roots) > 1 {
		n := tree.notes[book.Roots[0]]
		if (n.Title == book.Title || book.SourceTitle != "" && n.Title == book.SourceTitle) && len(n.Children) > 0 {
			tree.root = n.ID
			n.Title = book.Title
			tree.notes[n.ID] = n
			tree.kids[n.ID] = append(slices.Clone(n.Children), book.Roots[1:]...)
		}
	}
	seen := map[string]bool{tree.root: true}
	type entry struct{ id, parent string }
	stack := []entry{}
	push := func(id string) {
		for _, child := range slices.Backward(tree.kids[id]) {
			if _, exists := tree.notes[child]; exists {
				stack = append(stack, entry{child, id})
			}
		}
	}
	push(tree.root)
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !seen[n.id] {
			seen[n.id] = true
			tree.parent[n.id] = n.parent
			tree.order = append(tree.order, n.id)
			push(n.id)
		}
	}
	indexedSources := make(map[string]bool, len(tree.order)+1)
	addBacklinks := func(srcID string) {
		if srcID == "" || indexedSources[srcID] {
			return
		}
		indexedSources[srcID] = true
		src, ok := tree.notes[srcID]
		if !ok || len(src.Links) == 0 {
			return
		}
		var seenTargets map[string]bool
		for _, targetID := range src.Links {
			if targetID == "" || targetID == srcID {
				continue
			}
			if _, exists := tree.notes[targetID]; !exists {
				continue
			}
			if seenTargets == nil {
				seenTargets = make(map[string]bool, len(src.Links))
			}
			if seenTargets[targetID] {
				continue
			}
			seenTargets[targetID] = true
			tree.backlinks[targetID] = append(tree.backlinks[targetID], srcID)
		}
	}
	if tree.root != "" {
		addBacklinks(tree.root)
	}
	for _, id := range tree.order {
		addBacklinks(id)
	}
	for _, n := range book.Notes {
		addBacklinks(n.ID)
	}
	return tree
}

func (t noteTree) outgoingLinks(id string) []string {
	if id == "" {
		return nil
	}
	n, ok := t.notes[id]
	if !ok || len(n.Links) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(n.Links))
	var out []string
	for _, targetID := range n.Links {
		if targetID == "" || targetID == id || seen[targetID] {
			continue
		}
		if _, exists := t.notes[targetID]; !exists {
			continue
		}
		seen[targetID] = true
		out = append(out, targetID)
	}
	return out
}

func (t noteTree) incomingLinks(id string) []string {
	if id == "" {
		return nil
	}
	return t.backlinks[id]
}

func (t noteTree) totalLinkCount(id string) int {
	if id == "" {
		return 0
	}
	n, ok := t.notes[id]
	in := t.backlinks[id]
	if (!ok || len(n.Links) == 0) && len(in) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(n.Links)+len(in))
	if ok {
		for _, targetID := range n.Links {
			if targetID != "" && targetID != id {
				if _, exists := t.notes[targetID]; exists {
					seen[targetID] = struct{}{}
				}
			}
		}
	}
	for _, srcID := range in {
		if srcID != "" && srcID != id {
			seen[srcID] = struct{}{}
		}
	}
	return len(seen)
}

func buildSearchText(n notebook.Note) string {
	var b strings.Builder
	b.WriteString(n.Title)
	b.WriteByte(' ')
	b.WriteString(n.Body)
	b.WriteByte(' ')
	b.WriteString(n.Excerpt)
	for _, blk := range n.Blocks {
		if txt := blockPlainText(blk); txt != "" {
			b.WriteByte(' ')
			b.WriteString(txt)
		}
	}
	for _, tag := range n.Tags {
		if tag != "" {
			b.WriteByte(' ')
			b.WriteString(tag)
		}
	}
	return strings.ToLower(b.String())
}

func (a *workspace) searchResultSubtitle(id, query string) string {
	return a.searchResultSubtitleWords(id, strings.Fields(strings.ToLower(query)))
}

func (a *workspace) searchResultSubtitleWords(id string, words []string) string {
	if a.onSearchSubtitle != nil {
		a.onSearchSubtitle(id)
	}
	n := a.tree.notes[id]
	title := strings.TrimSpace(n.Title)
	formatPreview := func(line string) string {
		runes := []rune(line)
		if len(runes) > 40 {
			return string(runes[:40]) + "…"
		}
		return line
	}
	parentFallback := func() string {
		if pid := a.tree.parent[id]; pid != "" {
			if pNote, ok := a.tree.notes[pid]; ok && pNote.ID != a.tree.root {
				return noteTitle(pNote)
			}
		}
		return ""
	}
	normalize := func(src string) string {
		if strings.TrimSpace(src) == "" {
			return ""
		}
		line := strings.Join(strings.Fields(src), " ")
		if line == "" || line == title {
			return ""
		}
		return line
	}

	if len(words) == 0 {
		if pf := parentFallback(); pf != "" {
			return pf
		}
		if line := normalize(n.Body); line != "" {
			return formatPreview(line)
		}
		if line := normalize(n.Excerpt); line != "" {
			return formatPreview(line)
		}
		for _, blk := range n.Blocks {
			if line := normalize(blockPlainText(blk)); line != "" {
				return formatPreview(line)
			}
		}
		return ""
	}

	firstLine := ""
	checkSrc := func(src string) (string, bool) {
		line := normalize(src)
		if line == "" {
			return "", false
		}
		if firstLine == "" {
			firstLine = line
		}
		low := strings.ToLower(line)
		for _, w := range words {
			if w == "" {
				continue
			}
			before, _, ok := strings.Cut(low, w)
			if !ok {
				continue
			}
			runes := []rune(line)
			if len(runes) > 42 {
				runeIdx := min(len([]rune(before)), len(runes))
				start := max(0, runeIdx-10)
				end := min(len(runes), start+40)
				snippet := string(runes[start:end])
				if start > 0 {
					snippet = "…" + snippet
				}
				if end < len(runes) {
					snippet += "…"
				}
				return snippet, true
			}
			return line, true
		}
		return "", false
	}

	if s, ok := checkSrc(n.Body); ok {
		return s
	}
	if s, ok := checkSrc(n.Excerpt); ok {
		return s
	}
	for _, blk := range n.Blocks {
		if s, ok := checkSrc(blockPlainText(blk)); ok {
			return s
		}
	}
	if pf := parentFallback(); pf != "" {
		return pf
	}
	if firstLine != "" {
		return formatPreview(firstLine)
	}
	return ""
}

func (t noteTree) trail(id string) []string {
	path := []string{id}
	for id != t.root {
		p, ok := t.parent[id]
		if !ok {
			break
		}
		path = append(path, p)
		id = p
	}
	slices.Reverse(path)
	return path
}

func (t noteTree) validTrail(path []string, target string) bool {
	if len(path) == 0 || path[0] != t.root || path[len(path)-1] != target {
		return false
	}
	for i := 1; i < len(path); i++ {
		if _, ok := t.notes[path[i]]; !ok {
			return false
		}
		if !slices.Contains(t.kids[path[i-1]], path[i]) {
			return false
		}
	}
	return true
}

func (t noteTree) resolveTrail(path []string, target string) []string {
	if len(path) > 0 && path[0] != t.root {
		if _, ok := t.notes[path[0]]; ok {
			if prefix := t.trail(path[0]); len(prefix) > 0 {
				full := make([]string, 0, len(prefix)-1+len(path))
				full = append(full, prefix[:len(prefix)-1]...)
				full = append(full, path...)
				path = full
			}
		}
	}
	if t.validTrail(path, target) {
		return slices.Clone(path)
	}
	return t.trail(target)
}

func (a *workspace) editing() bool { return a.editMode != editNone }

func (a *workspace) currentTrail() []string {
	if a.tree.validTrail(a.activeTrail, a.selected) {
		return a.activeTrail
	}
	return a.tree.trail(a.selected)
}

func noteTitle(n notebook.Note) string {
	if n.Title != "" {
		return n.Title
	}
	s, _, _ := strings.Cut(strings.TrimSpace(noteText(n)), "\n")
	if s == "" {
		return "未命名笔记"
	}
	runes := []rune(s)
	if len(runes) > 40 {
		return string(runes[:40]) + "…"
	}
	return s
}

func noteText(n notebook.Note) string {
	if n.Body != "" {
		return n.Body
	}
	return n.Excerpt
}

func noteHasImage(n notebook.Note) bool {
	if n.Clip != "" {
		return true
	}
	for _, b := range n.Blocks {
		if b.Image != "" {
			return true
		}
	}
	return false
}

// noteCardText returns the readable multi-line body to display inline on cards.
// When a clean PDF excerpt clip image is present, omit raw PDF OCR excerpt text
// just like MarginNote and the note detail reader do.
func noteCardText(n notebook.Note) string {
	var text string
	if n.Clip != "" {
		text = strings.TrimSpace(n.Body)
	} else {
		text = strings.TrimSpace(noteText(n))
	}
	if text == "" {
		return ""
	}
	title := strings.TrimSpace(n.Title)
	if title != "" && text == title {
		return ""
	}
	return cleanCardBody(text)
}

// cleanCardBody normalizes line breaks so blank spacer lines never produce orphaned "..." lines on cards.
func cleanCardBody(s string) string {
	if s == "" {
		return ""
	}
	if !strings.ContainsRune(s, '\r') {
		clean := true
		prevBlank := true
		start := 0
		for start <= len(s) {
			end := strings.IndexByte(s[start:], '\n')
			var ln string
			if end < 0 {
				ln = s[start:]
				start = len(s) + 1
			} else {
				ln = s[start : start+end]
				start += end + 1
			}
			if len(ln) > 0 && (ln[len(ln)-1] == ' ' || ln[len(ln)-1] == '\t') {
				clean = false
				break
			}
			if strings.TrimSpace(ln) == "" {
				if prevBlank {
					clean = false
					break
				}
				prevBlank = true
			} else {
				prevBlank = false
			}
		}
		if clean && !prevBlank {
			return s
		}
	}
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	prevBlank := false
	for _, ln := range lines {
		trimmed := strings.TrimRight(ln, " \t")
		if strings.TrimSpace(trimmed) == "" {
			if len(out) > 0 && !prevBlank {
				out = append(out, "")
				prevBlank = true
			}
			continue
		}
		out = append(out, trimmed)
		prevBlank = false
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func noteCardImages(n notebook.Note) []string {
	var refs []string
	if n.Clip != "" {
		refs = append(refs, n.Clip)
	}
	for _, b := range n.Blocks {
		if b.Image != "" && !slices.Contains(refs, b.Image) {
			refs = append(refs, b.Image)
		}
	}
	return refs
}

func hasNoteContent(n notebook.Note) bool {
	return noteText(n) != "" || n.Clip != "" || len(n.Blocks) > 0 || n.PendingMedia
}

func blockPlainText(blk notebook.ContentBlock) string {
	if s := strings.TrimSpace(blk.Text); s != "" {
		return s
	}
	if len(blk.Spans) == 0 {
		return ""
	}
	var b strings.Builder
	for _, sp := range blk.Spans {
		b.WriteString(sp.Text)
	}
	return strings.TrimSpace(b.String())
}

func (a *workspace) touchUI() bool {
	return runtime.GOOS == "android" || runtime.GOOS == "ios" || a.forceTouchUI
}

func (a *workspace) enterSplitMode() {
	a.mode = splitMode
	if a.lastViewW > 0 && a.lastViewW < 1160 && !a.settings.SidebarCollapsed {
		a.sidebarHiddenForSplit = true
	}
}

func (a *workspace) jumpToNotePDF(n notebook.Note) {
	if n.Page == nil || *n.Page <= 0 {
		return
	}
	docs := a.tree.book.Documents
	if len(docs) == 0 {
		a.showMessage("当前笔记本未附带 PDF 原文", false)
		return
	}
	targetDoc := a.pdf.document
	if n.BookMD5 != "" || n.BookTitle != "" {
		for _, d := range docs {
			if (n.BookMD5 != "" && d.ID == n.BookMD5) || (n.BookTitle != "" && d.Title == n.BookTitle) {
				targetDoc = d.ID
				break
			}
		}
	}
	if targetDoc == "" || !slices.ContainsFunc(docs, func(d notebook.Document) bool { return d.ID == targetDoc }) {
		targetDoc = docs[0].ID
	}
	if a.pdf.document != targetDoc {
		a.setPDFDocument(targetDoc)
	}
	a.setPDFPage(int(*n.Page) - 1)
	a.pdfHighlightNoteID = n.ID
	a.setPDFTOC(false)
	if a.mode == canvasMode {
		a.enterSplitMode()
		a.recenter = true
	}
	a.cardMenuOpen = false
	a.page = browse
	a.notify()
	a.notifyPDF()
}

func formatNoteTime(unixSec int64) string {
	if unixSec <= 0 {
		return ""
	}
	return time.Unix(unixSec, 0).Local().Format("2006-01-02 15:04")
}

func (a *workspace) invalidateSearch() {
	a.cachedQueryReady = false
	a.cachedFilterSig = ""
	a.cachedHits = nil
	a.cachedHitSet = nil
	a.cachedSearchGen++
}

func (a *workspace) hasActiveFilter() bool {
	return a.filterColorSet || a.filterTag != "" || a.filterHasImage || a.filterHasPage
}

func (a *workspace) hasActiveLookup() bool {
	return strings.TrimSpace(a.query) != "" || a.hasActiveFilter()
}

func (a *workspace) clearLookup() {
	a.query = ""
	if a.sigQuery != nil {
		a.sigQuery.Set("")
	}
	a.clearFilters()
}

func (a *workspace) activeFilterCount() int {
	n := 0
	if a.filterColorSet {
		n++
	}
	if a.filterTag != "" {
		n++
	}
	if a.filterHasImage {
		n++
	}
	if a.filterHasPage {
		n++
	}
	return n
}

func (a *workspace) clearFilters() {
	a.filterColorSet, a.filterColor = false, 0
	a.filterTag = ""
	a.filterHasImage, a.filterHasPage = false, false
	a.filterPopoverOpen = false
	a.invalidateSearch()
}

func (a *workspace) filterSignature() string {
	return fmt.Sprintf("%v:%d|%s|%v|%v", a.filterColorSet, a.filterColor, a.filterTag, a.filterHasImage, a.filterHasPage)
}

func (a *workspace) bookUsedColors() []int {
	seen := make(map[int]bool)
	var colors []int
	for _, id := range a.tree.order {
		n := a.tree.notes[id]
		if n.Color != nil && *n.Color >= 0 && *n.Color < 16 && !seen[*n.Color] {
			seen[*n.Color] = true
			colors = append(colors, *n.Color)
		}
	}
	slices.Sort(colors)
	return colors
}

func (a *workspace) bookUsedTags() []string {
	seen := make(map[string]bool)
	var tags []string
	for _, id := range a.tree.order {
		for _, raw := range a.tree.notes[id].Tags {
			tag := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "#"))
			if tag != "" && !seen[tag] {
				seen[tag] = true
				tags = append(tags, tag)
			}
		}
	}
	slices.Sort(tags)
	return tags
}

func (a *workspace) noteMatchesFilter(n notebook.Note) bool {
	if a.filterColorSet && (n.Color == nil || *n.Color != a.filterColor) {
		return false
	}
	if a.filterTag != "" {
		found := false
		for _, raw := range n.Tags {
			tag := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "#"))
			if tag == a.filterTag {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if a.filterHasImage && !noteHasImage(n) {
		return false
	}
	if a.filterHasPage && (n.Page == nil || *n.Page <= 0) {
		return false
	}
	return true
}

func (a *workspace) searchNotes() []string {
	return a.searchNotesFor(a.query)
}

func (a *workspace) searchNotesFor(query string) []string {
	sig := a.filterSignature()
	if a.cachedQueryReady && a.cachedQuery == query && a.cachedFilterSig == sig {
		return a.cachedHits
	}
	words := strings.Fields(strings.ToLower(query))
	filtering := a.hasActiveFilter()
	var ids []string
	for _, id := range a.tree.order {
		if filtering && !a.noteMatchesFilter(a.tree.notes[id]) {
			continue
		}
		if len(words) > 0 {
			text := a.tree.search[id]
			matches := true
			for _, word := range words {
				if !strings.Contains(text, word) {
					matches = false
					break
				}
			}
			if !matches {
				continue
			}
		}
		ids = append(ids, id)
	}
	a.cachedQuery = query
	a.cachedFilterSig = sig
	a.cachedHits = ids
	a.cachedHitSet = nil
	a.cachedSearchGen++
	a.cachedQueryReady = true
	return ids
}

func (a *workspace) searchMatchSet() (active bool, hits []string, hitSet map[string]bool, gen uint64) {
	if !a.hasActiveLookup() {
		return false, nil, nil, a.cachedSearchGen
	}
	hits = a.searchNotes()
	if a.cachedHitSet == nil {
		a.cachedHitSet = make(map[string]bool, len(hits))
		for _, id := range hits {
			a.cachedHitSet[id] = true
		}
	}
	return true, hits, a.cachedHitSet, a.cachedSearchGen
}

func (a *workspace) isLookupMatch(id string) bool {
	active, _, hitSet, _ := a.searchMatchSet()
	return active && hitSet[id]
}

func (a *workspace) focusMatchNote(id string) {
	if a.editing() {
		return
	}
	if _, ok := a.tree.notes[id]; !ok {
		return
	}
	a.cardMenuOpen = false
	trail := a.tree.trail(id)
	a.ensureExpanded(trail)
	for i := 0; i < len(trail)-1; i++ {
		a.setExpanded(trail[i], true)
	}
	if a.scope != "" && !slices.Contains(trail, a.scope) {
		a.scope = ""
	}
	a.setNoteAt(id, trail, false)
	a.focusSelected = true
	a.outlineFocusID = id
	a.outlineFocusRev++
	a.notify()
	a.notifyCanvas()
}

func (a *workspace) stepLookupMatch(delta int) {
	if a.editing() {
		return
	}
	active, hits, _, _ := a.searchMatchSet()
	if !active || len(hits) == 0 {
		return
	}
	idx := slices.Index(hits, a.selected)
	var next int
	if idx < 0 {
		if delta < 0 {
			next = len(hits) - 1
		} else {
			next = 0
		}
	} else {
		next = (idx + delta) % len(hits)
		if next < 0 {
			next += len(hits)
		}
	}
	a.focusMatchNote(hits[next])
}

func (a *workspace) queryTerms() []string {
	if a.sigQuery == nil {
		return nil
	}
	return strings.Fields(a.sigQuery.Get())
}

func (a *workspace) newSearchHighlight(p palette) *ui.TextHighlight {
	return &ui.TextHighlight{
		Terms: a.queryTerms,
		Color: p.searchHit,
	}
}

func (a *workspace) openFigraPreview(dsl string) {
	a.figraPreview = dsl
	a.notify()
}

func (a *workspace) closeFigraPreview() {
	if a.figraPreview == "" {
		return
	}
	a.figraPreview = ""
	a.notify()
}

func (a *workspace) resolveBookIndex(preferred string) int {
	if preferred == "" {
		preferred = a.bookID
	}
	i := slices.IndexFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == preferred })
	if i < 0 {
		if preferredTopic := notebook.BookTopicID(preferred); preferredTopic != "" {
			i = slices.IndexFunc(a.books, func(b notebook.BookSummary) bool { return notebook.BookTopicID(b.ID) == preferredTopic })
		}
	}
	if i < 0 && len(a.books) > 0 {
		i = 0
	}
	return i
}

func (a *workspace) clearActiveBook() {
	a.bookLoadGen++
	a.bookID, a.bookChoice, a.scope, a.selected, a.query = "", "", "", "", ""
	a.activeTrail = nil
	a.clearMediaCache()
	a.clearActiveMediaDims()
	a.cardMenuOpen = false
	a.pdfHighlightNoteID = ""
	a.pdfTOCOpen = false
	a.preview = ""
	a.figraPreview = ""
	a.tree = noteTree{}
	a.invalidateReciteCache()
	a.loadDrawing("")
	a.resetPDF(nil)
	a.page = browse
}

func (a *workspace) setActiveBook(book notebook.Book) {
	a.bookLoadGen++
	a.bookChoice = book.ID
	a.tree = buildTree(book)
	a.invalidateReciteCache()
	if a.bookID != book.ID {
		prevSelected := a.selected
		prevTrail := a.activeTrail
		sameTopic := notebook.BookTopicID(a.bookID) != "" && notebook.BookTopicID(a.bookID) == notebook.BookTopicID(book.ID)
		a.bookID = book.ID
		a.canvasReady = false
		a.resetExpanded()
		a.clearMediaCache()
		a.clearActiveMediaDims()
		a.cardMenuOpen = false
		a.pdfHighlightNoteID = ""
		a.pdfTOCOpen = false
		a.preview = ""
		a.figraPreview = ""
		if a.outlineScroll != nil {
			a.outlineScroll.ScrollTo(0, 0)
		}
		if !sameTopic {
			a.loadDrawing(book.ID)
		}
		a.resetPDF(book.Documents)
		if sameTopic && prevSelected != "" {
			if _, ok := a.tree.notes[prevSelected]; ok {
				if a.tree.validTrail(prevTrail, prevSelected) {
					a.setNoteWithTrail(prevSelected, prevTrail)
				} else {
					a.setNote(prevSelected)
				}
				return
			}
		}
		a.clearFilters()
		a.reciteMode, a.revealedMasks, a.revealedNotes = false, nil, nil
		a.revealRev++
		a.scope, a.query, a.scale = "", "", 0
		a.page = browse
		a.setNote(a.firstNote())
		if a.store != nil && !a.settingsLoadFailed && a.settings.LastBookID != book.ID && !slices.ContainsFunc(book.Notes, func(n notebook.Note) bool { return n.PendingMedia }) {
			a.settings.LastBookID = book.ID
			if err := a.store.SaveSettings(a.settings); err != nil {
				log.Printf("folio warning: save lastBookId %q: %v", book.ID, err)
			}
		}
	}
}

func (a *workspace) setStartupLibrary(startup notebook.StartupLibrary) {
	a.bookLoadGen++
	a.books = startup.Books
	a.loadedBooks = nil
	a.invalidateSearch()
	if startup.Active == nil {
		a.clearActiveBook()
		return
	}
	a.setActiveBook(*startup.Active)
}

func (a *workspace) setLibrary(library notebook.Library, preferred string) {
	a.bookLoadGen++
	a.books = notebook.BookSummaries(library.Books)
	if (a.store == nil || !a.store.HasPersistedIndex()) && len(library.Books) > 0 {
		loaded := make(map[string]notebook.Book, len(library.Books))
		for _, b := range library.Books {
			loaded[b.ID] = b
		}
		a.loadedBooks = loaded
	} else {
		a.loadedBooks = nil
	}
	a.invalidateSearch()
	i := a.resolveBookIndex(preferred)
	if i < 0 {
		a.clearActiveBook()
		return
	}
	a.setActiveBook(library.Books[i])
}

func (a *workspace) loadBookFromStore(store *notebook.Store, targetID string, loadFn func(string) (notebook.Book, error)) (notebook.Book, error) {
	if loadFn != nil {
		return loadFn(targetID)
	}
	return store.Book(targetID)
}

func (a *workspace) selectBook(preferred string) bool {
	return a.selectBookWithCallback(preferred, nil)
}

func (a *workspace) selectBookWithCallback(preferred string, onLoaded func()) bool {
	if preferred == "" {
		return false
	}
	i := slices.IndexFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == preferred })
	if i < 0 {
		if preferredTopic := notebook.BookTopicID(preferred); preferredTopic != "" {
			i = slices.IndexFunc(a.books, func(b notebook.BookSummary) bool { return notebook.BookTopicID(b.ID) == preferredTopic })
		}
	}
	if i < 0 {
		return false
	}
	targetID := a.books[i].ID
	if targetID == a.bookID {
		a.bookLoadGen++
		a.bookChoice = targetID
		if onLoaded != nil {
			onLoaded()
		}
		return true
	}
	if a.store == nil {
		cached, found := a.loadedBooks[targetID]
		if !found {
			return false
		}
		a.invalidateSearch()
		a.setActiveBook(cached)
		if onLoaded != nil {
			onLoaded()
		}
		return true
	}
	applyLoaded := func(loaded notebook.Book, err error) bool {
		if err != nil {
			if a.loadedBooks != nil && !errors.Is(err, notebook.ErrStoreIntegrity) && !errors.Is(err, os.ErrNotExist) {
				if cached, found := a.loadedBooks[targetID]; found {
					loaded = cached
					err = nil
				}
			}
		}
		if err != nil {
			a.bookChoice = a.bookID
			a.showError(err)
			return false
		}
		if idx := slices.IndexFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == targetID }); idx >= 0 {
			a.books[idx] = loaded.Summary()
		}
		a.invalidateSearch()
		a.setActiveBook(loaded)
		if onLoaded != nil {
			onLoaded()
		}
		return true
	}
	if a.hasUI() {
		a.bookChoice = targetID
		a.bookLoadGen++
		gen := a.bookLoadGen
		store := a.store
		loadFn := a.loadBookFn
		go func() {
			a.flushPendingPDFPageSave()
			loaded, err := a.loadBookFromStore(store, targetID, loadFn)
			a.updateUI(func() {
				if a.bookLoadGen != gen || a.editing() {
					return
				}
				if !slices.ContainsFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == targetID }) {
					a.bookChoice = a.bookID
					return
				}
				applyLoaded(loaded, err)
			})
		}()
		return true
	}
	a.flushPendingPDFPageSave()
	loaded, err := a.loadBookFromStore(a.store, targetID, a.loadBookFn)
	return applyLoaded(loaded, err)
}

func (a *workspace) replaceBook(book notebook.Book) {
	summary := book.Summary()
	if i := slices.IndexFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == book.ID }); i >= 0 {
		a.books[i] = summary
	} else {
		a.books = append(a.books, summary)
	}
	if a.store == nil && a.loadedBooks != nil {
		a.loadedBooks[book.ID] = book
	}
	a.invalidateSearch()
	if a.bookID == "" {
		a.setActiveBook(book)
		return
	}
	if a.bookID == book.ID {
		a.bookChoice = book.ID
		a.tree = buildTree(book)
		a.invalidateReciteCache()
	}
}

type librarySnapshot struct {
	books       []notebook.BookSummary
	loadedBooks map[string]notebook.Book
	active      *notebook.Book
	bookID      string
}

func (a *workspace) snapshotLibrary() librarySnapshot {
	snap := librarySnapshot{
		books:       slices.Clone(a.books),
		loadedBooks: maps.Clone(a.loadedBooks),
		bookID:      a.bookID,
	}
	if a.bookID != "" {
		active := a.tree.book
		snap.active = &active
	}
	return snap
}

func (a *workspace) firstNote() string {
	for _, id := range a.tree.order {
		if hasNoteContent(a.tree.notes[id]) && (a.scope == "" || slices.Contains(a.tree.trail(id), a.scope)) {
			return id
		}
	}
	if a.scope != "" {
		return a.scope
	}
	return a.tree.root
}

func (a *workspace) toggleReciteMode() {
	a.reciteMode = !a.reciteMode
	if !a.reciteMode {
		a.revealedMasks = nil
		a.revealedNotes = nil
		a.invalidateReciteCache()
	}
	a.revealRev++
	hapticSelection()
	a.notifyAll()
}

func (a *workspace) setMaskRevealed(key string, revealed bool) {
	if a.revealedMasks == nil {
		a.revealedMasks = make(map[string]bool)
	}
	changed := false
	if revealed {
		changed = !a.revealedMasks[key]
		a.revealedMasks[key] = true
	} else {
		changed = a.revealedMasks[key]
		delete(a.revealedMasks, key)
	}
	if changed {
		a.revealRev++
		if a.reciteCache.ready {
			if a.reciteCache.key == a.currentReciteScopeKey() {
				if _, ok := a.reciteCache.masks[key]; ok {
					if revealed {
						a.reciteCache.revealed++
					} else {
						a.reciteCache.revealed--
					}
				}
			} else {
				a.invalidateReciteCache()
			}
		}
	}
}

func (a *workspace) setNoteRevealed(id string, revealed bool) {
	if a.revealedNotes == nil {
		a.revealedNotes = make(map[string]bool)
	}
	changed := false
	if revealed {
		changed = !a.revealedNotes[id]
		a.revealedNotes[id] = true
	} else {
		changed = a.revealedNotes[id]
		delete(a.revealedNotes, id)
	}
	if changed {
		a.revealRev++
		if a.reciteCache.ready {
			if a.reciteCache.key == a.currentReciteScopeKey() {
				if _, ok := a.reciteCache.notes[id]; ok {
					if revealed {
						a.reciteCache.revealed++
					} else {
						a.reciteCache.revealed--
					}
				}
			} else {
				a.invalidateReciteCache()
			}
		}
	}
}

func isNoteMaskable(n notebook.Note) bool {
	return n.ID != "" && (noteCardText(n) != "" || noteHasImage(n))
}

func (a *workspace) reciteScopeNotes() []notebook.Note {
	if a.scope == "" || a.mode == pdfMode {
		return a.tree.book.Notes
	}
	if _, ok := a.tree.notes[a.scope]; !ok {
		return a.tree.book.Notes
	}
	seen := make(map[string]bool, 32)
	out := make([]notebook.Note, 0, 32)
	var walk func(id string)
	walk = func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		if n, ok := a.tree.notes[id]; ok {
			out = append(out, n)
		}
		for _, cid := range a.tree.kids[id] {
			walk(cid)
		}
	}
	walk(a.scope)
	return out
}

func (a *workspace) bookHasImages() bool {
	for _, id := range a.tree.order {
		if noteHasImage(a.tree.notes[id]) {
			return true
		}
	}
	return false
}

func (a *workspace) bookHasPages() bool {
	for _, id := range a.tree.order {
		if n := a.tree.notes[id]; n.Page != nil && *n.Page > 0 {
			return true
		}
	}
	return false
}

func (a *workspace) scopedNoteCount() int {
	if a.scope == "" || a.mode == pdfMode {
		return len(a.tree.order)
	}
	if _, ok := a.tree.notes[a.scope]; !ok {
		return len(a.tree.order)
	}
	seen := make(map[string]bool, 32)
	var walk func(id string)
	walk = func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		for _, cid := range a.tree.kids[id] {
			walk(cid)
		}
	}
	walk(a.scope)
	return max(0, len(seen)-1)
}

func (a *workspace) noteMatchesPDFDoc(n notebook.Note, docID string) bool {
	docs := a.tree.book.Documents
	if docID == "" || len(docs) <= 1 || (n.BookMD5 == "" && n.BookTitle == "") {
		return true
	}
	for _, d := range docs {
		if (n.BookMD5 != "" && d.ID == n.BookMD5) || (n.BookTitle != "" && d.Title == n.BookTitle) {
			return d.ID == docID
		}
	}
	// Keep imported notes with unmatched source MD5 aligned with jumpToNotePDF's fallback doc.
	return docID == docs[0].ID
}

type reciteProgressKey struct {
	treeID    uint64
	scope     string
	mode      workspaceMode
	pdfDoc    string
	revealRev uint64
}

type reciteScopeKey struct {
	treeID uint64
	scope  string
	mode   workspaceMode
	pdfDoc string
}

type reciteProgressCache struct {
	ready    bool
	key      reciteScopeKey
	notes    map[string]struct{}
	masks    map[string]struct{}
	revealed int
	total    int
}

func (a *workspace) invalidateReciteCache() {
	a.reciteCache = reciteProgressCache{}
}

func (a *workspace) currentReciteScopeKey() reciteScopeKey {
	pdfDoc := ""
	if a.mode != canvasMode {
		pdfDoc = a.pdf.document
	}
	return reciteScopeKey{
		treeID: a.tree.id,
		scope:  a.scope,
		mode:   a.mode,
		pdfDoc: pdfDoc,
	}
}

func (a *workspace) reciteProgress() (revealed, total int) {
	key := a.currentReciteScopeKey()
	if a.reciteCache.ready && a.reciteCache.key == key {
		return a.reciteCache.revealed, a.reciteCache.total
	}
	includeNotes := a.mode != pdfMode
	includeMasks := a.mode != canvasMode
	scopeNotes := a.reciteScopeNotes()
	var notes map[string]struct{}
	if includeNotes {
		notes = make(map[string]struct{}, len(scopeNotes))
	}
	var masks map[string]struct{}
	if includeMasks {
		masks = make(map[string]struct{})
	}
	for _, n := range scopeNotes {
		if includeNotes && isNoteMaskable(n) {
			if _, dup := notes[n.ID]; !dup {
				notes[n.ID] = struct{}{}
				total++
				if a.revealedNotes[n.ID] {
					revealed++
				}
			}
		}
		if includeMasks && a.noteMatchesPDFDoc(n, key.pdfDoc) {
			for mi, mr := range n.MaskRects {
				if mr.Page <= 0 {
					continue
				}
				mk := fmt.Sprintf("%s:%d:%d", n.ID, mr.Page, mi)
				if _, dup := masks[mk]; !dup {
					masks[mk] = struct{}{}
					total++
					if len(a.revealedMasks) > 0 && a.revealedMasks[mk] {
						revealed++
					}
				}
			}
		}
	}
	a.reciteCache = reciteProgressCache{
		ready:    true,
		key:      key,
		notes:    notes,
		masks:    masks,
		revealed: revealed,
		total:    total,
	}
	return revealed, total
}

func (a *workspace) resetReciteProgress() {
	includeNotes := a.mode != pdfMode
	includeMasks := a.mode != canvasMode
	key := a.currentReciteScopeKey()
	scoped := a.scope != "" && a.mode != pdfMode
	if scoped {
		_, scoped = a.tree.notes[a.scope]
	}
	if a.reciteCache.ready && a.reciteCache.key == key {
		if !scoped && (len(a.tree.book.Documents) <= 1 || !includeMasks) {
			if includeNotes {
				a.revealedNotes = nil
			}
			if includeMasks {
				a.revealedMasks = nil
			}
		} else {
			if includeNotes && len(a.revealedNotes) > 0 {
				for id := range a.reciteCache.notes {
					delete(a.revealedNotes, id)
				}
			}
			if includeMasks && len(a.revealedMasks) > 0 {
				for mk := range a.reciteCache.masks {
					delete(a.revealedMasks, mk)
				}
			}
		}
		a.reciteCache.revealed = 0
	} else {
		if !scoped && (len(a.tree.book.Documents) <= 1 || !includeMasks) {
			if includeNotes {
				a.revealedNotes = nil
			}
			if includeMasks {
				a.revealedMasks = nil
			}
		} else {
			for _, n := range a.reciteScopeNotes() {
				if includeNotes && len(a.revealedNotes) > 0 {
					delete(a.revealedNotes, n.ID)
				}
				if includeMasks && len(a.revealedMasks) > 0 && a.noteMatchesPDFDoc(n, key.pdfDoc) {
					for mi, mr := range n.MaskRects {
						if mr.Page <= 0 {
							continue
						}
						delete(a.revealedMasks, fmt.Sprintf("%s:%d:%d", n.ID, mr.Page, mi))
					}
				}
			}
		}
		a.invalidateReciteCache()
	}
	a.revealRev++
	hapticSelection()
	a.notifyAll()
}

func (a *workspace) revealAllRecite() {
	includeNotes := a.mode != pdfMode
	includeMasks := a.mode != canvasMode
	if includeNotes && a.revealedNotes == nil {
		a.revealedNotes = make(map[string]bool)
	}
	if includeMasks && a.revealedMasks == nil {
		a.revealedMasks = make(map[string]bool)
	}
	key := a.currentReciteScopeKey()
	if a.reciteCache.ready && a.reciteCache.key == key {
		if includeNotes {
			for id := range a.reciteCache.notes {
				a.revealedNotes[id] = true
			}
		}
		if includeMasks {
			for mk := range a.reciteCache.masks {
				a.revealedMasks[mk] = true
			}
		}
		a.reciteCache.revealed = a.reciteCache.total
	} else {
		for _, n := range a.reciteScopeNotes() {
			if includeNotes && isNoteMaskable(n) {
				a.revealedNotes[n.ID] = true
			}
			if includeMasks && a.noteMatchesPDFDoc(n, key.pdfDoc) {
				for mi, mr := range n.MaskRects {
					if mr.Page <= 0 {
						continue
					}
					key := fmt.Sprintf("%s:%d:%d", n.ID, mr.Page, mi)
					a.revealedMasks[key] = true
				}
			}
		}
		a.invalidateReciteCache()
	}
	a.revealRev++
	hapticSelection()
	a.notifyAll()
}

func (a *workspace) setNote(id string) {
	a.setNoteWithTrail(id, nil)
}

func (a *workspace) setNoteWithTrail(id string, trail []string) {
	a.setNoteAt(id, trail, true)
}

func (a *workspace) setNoteAt(id string, trail []string, recenter bool) {
	_, ok := a.tree.notes[id]
	if !ok {
		return
	}
	a.selected = id
	if recenter {
		a.recenter = true
	}
	a.activeTrail = a.tree.resolveTrail(trail, id)
	if a.readerScroll != nil {
		a.readerScroll.ScrollTo(0, 0)
	}
}

func (a *workspace) openNote(id string) {
	a.openNoteWithTrail(id, nil)
}

func (a *workspace) openNoteWithTrail(id string, trail []string) {
	if a.editing() {
		return
	}
	a.cardMenuOpen = false
	useTrail := a.tree.resolveTrail(trail, id)
	if a.scope != "" && !slices.Contains(useTrail, a.scope) {
		a.scope = ""
	}
	a.setNoteWithTrail(id, useTrail)
	a.focusSelected = true
	a.page = detail
	a.notify()
}

func noteCopyText(n notebook.Note) string {
	title := strings.TrimSpace(n.Title)
	text := noteText(n)
	if n.Clip != "" {
		text = n.Body
	}
	var parts []string
	if n.Clip == "" && n.Body != "" {
		if ex := strings.TrimSpace(n.Excerpt); ex != "" && ex != strings.TrimSpace(n.Body) {
			parts = append(parts, ex)
		}
	}
	useBlocks := n.BlocksCoverBody(text)
	if !useBlocks {
		if t := strings.TrimSpace(text); t != "" {
			parts = append(parts, t)
		}
	} else {
		for _, blk := range n.Blocks {
			if blk.Image != "" {
				continue
			}
			if bt := blockPlainText(blk); bt != "" {
				parts = append(parts, bt)
			}
		}
	}
	if len(parts) == 0 && len(n.Blocks) > 0 {
		for _, blk := range n.Blocks {
			if blk.Image != "" {
				continue
			}
			if bt := blockPlainText(blk); bt != "" {
				parts = append(parts, bt)
			}
		}
	}
	body := strings.Join(parts, "\n\n")
	switch {
	case title != "" && body != "" && body != title:
		return title + "\n\n" + body
	case body != "":
		return body
	default:
		return title
	}
}

func (a *workspace) copyText(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if a.writeClipboardFn != nil {
		a.writeClipboardFn(text)
	} else if mygo.App.IsReady() {
		mygo.Clipboard.WriteText(text)
	}
	a.showMessage("已复制到剪贴板", false)
	a.notify()
}

func (a *workspace) revealNoteInWorkspace(id string) {
	if a.editing() {
		return
	}
	if _, ok := a.tree.notes[id]; !ok {
		return
	}
	a.cardMenuOpen = false
	trail := a.tree.trail(id)
	a.ensureExpanded(trail)
	for i := 0; i < len(trail)-1; i++ {
		a.setExpanded(trail[i], true)
	}
	if a.scope != "" && !slices.Contains(trail, a.scope) {
		a.scope = ""
	}
	if a.mode == pdfMode {
		a.enterSplitMode()
	}
	a.page = browse
	a.setNoteAt(id, trail, true)
	a.focusSelected = true
	a.outlineFocusID = id
	a.outlineFocusRev++
	a.notify()
}

func (a *workspace) openChildNote(id string) {
	if a.editing() {
		return
	}
	a.cardMenuOpen = false
	cur := a.currentTrail()
	var nextTrail []string
	if !slices.Contains(cur, id) && slices.Contains(a.tree.kids[a.selected], id) {
		nextTrail = append(slices.Clone(cur), id)
	}
	if a.scope != "" {
		check := nextTrail
		if len(check) == 0 {
			check = a.tree.trail(id)
		}
		if !slices.Contains(check, a.scope) {
			a.scope = ""
		}
	}
	a.setNoteWithTrail(id, nextTrail)
	a.focusSelected = true
	a.page = detail
	a.notify()
}

func (a *workspace) showMessage(text string, failed bool) {
	a.toastGen++
	a.message, a.messageError, a.messagePending = text, failed, false
	a.toastActionLabel, a.toastActionFn = "", nil
	if failed {
		a.messageUntil = time.Time{}
		a.toastShakeRun++
	} else {
		a.messageUntil = time.Now().Add(4 * time.Second)
	}
}

func (a *workspace) showActionMessage(text, actionLabel string, actionFn func()) {
	a.toastGen++
	a.message, a.messageError, a.messagePending = text, false, false
	a.toastActionLabel, a.toastActionFn = actionLabel, actionFn
	a.messageUntil = time.Now().Add(5 * time.Second)
}

func (a *workspace) dismissMessage() {
	a.toastGen++
	a.message, a.messageError, a.messagePending = "", false, false
	a.toastActionLabel, a.toastActionFn = "", nil
	a.messageUntil = time.Time{}
}

func (a *workspace) showProgress(text string) {
	a.showProgressAction(text, "", nil)
}

func (a *workspace) showProgressAction(text, actionLabel string, actionFn func()) {
	a.toastGen++
	a.message, a.messageError, a.messagePending = text, false, true
	a.toastActionLabel, a.toastActionFn = actionLabel, actionFn
	a.messageUntil = time.Time{}
}

func (a *workspace) clearPendingMessage() {
	if !a.messagePending {
		return
	}
	a.dismissMessage()
}

func (a *workspace) showError(err error) {
	a.showMessage(friendlyError(err), true)
}

func (a *workspace) showErrorAction(text, actionLabel string, actionFn func()) {
	a.toastGen++
	a.message, a.messageError, a.messagePending = text, true, false
	a.toastActionLabel, a.toastActionFn = actionLabel, actionFn
	a.messageUntil = time.Time{}
	a.toastShakeRun++
}

func (a *workspace) setWindow(win *mygo.Window) {
	a.importMu.Lock()
	a.win = win
	a.importMu.Unlock()
}

func (a *workspace) window() *mygo.Window {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	return a.win
}

func (a *workspace) focusWindow() {
	win := a.window()
	if win == nil || win.IsDestroyed() {
		return
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
	mygo.App.Focus()
}

func (a *workspace) hasUI() bool {
	a.importMu.Lock()
	defer a.importMu.Unlock()
	return a.win != nil || a.postUI != nil
}

func (a *workspace) ensureReactive() {
	a.uiCtx = ui.Current()
	if a.readerScroll == nil {
		a.readerScroll = ui.NewScrollState()
	}
	if a.outlineScroll == nil {
		a.outlineScroll = ui.NewScrollState()
	}
	if a.settingsScroll == nil {
		a.settingsScroll = ui.NewScrollState()
	}
	if a.pdf.scroll == nil {
		a.pdf.scroll = ui.NewScrollState()
	}
	if a.pdf.thumbScroll == nil {
		a.pdf.thumbScroll = ui.NewScrollState()
	}
	if a.pdf.searchScroll == nil {
		a.pdf.searchScroll = ui.NewScrollState()
	}
	if a.rev != nil {
		return
	}
	a.rev = ui.NewSignal(uint64(0))
	a.canvasRev = ui.NewSignal(uint64(0))
	a.pdfRev = ui.NewSignal(uint64(0))
	a.inkRev = ui.NewSignal(uint64(0))

	bindStr := func(cur string, get func() string, set func(string)) *ui.Signal[string] {
		sig := ui.NewSignal(cur)
		ui.Watch(sig.Get, func(v, _ string) {
			if get() != v {
				set(v)
				a.bumpRev()
			}
		})
		return sig
	}
	bindBool := func(cur bool, get func() bool, set func(bool)) *ui.Signal[bool] {
		sig := ui.NewSignal(cur)
		ui.Watch(sig.Get, func(v, _ bool) {
			if get() != v {
				set(v)
				a.bumpRev()
			}
		})
		return sig
	}

	a.sigBookChoice = bindStr(a.bookChoice, func() string { return a.bookChoice }, func(v string) {
		a.bookChoice = v
		if !a.editing() && v != a.bookID {
			a.selectBook(v)
		}
	})
	a.sigQuery = bindStr(a.query, func() string { return a.query }, func(v string) { a.query = v })
	a.sigFilterPopover = bindBool(a.filterPopoverOpen, func() bool { return a.filterPopoverOpen }, func(v bool) { a.filterPopoverOpen = v })
	a.sigDraftTitle = ui.NewSignal(a.draftTitle)
	ui.Watch(a.sigDraftTitle.Get, func(v, _ string) {
		if a.draftTitle != v {
			a.draftTitle = v
			if a.messageError && a.message == "请先填写标题或正文" && a.canSaveEditor() {
				a.dismissMessage()
			}
			a.syncDocumentEdited()
			a.bumpRev()
		}
	})
	a.sigDraftBody = ui.NewSignal(a.draftBody)
	ui.Watch(a.sigDraftBody.Get, func(v, _ string) {
		if a.draftBody != v {
			a.draftBody = v
			if a.messageError && a.message == "请先填写标题或正文" && a.canSaveEditor() {
				a.dismissMessage()
			}
			a.syncDocumentEdited()
			a.bumpRev()
		}
	})
	a.sigDraftTagList = ui.NewSignalFunc(parseTagsInput(a.draftTags), func(x, y []string) bool { return slices.Equal(x, y) })
	ui.WatchFunc(a.sigDraftTagList.Get, func(tags, _ []string) {
		joined := formatTagsInput(tags)
		if a.draftTags != joined {
			a.draftTags = joined
			a.syncDocumentEdited()
			a.bumpRev()
		}
	}, func(x, y []string) bool { return slices.Equal(x, y) })
	a.sigDraftTagQuery = ui.NewSignal(a.draftTagQuery)
	ui.Watch(a.sigDraftTagQuery.Get, func(v, prev string) {
		a.draftTagQuery = v
		a.syncDocumentEdited()
		if (strings.TrimSpace(prev) == "") != (strings.TrimSpace(v) == "") {
			a.bumpRev()
		}
	})
	a.sigPDFTOC = bindBool(a.pdfTOCOpen, func() bool { return a.pdfTOCOpen }, func(v bool) { a.pdfTOCOpen = v })
	a.sigPDFJump = bindStr(a.pdf.jumpPageText, func() string { return a.pdf.jumpPageText }, func(v string) { a.pdf.jumpPageText = v })
	a.sigPDFSearch = bindStr(a.pdf.searchQuery, func() string { return a.pdf.searchQuery }, func(v string) { a.pdf.searchQuery = v })
	a.sigShortcuts = make(map[string]*ui.Signal[ui.KeyShortcut], len(shortcutCatalog))
	for _, spec := range shortcutCatalog {
		id := spec.ID
		sig := ui.NewSignal(a.shortcutFor(id))
		ui.Watch(sig.Get, func(ks, _ ui.KeyShortcut) {
			if a.shortcutFor(id) != ks {
				a.setCustomShortcut(id, ks)
			}
		})
		a.sigShortcuts[id] = sig
	}
}

func (a *workspace) syncSignals() {
	if a.rev == nil {
		return
	}
	syncStr := func(sig *ui.Signal[string], v string) {
		if sig != nil && sig.Peek() != v {
			sig.Set(v)
		}
	}
	syncBool := func(sig *ui.Signal[bool], v bool) {
		if sig != nil && sig.Peek() != v {
			sig.Set(v)
		}
	}
	syncStr(a.sigBookChoice, a.bookChoice)
	syncStr(a.sigQuery, a.query)
	syncBool(a.sigFilterPopover, a.filterPopoverOpen)
	syncStr(a.sigDraftTitle, a.draftTitle)
	syncStr(a.sigDraftBody, a.draftBody)
	if a.sigDraftTagList != nil {
		parsed := parseTagsInput(a.draftTags)
		if !slices.Equal(a.sigDraftTagList.Peek(), parsed) {
			a.sigDraftTagList.Set(parsed)
		}
	}
	syncStr(a.sigDraftTagQuery, a.draftTagQuery)
	syncBool(a.sigPDFTOC, a.pdfTOCOpen)
	syncStr(a.sigPDFJump, a.pdf.jumpPageText)
	syncStr(a.sigPDFSearch, a.pdf.searchQuery)
	for _, spec := range shortcutCatalog {
		if sig := a.sigShortcuts[spec.ID]; sig != nil {
			want := a.shortcutFor(spec.ID)
			if sig.Peek() != want {
				sig.Set(want)
			}
		}
	}
}

func (a *workspace) bumpRev() {
	if a.rev != nil {
		a.rev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (a *workspace) notify() {
	a.syncDocumentEdited()
	a.syncAppMenu()
	if a.rev == nil {
		return
	}
	a.syncSignals()
	a.bumpRev()
}

func (a *workspace) syncDocumentEdited() {
	win := a.window()
	if win == nil {
		return
	}
	dirty := a.editing() && a.editorDirty()
	if !a.docEditedSet || a.docEditedVal != dirty {
		a.docEditedSet = true
		a.docEditedVal = dirty
		win.SetDocumentEdited(dirty)
	}
}

func (a *workspace) clearPendingSaves() {
	a.pdfPageSaveMu.Lock()
	if a.pdfPageSaveTimer != nil {
		a.pdfPageSaveTimer.Stop()
		a.pdfPageSaveTimer = nil
	}
	a.pendingPDFSave = struct {
		bookID string
		docID  string
		page   int
	}{}
	a.pdfPageSaveMu.Unlock()
	a.splitSaveMu.Lock()
	a.pendingSplitSave = struct {
		valid    bool
		vertical bool
		ratio    float32
	}{}
	a.splitSaveMu.Unlock()
}

// flushBackgroundWrites flushes background-safe pending writes without touching UI state or MyGo signals.
func (a *workspace) flushBackgroundWrites() error {
	if a.restoreInFlight.Load() {
		return nil
	}
	if a.window() != nil {
		release := mygo.Power.KeepRunning("正在保存手写与阅读进度")
		defer release()
	}
	if a.store == nil {
		return nil
	}
	if err := a.drawingWrites.flush(a.store); err != nil {
		log.Print(err)
		return err
	}
	return nil
}

func (a *workspace) flushPendingWrites() error {
	if a.restoreInFlight.Load() {
		return nil
	}
	a.flushPendingPDFPageSave()
	a.flushPendingSplitSave()
	return a.flushBackgroundWrites()
}

func (a *workspace) handleExit(force bool, intent exitIntent) bool {
	if force {
		_ = a.flushPendingWrites()
		return false
	}
	if a.editing() && a.editorDirty() {
		if !a.discardPrompt {
			a.pendingExit = intent
			a.discardPrompt = true
			a.discardShakeRun++
			a.focusWindow()
			a.notify()
			return true
		}
		a.editMode = editNone
		a.editReturnPage = browse
		a.draftTagQuery = ""
		a.discardPrompt = false
		a.pendingExit = exitNone
		a.syncDocumentEdited()
	} else {
		a.pendingExit = exitNone
	}
	_ = a.flushPendingWrites()
	return false
}

func (a *workspace) handleWindowClose(quitting bool) bool {
	return a.handleExit(quitting, exitCloseWindow)
}

func (a *workspace) handleBeforeQuit(sessionEnding bool) bool {
	return a.handleExit(sessionEnding, exitQuitApp)
}

func (a *workspace) continueEditing() {
	a.discardPrompt = false
	a.pendingExit = exitNone
	a.pendingCloseDetail = false
	a.notify()
}

func (a *workspace) confirmDiscardEdit() {
	intent := a.pendingExit
	closeDetail := a.pendingCloseDetail
	wasNew := a.editMode == editNewChild
	returnPage := a.editReturnPage
	a.editMode = editNone
	a.editReturnPage = browse
	a.draftTagQuery = ""
	a.discardPrompt = false
	a.pendingExit = exitNone
	a.pendingCloseDetail = false
	a.syncDocumentEdited()
	if intent != exitNone {
		_ = a.flushPendingWrites()
		a.notify()
		switch intent {
		case exitCloseWindow:
			if a.closeWindowFn != nil {
				a.closeWindowFn()
			} else if win := a.window(); win != nil {
				win.Close()
			}
		case exitQuitApp:
			if a.quitAppFn != nil {
				a.quitAppFn()
			} else {
				mygo.App.Quit()
			}
		}
		return
	}
	if closeDetail || a.selected == "" {
		a.page = browse
	} else if wasNew && returnPage != detail {
		a.page = returnPage
	}
	a.flushImports()
	a.notify()
}

func (a *workspace) notifyCanvas() {
	if a.canvasRev != nil {
		a.canvasRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (a *workspace) notifyPDF() {
	if a.pdfRev != nil {
		a.pdfRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (a *workspace) notifyInk() {
	if a.inkRev != nil {
		a.inkRev.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (a *workspace) notifyAll() {
	a.notify()
	a.notifyCanvas()
	a.notifyPDF()
	a.notifyInk()
}

func (a *workspace) trackUI() uint64 {
	if a.rev != nil {
		return a.rev.Get()
	}
	return 0
}

func (a *workspace) trackCanvas() uint64 {
	if a.canvasRev != nil {
		return a.canvasRev.Get()
	}
	return 0
}

func (a *workspace) trackPDF() uint64 {
	if a.pdfRev != nil {
		return a.pdfRev.Get()
	}
	return 0
}

func (a *workspace) trackInk() uint64 {
	if a.inkRev != nil {
		return a.inkRev.Get()
	}
	return 0
}

func (a *workspace) postUIUpdate(fn func()) bool {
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

func (a *workspace) updateUI(fn func()) {
	a.postUIUpdate(func() {
		if fn != nil {
			fn()
		}
		a.notifyAll()
	})
}

type savedWorkspaceState struct {
	BookID      string        `json:"bookID,omitempty"`
	Scope       string        `json:"scope,omitempty"`
	Selected    string        `json:"selected,omitempty"`
	ActiveTrail []string      `json:"activeTrail,omitempty"`
	Mode        workspaceMode `json:"mode,omitempty"`
	PDFDocument string        `json:"pdfDocument,omitempty"`
	PDFPage     int           `json:"pdfPage,omitempty"`
	Query       string        `json:"query,omitempty"`
}

func (a *workspace) marshalSessionState() []byte {
	_ = a.flushPendingWrites()
	if a.bookID == "" {
		return nil
	}
	state := savedWorkspaceState{
		BookID:      a.bookID,
		Scope:       a.scope,
		Selected:    a.selected,
		ActiveTrail: slices.Clone(a.activeTrail),
		Mode:        a.mode,
		PDFDocument: a.pdf.document,
		PDFPage:     a.pdf.page,
		Query:       a.query,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return nil
	}
	return raw
}

func (a *workspace) restoreSessionState(raw []byte) {
	if len(raw) == 0 {
		return
	}
	var state savedWorkspaceState
	if err := json.Unmarshal(raw, &state); err != nil || state.BookID == "" {
		return
	}
	if !slices.ContainsFunc(a.books, func(b notebook.BookSummary) bool { return b.ID == state.BookID }) {
		return
	}
	a.selectBookWithCallback(state.BookID, func() {
		if state.Scope != "" {
			if _, ok := a.tree.notes[state.Scope]; ok {
				a.scope = state.Scope
			}
		}
		if state.Selected != "" {
			if _, ok := a.tree.notes[state.Selected]; ok {
				if a.tree.validTrail(state.ActiveTrail, state.Selected) {
					a.setNoteWithTrail(state.Selected, state.ActiveTrail)
				} else {
					a.setNote(state.Selected)
				}
			}
		}
		if state.Query != "" {
			a.query = state.Query
			a.invalidateSearch()
		}
		if state.PDFDocument != "" && slices.ContainsFunc(a.tree.book.Documents, func(d notebook.Document) bool { return d.ID == state.PDFDocument }) {
			a.setPDFDocument(state.PDFDocument)
			if state.PDFPage >= 0 {
				a.setPDFPage(state.PDFPage)
			}
		}
		switch state.Mode {
		case splitMode:
			a.setMode(splitMode)
		case pdfMode:
			a.setMode(pdfMode)
		case canvasMode:
			a.setMode(canvasMode)
		}
	})
}
