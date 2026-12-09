package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mapNode struct {
	id          string
	x, y        float32
	w, h        float32
	parent      int
	depth       int
	active      bool
	hasKids     bool
	expanded    bool
	inGroup     bool // true when card lives inside a 2D leaf-grid group box (single trunk edge instead of spaghetti)
	isHeading   bool
	isFrameHead bool // true when rendered as the embedded header/intro inside a framework section
	imageHeight []float32
}

type boardSection struct {
	id          string
	note        notebook.Note
	title       string
	count       int
	x, y        float32
	w, h        float32
	depth       int
	isLeafGroup bool // subtle 2D leaf-grid wrapper in cards mode
	parentNode  int  // parent mapNode index for leaf-group trunk edge (-1 for board frames)
	active      bool
}

type cardMeasureKey struct {
	noteID     string
	fixedWidth float32
	rootDepth  bool
	hasKids    bool
	noHeader   bool
}

type secTitleKey struct {
	secID     string
	fsTenths  int
	maxTenths int
}

type mindmapLayoutCache struct {
	valid        bool
	gen          uint64
	treeID       uint64
	layoutMode   string
	scope        string
	mediaDimsRev uint64
	hasDocs      bool
	expandedSig  uint64
	emptySelID   string
	selected     string
	trailSig     string
	nodes        []mapNode
	sections     []boardSection
	nodeTrails   [][]string
	nodeTrailKey []string
	worldBase    ui.Rect
	picked       int
}

const (
	lodOverviewScale = float32(0.28)
	lodNodeThreshold = 60
)
const (
	mapInset          = 32
	cardHeadingMinW   = 148
	cardHeadingMaxW   = 244
	cardRootMinW      = 176
	cardContentWidth  = 304
	cardColGap        = 48
	cardRowGap        = 12
	cardBranchGap     = 20
	cardGridGapX      = 12
	cardGridGapY      = 12
	cardGroupPad      = 12
	cardMaxImgH       = 210
	boardCardWidth    = 292
	boardHeaderH      = 40
	boardSubHeaderH   = 34
	boardPad          = 12
	boardCardGap      = 12
	boardFrameGap     = 18
	boardTopMaxW      = 2860
	boardSubMaxW      = 2520
	miniTreeColGap    = 36
	miniTreeRowGap    = 10
	miniTreeBranchGap = 14
	cardBlockDividerH = 9
)

func (a *workspace) visibleKids(id string) []string {
	children := a.tree.kids[id]
	shown := make([]string, 0, len(children))
	for _, cid := range children {
		n := a.tree.notes[cid]
		if n.Title != "" || hasNoteContent(n) || len(a.tree.kids[cid]) > 0 || cid == a.selected {
			shown = append(shown, cid)
		}
	}
	return shown
}

func (a *workspace) ensureExpanded(trail []string) {
	if a.expanded == nil {
		// MarginNote opens mindmaps fully expanded so the entire "一页纸" is immediately visible.
		a.expanded = make(map[string]bool, len(a.tree.order)+2)
		a.expanded[a.tree.root] = true
		for _, id := range a.tree.order {
			if len(a.tree.kids[id]) > 0 {
				a.expanded[id] = true
			}
		}
		for i := 0; i < len(trail)-1; i++ {
			a.expanded[trail[i]] = true
		}
		if a.scope != "" {
			a.expanded[a.scope] = true
		}
	}
	a.expanded[a.tree.root] = true
}

func (a *workspace) activeRootID() string {
	if a.scope != "" {
		if _, ok := a.tree.notes[a.scope]; ok {
			return a.scope
		}
	}
	return a.tree.root
}

func (a *workspace) walkBranchState(visit func(id string, hasKids bool) bool) bool {
	rootID := a.activeRootID()
	seen := make(map[string]bool, len(a.tree.order))
	var walk func(id string) bool
	walk = func(id string) bool {
		if seen[id] {
			return false
		}
		seen[id] = true
		kids := a.visibleKids(id)
		if id != rootID && len(kids) > 0 && visit(id, true) {
			return true
		}
		for _, cid := range kids {
			if walk(cid) {
				return true
			}
		}
		return false
	}
	return walk(rootID)
}

func (a *workspace) hasExpandableBranches() bool {
	return a.walkBranchState(func(_ string, hasKids bool) bool {
		return hasKids
	})
}

func (a *workspace) hasCollapsedBranches() bool {
	if a.expanded == nil {
		return false
	}
	return a.walkBranchState(func(id string, hasKids bool) bool {
		return hasKids && !a.expanded[id]
	})
}

func (a *workspace) toggleBranch(id string) {
	trail := a.currentTrail()
	a.ensureExpanded(trail)
	a.expanded[id] = !a.expanded[id]
	a.notify()
}

// estimateTextWidth estimates rendered pixel width for CJK/ASCII mixed strings.
func estimateTextWidth(s string, fontSize float32) float32 {
	var w float32
	for _, r := range s {
		switch {
		case r == ' ' || r == '\t':
			w += fontSize * 0.36
		case r <= 0x007f:
			w += fontSize * 0.60
		default:
			w += fontSize * 1.07
		}
	}
	return w
}

// wrapLineCount computes conservative wrapped line count preserving explicit newlines.
func wrapLineCount(s string, maxW, fontSize float32) int {
	if strings.TrimSpace(s) == "" || maxW <= 8 {
		return 0
	}
	paragraphs := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	total := 0
	for _, para := range paragraphs {
		if strings.TrimSpace(para) == "" {
			total++
			continue
		}
		w := estimateTextWidth(para, fontSize)
		lines := max(1, int(math.Ceil(float64(w/maxW))))
		total += lines
	}
	return total
}

type cardMeasure struct {
	w, h        float32
	isHeading   bool
	imageHeight []float32
}

func measureRichTextBlock(blk notebook.ContentBlock, fallbackTxt string, maxW, baseFontSize float32) float32 {
	if len(blk.Spans) == 0 {
		cleaned := cleanCardBody(fallbackTxt)
		if cleaned == "" {
			return 0
		}
		lines := wrapLineCount(cleaned, maxW, baseFontSize)
		return float32(lines)*18.6 + 4
	}
	if maxW <= 8 {
		return 0
	}
	dominant := dominantSpanFontSize(blk.Spans)
	var totalH float32
	var paraW float32
	paraMaxScale := float32(1)
	paraHasText := false
	flushPara := func() {
		if !paraHasText {
			totalH += 18.6
		} else {
			lines := max(1, int(math.Ceil(float64(paraW/maxW))))
			totalH += float32(lines) * (18.6 * paraMaxScale)
		}
		paraW = 0
		paraMaxScale = 1
		paraHasText = false
	}
	anyContent := false
	for _, s := range blk.Spans {
		if s.Text == "" {
			continue
		}
		sc := spanFontScale(s, dominant)
		fs := baseFontSize * sc
		txt := strings.ReplaceAll(s.Text, "\r\n", "\n")
		parts := strings.Split(txt, "\n")
		for pi, part := range parts {
			if pi > 0 {
				flushPara()
			}
			if strings.TrimSpace(part) != "" {
				paraHasText = true
				anyContent = true
				if sc > paraMaxScale {
					paraMaxScale = sc
				}
			}
			paraW += estimateTextWidth(part, fs)
		}
	}
	if !anyContent {
		return 0
	}
	flushPara()
	return totalH + 4
}

func (a *workspace) measureCard(n notebook.Note, fixedWidth float32, depth int, hasKids, noHeader bool) cardMeasure {
	title := strings.TrimSpace(n.Title)
	bodyText := noteCardText(n)
	imgs := noteCardImages(n)
	hasPage := n.Page != nil && *n.Page > 0
	hasDocs := len(a.tree.book.Documents) > 0
	pageReserve := float32(46)
	if hasDocs {
		pageReserve = 56
	}
	isHeading := !noHeader && bodyText == "" && len(imgs) == 0

	if isHeading {
		displayTitle := noteTitle(n)
		w := fixedWidth
		if w <= 0 {
			minW := float32(cardHeadingMinW)
			maxW := float32(cardHeadingMaxW)
			if depth == 0 {
				minW = cardRootMinW
				maxW = 264
			}
			extra := float32(34)
			if hasKids && depth > 0 {
				extra += 42
			}
			if hasPage {
				extra += pageReserve
			}
			w = clamp(estimateTextWidth(displayTitle, 13.5)+extra, minW, maxW)
		}
		titleAvail := max(60, w-26)
		if hasPage {
			titleAvail = max(60, titleAvail-pageReserve)
		}
		if hasKids && depth > 0 {
			titleAvail = max(60, titleAvail-40)
		}
		lines := min(2, max(1, wrapLineCount(displayTitle, titleAvail, 13.5)))
		h := float32(24 + lines*20)
		if depth == 0 {
			h = max(h, 52)
		}
		return cardMeasure{w: w, h: h, isHeading: true}
	}

	w := fixedWidth
	if w <= 0 {
		w = cardContentWidth
	}
	innerW := max(110, w-22)

	var h float32
	if !noHeader {
		if title != "" || hasPage {
			titleAvail := innerW
			if hasPage {
				titleAvail = max(70, innerW-pageReserve)
			}
			if hasKids && depth > 0 {
				titleAvail = max(70, titleAvail-40)
			}
			tLines := min(2, max(1, wrapLineCount(noteTitle(n), titleAvail, 13)))
			h += float32(15 + tLines*18)
		} else {
			// Pure sketch/image card without title uses a sleek colored top strip.
			h += 5
		}
	}

	// Body container top+bottom padding (9px + 9px = 18px) + slight bottom cushion for full-text cards.
	h += 22
	items := 0
	imgHeights := make([]float32, 0, len(imgs))
	frameInnerW := max(80, innerW-10)
	addImg := func(ref string) {
		iw, ih := a.imageDims(ref)
		dispH := float32(64)
		if iw > 0 && ih > 0 {
			dispH = clamp(frameInnerW*float32(ih)/float32(iw), 32, cardMaxImgH)
		}
		imgHeights = append(imgHeights, dispH)
		if items > 0 {
			h += 8
		}
		h += dispH + 11 // frame padding + hairline border
		items++
	}

	addText := func(blk notebook.ContentBlock, fallbackTxt string) {
		blockH := measureRichTextBlock(blk, fallbackTxt, innerW, 12.2)
		if blockH == 0 {
			return
		}
		if items > 0 {
			h += 8
		}
		h += blockH
		items++
	}

	if n.Clip != "" {
		addImg(n.Clip)
	}
	useBlocks := n.BlocksCoverBody(bodyText)
	if !useBlocks && bodyText != "" {
		addText(notebook.ContentBlock{Text: bodyText}, bodyText)
	}
	renderedBlocks := 0
	addDivider := func() {
		if useBlocks && len(n.Blocks) > 1 && renderedBlocks > 0 {
			h += cardBlockDividerH
		}
	}
	for _, blk := range n.Blocks {
		if blk.Image != "" {
			addDivider()
			addImg(blk.Image)
			renderedBlocks++
		} else if useBlocks && blockPlainText(blk) != "" {
			addDivider()
			addText(blk, blk.Text)
			renderedBlocks++
		}
	}
	minH := float32(48)
	if noHeader {
		minH = 36
	}
	return cardMeasure{
		w:           w,
		h:           max(minH, h),
		isHeading:   false,
		imageHeight: imgHeights,
	}
}

// chooseGridCols picks a natural 2D column count so sibling leaf lists form
// balanced landscape "一页纸" blocks instead of endless 1-column skyscrapers.
func chooseGridCols(count, minForMulti, maxCols int) int {
	if count < minForMulti || maxCols <= 1 {
		return 1
	}
	var cols int
	switch {
	case count == 2:
		cols = 2
	case count == 3:
		cols = 3
	case count == 4:
		cols = 2
	case count <= 9:
		cols = 3
	case count <= 20:
		cols = 4
	default:
		cols = 5
	}
	return min(min(cols, count), maxCols)
}

type packedCell struct {
	idx  int
	x, y float32
}

// packBalancedColumns uses exact sequential Painter's Partition DP to split `n`
// items into `cols` non-empty columns minimizing the tallest column while
// preserving top-to-bottom, left-to-right sequential reading order.
func packBalancedColumns(widths, heights []float32, cols int, gapX, gapY float32) ([]packedCell, float32, float32) {
	n := len(heights)
	if n == 0 {
		return nil, 0, 0
	}
	cols = clampInt(cols, 1, n)

	// prefix[i] = sum of heights[0..i-1]
	prefix := make([]float32, n+1)
	for i := 0; i < n; i++ {
		prefix[i+1] = prefix[i] + heights[i]
	}
	spanHeight := func(l, r int) float32 {
		if r <= l {
			return 0
		}
		return (prefix[r] - prefix[l]) + float32(r-l-1)*gapY
	}

	// dp[c][i] = minimal max column height partitioning items [0..i-1] into c columns.
	const inf = float32(1e18)
	dp := make([][]float32, cols+1)
	split := make([][]int, cols+1)
	for c := 0; c <= cols; c++ {
		dp[c] = make([]float32, n+1)
		split[c] = make([]int, n+1)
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
			bestK := c - 1
			for k := c - 1; k < i; k++ {
				cost := max(dp[c-1][k], spanHeight(k, i))
				if cost < best {
					best = cost
					bestK = k
				}
			}
			dp[c][i] = best
			split[c][i] = bestK
		}
	}

	// Reconstruct column ranges [starts[c], ends[c]).
	ranges := make([][2]int, cols)
	end := n
	for c := cols; c >= 1; c-- {
		start := 0
		if c > 1 {
			start = split[c][end]
		}
		ranges[c-1] = [2]int{start, end}
		end = start
	}

	cells := make([]packedCell, 0, n)
	var x, maxH float32
	for c, rg := range ranges {
		if rg[1] <= rg[0] {
			continue
		}
		if c > 0 && x > 0 {
			x += gapX
		}
		var colW, y float32
		for idx := rg[0]; idx < rg[1]; idx++ {
			if idx > rg[0] {
				y += gapY
			}
			cells = append(cells, packedCell{idx: idx, x: x, y: y})
			y += heights[idx]
			colW = max(colW, widths[idx])
		}
		maxH = max(maxH, y)
		x += colW
	}
	return cells, x, maxH
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func boolMapSignature(m map[string]bool) uint64 {
	if len(m) == 0 {
		return 0
	}
	var h uint64 = 0x9e3779b97f4a7c15
	var count uint64
	for k, v := range m {
		if v {
			count++
			var kh uint64 = 14695981039346656037
			for i := 0; i < len(k); i++ {
				kh ^= uint64(k[i])
				kh *= 1099511628211
			}
			h ^= kh
		}
	}
	return h ^ (count * 0xbf58476d1ce4e5b9)
}

func (a *workspace) expandedSignature() uint64 {
	if a.expanded == nil {
		return 0
	}
	return boolMapSignature(a.expanded)
}

func (a *workspace) measureCardCached(n notebook.Note, fixedWidth float32, depth int, hasKids, noHeader bool) cardMeasure {
	hasDocs := len(a.tree.book.Documents) > 0
	if a.measureCache == nil || a.measureCacheTreeID != a.tree.id || a.measureCacheMediaRev != a.mediaDimsRev || a.measureCacheHasDocs != hasDocs {
		a.measureCache = make(map[cardMeasureKey]cardMeasure, len(a.tree.notes))
		a.measureCacheTreeID = a.tree.id
		a.measureCacheMediaRev = a.mediaDimsRev
		a.measureCacheHasDocs = hasDocs
	}
	key := cardMeasureKey{
		noteID:     n.ID,
		fixedWidth: fixedWidth,
		rootDepth:  depth == 0,
		hasKids:    hasKids && depth > 0,
		noHeader:   noHeader,
	}
	if m, ok := a.measureCache[key]; ok {
		return m
	}
	m := a.measureCard(n, fixedWidth, depth, hasKids, noHeader)
	a.measureCache[key] = m
	return m
}

func (a *workspace) mapNodes(_ float32) ([]mapNode, int) {
	nodes, _, picked := a.mapLayout()
	return nodes, picked
}

func (a *workspace) mapLayout() ([]mapNode, []boardSection, int) {
	fullTrail := a.currentTrail()
	a.ensureExpanded(fullTrail)
	layoutMode := a.settings.LayoutMode()
	if layoutMode != notebook.LayoutBoard {
		// Keep every ancestor on the active trail expanded so the active node is always reachable.
		for i := 0; i < len(fullTrail)-1; i++ {
			a.expanded[fullTrail[i]] = true
		}
	}
	rootID := a.activeRootID()
	if a.expanded != nil {
		a.expanded[rootID] = true
	}

	emptySelID := ""
	if a.selected != "" {
		if n, ok := a.tree.notes[a.selected]; ok && n.Title == "" && !hasNoteContent(n) && len(a.tree.kids[a.selected]) == 0 {
			emptySelID = a.selected
		}
	}
	hasDocs := len(a.tree.book.Documents) > 0
	expSig := a.expandedSignature()
	trailSig := strings.Join(fullTrail, "\x00")

	c := &a.layoutCache
	if c.valid &&
		c.treeID == a.tree.id &&
		c.layoutMode == layoutMode &&
		c.scope == a.scope &&
		c.mediaDimsRev == a.mediaDimsRev &&
		c.hasDocs == hasDocs &&
		c.expandedSig == expSig &&
		c.emptySelID == emptySelID {
		if c.selected != a.selected || c.trailSig != trailSig {
			a.refreshLayoutSelection(fullTrail, trailSig)
		}
		return c.nodes, c.sections, c.picked
	}

	var nodes []mapNode
	var sections []boardSection
	var picked int
	if layoutMode == notebook.LayoutBoard {
		nodes, sections, picked = a.boardMapNodes()
	} else {
		nodes, sections, picked = a.cardMapNodes()
	}

	nodeTrails := make([][]string, len(nodes))
	nodeTrailKey := make([]string, len(nodes))
	for i, node := range nodes {
		var path []string
		if node.parent >= 0 || layoutMode != notebook.LayoutBoard {
			path = mapNodeTrail(nodes, i)
		}
		path = a.tree.resolveTrail(path, node.id)
		nodeTrails[i] = path
		nodeTrailKey[i] = strings.Join(path, "\x00")
	}

	c.valid = true
	c.gen++
	c.treeID = a.tree.id
	c.layoutMode = layoutMode
	c.scope = a.scope
	c.mediaDimsRev = a.mediaDimsRev
	c.hasDocs = hasDocs
	c.expandedSig = expSig
	c.emptySelID = emptySelID
	c.selected = a.selected
	c.trailSig = trailSig
	c.nodes = nodes
	c.sections = sections
	c.nodeTrails = nodeTrails
	c.nodeTrailKey = nodeTrailKey
	c.worldBase = layoutBounds(nodes, sections)
	c.picked = picked
	return nodes, sections, picked
}

func (a *workspace) refreshLayoutSelection(fullTrail []string, trailSig string) {
	c := &a.layoutCache
	c.selected = a.selected
	c.trailSig = trailSig
	c.picked = 0
	if c.layoutMode == notebook.LayoutBoard {
		trailSet := make(map[string]bool, len(fullTrail))
		for _, id := range fullTrail {
			trailSet[id] = true
		}
		for i := range c.nodes {
			nd := &c.nodes[i]
			nd.active = trailSet[nd.id]
			if nd.id == a.selected {
				c.picked = i
			}
		}
		for i := range c.sections {
			sec := &c.sections[i]
			sec.active = trailSet[sec.id]
		}
		return
	}

	scoped := a.scopedTrail(a.activeRootID())
	scopedSig := strings.Join(scoped, "\x00")
	groupActive := make(map[int]bool)
	for i := range c.nodes {
		nd := &c.nodes[i]
		tk := c.nodeTrailKey[i]
		active := tk != "" && len(tk) <= len(scopedSig) && strings.HasPrefix(scopedSig, tk) &&
			(len(scopedSig) == len(tk) || scopedSig[len(tk)] == 0)
		nd.active = active
		if nd.inGroup && active {
			groupActive[nd.parent] = true
		}
		if tk == scopedSig {
			c.picked = i
		}
	}
	for i := range c.sections {
		sec := &c.sections[i]
		if sec.isLeafGroup {
			sec.active = groupActive[sec.parentNode]
		}
	}
}

func (a *workspace) scopedTrail(rootID string) []string {
	trail := a.currentTrail()
	if rootID != a.tree.root {
		if idx := slices.Index(trail, rootID); idx >= 0 {
			return trail[idx:]
		}
		return []string{rootID}
	}
	return trail
}

type cardChildBlock struct {
	branch    *cardTreeNode
	leafGroup []*cardTreeNode
	cells     []packedCell
	w, h      float32
}

type cardTreeNode struct {
	id       string
	path     []string
	m        cardMeasure
	subH     float32
	hasKids  bool
	expanded bool
	blocks   []cardChildBlock
}

func (a *workspace) cardMapNodes() ([]mapNode, []boardSection, int) {
	fullTrail := a.currentTrail()
	a.ensureExpanded(fullTrail)
	// Keep every ancestor on the active trail expanded so the active node is always reachable.
	for i := 0; i < len(fullTrail)-1; i++ {
		a.expanded[fullTrail[i]] = true
	}

	rootID := a.activeRootID()
	trail := a.scopedTrail(rootID)
	if a.expanded != nil {
		a.expanded[rootID] = true
	}

	var build func(id string, path []string, depth int) *cardTreeNode
	build = func(id string, path []string, depth int) *cardTreeNode {
		n := a.tree.notes[id]
		kids := a.visibleKids(id)
		filtered := make([]string, 0, len(kids))
		for _, cid := range kids {
			if !slices.Contains(path, cid) {
				filtered = append(filtered, cid)
			}
		}
		hasKids := len(filtered) > 0
		m := a.measureCardCached(n, 0, depth, hasKids, false)
		exp := a.expanded[id] && hasKids && depth < 10
		tn := &cardTreeNode{id: id, path: path, m: m, hasKids: hasKids, expanded: exp}
		if !exp {
			tn.subH = m.h
			return tn
		}

		built := make([]*cardTreeNode, 0, len(filtered))
		for _, cid := range filtered {
			childPath := append(slices.Clone(path), cid)
			built = append(built, build(cid, childPath, depth+1))
		}

		// Group contiguous runs of >=3 unexpanded leaf siblings into 2D multi-column grids!
		flushLeaves := func(run []*cardTreeNode) {
			if len(run) == 0 {
				return
			}
			if len(run) < 3 {
				for _, leaf := range run {
					tn.blocks = append(tn.blocks, cardChildBlock{branch: leaf, w: leaf.m.w, h: leaf.subH})
				}
				return
			}
			cols := chooseGridCols(len(run), 3, 5)
			ws := make([]float32, len(run))
			hs := make([]float32, len(run))
			for i, leaf := range run {
				ws[i], hs[i] = leaf.m.w, leaf.m.h
			}
			cells, gw, gh := packBalancedColumns(ws, hs, cols, cardGridGapX, cardGridGapY)
			tn.blocks = append(tn.blocks, cardChildBlock{
				leafGroup: run,
				cells:     cells,
				w:         gw + 2*cardGroupPad,
				h:         gh + 2*cardGroupPad,
			})
		}

		var leafRun []*cardTreeNode
		for _, ch := range built {
			if !ch.expanded {
				leafRun = append(leafRun, ch)
			} else {
				flushLeaves(leafRun)
				leafRun = nil
				tn.blocks = append(tn.blocks, cardChildBlock{branch: ch, w: ch.m.w, h: ch.subH})
			}
		}
		flushLeaves(leafRun)

		var total float32
		for i, blk := range tn.blocks {
			if i > 0 {
				gap := float32(cardRowGap)
				if blk.leafGroup != nil || tn.blocks[i-1].leafGroup != nil ||
					(blk.branch != nil && blk.branch.expanded) ||
					(tn.blocks[i-1].branch != nil && tn.blocks[i-1].branch.expanded) {
					gap = cardBranchGap
				}
				total += gap
			}
			total += blk.h
		}
		tn.subH = max(m.h, total)
		return tn
	}

	root := build(rootID, []string{rootID}, 0)
	var nodes []mapNode
	var groups []boardSection
	picked := 0

	pathOnTrail := func(path []string) bool {
		if len(path) == 0 || len(path) > len(trail) {
			return false
		}
		return slices.Equal(path, trail[:len(path)])
	}

	var place func(tn *cardTreeNode, depth int, x, topY float32, parentIdx int)
	place = func(tn *cardTreeNode, depth int, x, topY float32, parentIdx int) {
		cy := topY + tn.subH/2
		if tn.subH > 520 {
			cy = topY + min(tn.subH/2, max(tn.m.h/2+12, 150))
		}
		idx := len(nodes)
		active := pathOnTrail(tn.path)
		nodes = append(nodes, mapNode{
			id: tn.id, x: x, y: cy, w: tn.m.w, h: tn.m.h,
			parent: parentIdx, depth: depth,
			active: active, hasKids: tn.hasKids, expanded: tn.expanded,
			isHeading: tn.m.isHeading, imageHeight: tn.m.imageHeight,
		})
		if slices.Equal(tn.path, trail) {
			picked = idx
		}
		if len(tn.blocks) == 0 {
			return
		}

		var kidsTotal float32
		for i, blk := range tn.blocks {
			if i > 0 {
				gap := float32(cardRowGap)
				if blk.leafGroup != nil || tn.blocks[i-1].leafGroup != nil ||
					(blk.branch != nil && blk.branch.expanded) ||
					(tn.blocks[i-1].branch != nil && tn.blocks[i-1].branch.expanded) {
					gap = cardBranchGap
				}
				kidsTotal += gap
			}
			kidsTotal += blk.h
		}
		curY := topY + (tn.subH-kidsTotal)/2
		nextX := x + tn.m.w + cardColGap

		for i, blk := range tn.blocks {
			if i > 0 {
				gap := float32(cardRowGap)
				if blk.leafGroup != nil || tn.blocks[i-1].leafGroup != nil ||
					(blk.branch != nil && blk.branch.expanded) ||
					(tn.blocks[i-1].branch != nil && tn.blocks[i-1].branch.expanded) {
					gap = cardBranchGap
				}
				curY += gap
			}
			if blk.branch != nil {
				place(blk.branch, depth+1, nextX, curY, idx)
			} else {
				groupActive := false
				for _, cell := range blk.cells {
					leaf := blk.leafGroup[cell.idx]
					leafActive := pathOnTrail(leaf.path)
					if leafActive {
						groupActive = true
					}
					lx := nextX + cardGroupPad + cell.x
					ly := curY + cardGroupPad + cell.y + leaf.m.h/2
					leafIdx := len(nodes)
					nodes = append(nodes, mapNode{
						id: leaf.id, x: lx, y: ly, w: leaf.m.w, h: leaf.m.h,
						parent: idx, depth: depth + 1,
						active: leafActive, hasKids: leaf.hasKids, expanded: false, inGroup: true,
						isHeading: leaf.m.isHeading, imageHeight: leaf.m.imageHeight,
					})
					if slices.Equal(leaf.path, trail) {
						picked = leafIdx
					}
				}
				groups = append(groups, boardSection{
					id:          tn.id + "-grp",
					note:        a.tree.notes[tn.id],
					x:           nextX,
					y:           curY,
					w:           blk.w,
					h:           blk.h,
					depth:       depth,
					isLeafGroup: true,
					parentNode:  idx,
					active:      groupActive,
				})
			}
			curY += blk.h
		}
	}

	place(root, 0, 0, -root.subH/2, -1)
	if len(nodes) == 0 {
		nodes = []mapNode{{id: rootID, w: cardRootMinW, h: 54, parent: -1, active: true, isHeading: true}}
	}
	return nodes, groups, picked
}

func isInlineTreeMode(n notebook.Note) bool {
	return n.LayoutMode != nil && (*n.LayoutMode == 0 || *n.LayoutMode == 1)
}

// boardMapNodes implements MarginNote's iconic 2D Recursive Nested Framework ("专题框架") layout:
// sibling branches wrap side-by-side in 2D rows, leaf cards pack into balanced multi-column grids,
// and sub-branches with explicit tree layoutMode (0/1) embed as horizontal mini-trees with bezier edges.
func (a *workspace) boardMapNodes() ([]mapNode, []boardSection, int) {
	trail := a.currentTrail()
	a.ensureExpanded(trail)
	trailSet := make(map[string]bool, len(trail))
	for _, id := range trail {
		trailSet[id] = true
	}

	rootID := a.tree.root
	if a.scope != "" {
		if _, ok := a.tree.notes[a.scope]; ok {
			rootID = a.scope
		}
	}

	type miniTreeNode struct {
		id       string
		depth    int
		m        cardMeasure
		hasKids  bool
		expanded bool
		kids     []*miniTreeNode
		w, h     float32
		yOffset  float32
		kidYs    []float32
		count    int
	}

	type frameBox struct {
		id      string
		note    notebook.Note
		title   string
		depth   int
		isLeaf  bool
		hasKids bool
		m       cardMeasure
		w, h    float32
		count   int

		// Embedded horizontal mini-tree when sub-branch explicitly uses tree layoutMode (0 or 1).
		tree *miniTreeNode

		// Children when !isLeaf && tree == nil: placed relative to (0, 0) of this frameBox.
		introCard *cardMeasure
		introY    float32
		kids      []*frameBox
		kidPos    [][2]float32
	}

	seen := map[string]bool{rootID: true}

	var buildMiniTree func(id string, depth int) *miniTreeNode
	buildMiniTree = func(id string, depth int) *miniTreeNode {
		n := a.tree.notes[id]
		kids := a.visibleKids(id)
		var unseenKids []string
		for _, cid := range kids {
			if !seen[cid] {
				unseenKids = append(unseenKids, cid)
			}
		}
		hasKids := len(unseenKids) > 0
		exp := hasKids && a.expanded[id] && depth < 10

		fixedW := float32(boardCardWidth)
		if noteCardText(n) == "" && !noteHasImage(n) {
			fixedW = 0 // compact heading width (148..244px)
		}
		m := a.measureCardCached(n, fixedW, depth+1, hasKids, false)
		mt := &miniTreeNode{
			id: id, depth: depth, m: m,
			hasKids: hasKids, expanded: exp, count: 1,
		}
		if !exp {
			mt.w, mt.h = m.w, m.h
			return mt
		}

		for _, cid := range unseenKids {
			seen[cid] = true
		}
		mt.kids = make([]*miniTreeNode, 0, len(unseenKids))
		mt.kidYs = make([]float32, 0, len(unseenKids))
		var curY, kidsMaxW float32
		childCount := 0
		for i, cid := range unseenKids {
			ch := buildMiniTree(cid, depth+1)
			if i > 0 {
				gap := float32(miniTreeRowGap)
				if ch.expanded || mt.kids[i-1].expanded {
					gap = miniTreeBranchGap
				}
				curY += gap
			}
			mt.kids = append(mt.kids, ch)
			mt.kidYs = append(mt.kidYs, curY)
			curY += ch.h
			kidsMaxW = max(kidsMaxW, ch.w)
			childCount += ch.count
		}
		kidsH := curY
		mt.h = max(m.h, kidsH)
		mt.w = m.w + miniTreeColGap + kidsMaxW
		mt.count = childCount
		if mt.h > m.h {
			mt.yOffset = (mt.h - m.h) / 2
			if mt.h > 420 {
				mt.yOffset = min(mt.yOffset, max(12, 130))
			}
		}
		if mt.h > kidsH {
			shift := (mt.h - kidsH) / 2
			for i := range mt.kidYs {
				mt.kidYs[i] += shift
			}
		}
		return mt
	}

	var buildFrame func(id string, depth int) *frameBox
	buildFrame = func(id string, depth int) *frameBox {
		n := a.tree.notes[id]
		kids := a.visibleKids(id)
		var unseenKids []string
		for _, cid := range kids {
			if !seen[cid] {
				unseenKids = append(unseenKids, cid)
			}
		}
		hasKids := len(unseenKids) > 0
		exp := hasKids && a.expanded[id] && depth < 6

		if !exp {
			m := a.measureCardCached(n, boardCardWidth, depth+1, hasKids, false)
			return &frameBox{
				id: id, note: n, title: noteTitle(n), depth: depth,
				isLeaf: true, hasKids: hasKids,
				m: m, w: m.w, h: m.h, count: 1,
			}
		}

		// Hybrid MarginNote layout: sub-branches explicitly configured as tree (layoutMode 0 or 1)
		// render as clean inline horizontal mini-trees inside their parent framework.
		if depth > 0 && isInlineTreeMode(n) {
			mt := buildMiniTree(id, depth)
			return &frameBox{
				id: id, note: n, title: noteTitle(n), depth: depth,
				isLeaf: false, hasKids: true,
				w: mt.w, h: mt.h, count: mt.count, tree: mt,
			}
		}

		for _, cid := range unseenKids {
			seen[cid] = true
		}
		children := make([]*frameBox, 0, len(unseenKids))
		totalCount := 0
		for _, cid := range unseenKids {
			ch := buildFrame(cid, depth+1)
			children = append(children, ch)
			totalCount += ch.count
		}

		headerH := float32(boardHeaderH)
		if depth > 0 {
			headerH = boardSubHeaderH
		}

		fb := &frameBox{
			id: id, note: n, title: noteTitle(n), depth: depth,
			isLeaf: false, hasKids: true,
			count: totalCount,
		}

		curY := headerH + boardPad
		var contentMaxW float32

		// Pack children first so any framework intro card aligns flush with the full
		// content width of the child columns underneath it.
		maxRowW := float32(boardSubMaxW)
		if depth == 0 {
			maxRowW = boardTopMaxW - 2*boardPad
		}

		flushLeaves := func(run []*frameBox) {
			if len(run) == 0 {
				return
			}
			maxCols := 5
			if depth >= 2 {
				maxCols = 3
			} else if depth == 1 {
				maxCols = 4
			}
			cols := chooseGridCols(len(run), 2, maxCols)
			ws := make([]float32, len(run))
			hs := make([]float32, len(run))
			for i, lf := range run {
				ws[i], hs[i] = lf.w, lf.h
			}
			cells, gw, gh := packBalancedColumns(ws, hs, cols, boardCardGap, boardCardGap)
			for _, cell := range cells {
				fb.kids = append(fb.kids, run[cell.idx])
				fb.kidPos = append(fb.kidPos, [2]float32{boardPad + cell.x, curY + cell.y})
			}
			contentMaxW = max(contentMaxW, gw)
			curY += gh + boardFrameGap
		}

		flushSubFrames := func(run []*frameBox) {
			if len(run) == 0 {
				return
			}
			var rowX, rowH float32
			for _, sf := range run {
				if rowX > 0 && rowX+boardFrameGap+sf.w > maxRowW {
					curY += rowH + boardFrameGap
					rowX, rowH = 0, 0
				}
				if rowX > 0 {
					rowX += boardFrameGap
				}
				fb.kids = append(fb.kids, sf)
				fb.kidPos = append(fb.kidPos, [2]float32{boardPad + rowX, curY})
				rowX += sf.w
				rowH = max(rowH, sf.h)
				contentMaxW = max(contentMaxW, rowX)
			}
			curY += rowH + boardFrameGap
		}

		var leafRun []*frameBox
		var subRun []*frameBox
		for _, ch := range children {
			if ch.isLeaf {
				flushSubFrames(subRun)
				subRun = nil
				leafRun = append(leafRun, ch)
			} else {
				flushLeaves(leafRun)
				leafRun = nil
				subRun = append(subRun, ch)
			}
		}
		flushLeaves(leafRun)
		flushSubFrames(subRun)

		if len(fb.kids) > 0 {
			curY -= boardFrameGap
		}

		// If the branch container itself has body text or images (e.g., 审敛流水线, 正项级数, 墓碑词),
		// render its own rich lead block flush across the full framework width right above its children.
		if noteCardText(n) != "" || noteHasImage(n) {
			introW := max(float32(boardCardWidth), contentMaxW)
			intro := a.measureCardCached(n, introW, depth+1, false, true)
			fb.introCard = &intro
			fb.introY = headerH + boardPad
			shift := intro.h + boardCardGap
			for i := range fb.kidPos {
				fb.kidPos[i][1] += shift
			}
			curY += shift
			contentMaxW = max(contentMaxW, intro.w)
		}

		headerMinW := estimateTextWidth(fb.title, 13.5) + 96
		fb.w = max(max(contentMaxW, headerMinW)+2*boardPad, boardCardWidth+2*boardPad)
		fb.h = max(headerH+2*boardPad+36, curY+boardPad)
		return fb
	}

	topKids := a.visibleKids(rootID)
	var topFrames []*frameBox
	var looseLeaves []*frameBox

	for _, id := range topKids {
		if seen[id] {
			continue
		}
		seen[id] = true
		fb := buildFrame(id, 0)
		// Keep branch nodes in topFrames even when collapsed so folding a top section
		// collapses cleanly in-place instead of moving into "核心卡片".
		if fb.isLeaf && !fb.hasKids {
			looseLeaves = append(looseLeaves, fb)
		} else {
			topFrames = append(topFrames, fb)
		}
	}

	if len(looseLeaves) > 0 || len(topFrames) == 0 {
		rootNote := a.tree.notes[rootID]
		title := noteTitle(rootNote)
		if len(topFrames) > 0 {
			title = "核心卡片"
		}
		if len(looseLeaves) == 0 && rootID != "" {
			m := a.measureCardCached(rootNote, boardCardWidth, 1, false, false)
			looseLeaves = []*frameBox{{
				id: rootID, note: rootNote, title: title, depth: 1,
				isLeaf: true, m: m, w: m.w, h: m.h, count: 1,
			}}
		}
		cols := chooseGridCols(len(looseLeaves), 2, 4)
		ws := make([]float32, len(looseLeaves))
		hs := make([]float32, len(looseLeaves))
		for i, lf := range looseLeaves {
			ws[i], hs[i] = lf.w, lf.h
		}
		cells, gw, gh := packBalancedColumns(ws, hs, cols, boardCardGap, boardCardGap)
		wrap := &frameBox{
			id: rootID, note: rootNote, title: title, depth: 0,
			isLeaf: false, hasKids: true, count: len(looseLeaves),
			w: gw + 2*boardPad, h: boardHeaderH + gh + 2*boardPad,
		}
		for _, cell := range cells {
			wrap.kids = append(wrap.kids, looseLeaves[cell.idx])
			wrap.kidPos = append(wrap.kidPos, [2]float32{boardPad + cell.x, boardHeaderH + boardPad + cell.y})
		}
		topFrames = append([]*frameBox{wrap}, topFrames...)
	}

	var nodes []mapNode
	var sections []boardSection
	picked := 0

	var emitMiniTree func(mt *miniTreeNode, ox, oy float32, parentIdx int)
	emitMiniTree = func(mt *miniTreeNode, ox, oy float32, parentIdx int) {
		idx := len(nodes)
		cy := oy + mt.yOffset + mt.m.h/2
		nodes = append(nodes, mapNode{
			id: mt.id, x: ox, y: cy, w: mt.m.w, h: mt.m.h,
			parent: parentIdx, depth: mt.depth + 1, active: trailSet[mt.id],
			hasKids: mt.hasKids, expanded: mt.expanded,
			isHeading: mt.m.isHeading, imageHeight: mt.m.imageHeight,
		})
		if mt.id == a.selected {
			picked = idx
		}
		childX := ox + mt.m.w + miniTreeColGap
		for i, ch := range mt.kids {
			emitMiniTree(ch, childX, oy+mt.kidYs[i], idx)
		}
	}

	var emit func(fb *frameBox, ox, oy float32)
	emit = func(fb *frameBox, ox, oy float32) {
		if fb.tree != nil {
			emitMiniTree(fb.tree, ox, oy, -1)
			return
		}
		if fb.isLeaf {
			idx := len(nodes)
			nodes = append(nodes, mapNode{
				id: fb.id, x: ox, y: oy + fb.h/2, w: fb.w, h: fb.h,
				parent: -1, depth: fb.depth + 1, active: trailSet[fb.id],
				hasKids: fb.hasKids, expanded: false,
				isHeading: fb.m.isHeading, imageHeight: fb.m.imageHeight,
			})
			if fb.id == a.selected {
				picked = idx
			}
			return
		}

		// Emit outer framework container first so nested sub-frames paint cleanly on top.
		sections = append(sections, boardSection{
			id: fb.id, note: fb.note, title: fb.title, count: fb.count,
			x: ox, y: oy, w: fb.w, h: fb.h, depth: fb.depth,
			parentNode: -1, active: trailSet[fb.id],
		})

		// If the framework node itself carries body/image content, emit its seamless full-width lead block inside.
		if fb.introCard != nil {
			m := *fb.introCard
			idx := len(nodes)
			nodes = append(nodes, mapNode{
				id: fb.id, x: ox + boardPad, y: oy + fb.introY + m.h/2, w: m.w, h: m.h,
				parent: -1, depth: fb.depth + 1, active: trailSet[fb.id],
				hasKids: false, expanded: false, isFrameHead: true,
				isHeading: m.isHeading, imageHeight: m.imageHeight,
			})
			if fb.id == a.selected {
				picked = idx
			}
		}

		for i, ch := range fb.kids {
			pos := fb.kidPos[i]
			emit(ch, ox+pos[0], oy+pos[1])
		}
	}

	// Arrange top-level frameworks cleanly in 2D:
	// - 1..3 big top frameworks use clean row-wrap (preserving natural chapter order).
	// - 4+ top frameworks (e.g. multi-topic study maps) use 2D Skyline packing to eliminate huge empty holes!
	if len(topFrames) >= 4 {
		gap := float32(boardFrameGap + 6)
		maxW := float32(boardTopMaxW)
		if len(topFrames) >= 6 {
			maxW = 3560
		}
		for _, tf := range topFrames {
			maxW = max(maxW, tf.w)
		}
		type placedRect struct{ x, y, w, h float32 }
		var placed []placedRect
		for _, tf := range topFrames {
			candX := []float32{0}
			for _, pr := range placed {
				if rx := pr.x + pr.w + gap; rx+tf.w <= maxW+1 {
					candX = append(candX, rx)
				}
			}
			bestX, bestY := float32(0), float32(1e18)
			for _, cx := range candX {
				cy := float32(0)
				for _, pr := range placed {
					if cx < pr.x+pr.w+gap-1 && pr.x < cx+tf.w+gap-1 {
						cy = max(cy, pr.y+pr.h+gap)
					}
				}
				if cy < bestY-1 || (abs(cy-bestY) <= 1 && cx < bestX) {
					bestX, bestY = cx, cy
				}
			}
			emit(tf, bestX, bestY)
			placed = append(placed, placedRect{x: bestX, y: bestY, w: tf.w, h: tf.h})
		}
	} else {
		var rowX, rowY, rowH float32
		for _, tf := range topFrames {
			if rowX > 0 && rowX+boardFrameGap+tf.w > boardTopMaxW {
				rowY += rowH + boardFrameGap + 6
				rowX, rowH = 0, 0
			}
			if rowX > 0 {
				rowX += boardFrameGap + 4
			}
			emit(tf, rowX, rowY)
			rowX += tf.w
			rowH = max(rowH, tf.h)
		}
	}

	if len(nodes) == 0 {
		nodes = []mapNode{{id: rootID, x: 12, y: 74, w: boardCardWidth, h: 52, parent: -1, active: true, isHeading: true}}
	}
	return nodes, sections, picked
}

func mapNodeTrail(nodes []mapNode, idx int) []string {
	var path []string
	for cur := idx; cur >= 0 && cur < len(nodes); cur = nodes[cur].parent {
		path = append(path, nodes[cur].id)
	}
	slices.Reverse(path)
	return path
}

func (a *workspace) selectGraphNode(id string, trail []string) {
	if !a.tree.validTrail(trail, id) {
		trail = a.tree.trail(id)
	}
	wasSelected := id == a.selected && slices.Equal(trail, a.currentTrail())
	// Select in place without jerking the camera; only a second click opens the detail focus modal.
	a.setNoteAt(id, trail, false)
	if wasSelected {
		a.cardMenuOpen = false
		a.page = detail
		a.notify()
		return
	}
	a.page = browse
	a.cardMenuOpen = true
	hapticLight()
	a.notify()
}

type canvasPointer struct {
	active, dragged bool
	startX, startY  float32
	left, top       float32
}

func (a *workspace) graph(p palette, width, height float32) {
	a.ensureReactive()
	c := ui.Current()
	width, height = max(1, width), max(1, height)
	a.canvasWidth, a.canvasHeight = width, height

	type canvasFrameState struct {
		nodes          []mapNode
		sections       []boardSection
		world          ui.Rect
		layoutMode     string
		layoutGen      uint64
		trailSig       string
		picked         int
		scale          float32
		x, y           float32
		hasSelectedBox bool
		selectedNode   mapNode
		selectedBox    ui.Rect
	}
	var st canvasFrameState
	var camLoop *ui.FrameLoop
	camLoop = ui.OnFrame(func(f ui.Frame) bool {
		if !a.camAnim.active {
			return false
		}
		a.notifyCanvas()
		return true
	})
	camLoop.Stop()

	var lastRecomputeValid bool
	var lastRecomputeUI, lastRecomputeCanvas, lastRecomputeInk uint64
	recompute := func() {
		var uRev, cRev, iRev uint64
		if a.rev != nil {
			uRev = a.rev.Peek()
		}
		if a.canvasRev != nil {
			cRev = a.canvasRev.Peek()
		}
		if a.inkRev != nil {
			iRev = a.inkRev.Peek()
		}
		if lastRecomputeValid && lastRecomputeUI == uRev && lastRecomputeCanvas == cRev && lastRecomputeInk == iRev {
			return
		}
		lastRecomputeValid = true
		lastRecomputeUI, lastRecomputeCanvas, lastRecomputeInk = uRev, cRev, iRev

		layoutMode := a.settings.LayoutMode()
		nodes, sections, picked := a.mapLayout()
		worldBase := a.layoutCache.worldBase
		world := a.withInkBounds(worldBase)
		firstOpen := !a.canvasReady || a.camAnim.at.IsZero()
		prevScale, prevPanX, prevPanY := a.scale, a.panX, a.panY
		if !firstOpen {
			prevScale = float32(a.camAnim.s.target)
			prevPanX = float32(a.camAnim.x.target)
			prevPanY = float32(a.camAnim.y.target)
		}
		if a.scale == 0 {
			fitW := (width - 2*mapInset) / max(1, world.W)
			fitH := (height - 2*mapInset) / max(1, world.H)
			if a.canvasReady {
				// Explicit "适应视图" button fits the entire 2D panorama cleanly on screen.
				a.scale = clamp(min(fitW, fitH), .10, 1)
			} else if layoutMode == notebook.LayoutBoard {
				a.scale = clamp(fitW, .58, 1)
			} else {
				// Initial open stays crisp & readable rather than shrinking huge maps to tiny dots.
				a.scale = clamp(fitW, .64, 1)
			}
			if prevScale == 0 && a.scale > 0 {
				c.Post(func() { a.notifyCanvas() })
			}
		}
		if a.focusSelected && a.canvasReady {
			focused := false
			if picked >= 0 && picked < len(nodes) && nodes[picked].id == a.selected {
				nd := nodes[picked]
				a.panX = width/2 - (nd.x+nd.w/2)*a.scale
				a.panY = height/2 - nd.y*a.scale
				focused = true
			} else {
				for _, sec := range sections {
					if sec.id == a.selected {
						a.panX = width/2 - (sec.x+sec.w/2)*a.scale
						a.panY = mapInset - sec.y*a.scale
						focused = true
						break
					}
				}
			}
			a.focusSelected = false
			if focused {
				a.recenter = false
			}
		}
		if a.recenter || !a.canvasReady {
			if world.W*a.scale < width-2*mapInset {
				a.panX = (width-world.W*a.scale)/2 - world.X*a.scale
			} else {
				a.panX = mapInset - world.X*a.scale
			}
			if world.H*a.scale < height-2*mapInset {
				a.panY = (height-world.H*a.scale)/2 - world.Y*a.scale
			} else if layoutMode != notebook.LayoutBoard && a.scope != "" {
				if idx := slices.IndexFunc(nodes, func(n mapNode) bool { return n.id == a.scope }); idx >= 0 {
					anchor := nodes[idx]
					a.panX = mapInset - anchor.x*a.scale
					a.panY = max(mapInset-world.Y*a.scale, mapInset-(anchor.y-anchor.h/2)*a.scale)
					if anchor.y*a.scale+a.panY > height-mapInset || anchor.y*a.scale+a.panY < mapInset {
						a.panY = height/3 - anchor.y*a.scale
					}
				} else {
					a.panY = mapInset - world.Y*a.scale
				}
			} else {
				// Start cleanly at the top-left of tall "一页纸" mindmaps just like MarginNote.
				a.panY = mapInset - world.Y*a.scale
			}
			a.recenter, a.canvasReady = false, true
		}

		now := c.Now()
		reduceMotion := c.Instant() || c.Preferences().ReduceMotion
		if firstOpen || reduceMotion {
			a.syncCamera(a.scale, a.panX, a.panY, now)
		} else if a.scale != prevScale || a.panX != prevPanX || a.panY != prevPanY {
			curS, curX, curY := prevScale, prevPanX, prevPanY
			if a.camAnim.active {
				curS = float32(a.camAnim.s.pos)
				curX = float32(a.camAnim.x.pos)
				curY = float32(a.camAnim.y.pos)
			}
			a.camAnim.start(curS, curX, curY, a.scale, a.panX, a.panY, now)
		}

		a.checkShape()
		scale, x, y := a.scale, a.panX, a.panY
		if a.camAnim.active {
			var moving bool
			scale, x, y, moving = a.camAnim.step(now, reduceMotion)
			if moving {
				camLoop.Start()
			}
		}

		var selectedBox ui.Rect
		var selectedNode mapNode
		hasSelectedBox := false
		if a.selected != "" {
			if layoutMode == notebook.LayoutBoard && scale >= .35 {
				for _, sec := range sections {
					if sec.isLeafGroup || sec.id != a.selected {
						continue
					}
					headerH := float32(boardHeaderH)
					if sec.depth > 0 {
						headerH = boardSubHeaderH
					}
					box := ui.Rect{X: x + sec.x*scale, Y: y + sec.y*scale, W: sec.w * scale, H: headerH * scale}
					if !onScreen(box, width, height) {
						continue
					}
					selectedBox = box
					selectedNode = mapNode{
						id: sec.id, x: sec.x, y: sec.y + headerH/2, w: sec.w, h: headerH,
						depth: sec.depth + 1, hasKids: true, expanded: true,
					}
					hasSelectedBox = true
					break
				}
			}
			trailSig := a.layoutCache.trailSig
			for i, node := range nodes {
				if node.id != a.selected {
					continue
				}
				box := ui.Rect{X: x + node.x*scale, Y: y + (node.y-node.h/2)*scale, W: node.w * scale, H: node.h * scale}
				if !onScreen(box, width, height) {
					continue
				}
				if i < len(a.layoutCache.nodeTrailKey) && a.layoutCache.nodeTrailKey[i] == trailSig && (!node.isFrameHead || !hasSelectedBox) {
					selectedBox = box
					selectedNode = node
					hasSelectedBox = true
				}
			}
		}

		st = canvasFrameState{
			nodes:          nodes,
			sections:       sections,
			world:          world,
			layoutMode:     layoutMode,
			layoutGen:      a.layoutCache.gen,
			trailSig:       a.layoutCache.trailSig,
			picked:         picked,
			scale:          scale,
			x:              x,
			y:              y,
			hasSelectedBox: hasSelectedBox,
			selectedNode:   selectedNode,
			selectedBox:    selectedBox,
		}
	}
	recompute()

	ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Overflow(style.Clip), style.Background(p.canvas)).Children(func() {
		var vpEl ui.Element
		viewport := ui.Box().Key("mindmap-viewport").Ref(&vpEl).Style(
			style.Width(style.Fill),
			style.Height(style.Fill),
			style.Dynamic(func() style.Attr {
				a.trackInk()
				if a.drawing.canvasToolActive() {
					return style.Cursor(style.CursorCrosshair)
				}
				return style.Of()
			}),
		).Label("无限画布").
			OnPinch(func(ev ui.Pinch) {
				if a.editing() || a.scale <= 0 {
					return
				}
				if ev.Scale > 0 {
					a.pinchZoomCanvas(ev.Scale, ev.X, ev.Y, c.Now())
					a.notifyCanvas()
				}
			}).
			OnScroll(func(ev ui.ScrollEvent) bool {
				return a.canvasScrollInput(ev, ev.X, ev.Y)
			}).
			OnPointer(func(ev ui.PointerEvent) {
				a.canvasPointerInput(ev, c.Now(), st.nodes, st.sections)
			})

		ui.Effect(func() {
			a.trackCanvas()
			a.trackUI()
			a.trackInk()
			recompute()
			if vpEl.Valid() {
				vpEl.Repaint()
			}
		})

		viewport.Draw(func(paint *ui.Painter, rect ui.Rect) {
			drawGrid(paint, rect, p, st.x, st.y, st.scale)
			if len(st.sections) > 0 {
				a.drawBoardSections(paint, rect, p, st.sections, a.selected, st.layoutGen, st.x, st.y, st.scale)
			}
			drawMapEdges(paint, rect, p, st.nodes, st.sections, st.x, st.y, st.scale)
			if st.scale < lodOverviewScale && len(st.nodes) > lodNodeThreshold {
				a.drawOverviewNodes(paint, rect, p, st.nodes, a.selected, st.x, st.y, st.scale)
			}
			a.canvasPenZone(rect, rect.X+st.x, rect.Y+st.y, st.scale)
		}).DrawOver(func(paint *ui.Painter, rect ui.Rect) {
			// Paint canvas ink and lasso selection ABOVE all cards so users can annotate directly on cards.
			a.drawing.drawInk(paint, rect, p, "", rect.X+st.x, rect.Y+st.y, st.scale, &a.drawing.canvas)
			if selected := a.drawing.lasso; len(selected) > 0 {
				shape := inkPath(selected, rect.X+st.x, rect.Y+st.y, st.scale).Close()
				paint.FillPath(shape, p.accent.Alpha(.06))
				paint.StrokePath(shape.Dash(0, 5, 4), 1.5, p.accent)
			}
		}).Children(func() {
			camPoseMemo := ui.NewMemo(func() style.Transform {
				a.trackCanvas()
				a.trackUI()
				a.trackInk()
				recompute()
				return style.Transform{X: st.x, Y: st.y, Scale: st.scale}
			})

			editingMemo := ui.NewMemo(func() bool {
				a.trackUI()
				return a.editing()
			})
			showFoldMemo := ui.NewMemo(func() bool {
				a.trackCanvas()
				a.trackUI()
				recompute()
				return st.scale >= .48
			})
			showPageMemo := ui.NewMemo(func() bool {
				a.trackCanvas()
				a.trackUI()
				recompute()
				return st.scale >= .50
			})
			showSecToggleMemo := ui.NewMemo(func() bool {
				a.trackCanvas()
				a.trackUI()
				recompute()
				return st.scale >= .45
			})
			touchScaleInvMemo := ui.NewMemo(func() float32 {
				if !a.touchUI() {
					return 1
				}
				a.trackCanvas()
				a.trackUI()
				recompute()
				sc := max(st.scale, 0.45)
				if sc >= 1 {
					return 1
				}
				return 1 / sc
			})

			activeTrailKeyMemo := ui.NewMemo(func() string {
				a.trackUI()
				if a.selected == "" {
					return ""
				}
				return strings.Join(a.currentTrail(), "\x00")
			})
			isNodeSelected := ui.NewSelector(activeTrailKeyMemo)

			selectedIDMemo := ui.NewMemo(func() string {
				a.trackUI()
				return a.selected
			})
			isIDSelected := ui.NewSelector(selectedIDMemo)

			type mountedItem struct {
				key       string
				layoutGen uint64
				idx       int
			}

			var mountedWorld ui.Rect
			var mountedGen uint64
			var mountedLOD bool
			var cachedNodes []mountedItem
			var cachedSections []mountedItem
			var mountedSecOn bool

			rectContains := func(outer, inner ui.Rect) bool {
				return inner.X >= outer.X && inner.Y >= outer.Y &&
					inner.X+inner.W <= outer.X+outer.W &&
					inner.Y+inner.H <= outer.Y+outer.H
			}
			rectOverlaps := func(a, b ui.Rect) bool {
				return a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H
			}

			updateWindow := func() {
				recompute()
				lod := st.scale < lodOverviewScale && len(st.nodes) > lodNodeThreshold
				secOn := st.layoutMode == notebook.LayoutBoard && st.scale >= .35 && !lod
				if lod {
					if !mountedLOD {
						mountedLOD = true
						mountedWorld = ui.Rect{}
						cachedNodes = nil
						cachedSections = nil
						mountedSecOn = false
					}
					return
				}
				mountedLOD = false
				if len(st.nodes) <= lodNodeThreshold {
					if mountedGen != st.layoutGen || cachedNodes == nil || mountedSecOn != secOn {
						mountedGen = st.layoutGen
						mountedSecOn = secOn
						cachedNodes = make([]mountedItem, len(st.nodes))
						for i, nd := range st.nodes {
							cachedNodes[i] = mountedItem{
								key:       fmt.Sprintf("gnode-%d-%d-%s", i, nd.parent, nd.id),
								layoutGen: st.layoutGen,
								idx:       i,
							}
						}
						if secOn {
							cachedSections = make([]mountedItem, 0, len(st.sections))
							for i, sec := range st.sections {
								if sec.isLeafGroup {
									continue
								}
								cachedSections = append(cachedSections, mountedItem{
									key:       "sec-hdr-" + sec.id,
									layoutGen: st.layoutGen,
									idx:       i,
								})
							}
						} else {
							cachedSections = nil
						}
					}
					return
				}

				sc := max(st.scale, .05)
				vis := ui.Rect{X: -st.x / sc, Y: -st.y / sc, W: width / sc, H: height / sc}
				if mountedGen == st.layoutGen && mountedSecOn == secOn && mountedWorld.W > 0 &&
					rectContains(mountedWorld, vis) && mountedWorld.W <= vis.W*3.5 && mountedWorld.H <= vis.H*3.5 {
					return
				}
				padFactor := float32(0.50)
				if st.scale < 0.45 {
					padFactor = 0.25
				}
				padX := max(float32(360), vis.W*padFactor)
				padY := max(float32(360), vis.H*padFactor)
				mountedWorld = ui.Rect{
					X: vis.X - padX,
					Y: vis.Y - padY,
					W: vis.W + 2*padX,
					H: vis.H + 2*padY,
				}
				mountedGen = st.layoutGen
				mountedSecOn = secOn

				nextNodes := make([]mountedItem, 0, 64)
				for i, nd := range st.nodes {
					nb := ui.Rect{X: nd.x, Y: nd.y - nd.h/2, W: nd.w, H: nd.h}
					if rectOverlaps(mountedWorld, nb) {
						nextNodes = append(nextNodes, mountedItem{
							key:       fmt.Sprintf("gnode-%d-%d-%s", i, nd.parent, nd.id),
							layoutGen: st.layoutGen,
							idx:       i,
						})
					}
				}
				cachedNodes = nextNodes

				if secOn {
					nextSecs := make([]mountedItem, 0, 16)
					for i, sec := range st.sections {
						if sec.isLeafGroup {
							continue
						}
						headerH := float32(boardHeaderH)
						if sec.depth > 0 {
							headerH = boardSubHeaderH
						}
						sb := ui.Rect{X: sec.x, Y: sec.y, W: sec.w, H: headerH}
						if rectOverlaps(mountedWorld, sb) {
							nextSecs = append(nextSecs, mountedItem{
								key:       "sec-hdr-" + sec.id,
								layoutGen: st.layoutGen,
								idx:       i,
							})
						}
					}
					cachedSections = nextSecs
				} else {
					cachedSections = nil
				}
			}

			mountedSectionsMemo := ui.NewMemoFunc(func() []mountedItem {
				a.trackCanvas()
				a.trackUI()
				updateWindow()
				return cachedSections
			}, slices.Equal)

			mountedNodesMemo := ui.NewMemoFunc(func() []mountedItem {
				a.trackCanvas()
				a.trackUI()
				updateWindow()
				return cachedNodes
			}, slices.Equal)

			ui.Box().Key("cards-layer").Style(
				style.Position(style.Absolute),
				style.Left(0), style.Top(0),
				style.Width(style.Fill), style.Height(style.Fill),
				style.Origin(0, 0),
				ui.LivePose(camPoseMemo),
			).Children(func() {
				ignoreCardsInput := func() bool {
					a.trackInk()
					return a.drawing.canvasToolActive() && len(a.drawing.gesture.stroke.Points) == 0
				}

				// Framework header bars (clickable bold vertically-centered title + fold toggle in one aligned Row).
				ui.For(mountedSectionsMemo, func(it mountedItem) string { return it.key }, func(it mountedItem) {
					if it.idx < 0 || it.idx >= len(st.sections) {
						return
					}
					sec := st.sections[it.idx]
					headerH := float32(boardHeaderH)
					fontSize := float32(13.5)
					if sec.depth > 0 {
						headerH = boardSubHeaderH
						fontSize = 12.5
					}
					secID, secTitle, secCount := sec.id, sec.title, sec.count
					ct := cardThemeFor(p, sec.note)
					ui.Row().Key("sec-hdr-"+secID).Style(
						style.Position(style.Absolute), style.Left(sec.x), style.Top(sec.y), style.ZIndex(2),
						style.Width(sec.w), style.Height(headerH),
						style.Padding(0, 12, 0, 12), style.Gap(8), style.Align(style.Center),
					).IgnoreInput(ignoreCardsInput).Children(func() {
						hdrBtn := ui.ButtonBase().Key("sec-title-"+secID).Style(
							style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Align(style.Center),
						).Label("框架 " + secTitle).Disabled(editingMemo).FocusRingColor(p.accent).
							OnClick(func() {
								if a.drawing.strokeConsumed {
									a.drawing.strokeConsumed = false
									return
								}
								if secID != "" {
									a.selectGraphNode(secID, a.tree.trail(secID))
								}
							})
						a.attachCardOverlayHandlers(hdrBtn, vpEl, true)
						hdrBtn.Children(func() {
							ui.Text(secTitle).Style(
								style.FontSize(fontSize), style.FontWeight(700), style.LetterSpacing(-0.15),
								style.TextColor(func() style.Color {
									if secID != "" && isIDSelected.Is(secID) {
										return p.accent
									}
									return ct.headerInk
								}),
								style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0),
							)
						})
						if secID != "" && secID != a.tree.root {
							ui.Show(showSecToggleMemo, func() {
								secToggleHAttr := style.Height(float32(20))
								secToggleMinWAttr := style.MinWidth(float32(34))
								if a.touchUI() {
									secToggleHAttr = style.Height(func() style.Length { return style.Px(24 * touchScaleInvMemo.Get()) })
									secToggleMinWAttr = style.MinWidth(func() style.Length { return style.Px(40 * touchScaleInvMemo.Get()) })
								}
								secExpanded := a.expanded == nil || a.expanded[secID]
								toggle := ui.ButtonBase().Key("sec-toggle-"+secID).Style(
									secToggleHAttr, secToggleMinWAttr,
									style.Padding(0, 7, 0, 7), style.Gap(2.5),
									style.Radius(99), style.Align(style.Center), style.Justify(style.Center),
									style.Background(p.elevated.Alpha(.88)),
									style.BorderWidth(1), style.BorderColor(ct.border),
									style.NoShrink(true),
									style.Hover(style.Background(p.hover)),
									pressPoseAttr(false),
								).Label("折叠框架" + secTitle).Disabled(editingMemo).
									OnClick(func() { a.toggleBranch(secID) })
								a.attachCardOverlayHandlers(toggle, vpEl, false)
								toggle.Children(func() {
									ui.Icon(icChevronRight).Style(
										style.Width(9.5), style.Height(9.5),
										style.TextColor(ct.headerInk.Alpha(.75)), style.NoShrink(true),
										chevronPoseAttr(func() bool { return secExpanded }),
									)
									ui.Text(fmt.Sprint(secCount)).Style(
										style.FontSize(10), style.FontWeight(650), style.FontFeatures("tnum"),
										style.TextColor(ct.headerInk.Alpha(.75)), style.SingleLine(true),
									).ContentTransition(ctNumeric(false))
								})
							})
						}
					})
				})

				ui.For(mountedNodesMemo, func(it mountedItem) string { return it.key }, func(it mountedItem) {
					if it.idx < 0 || it.idx >= len(st.nodes) {
						return
					}
					node := st.nodes[it.idx]
					var path []string
					var trailKey string
					if it.idx < len(a.layoutCache.nodeTrails) {
						path = a.layoutCache.nodeTrails[it.idx]
						trailKey = a.layoutCache.nodeTrailKey[it.idx]
					} else {
						path = a.tree.trail(node.id)
						trailKey = strings.Join(path, "\x00")
					}
					nodeID, nodePath := node.id, path
					box := ui.Rect{X: node.x, Y: node.y - node.h/2, W: node.w, H: node.h}
					a.richGraphNode(p, it.key, node, nodePath, box,
						func() bool { return isNodeSelected.Is(trailKey) },
						editingMemo, showFoldMemo, showPageMemo, touchScaleInvMemo, vpEl,
						func() { a.selectGraphNode(nodeID, nodePath) },
					)
				})
			})
		})

		type actionBarKey struct {
			showBar    bool
			showLasso  bool
			selectedID string
			selectedX  float32
			selectedY  float32
			selectedW  float32
			selectedH  float32
			camX       float32
			camY       float32
			camScale   float32
			busy       bool
		}
		actionKey := ui.NewMemo(func() actionBarKey {
			a.trackCanvas()
			a.trackUI()
			a.trackInk()
			recompute()
			showBar := !a.drawing.canvasToolActive() && a.cardMenuOpen && st.hasSelectedBox && a.page == browse && !a.editing() && len(a.drawing.selected) == 0
			showLasso := len(a.drawing.selected) != 0
			var k actionBarKey
			k.showBar = showBar
			k.showLasso = showLasso
			k.busy = a.busy
			if showBar {
				k.selectedID = st.selectedNode.id
				k.selectedX = st.selectedBox.X
				k.selectedY = st.selectedBox.Y
				k.selectedW = st.selectedBox.W
				k.selectedH = st.selectedBox.H
			}
			if showLasso {
				k.camX, k.camY, k.camScale = st.x, st.y, st.scale
			}
			return k
		})
		ui.Dynamic(func() {
			ak := actionKey.Get()
			if ak.showBar {
				a.cardActionBar(p, st.selectedNode, st.selectedBox, width, height)
			}
			if ak.showLasso {
				a.lassoMenu(p, st.x, st.y, st.scale, width, height)
			}
		})

		dockKey := ui.NewMemo(func() struct {
			dockOpen bool
			isSplit  bool
			editing  bool
			dark     bool
		} {
			a.trackInk()
			a.trackUI()
			return struct {
				dockOpen bool
				isSplit  bool
				editing  bool
				dark     bool
			}{a.drawing.dockOpen, a.mode == splitMode, a.editing(), p.dark}
		})
		ui.Dynamic(func() {
			dk := dockKey.Get()
			if dk.dockOpen || dk.isSplit {
				a.inkDock(p, a.mode, width)
			} else {
				ui.Box().Key("ink-fab").Style(
					style.Position(style.Absolute), style.Bottom(16), style.Left(16), style.ZIndex(5),
					trFloatingBarStatic,
				).Children(func() {
					icons := dockIcons[0]
					if dk.dark {
						icons = dockIcons[1]
					}
					fabSize := float32(34)
					if a.touchUI() {
						fabSize = 44
					}
					designToolbarButton(p, icons[dockPen], "打开笔盒", fabSize, true, dk.editing, func() {
						a.drawing.dockOpen, a.drawing.tool, a.drawing.penBrowseMode = true, penTool, false
						a.notifyInk()
					})
				})
			}
		})
		a.minimap(p, width, height, func() ([]mapNode, []boardSection, ui.Rect, uint64, string, float32, float32, float32) {
			return st.nodes, st.sections, st.world, st.layoutGen, st.trailSig, st.x, st.y, st.scale
		})
	})
}

func (a *workspace) cardActionBar(p palette, node mapNode, box ui.Rect, width, height float32) {
	n := a.tree.notes[node.id]
	touch := a.touchUI()
	barH, btnH, btnPadX, fontSize, icSize := float32(34), float32(26), float32(7), float32(11.5), float32(12.5)
	estW := float32(256)
	if touch {
		barH, btnH, btnPadX, fontSize, icSize = 42, 34, 10, 12.5, 14
		estW = 304
	}
	barX := clamp(box.X+(box.W-estW)/2, 12, max(12, width-estW-12))
	barY := box.Y - (barH + 8)
	if barY < 10 {
		barY = clamp(box.Y+box.H+8, 12, max(12, height-barH-12))
	}

	ui.Row().Key("card-action-bar").Style(
		style.Position(style.Absolute), style.Left(barX), style.Top(barY), style.ZIndex(7),
		style.Height(barH), style.Padding(0, 6, 0, 6), style.Gap(2), style.Align(style.Center), style.Radius(10),
		style.Background(p.elevated), style.BorderWidth(1), style.BorderColor(p.border),
		style.Shadow(
			style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
			style.BoxShadow{X: 0, Y: 8, Blur: 22, Spread: -4, Color: p.modalShadow},
		),
		trFloatingBar,
	).Children(func() {
		actionBtn := func(key, textLabel, a11yLabel string, icon *ui.SVG, danger, disabled bool, onClick func()) {
			attr, fg, icFg := actionPillButtonAttrs(p, p.ink, danger, disabled)
			ui.ButtonBase().Key(key).Style(
				style.Height(btnH), style.Padding(0, btnPadX, 0, btnPadX), style.Gap(4), style.Radius(6),
				style.Align(style.Center), style.Justify(style.Center),
				attr,
			).Label(a11yLabel).Tooltip(a11yLabel).Disabled(disabled).OnClick(onClick).Children(func() {
				if icon != nil {
					ui.Icon(icon).Style(style.Width(icSize), style.Height(icSize), style.TextColor(icFg), style.NoShrink(true))
				}
				if textLabel != "" {
					ui.Text(textLabel).Style(style.FontSize(fontSize), style.FontWeight(550), style.TextColor(fg), style.SingleLine(true))
				}
			})
		}

		actionBtn("act-detail", "详情", "查看笔记详情", icBook, false, false, func() {
			a.cardMenuOpen = false
			a.page = detail
			a.notify()
		})
		actionBtn("act-edit", "编辑", "编辑笔记", icEdit, false, a.busy, func() {
			a.startEditNote()
			a.notify()
		})
		actionBtn("act-child", "子笔记", "新建子笔记", icPlus, false, a.busy, func() {
			a.startAddChild()
			a.notify()
		})
		if n.ID != "" {
			ui.Box().Style(style.Width(1), style.Height(14), style.Background(p.rule), style.Margin(0, 2))
			actionBtn("act-del", "", "删除笔记", icSettingDelete, true, a.busy, func() {
				a.confirmDeleteNote()
				a.notify()
			})
		}
	})
}

func (a *workspace) drawBoardSections(paint *ui.Painter, rect ui.Rect, p palette, sections []boardSection, selectedID string, layoutGen uint64, ox, oy, scale float32) {
	// Cache shaped section titles across pan frames in overview zoom.
	if a.secTitleCacheGen != layoutGen {
		a.secTitleCache = nil
		a.secTitleCacheGen = layoutGen
	}
	for _, sec := range sections {
		box := ui.Rect{
			X: rect.X + ox + sec.x*scale,
			Y: rect.Y + oy + sec.y*scale,
			W: sec.w * scale,
			H: sec.h * scale,
		}
		if !onScreen(ui.Rect{X: box.X - rect.X, Y: box.Y - rect.Y, W: box.W, H: box.H}, rect.W, rect.H) {
			continue
		}
		ct := cardThemeFor(p, sec.note)

		if sec.isLeafGroup {
			// Subtle 2D leaf-grid group frame in cards mode (eliminates spaghetti lines!).
			radius := 12 * scale
			fill := p.shell.Alpha(.55)
			border := p.border.Alpha(.65)
			if ct.tinted {
				fill = ct.bodyBg.Alpha(.48)
				border = ct.border.Alpha(.55)
			}
			if sec.active {
				border = p.accent.Alpha(.45)
			}
			paint.Fill(box, fill, radius)
			paint.Border(box, border, max(.75, 1*scale), radius)
			continue
		}

		// True MarginNote Nested Framework Container!
		radius := max(3, (14-float32(min(sec.depth, 3))*2)*scale)
		headerH := float32(boardHeaderH) * scale
		if sec.depth > 0 {
			headerH = float32(boardSubHeaderH) * scale
		}

		bodyFill := p.shell.Alpha(.9)
		if ct.tinted {
			alpha := float32(.62)
			if sec.depth > 0 {
				alpha = .82
			}
			bodyFill = ct.bodyBg.Alpha(alpha)
		} else if sec.depth%2 == 1 {
			bodyFill = p.surface.Alpha(.88)
		}
		paint.Fill(box, bodyFill, radius)

		// Colored MarginNote framework header band.
		headerBox := ui.Rect{X: box.X, Y: box.Y, W: box.W, H: headerH}
		paint.Fill(headerBox, ct.headerBg, radius)
		if headerH > radius {
			paint.Fill(ui.Rect{X: box.X, Y: box.Y + headerH - radius, W: box.W, H: radius}, ct.headerBg, 0)
		}
		frameBorder := ct.border
		strokeW := max(.75, 1.25*scale)
		if selectedID != "" && sec.id == selectedID {
			frameBorder = p.accent
			strokeW = max(1.5, 2*scale)
		}
		paint.Line(box.X, box.Y+headerH, box.X+box.W, box.Y+headerH, max(.6, 1*scale), ct.border.Alpha(.7))
		paint.Border(box, frameBorder, strokeW, radius)

		if scale >= .14 && scale < .35 {
			fontSize := 13.5 * scale
			if sec.depth > 0 {
				fontSize = 12.5 * scale
			}
			fs := max(3.5, fontSize)
			textY := box.Y + max(1, (headerH-fs*1.22)/2)
			maxW := max(0, box.W-24*scale)
			key := secTitleKey{secID: sec.id, fsTenths: int(fs*10 + 0.5), maxTenths: int(maxW*2 + 0.5)}
			if a.secTitleCache == nil {
				a.secTitleCache = make(map[secTitleKey]func(*ui.Painter, float32, float32, style.Color), 64)
			}
			drawFn, ok := a.secTitleCache[key]
			if !ok {
				title := sec.title
				maxChars := max(6, int((sec.w-42)/14))
				runes := []rune(title)
				if len(runes) > maxChars {
					title = string(runes[:maxChars]) + "…"
				}
				layout := paint.ShapeText(title, style.FontSize(fs), maxW)
				drawFn = func(pt *ui.Painter, x, y float32, col style.Color) {
					pt.Text(layout, x, y, col)
				}
				if len(a.secTitleCache) > 512 {
					clear(a.secTitleCache)
				}
				a.secTitleCache[key] = drawFn
			}
			drawFn(paint, box.X+12*scale, textY, ct.headerInk)
		}
	}
}

// pinchZoomCanvas handles both zoom scaling and simultaneous two-finger midpoint panning
// (Android multi-touch pinches shift midpoint between frames without sending separate scroll events).
func (a *workspace) pinchZoomCanvas(scaleFactor, sx, sy float32, now time.Time) {
	if !a.lastZoomAt.IsZero() && !now.IsZero() {
		dt := now.Sub(a.lastZoomAt)
		if dt >= 0 && dt < 150*time.Millisecond {
			dx, dy := sx-a.lastZoomX, sy-a.lastZoomY
			if abs(dx) < 160 && abs(dy) < 160 {
				a.panX += dx
				a.panY += dy
			}
		}
	}
	a.zoomAt(a.scale*scaleFactor, sx, sy)
	a.cancelCameraAnim()
	a.lastZoomX, a.lastZoomY, a.lastZoomAt = sx, sy, now
	a.canvasPointer = canvasPointer{}
}

func (a *workspace) canvasScrollInput(ev ui.ScrollEvent, sx, sy float32) bool {
	if a.editing() {
		return false
	}
	scale := a.scale
	if scale <= 0 {
		return false
	}
	a.lastZoomAt = time.Time{}
	if a.wheelZoomModMatches(ev.Mods) {
		a.zoomAt(scale*float32(math.Exp(float64(-ev.DY)/260)), sx, sy)
	} else {
		dx, dy := ev.DX, ev.DY
		if a.wheelPanModMatches(ev.Mods) && dx == 0 {
			dx, dy = dy, 0
		}
		a.panX -= dx
		a.panY -= dy
	}
	a.cancelCameraAnim()
	a.notifyCanvas()
	return true
}

// attachCardOverlayHandlers handles stylus ink and optional mouse drag-pan on interactive
// buttons inside the mindmap viewport so ButtonBase clicks work reliably without breaking
// dragging or pen drawing over cards (wheel scroll and pinch bubble directly to viewport).
func (a *workspace) attachCardOverlayHandlers(el, vpEl ui.Element, allowPan bool) {
	c := ui.Current()
	toViewport := func(lx, ly float32) (float32, float32) {
		wx, wy := el.LocalToWindow(lx, ly)
		if vpEl.Valid() {
			vx, vy := vpEl.LocalToWindow(0, 0)
			return wx - vx, wy - vy
		}
		return wx, wy
	}
	el.OnPointer(func(ev ui.PointerEvent) {
		if a.editing() || a.scale <= 0 {
			return
		}
		scale := a.scale
		now := c.Now()
		sx, sy := ev.Window.X, ev.Window.Y
		if vpEl.Valid() {
			vx, vy := vpEl.LocalToWindow(0, 0)
			sx, sy = sx-vx, sy-vy
		} else {
			sx, sy = toViewport(ev.X, ev.Y)
		}
		point := inkPoint{X: (sx - a.panX) / scale, Y: (sy - a.panY) / scale, Pressure: ev.Pressure}
		if a.inkInput(ev, now, "", point, scale, true) {
			a.notifyInk()
			return
		}
		if !allowPan {
			return
		}
		g := &a.canvasPointer
		switch ev.Kind {
		case ui.PointerPress:
			a.lastZoomAt = time.Time{}
			a.drawing.strokeConsumed = false
			if ev.Button == 0 {
				*g = canvasPointer{active: true, startX: ev.Window.X, startY: ev.Window.Y, left: a.panX, top: a.panY}
			}
		case ui.PointerMove:
			if !g.active {
				return
			}
			dx, dy := ev.Window.X-g.startX, ev.Window.Y-g.startY
			if !g.dragged && abs(dx)+abs(dy) > 5 {
				g.dragged = true
			}
			if g.dragged {
				a.panX, a.panY = g.left+dx, g.top+dy
				a.cancelCameraAnim()
				a.notifyCanvas()
			}
		case ui.PointerRelease, ui.PointerCancel:
			if !g.active {
				return
			}
			if g.dragged {
				a.drawing.strokeConsumed = true
			}
			*g = canvasPointer{}
			a.notifyCanvas()
		}
	})
}

func (a *workspace) canvasPointerInput(ev ui.PointerEvent, now time.Time, nodes []mapNode, sections []boardSection) {
	if a.editing() {
		return
	}
	scale := a.scale
	if scale <= 0 {
		return
	}
	point := inkPoint{X: (ev.X - a.panX) / scale, Y: (ev.Y - a.panY) / scale, Pressure: ev.Pressure}
	if a.inkInput(ev, now, "", point, scale, true) {
		a.notifyInk()
		return
	}
	g := &a.canvasPointer
	switch ev.Kind {
	case ui.PointerPress:
		a.lastZoomAt = time.Time{}
		if ev.Button != 0 && ev.Button != 2 {
			return
		}
		a.cancelCameraAnim()
		*g = canvasPointer{active: true, startX: ev.Window.X, startY: ev.Window.Y, left: a.panX, top: a.panY}
	case ui.PointerMove:
		if !g.active {
			return
		}
		dx, dy := ev.Window.X-g.startX, ev.Window.Y-g.startY
		g.dragged = g.dragged || abs(dx)+abs(dy) > 4
		if g.dragged {
			a.panX, a.panY = g.left+dx, g.top+dy
			a.cancelCameraAnim()
			a.notifyCanvas()
		}
	case ui.PointerRelease, ui.PointerCancel:
		if !g.active {
			return
		}
		click := ev.Kind != ui.PointerCancel && !g.dragged && ev.Button == 0
		*g = canvasPointer{}
		if click {
			if !a.drawing.canvasToolActive() {
				for i := len(nodes) - 1; i >= 0; i-- {
					n := nodes[i]
					if (ui.Rect{X: n.x, Y: n.y - n.h/2, W: n.w, H: n.h}).Contains(ui.Point{X: point.X, Y: point.Y}) {
						var path []string
						if i < len(a.layoutCache.nodeTrails) {
							path = a.layoutCache.nodeTrails[i]
						} else {
							path = mapNodeTrail(nodes, i)
						}
						a.selectGraphNode(n.id, path)
						return
					}
				}
				for i := len(sections) - 1; i >= 0; i-- {
					sec := sections[i]
					if sec.isLeafGroup || sec.id == "" {
						continue
					}
					headerH := float32(boardHeaderH)
					if sec.depth > 0 {
						headerH = boardSubHeaderH
					}
					if (ui.Rect{X: sec.x, Y: sec.y, W: sec.w, H: headerH}).Contains(ui.Point{X: point.X, Y: point.Y}) {
						a.selectGraphNode(sec.id, a.tree.trail(sec.id))
						return
					}
				}
			}
			a.cardMenuOpen = false
			a.drawing.lasso, a.drawing.selected = nil, nil
			a.notify()
			return
		}
		a.notifyCanvas()
	}
}

func (a *workspace) syncCamera(s, x, y float32, now time.Time) {
	a.camAnim.cancel()
	a.camAnim.s = spring1D{pos: float64(s), target: float64(s)}
	a.camAnim.x = spring1D{pos: float64(x), target: float64(x)}
	a.camAnim.y = spring1D{pos: float64(y), target: float64(y)}
	if now.IsZero() {
		now = time.Now()
	}
	a.camAnim.at = now
}

func (a *workspace) cancelCameraAnim() {
	a.camAnim.cancel()
	a.camAnim.s = spring1D{pos: float64(a.scale), target: float64(a.scale)}
	a.camAnim.x = spring1D{pos: float64(a.panX), target: float64(a.panX)}
	a.camAnim.y = spring1D{pos: float64(a.panY), target: float64(a.panY)}
}

func (a *workspace) zoom(scale float32) {
	a.scale, a.recenter = scale, true
	a.notifyCanvas()
}

func (a *workspace) zoomAt(scale, x, y float32) {
	scale = clamp(scale, .10, 3)
	if a.scale == 0 {
		a.zoom(scale)
		return
	}
	factor := scale / a.scale
	a.panX = x - (x-a.panX)*factor
	a.panY = y - (y-a.panY)*factor
	a.scale = scale
	a.notifyCanvas()
}

// drawGrid renders a zoom-responsive dot grid (octave scaling like Figma/MarginNote).
func drawGrid(paint *ui.Painter, rect ui.Rect, p palette, panX, panY, scale float32) {
	step := 28 * max(.15, scale)
	for step < 18 {
		step *= 2
	}
	for step > 44 {
		step /= 2
	}
	dotSize := clamp(1.5*scale, 1.1, 2.2)
	x0 := float32(math.Mod(float64(panX), float64(step)))
	if x0 < 0 {
		x0 += step
	}
	y0 := float32(math.Mod(float64(panY), float64(step)))
	if y0 < 0 {
		y0 += step
	}
	for y := y0; y < rect.H; y += step {
		for x := x0; x < rect.W; x += step {
			paint.Fill(ui.Rect{X: rect.X + x, Y: rect.Y + y, W: dotSize, H: dotSize}, p.dot, 0)
		}
	}
}

func strokeBezierEdge(paint *ui.Painter, p palette, rect ui.Rect, x1, y1, x2, y2 float32, active bool, baseW, activeW float32) {
	if !onScreen(ui.Rect{X: min(x1, x2), Y: min(y1, y2), W: max(2, abs(x2-x1)), H: max(2, abs(y1-y2))}, rect.W, rect.H) {
		return
	}
	mid := (x1 + x2) / 2
	path := (&ui.Path{}).MoveTo(rect.X+x1, rect.Y+y1).
		CubeTo(rect.X+mid, rect.Y+y1, rect.X+mid, rect.Y+y2, rect.X+x2, rect.Y+y2)
	color, weight := p.edge, baseW
	if active {
		color, weight = p.accent, activeW
	}
	paint.StrokePath(path, weight, color)
}

func drawMapEdges(paint *ui.Painter, rect ui.Rect, p palette, nodes []mapNode, sections []boardSection, ox, oy, scale float32) {
	baseW := max(.85, 1.4*scale)
	activeW := max(1.3, 2.2*scale)
	sc := max(scale, .01)
	visLeft := -ox/sc - 16
	visTop := -oy/sc - 16
	visRight := (rect.W-ox)/sc + 16
	visBottom := (rect.H-oy)/sc + 16
	edgeVisible := func(x1, y1, x2, y2 float32) bool {
		return max(x1, x2) >= visLeft && min(x1, x2) <= visRight &&
			max(y1, y2) >= visTop && min(y1, y2) <= visBottom
	}

	var activeNodes []int
	for i, node := range nodes {
		if node.parent < 0 || node.inGroup {
			continue
		}
		parent := nodes[node.parent]
		px, py := parent.x+parent.w, parent.y
		if !edgeVisible(px, py, node.x, node.y) {
			continue
		}
		if node.active {
			activeNodes = append(activeNodes, i)
			continue
		}
		strokeBezierEdge(paint, p, rect, ox+px*scale, oy+py*scale, ox+node.x*scale, oy+node.y*scale, false, baseW, activeW)
	}
	var activeSecs []int
	for i, sec := range sections {
		if !sec.isLeafGroup || sec.parentNode < 0 || sec.parentNode >= len(nodes) {
			continue
		}
		parent := nodes[sec.parentNode]
		px, py := parent.x+parent.w, parent.y
		sx, sy := sec.x, sec.y+sec.h/2
		if !edgeVisible(px, py, sx, sy) {
			continue
		}
		if sec.active {
			activeSecs = append(activeSecs, i)
			continue
		}
		strokeBezierEdge(paint, p, rect, ox+px*scale, oy+py*scale, ox+sx*scale, oy+sy*scale, false, baseW, activeW)
	}
	for _, i := range activeNodes {
		node := nodes[i]
		parent := nodes[node.parent]
		strokeBezierEdge(paint, p, rect, ox+(parent.x+parent.w)*scale, oy+parent.y*scale, ox+node.x*scale, oy+node.y*scale, true, baseW, activeW)
	}
	for _, i := range activeSecs {
		sec := sections[i]
		parent := nodes[sec.parentNode]
		strokeBezierEdge(paint, p, rect, ox+(parent.x+parent.w)*scale, oy+parent.y*scale, ox+sec.x*scale, oy+(sec.y+sec.h/2)*scale, true, baseW, activeW)
	}
}

// drawOverviewNodes renders ultra-fast level-of-detail cards directly on the canvas
// when large mindmaps are zoomed out into overview panorama mode.
func (a *workspace) drawOverviewNodes(paint *ui.Painter, rect ui.Rect, p palette, nodes []mapNode, selectedID string, ox, oy, scale float32) {
	sc := max(scale, .01)
	visLeft := -ox/sc - 40
	visTop := -oy/sc - 40
	visRight := (rect.W-ox)/sc + 40
	visBottom := (rect.H-oy)/sc + 40
	trailSig := a.layoutCache.trailSig

	for i, node := range nodes {
		nt := node.y - node.h/2
		if node.x+node.w < visLeft || node.x > visRight || nt+node.h < visTop || nt > visBottom {
			continue
		}
		box := ui.Rect{
			X: rect.X + ox + node.x*scale,
			Y: rect.Y + oy + nt*scale,
			W: max(2, node.w*scale),
			H: max(2, node.h*scale),
		}
		n := a.tree.notes[node.id]
		ct := cardThemeFor(p, n)
		selected := selectedID != "" && node.id == selectedID &&
			(i < len(a.layoutCache.nodeTrailKey) && a.layoutCache.nodeTrailKey[i] == trailSig)

		border := ct.border
		bw := max(.7, 1.2*scale)
		if node.depth == 0 && !selected {
			border = p.accent.Alpha(.55)
		}
		if node.isFrameHead {
			border = ct.border.Alpha(.28)
		} else if selected {
			border = p.accent
			bw = max(1.5, 2*scale)
		}

		bg := ct.bodyBg
		if node.isHeading {
			bg = ct.headerBg
		} else if node.isFrameHead {
			if p.dark {
				bg = p.surface.Alpha(.65)
			} else {
				bg = p.surface.Alpha(.88)
			}
		}
		if selected && node.isHeading && !ct.tinted {
			bg = p.tint
		}
		radius := max(1.5, 11*scale)
		if node.isFrameHead {
			radius = max(1.5, 8*scale)
		}
		paint.Fill(box, bg, radius)

		if node.isHeading {
			accentBar := ct.accent
			if node.depth == 0 {
				accentBar = p.accent
			}
			paint.Fill(ui.Rect{X: box.X, Y: box.Y, W: max(1.5, 4.5*scale), H: box.H}, accentBar, 0)
			if box.W > 14 && box.H > 6 {
				barH := max(1.5, 4*scale)
				barW := max(4, (box.W-10)*0.68)
				paint.Fill(ui.Rect{X: box.X + max(3, 8*scale), Y: box.Y + (box.H-barH)/2, W: barW, H: barH}, ct.headerInk.Alpha(.45), 1)
			}
		} else {
			headerH := min(box.H*0.35, max(2, 26*scale))
			if !node.isFrameHead && (strings.TrimSpace(n.Title) != "" || (n.Page != nil && *n.Page > 0)) {
				paint.Fill(ui.Rect{X: box.X, Y: box.Y, W: box.W, H: headerH}, ct.headerBg, radius)
				if box.W > 14 && headerH > 3 {
					titleH := max(1.2, 3.2*scale)
					paint.Fill(ui.Rect{X: box.X + max(2, 8*scale), Y: box.Y + (headerH-titleH)/2, W: (box.W - 12) * 0.55, H: titleH}, ct.headerInk.Alpha(.45), 1)
				}
			} else if !node.isFrameHead {
				headerH = max(1.5, 4*scale)
				paint.Fill(ui.Rect{X: box.X, Y: box.Y, W: box.W, H: headerH}, ct.accent.Alpha(.8), 0)
			} else {
				headerH = 0
			}
			bodyTop := box.Y + headerH + max(2, 6*scale)
			bodyAvailH := box.Y + box.H - bodyTop - max(2, 4*scale)
			if box.W > 12 && bodyAvailH > 3 {
				lineH := max(1.2, 3.5*scale)
				gap := max(1.5, 4*scale)
				maxLines := clampInt(int(bodyAvailH/(lineH+gap)), 1, 4)
				barX := box.X + max(2, 8*scale)
				barMaxW := max(3, box.W-max(4, 16*scale))
				barCol := p.ink.Alpha(.18)
				for li := 0; li < maxLines; li++ {
					wFrac := float32(0.88)
					if li == maxLines-1 && maxLines > 1 {
						wFrac = 0.56
					}
					paint.Fill(ui.Rect{X: barX, Y: bodyTop + float32(li)*(lineH+gap), W: barMaxW * wFrac, H: lineH}, barCol, 1)
				}
			}
		}
		paint.Border(box, border, bw, radius)
	}
}

func onScreen(b ui.Rect, width, height float32) bool {
	return b.X+b.W >= 0 && b.Y+b.H >= 0 && b.X <= width && b.Y <= height
}

func layoutBounds(nodes []mapNode, sections []boardSection) ui.Rect {
	if len(nodes) == 0 && len(sections) == 0 {
		return ui.Rect{}
	}
	var left, top, right, bottom float32
	init := false
	include := func(x, y, w, h float32) {
		if !init {
			left, top, right, bottom, init = x, y, x+w, y+h, true
			return
		}
		left, top = min(left, x), min(top, y)
		right, bottom = max(right, x+w), max(bottom, y+h)
	}
	for _, n := range nodes {
		include(n.x, n.y-n.h/2, n.w, n.h)
	}
	for _, s := range sections {
		include(s.x, s.y, s.w, s.h)
	}
	return ui.Rect{X: left, Y: top, W: right - left, H: bottom - top}
}

func (a *workspace) richGraphNode(
	p palette,
	key string,
	node mapNode,
	trail []string,
	box ui.Rect,
	isSelected func() bool,
	editingMemo *ui.Memo[bool],
	showFoldMemo *ui.Memo[bool],
	showPageMemo *ui.Memo[bool],
	touchScaleInvMemo *ui.Memo[float32],
	vpEl ui.Element,
	click func(),
) {
	n := a.tree.notes[node.id]
	title := noteTitle(n)
	rawTitle := strings.TrimSpace(n.Title)
	bodyText := noteCardText(n)
	ct := cardThemeFor(p, n)
	count := len(a.visibleKids(node.id))
	hasPage := n.Page != nil && *n.Page > 0
	canFold := node.hasKids && node.depth > 0
	hasMaskContent := !node.isHeading && (bodyText != "" || noteHasImage(n))

	border := ct.border
	borderW := float32(1.2)
	if node.depth == 0 {
		border = p.accent.Alpha(.55)
		borderW = 1.5
	}
	if node.isFrameHead {
		border = ct.border.Alpha(.28)
		borderW = 0.9
	}

	var idleAttr, selAttr style.Attr
	if node.isFrameHead {
		bg := p.surface.Alpha(.88)
		if p.dark {
			bg = p.surface.Alpha(.65)
		}
		idleAttr = style.Of(style.Background(bg), style.BorderColor(border))
		selAttr = idleAttr
	} else {
		idleShadow := style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 7, Spread: -1, Color: p.shadowSoft})
		selShadow := style.Shadow(
			style.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: 1, Color: p.accent},
			style.BoxShadow{X: 0, Y: 6, Blur: 18, Spread: -4, Color: p.accent.Alpha(.28)},
		)
		idleBg := ct.bodyBg
		selBg := ct.bodyBg
		if node.isHeading {
			idleBg = ct.headerBg
			selBg = ct.headerBg
			if !ct.tinted {
				selBg = p.tint
			}
		}
		idleAttr = style.Of(style.Background(idleBg), style.BorderColor(border), idleShadow)
		selAttr = style.Of(style.Background(selBg), style.BorderColor(p.accent), selShadow)
	}

	radius := float32(11)
	if node.isFrameHead {
		radius = 8
	}
	ignoreCardInput := func() bool {
		a.trackInk()
		return a.drawing.canvasToolActive() && len(a.drawing.gesture.stroke.Points) == 0
	}
	cardStyle := style.Of(
		style.Radius(radius), style.Overflow(style.Clip),
		style.BorderWidth(borderW),
		style.Dynamic(func() style.Attr {
			if isSelected() {
				return selAttr
			}
			return idleAttr
		}),
		trColorMicro,
	)

	var host, card ui.Element
	unclippedTouchFold := canFold && a.touchUI()
	if unclippedTouchFold {
		host = ui.Box().Key(key).Style(
			style.Position(style.Absolute), style.Left(box.X), style.Top(box.Y), style.Width(box.W), style.Height(box.H),
		).IgnoreInput(ignoreCardInput)
	} else {
		card = ui.Box().Key(key).Style(
			style.Position(style.Absolute), style.Left(box.X), style.Top(box.Y), style.Width(box.W), style.Height(box.H),
			cardStyle,
		).IgnoreInput(ignoreCardInput)
		host = card
	}
	nodeID := node.id
	nodeTrail := slices.Clone(trail)
	nodeCanFold := canFold
	nodeExpanded := node.expanded
	host.PopoverMenu(func(m *ui.Menu) {
		a.buildNoteContextMenu(m, p, nodeID, nodeTrail, nodeCanFold, nodeExpanded, noteMenuCard)
	})

	buildCardContent := func() {
		btn := ui.ButtonBase().Key("card-body").Style(style.Width(style.Fill), style.Height(style.Fill), style.Direction(style.Vertical), style.Align(style.Stretch)).
			Label(title).Disabled(editingMemo).FocusRingColor(p.accent).
			OnClick(func() {
				if a.drawing.strokeConsumed {
					a.drawing.strokeConsumed = false
					return
				}
				if hasMaskContent && a.reciteMode && !a.revealedNotes[node.id] {
					a.setNoteRevealed(node.id, true)
					hapticLight()
					a.notify()
					return
				}
				click()
			})
		a.attachCardOverlayHandlers(btn, vpEl, true)

		renderPageBadge := func() {
			if !hasPage {
				return
			}
			ui.Show(showPageMemo, func() {
				hasDocs := len(a.tree.book.Documents) > 0
				label := fmt.Sprintf("P.%d", *n.Page)
				if hasDocs {
					label += " ↗"
				}
				badgeBg := p.elevated.Alpha(.85)
				badgeBorder := ct.border.Alpha(.65)
				badgeFg := p.quiet
				if hasDocs {
					badgeBg = p.tint
					badgeBorder = p.tintBorder
					badgeFg = p.accent
				}
				badgeHAttr := style.Height(float32(17))
				badgePadAttr := style.Padding(0, float32(5.5), 0, float32(5.5))
				if a.touchUI() {
					badgeHAttr = style.Height(func() style.Length { return style.Px(22 * touchScaleInvMemo.Get()) })
					badgePadAttr = style.Padding(func() style.Edges { return style.Pad(0, 7*touchScaleInvMemo.Get()) })
				}
				pb := ui.ButtonBase().Key("page-badge").Style(
					badgeHAttr, badgePadAttr, style.Radius(99),
					style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					style.Background(badgeBg), style.BorderWidth(1), style.BorderColor(badgeBorder),
					style.Hover(style.Background(p.hover)),
					pressPoseAttr(false),
				).Label(label).Disabled(editingMemo).FocusRingColor(p.accent).
					OnClick(func() { a.jumpToNotePDF(n) })
				a.attachCardOverlayHandlers(pb, vpEl, false)
				pb.Children(func() {
					ui.Text(label).Style(style.FontSize(9.5), style.FontWeight(600), style.FontFeatures("tnum"), style.TextColor(badgeFg), style.SingleLine(true))
				})
			})
		}

		btn.Children(func() {
			if node.isHeading {
				ui.Row().Style(style.Width(style.Fill), style.Height(style.Fill), style.Align(style.Center)).Children(func() {
					accentBar := ct.accent
					if node.depth == 0 {
						accentBar = p.accent
					}
					ui.Box().Style(style.Width(4.5), style.Height(style.Fill), style.Background(accentBar), style.NoShrink(true))
					padR := float32(12)
					if canFold {
						padR = 46
					}
					ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Align(style.Center), style.Padding(8, padR, 8, 10), style.Gap(5)).Children(func() {
						fontSize := float32(13.5)
						if node.depth == 0 {
							fontSize = 14.5
						}
						ui.Text(title).Style(
							style.FontSize(fontSize), style.FontWeight(700), style.LetterSpacing(-0.15), style.LineHeight(1.3),
							style.TextColor(func() style.Color {
								if isSelected() {
									return p.accent
								}
								return ct.headerInk
							}),
							style.MaxLines(2), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0),
						)
						renderPageBadge()
					})
				})
				return
			}

			// Full MarginNote Content Card: Colored Header + Body + Inline Images (scaled cleanly via cards-layer Pose).
			if !node.isFrameHead && (rawTitle != "" || hasPage) {
				padR := float32(11)
				if canFold {
					padR = 46
				}
				ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Align(style.Center), style.Padding(7, padR, 7, 11), style.Gap(6), style.Background(ct.headerBg)).Children(func() {
					ui.Text(title).Style(
						style.FontSize(13), style.FontWeight(650), style.LetterSpacing(-0.1), style.LineHeight(1.32),
						style.TextColor(func() style.Color {
							if isSelected() {
								return p.accent
							}
							return ct.headerInk
						}),
						style.MaxLines(2), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0),
					)
					renderPageBadge()
				})
				ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(ct.border.Alpha(.5)))
			} else if !node.isFrameHead {
				ui.Box().Style(style.Width(style.Fill), style.Height(5), style.NoShrink(true), style.Background(ct.accent.Alpha(.8)))
			}

			padX := float32(11)
			padY := float32(9)
			renderFullBody := func() {
				innerW := max(16, box.W-2*padX)
				ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(padY, padX), style.Gap(7)).Children(func() {
					imgIdx := 0
					renderImg := func(ref string) {
						if ref == "" {
							return
						}
						dispH := float32(64)
						if imgIdx < len(node.imageHeight) {
							dispH = node.imageHeight[imgIdx]
						}
						imgIdx++
						framePad := float32(4.5)
						frameW := max(12, innerW)
						imgW := max(8, frameW-2*framePad)
						ui.Box().Key("img-"+ref).Style(style.Width(frameW), style.NoShrink(true), style.Padding(framePad), style.Radius(6), style.Align(style.Center), style.Justify(style.Center), style.Background(p.mediaPaper), style.BorderWidth(1), style.BorderColor(ct.border.Alpha(.45))).Children(func() {
							ui.Box().Style(style.Width(imgW), style.Height(max(6, dispH))).Draw(func(p *ui.Painter, rect ui.Rect) {
								a.paintMediaThumbnail(p, rect, ref)
							})
						})
					}

					if n.Clip != "" {
						renderImg(n.Clip)
					}

					renderTextBlock := func(blk notebook.ContentBlock, fallbackTxt string) {
						cleaned := cleanCardBody(fallbackTxt)
						if cleaned == "" && len(blk.Spans) > 0 {
							cleaned = cleanCardBody(blockPlainText(blk))
						}
						if cleaned == "" {
							return
						}
						renderRichBlock(p, blk, cleaned, 12.2, 1.48, false)
					}

					useBlocks := n.BlocksCoverBody(bodyText)
					if !useBlocks && bodyText != "" {
						renderTextBlock(notebook.ContentBlock{Text: bodyText}, bodyText)
					}

					renderedBlocks := 0
					renderDivider := func(bi int) {
						if useBlocks && len(n.Blocks) > 1 && renderedBlocks > 0 {
							ui.Box().Key(fmt.Sprintf("div-%d", bi)).Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(ct.border.Alpha(.38)))
						}
					}

					for bi, blk := range n.Blocks {
						if blk.Image != "" {
							renderDivider(bi)
							renderImg(blk.Image)
							renderedBlocks++
						} else if useBlocks && blockPlainText(blk) != "" {
							renderDivider(bi)
							renderTextBlock(blk, blk.Text)
							renderedBlocks++
						}
					}
				})
			}

			if !hasMaskContent {
				renderFullBody()
				return
			}
			ui.Show(func() bool {
				a.trackUI()
				return a.reciteMode && !a.revealedNotes[node.id]
			}, func() {
				ui.Box().Key("crec-"+node.id).Style(
					style.Width(style.Fill), style.Grow(1), style.MinHeight(0),
					style.Align(style.Center), style.Justify(style.Center),
					style.Padding(padY, padX), style.Background(p.tint.Alpha(.7)),
					trCrossfadePress,
				).Children(func() {
					ui.Text("点击揭晓内容").Style(
						style.FontSize(12), style.FontWeight(600),
						style.TextColor(p.accent), style.SingleLine(true),
					)
				})
			}, renderFullBody)
		})
	}

	renderFoldToggle := func() {
		if !canFold {
			return
		}
		ui.Show(showFoldMemo, func() {
			toggleBg := p.tint
			toggleBorder := p.accent.Alpha(.55)
			toggleFg := p.accent
			labelTxt := fmt.Sprintf("+%d", count)
			if node.expanded {
				toggleBg = p.elevated.Alpha(.92)
				toggleBorder = ct.border
				toggleFg = p.secondary
				labelTxt = fmt.Sprint(count)
			}
			pillHAttr := style.Height(float32(20))
			pillPadAttr := style.Padding(0, float32(6), 0, float32(6))
			topOffset := float32(7)
			if node.isHeading {
				topOffset = max(2, (box.H-20)/2)
			}
			pillTopAttr := style.Top(topOffset)
			if a.touchUI() {
				pillHAttr = style.Height(func() style.Length { return style.Px(24 * touchScaleInvMemo.Get()) })
				pillPadAttr = style.Padding(func() style.Edges { return style.Pad(0, 7.5*touchScaleInvMemo.Get()) })
				if node.isHeading {
					pillTopAttr = style.Top(func() style.Length { return style.Px((box.H - 24*touchScaleInvMemo.Get()) / 2) })
				}
			}
			toggle := ui.ButtonBase().Key("toggle-"+node.id).Style(
				style.Position(style.Absolute), style.Right(7), pillTopAttr, style.ZIndex(3),
				pillHAttr, pillPadAttr, style.Gap(2.5),
				style.Radius(99), style.Align(style.Center), style.Justify(style.Center),
				style.Background(toggleBg), style.BorderWidth(1), style.BorderColor(toggleBorder),
				style.Hover(style.Background(p.hover)),
				pressPoseAttr(false),
			).Label("展开或折叠" + title).Disabled(editingMemo).
				OnClick(func() { a.toggleBranch(node.id) })
			a.attachCardOverlayHandlers(toggle, vpEl, false)
			toggle.Children(func() {
				ui.Icon(icChevronRight).Style(
					style.Width(10), style.Height(10),
					style.TextColor(toggleFg), style.NoShrink(true),
					chevronPoseAttr(func() bool { return node.expanded }),
				)
				ui.Text(labelTxt).Style(style.FontSize(10), style.FontWeight(650), style.FontFeatures("tnum"), style.TextColor(toggleFg), style.SingleLine(true)).
					ContentTransition(ctNumeric(!node.expanded))
			})
		})
	}

	if unclippedTouchFold {
		host.Children(func() {
			card = ui.Box().Key(key+"-clip").Style(style.Width(style.Fill), style.Height(style.Fill), cardStyle)
			card.Children(buildCardContent)
			renderFoldToggle()
		})
	} else {
		card.Children(func() {
			buildCardContent()
			renderFoldToggle()
		})
	}
}

func (a *workspace) withInkBounds(world ui.Rect) ui.Rect {
	ink := &a.drawing.canvas.bounds
	ink.update(a.drawing.data.Ink)
	hasWorld := world.W > 0 || world.H > 0
	extend := func(r ui.Rect) {
		if r.W <= 0 && r.H <= 0 {
			return
		}
		if !hasWorld {
			world = r
			hasWorld = true
			return
		}
		world = unionRect(world, r)
	}
	if len(ink.boxes) > 0 {
		extend(ink.extent)
	}
	return world
}

func fillRGBARect(dst *image.RGBA, x0, y0, x1, y1 int, col style.Color) {
	b := dst.Bounds()
	x0 = max(b.Min.X, x0)
	y0 = max(b.Min.Y, y0)
	x1 = min(b.Max.X, x1)
	y1 = min(b.Max.Y, y1)
	if x1 <= x0 || y1 <= y0 || col.A == 0 {
		return
	}
	sr, sg, sb, sa := uint32(col.R), uint32(col.G), uint32(col.B), uint32(col.A)
	if sa == 255 {
		px := color.RGBA{R: col.R, G: col.G, B: col.B, A: 255}
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				dst.SetRGBA(x, y, px)
			}
		}
		return
	}
	inv := 255 - sa
	for y := y0; y < y1; y++ {
		off := dst.PixOffset(x0, y)
		for x := x0; x < x1; x++ {
			dr, dg, db, da := uint32(dst.Pix[off]), uint32(dst.Pix[off+1]), uint32(dst.Pix[off+2]), uint32(dst.Pix[off+3])
			dst.Pix[off] = uint8((sr*sa + dr*inv) / 255)
			dst.Pix[off+1] = uint8((sg*sa + dg*inv) / 255)
			dst.Pix[off+2] = uint8((sb*sa + db*inv) / 255)
			dst.Pix[off+3] = uint8(sa + (da*inv)/255)
			off += 4
		}
	}
}

func (a *workspace) minimap(p palette, width, height float32, getState func() ([]mapNode, []boardSection, ui.Rect, uint64, string, float32, float32, float32)) {
	miniW, miniH, inset := float32(126), float32(82), float32(9)
	if width < 700 {
		miniW, miniH, inset = 104, 66, 7
	}
	computeGeom := func() (nodes []mapNode, sections []boardSection, extent, cam ui.Rect, layoutGen uint64, trailSig string, camX, camY, camScale, k, x0, y0 float32) {
		nodes, sections, extent, layoutGen, trailSig, camX, camY, camScale = getState()
		if camScale <= 0 {
			camScale = 1
		}
		cam = ui.Rect{X: -camX / camScale, Y: -camY / camScale, W: width / camScale, H: height / camScale}
		extent = unionRect(extent, cam)
		extent = a.withInkBounds(extent)
		k = min((miniW-2*inset)/max(1, extent.W), (miniH-2*inset)/max(1, extent.H))
		x0, y0 = (miniW-extent.W*k)/2, (miniH-extent.H*k)/2
		return
	}
	center := func(x, y float32) {
		_, _, extent, _, _, _, _, _, _, k, x0, y0 := computeGeom()
		if k <= 0 {
			return
		}
		a.panX = width/2 - (extent.X+(x-x0)/k)*a.scale
		a.panY = height/2 - (extent.Y+(y-y0)/k)*a.scale
		a.cancelCameraAnim()
		a.notifyCanvas()
	}

	type miniCacheKey struct {
		layoutGen uint64
		dark      bool
		trailSig  string
		inkRev    uint64
		inkCount  int
		extent    ui.Rect
		miniW     float32
		miniH     float32
		dpi       float32
	}
	var cachedKey miniCacheKey
	var cachedBmp *ui.Bitmap

	ui.Show(func() bool {
		a.trackCanvas()
		a.trackInk()
		a.trackUI()
		if (width < 520 && a.drawing.dockOpen) || (width < 380 && a.mode == splitMode) {
			return false
		}
		_, _, world, _, _, _, _, camScale := getState()
		if camScale <= 0 {
			camScale = 1
		}
		return world.W*camScale > width*1.5 || world.H*camScale > height*1.5
	}, func() {
		var miniEl ui.Element
		button := ui.ButtonBase().Key("minimap").Ref(&miniEl).Style(
			style.Position(style.Absolute), style.Right(16),
			style.Bottom(func() style.Length {
				a.trackInk()
				if a.drawing.dockOpen {
					return style.Px(78)
				}
				return style.Px(16)
			}),
			style.ZIndex(5), style.Width(miniW), style.Height(miniH), style.Radius(10),
			style.Background(p.elevated), style.BorderWidth(1), style.BorderColor(p.border),
			style.Shadow(style.BoxShadow{X: 0, Y: 3, Blur: 12, Spread: -2, Color: p.shadow}),
			ui.Animate(&ui.Transition{Animation: animLayout, Position: true, Colors: true, Shadow: true}),
		).Label("导航缩略图").
			OnPointer(func(ev ui.PointerEvent) {
				switch ev.Kind {
				case ui.PointerPress:
					if ev.Button != 0 {
						return
					}
					a.minimapDragging = true
					center(ev.X, ev.Y)
				case ui.PointerMove:
					if !a.minimapDragging {
						return
					}
					center(ev.X, ev.Y)
				case ui.PointerRelease, ui.PointerCancel:
					if !a.minimapDragging {
						return
					}
					a.minimapDragging = false
					a.notifyCanvas()
				}
			})

		ui.Effect(func() {
			a.trackCanvas()
			a.trackUI()
			a.trackInk()
			if miniEl.Valid() {
				miniEl.Repaint()
			}
		})

		button.Draw(func(paint *ui.Painter, rect ui.Rect) {
			nodes, sections, extent, cam, layoutGen, trailSig, _, _, _, k, x0, y0 := computeGeom()
			ink := &a.drawing.canvas.bounds
			dpi := max(float32(1), paint.Scale())
			key := miniCacheKey{
				layoutGen: layoutGen,
				dark:      p.dark,
				trailSig:  trailSig,
				inkRev:    ink.revision,
				inkCount:  len(ink.boxes),
				extent:    extent,
				miniW:     miniW,
				miniH:     miniH,
				dpi:       dpi,
			}
			if cachedBmp == nil || cachedKey != key {
				cachedKey = key
				pw := max(1, int(math.Round(float64(miniW*dpi))))
				ph := max(1, int(math.Round(float64(miniH*dpi))))
				rgba := image.NewRGBA(image.Rect(0, 0, pw, ph))
				drawBitmapRect := func(r ui.Rect, col style.Color) {
					rx := x0 + (r.X-extent.X)*k
					ry := y0 + (r.Y-extent.Y)*k
					rw := max(1, r.W*k)
					rh := max(1, r.H*k)
					px0 := int(math.Floor(float64(rx * dpi)))
					py0 := int(math.Floor(float64(ry * dpi)))
					px1 := max(px0+1, int(math.Ceil(float64((rx+rw)*dpi))))
					py1 := max(py0+1, int(math.Ceil(float64((ry+rh)*dpi))))
					fillRGBARect(rgba, px0, py0, px1, py1, col)
				}
				for _, sec := range sections {
					col := p.rule.Alpha(.45)
					if !sec.isLeafGroup {
						ct := cardThemeFor(p, sec.note)
						if ct.tinted {
							col = ct.headerBg.Alpha(.8)
						}
					}
					drawBitmapRect(ui.Rect{X: sec.x, Y: sec.y, W: sec.w, H: sec.h}, col)
				}
				for _, n := range nodes {
					ct := cardThemeFor(p, a.tree.notes[n.id])
					col := p.quiet.Alpha(.55)
					if ct.tinted {
						col = ct.accent.Alpha(.55)
					}
					if n.active {
						col = p.accent.Alpha(.82)
					}
					drawBitmapRect(ui.Rect{X: n.x, Y: n.y - n.h/2, W: n.w, H: n.h}, col)
				}
				for _, bounds := range ink.boxes {
					drawBitmapRect(bounds, p.quiet.Alpha(.4))
				}
				cachedBmp = ui.NewBitmap(rgba)
			}
			if cachedBmp != nil {
				paint.ImageRegion(cachedBmp, ui.Rect{}, rect, ui.ImageOptions{})
			}
			r := ui.Rect{
				X: rect.X + x0 + (cam.X-extent.X)*k,
				Y: rect.Y + y0 + (cam.Y-extent.Y)*k,
				W: max(1, cam.W*k),
				H: max(1, cam.H*k),
			}
			paint.Fill(r, p.accent.Alpha(.12), 2)
			paint.Border(r, p.accent, 1, 0)
		})
	})
}

func rectPath(b ui.Rect) *ui.Path {
	return (&ui.Path{}).MoveTo(b.X, b.Y).LineTo(b.X+b.W, b.Y).
		LineTo(b.X+b.W, b.Y+b.H).LineTo(b.X, b.Y+b.H).Close()
}

func (a *workspace) lassoMenu(p palette, camX, camY, camScale, width, height float32) {
	b := inkBounds(a.drawing.lasso)
	touch := a.touchUI()
	barH, btnH, btnPadX, fontSize, menuW := float32(30), float32(24), float32(6), float32(11.5), float32(116)
	if touch {
		barH, btnH, btnPadX, fontSize, menuW = 40, 32, 10, 12.5, 148
	}
	x := clamp(camX+(b.X+b.W/2)*camScale-menuW/2, 4, max(4, width-menuW))
	y := clamp(camY+b.Y*camScale-(barH+6), 4, max(4, height-barH-4))
	ui.Row().Key("lasso-menu").Style(
		style.Position(style.Absolute), style.Left(x), style.Top(y), style.ZIndex(6),
		style.Height(barH), style.Padding(0, 6, 0, 6), style.Gap(3), style.Align(style.Center),
		style.Background(p.elevated), style.Radius(10), style.BorderWidth(1), style.BorderColor(p.border),
		style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: p.shadow}),
		trFloatingBar,
	).Children(func() {
		for _, opt := range []segment[string]{{"换色", "color"}, {"删除", "delete"}} {
			opt := opt
			if opt.value == "delete" {
				ui.Box().Style(style.Width(1), style.Height(14), style.Background(p.rule), style.Margin(0, 2))
			}
			attr, fg, _ := actionPillButtonAttrs(p, p.secondary, opt.value == "delete", false)
			ui.ButtonBase().Key(opt.value).Style(
				style.Height(btnH), style.Padding(0, btnPadX, 0, btnPadX),
				style.Align(style.Center), style.Justify(style.Center), style.Radius(6),
				attr,
			).Label(opt.title).OnClick(func() {
				a.editLasso(opt.value)
				if opt.value == "delete" {
					a.showActionMessage("已删除选中笔迹", "撤销", func() {
						a.stepDrawing(true)
						a.notify()
					})
				}
				a.notify()
			}).Children(func() {
				ui.Text(opt.title).Style(style.FontSize(fontSize), style.TextColor(fg))
			})
		}
	})
}

func actionPillButtonAttrs(p palette, normalFg style.Color, danger, disabled bool) (attr style.Attr, fg, icFg style.Color) {
	fg, icFg = normalFg, p.secondary
	if danger {
		fg, icFg = p.danger, p.danger
	}
	if disabled {
		fg, icFg = p.quiet.Alpha(.4), p.quiet.Alpha(.4)
		return pressPoseAttr(true), fg, icFg
	}
	hoverBg, pressBg := p.hover, p.pressed
	if danger {
		hoverBg, pressBg = p.dangerWash, p.dangerWash
	}
	return style.Of(
		style.Hover(style.Background(hoverBg)),
		style.Pressed(style.Background(pressBg)),
		pressPoseAttr(false),
	), fg, icFg
}
