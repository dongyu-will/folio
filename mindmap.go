package main

import (
	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
	"math"
	"slices"
	"strings"
	"time"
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
	truncated   bool // true when max layout depth prevents in-place expansion; click navigates into scope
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
	valid         bool
	gen           uint64
	treeID        uint64
	layoutMode    string
	scope         string
	mediaDimsRev  uint64
	hasDocs       bool
	expandedNil   bool
	expandedRev   uint64
	emptySelID    string
	selected      string
	trailSig      string
	nodes         []mapNode
	sections      []boardSection
	nodeTrails    [][]string
	nodeTrailKey  []string
	worldBase     ui.Rect
	picked        int
	pickedNode    int
	pickedSection int
	activeNodes   []int
	spatial       mindmapSpatialIndex
}

const (
	spatialCellSize      = float32(512)
	spatialWideThreshold = 64
)

type spatialCellKey struct {
	cx, cy int32
}

type spatialEdge struct {
	x1, y1, x2, y2 float32
	nodeIdx        int
	secIdx         int
}

type mindmapSpatialIndex struct {
	valid bool

	nodeCells map[spatialCellKey][]int
	secCells  map[spatialCellKey][]int
	edgeCells map[spatialCellKey][]int

	wideNodes []int
	wideSecs  []int
	wideEdges []int

	edges []spatialEdge

	hasNodeBounds                              bool
	minNodeCX, maxNodeCX, minNodeCY, maxNodeCY int32
	hasSecBounds                               bool
	minSecCX, maxSecCX, minSecCY, maxSecCY     int32
	hasEdgeBounds                              bool
	minEdgeCX, maxEdgeCX, minEdgeCY, maxEdgeCY int32

	nodeStamp []uint32
	secStamp  []uint32
	edgeStamp []uint32
	nodeGen   uint32
	secGen    uint32
	edgeGen   uint32

	nodeScratch       []int
	secScratch        []int
	edgeScratch       []int
	activeEdgeScratch []int
}

func spatialCellCoord(v float32) int32 {
	return int32(math.Floor(float64(v / spatialCellSize)))
}

func spatialOverlaps(ax0, ay0, ax1, ay1 float32, r ui.Rect) bool {
	return ax1 >= r.X && ax0 <= r.X+r.W && ay1 >= r.Y && ay0 <= r.Y+r.H
}

func spatialCellSpanTooWide(cx0, cx1, cy0, cy1 int32) bool {
	sx := int64(cx1) - int64(cx0) + 1
	sy := int64(cy1) - int64(cy0) + 1
	return sx > spatialWideThreshold || sy > spatialWideThreshold || sx*sy > spatialWideThreshold
}

func spatialEnsureStamp(stamp []uint32, n int) []uint32 {
	if cap(stamp) < n {
		return make([]uint32, n)
	}
	stamp = stamp[:n]
	return stamp
}

func spatialBumpGen(stamp []uint32, gen *uint32) uint32 {
	*gen++
	if *gen == 0 {
		clear(stamp)
		*gen = 1
	}
	return *gen
}

func (s *mindmapSpatialIndex) build(nodes []mapNode, sections []boardSection) {
	if s.nodeCells == nil {
		s.nodeCells = make(map[spatialCellKey][]int, max(16, len(nodes)/4))
	} else {
		clear(s.nodeCells)
	}
	if s.secCells == nil {
		s.secCells = make(map[spatialCellKey][]int, max(8, len(sections)/2))
	} else {
		clear(s.secCells)
	}
	if s.edgeCells == nil {
		s.edgeCells = make(map[spatialCellKey][]int, max(16, len(nodes)/4))
	} else {
		clear(s.edgeCells)
	}
	s.wideNodes = s.wideNodes[:0]
	s.wideSecs = s.wideSecs[:0]
	s.wideEdges = s.wideEdges[:0]
	s.edges = s.edges[:0]
	s.hasNodeBounds, s.hasSecBounds, s.hasEdgeBounds = false, false, false

	for i, nd := range nodes {
		x0, y0 := nd.x, nd.y-nd.h/2
		x1, y1 := x0+nd.w, y0+nd.h
		cx0, cx1 := spatialCellCoord(x0), spatialCellCoord(x1)
		cy0, cy1 := spatialCellCoord(y0), spatialCellCoord(y1)
		if spatialCellSpanTooWide(cx0, cx1, cy0, cy1) {
			s.wideNodes = append(s.wideNodes, i)
		} else {
			if !s.hasNodeBounds {
				s.hasNodeBounds = true
				s.minNodeCX, s.maxNodeCX, s.minNodeCY, s.maxNodeCY = cx0, cx1, cy0, cy1
			} else {
				s.minNodeCX, s.maxNodeCX = min(s.minNodeCX, cx0), max(s.maxNodeCX, cx1)
				s.minNodeCY, s.maxNodeCY = min(s.minNodeCY, cy0), max(s.maxNodeCY, cy1)
			}
			for cy := cy0; cy <= cy1; cy++ {
				for cx := cx0; cx <= cx1; cx++ {
					k := spatialCellKey{cx: cx, cy: cy}
					s.nodeCells[k] = append(s.nodeCells[k], i)
				}
			}
		}
		if nd.parent >= 0 && nd.parent < len(nodes) && !nd.inGroup {
			parent := nodes[nd.parent]
			s.edges = append(s.edges, spatialEdge{
				x1: parent.x + parent.w, y1: parent.y,
				x2: nd.x, y2: nd.y,
				nodeIdx: i, secIdx: -1,
			})
		}
	}

	for i, sec := range sections {
		x0, y0 := sec.x, sec.y
		x1, y1 := x0+sec.w, y0+sec.h
		cx0, cx1 := spatialCellCoord(x0), spatialCellCoord(x1)
		cy0, cy1 := spatialCellCoord(y0), spatialCellCoord(y1)
		if spatialCellSpanTooWide(cx0, cx1, cy0, cy1) {
			s.wideSecs = append(s.wideSecs, i)
		} else {
			if !s.hasSecBounds {
				s.hasSecBounds = true
				s.minSecCX, s.maxSecCX, s.minSecCY, s.maxSecCY = cx0, cx1, cy0, cy1
			} else {
				s.minSecCX, s.maxSecCX = min(s.minSecCX, cx0), max(s.maxSecCX, cx1)
				s.minSecCY, s.maxSecCY = min(s.minSecCY, cy0), max(s.maxSecCY, cy1)
			}
			for cy := cy0; cy <= cy1; cy++ {
				for cx := cx0; cx <= cx1; cx++ {
					k := spatialCellKey{cx: cx, cy: cy}
					s.secCells[k] = append(s.secCells[k], i)
				}
			}
		}
		if sec.isLeafGroup && sec.parentNode >= 0 && sec.parentNode < len(nodes) {
			parent := nodes[sec.parentNode]
			s.edges = append(s.edges, spatialEdge{
				x1: parent.x + parent.w, y1: parent.y,
				x2: sec.x, y2: sec.y + sec.h/2,
				nodeIdx: -1, secIdx: i,
			})
		}
	}

	for i, e := range s.edges {
		x0, x1 := min(e.x1, e.x2), max(e.x1, e.x2)
		y0, y1 := min(e.y1, e.y2), max(e.y1, e.y2)
		cx0, cx1 := spatialCellCoord(x0), spatialCellCoord(x1)
		cy0, cy1 := spatialCellCoord(y0), spatialCellCoord(y1)
		if spatialCellSpanTooWide(cx0, cx1, cy0, cy1) {
			s.wideEdges = append(s.wideEdges, i)
			continue
		}
		if !s.hasEdgeBounds {
			s.hasEdgeBounds = true
			s.minEdgeCX, s.maxEdgeCX, s.minEdgeCY, s.maxEdgeCY = cx0, cx1, cy0, cy1
		} else {
			s.minEdgeCX, s.maxEdgeCX = min(s.minEdgeCX, cx0), max(s.maxEdgeCX, cx1)
			s.minEdgeCY, s.maxEdgeCY = min(s.minEdgeCY, cy0), max(s.maxEdgeCY, cy1)
		}
		for cy := cy0; cy <= cy1; cy++ {
			for cx := cx0; cx <= cx1; cx++ {
				k := spatialCellKey{cx: cx, cy: cy}
				s.edgeCells[k] = append(s.edgeCells[k], i)
			}
		}
	}

	s.nodeStamp = spatialEnsureStamp(s.nodeStamp, len(nodes))
	s.secStamp = spatialEnsureStamp(s.secStamp, len(sections))
	s.edgeStamp = spatialEnsureStamp(s.edgeStamp, len(s.edges))
	clear(s.nodeStamp)
	clear(s.secStamp)
	clear(s.edgeStamp)
	s.nodeGen, s.secGen, s.edgeGen = 0, 0, 0
	s.valid = true
}

func (s *mindmapSpatialIndex) queryNodes(r ui.Rect, nodes []mapNode) []int {
	out := s.nodeScratch[:0]
	if len(nodes) == 0 {
		s.nodeScratch = out
		return out
	}
	if !s.valid || len(s.nodeStamp) != len(nodes) {
		for i, nd := range nodes {
			if spatialOverlaps(nd.x, nd.y-nd.h/2, nd.x+nd.w, nd.y+nd.h/2, r) {
				out = append(out, i)
			}
		}
		s.nodeScratch = out
		return out
	}
	qcx0, qcx1 := spatialCellCoord(r.X), spatialCellCoord(r.X+r.W)
	qcy0, qcy1 := spatialCellCoord(r.Y), spatialCellCoord(r.Y+r.H)
	if s.hasNodeBounds {
		qcx0, qcx1 = max(qcx0, s.minNodeCX), min(qcx1, s.maxNodeCX)
		qcy0, qcy1 = max(qcy0, s.minNodeCY), min(qcy1, s.maxNodeCY)
	}
	var probes int64
	if s.hasNodeBounds && qcx0 <= qcx1 && qcy0 <= qcy1 {
		probes = (int64(qcx1) - int64(qcx0) + 1) * (int64(qcy1) - int64(qcy0) + 1)
	}
	if probes > int64(len(nodes)) {
		for i, nd := range nodes {
			if spatialOverlaps(nd.x, nd.y-nd.h/2, nd.x+nd.w, nd.y+nd.h/2, r) {
				out = append(out, i)
			}
		}
		s.nodeScratch = out
		return out
	}
	gen := spatialBumpGen(s.nodeStamp, &s.nodeGen)
	if s.hasNodeBounds && qcx0 <= qcx1 && qcy0 <= qcy1 {
		for cy := qcy0; cy <= qcy1; cy++ {
			for cx := qcx0; cx <= qcx1; cx++ {
				for _, idx := range s.nodeCells[spatialCellKey{cx: cx, cy: cy}] {
					if s.nodeStamp[idx] == gen {
						continue
					}
					s.nodeStamp[idx] = gen
					nd := nodes[idx]
					if spatialOverlaps(nd.x, nd.y-nd.h/2, nd.x+nd.w, nd.y+nd.h/2, r) {
						out = append(out, idx)
					}
				}
			}
		}
	}
	for _, idx := range s.wideNodes {
		if s.nodeStamp[idx] == gen {
			continue
		}
		s.nodeStamp[idx] = gen
		nd := nodes[idx]
		if spatialOverlaps(nd.x, nd.y-nd.h/2, nd.x+nd.w, nd.y+nd.h/2, r) {
			out = append(out, idx)
		}
	}
	slices.Sort(out)
	s.nodeScratch = out
	return out
}

func (s *mindmapSpatialIndex) querySections(r ui.Rect, sections []boardSection) []int {
	out := s.secScratch[:0]
	if len(sections) == 0 {
		s.secScratch = out
		return out
	}
	if !s.valid || len(s.secStamp) != len(sections) {
		for i, sec := range sections {
			if spatialOverlaps(sec.x, sec.y, sec.x+sec.w, sec.y+sec.h, r) {
				out = append(out, i)
			}
		}
		s.secScratch = out
		return out
	}
	qcx0, qcx1 := spatialCellCoord(r.X), spatialCellCoord(r.X+r.W)
	qcy0, qcy1 := spatialCellCoord(r.Y), spatialCellCoord(r.Y+r.H)
	if s.hasSecBounds {
		qcx0, qcx1 = max(qcx0, s.minSecCX), min(qcx1, s.maxSecCX)
		qcy0, qcy1 = max(qcy0, s.minSecCY), min(qcy1, s.maxSecCY)
	}
	var probes int64
	if s.hasSecBounds && qcx0 <= qcx1 && qcy0 <= qcy1 {
		probes = (int64(qcx1) - int64(qcx0) + 1) * (int64(qcy1) - int64(qcy0) + 1)
	}
	if probes > int64(len(sections)) {
		for i, sec := range sections {
			if spatialOverlaps(sec.x, sec.y, sec.x+sec.w, sec.y+sec.h, r) {
				out = append(out, i)
			}
		}
		s.secScratch = out
		return out
	}
	gen := spatialBumpGen(s.secStamp, &s.secGen)
	if s.hasSecBounds && qcx0 <= qcx1 && qcy0 <= qcy1 {
		for cy := qcy0; cy <= qcy1; cy++ {
			for cx := qcx0; cx <= qcx1; cx++ {
				for _, idx := range s.secCells[spatialCellKey{cx: cx, cy: cy}] {
					if s.secStamp[idx] == gen {
						continue
					}
					s.secStamp[idx] = gen
					sec := sections[idx]
					if spatialOverlaps(sec.x, sec.y, sec.x+sec.w, sec.y+sec.h, r) {
						out = append(out, idx)
					}
				}
			}
		}
	}
	for _, idx := range s.wideSecs {
		if s.secStamp[idx] == gen {
			continue
		}
		s.secStamp[idx] = gen
		sec := sections[idx]
		if spatialOverlaps(sec.x, sec.y, sec.x+sec.w, sec.y+sec.h, r) {
			out = append(out, idx)
		}
	}
	slices.Sort(out)
	s.secScratch = out
	return out
}

func (s *mindmapSpatialIndex) queryEdges(r ui.Rect) []int {
	out := s.edgeScratch[:0]
	if len(s.edges) == 0 {
		s.edgeScratch = out
		return out
	}
	if !s.valid || len(s.edgeStamp) != len(s.edges) {
		for i, e := range s.edges {
			if spatialOverlaps(min(e.x1, e.x2), min(e.y1, e.y2), max(e.x1, e.x2), max(e.y1, e.y2), r) {
				out = append(out, i)
			}
		}
		s.edgeScratch = out
		return out
	}
	qcx0, qcx1 := spatialCellCoord(r.X), spatialCellCoord(r.X+r.W)
	qcy0, qcy1 := spatialCellCoord(r.Y), spatialCellCoord(r.Y+r.H)
	if s.hasEdgeBounds {
		qcx0, qcx1 = max(qcx0, s.minEdgeCX), min(qcx1, s.maxEdgeCX)
		qcy0, qcy1 = max(qcy0, s.minEdgeCY), min(qcy1, s.maxEdgeCY)
	}
	var probes int64
	if s.hasEdgeBounds && qcx0 <= qcx1 && qcy0 <= qcy1 {
		probes = (int64(qcx1) - int64(qcx0) + 1) * (int64(qcy1) - int64(qcy0) + 1)
	}
	if probes > int64(len(s.edges)) {
		for i, e := range s.edges {
			if spatialOverlaps(min(e.x1, e.x2), min(e.y1, e.y2), max(e.x1, e.x2), max(e.y1, e.y2), r) {
				out = append(out, i)
			}
		}
		s.edgeScratch = out
		return out
	}
	gen := spatialBumpGen(s.edgeStamp, &s.edgeGen)
	if s.hasEdgeBounds && qcx0 <= qcx1 && qcy0 <= qcy1 {
		for cy := qcy0; cy <= qcy1; cy++ {
			for cx := qcx0; cx <= qcx1; cx++ {
				for _, idx := range s.edgeCells[spatialCellKey{cx: cx, cy: cy}] {
					if s.edgeStamp[idx] == gen {
						continue
					}
					s.edgeStamp[idx] = gen
					e := s.edges[idx]
					if spatialOverlaps(min(e.x1, e.x2), min(e.y1, e.y2), max(e.x1, e.x2), max(e.y1, e.y2), r) {
						out = append(out, idx)
					}
				}
			}
		}
	}
	for _, idx := range s.wideEdges {
		if s.edgeStamp[idx] == gen {
			continue
		}
		s.edgeStamp[idx] = gen
		e := s.edges[idx]
		if spatialOverlaps(min(e.x1, e.x2), min(e.y1, e.y2), max(e.x1, e.x2), max(e.y1, e.y2), r) {
			out = append(out, idx)
		}
	}
	slices.Sort(out)
	s.edgeScratch = out
	return out
}

func (a *workspace) setExpanded(id string, expanded bool) {
	if a.expanded == nil {
		a.expanded = make(map[string]bool, 1)
		a.expanded[id] = expanded
		a.expandedRev++
		return
	}
	if a.expanded[id] == expanded {
		return
	}
	a.expanded[id] = expanded
	a.expandedRev++
}

func (a *workspace) resetExpanded() {
	if a.expanded != nil {
		a.expanded = nil
		a.expandedRev++
	}
}

func (a *workspace) replaceExpanded(m map[string]bool) {
	a.expanded = m
	a.expandedRev++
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

func (a *workspace) isVisibleNote(cid string) bool {
	n := a.tree.notes[cid]
	return n.Title != "" || hasNoteContent(n) || len(a.tree.kids[cid]) > 0 || cid == a.selected
}

func (a *workspace) visibleKids(id string) []string {
	children := a.tree.kids[id]
	shown := make([]string, 0, len(children))
	for _, cid := range children {
		if a.isVisibleNote(cid) {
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
		a.expandedRev++
		return
	}
	a.setExpanded(a.tree.root, true)
}

func (a *workspace) activeRootID() string {
	if a.scope != "" {
		if _, ok := a.tree.notes[a.scope]; ok {
			return a.scope
		}
	}
	return a.tree.root
}

type branchStateCache struct {
	valid        bool
	treeID       uint64
	scope        string
	expandedNil  bool
	expandedRev  uint64
	emptySelID   string
	hasExpand    bool
	hasCollapsed bool
}

func (a *workspace) branchState() (hasExpand, hasCollapsed bool) {
	expandedNil := a.expanded == nil
	expRev := a.expandedRev
	emptySelID := ""
	if a.selected != "" {
		if n, ok := a.tree.notes[a.selected]; ok && n.Title == "" && !hasNoteContent(n) && len(a.tree.kids[a.selected]) == 0 {
			emptySelID = a.selected
		}
	}
	bc := &a.branchCache
	if bc.valid &&
		bc.treeID == a.tree.id &&
		bc.scope == a.scope &&
		bc.expandedNil == expandedNil &&
		bc.expandedRev == expRev &&
		bc.emptySelID == emptySelID {
		return bc.hasExpand, bc.hasCollapsed
	}
	rootID := a.activeRootID()
	seen := make(map[string]bool, min(len(a.tree.order)+1, 32))
	var walk func(id string) bool
	walk = func(id string) bool {
		if seen[id] {
			return false
		}
		seen[id] = true
		checkedSelf := false
		for _, cid := range a.tree.kids[id] {
			if !a.isVisibleNote(cid) {
				continue
			}
			if id != rootID && !checkedSelf {
				checkedSelf = true
				hasExpand = true
				if !expandedNil && !a.expanded[id] {
					hasCollapsed = true
				}
				if expandedNil || hasCollapsed {
					return true
				}
			}
			if walk(cid) {
				return true
			}
		}
		return false
	}
	walk(rootID)
	*bc = branchStateCache{
		valid:        true,
		treeID:       a.tree.id,
		scope:        a.scope,
		expandedNil:  expandedNil,
		expandedRev:  expRev,
		emptySelID:   emptySelID,
		hasExpand:    hasExpand,
		hasCollapsed: hasCollapsed,
	}
	return hasExpand, hasCollapsed
}

func (a *workspace) hasExpandableBranches() bool {
	hasExpand, _ := a.branchState()
	return hasExpand
}

func (a *workspace) hasCollapsedBranches() bool {
	_, hasCollapsed := a.branchState()
	return hasCollapsed
}

func (a *workspace) toggleBranch(id string) {
	trail := a.currentTrail()
	a.ensureExpanded(trail)
	wantExpand := !a.expanded[id]
	if !wantExpand {
		if idx := slices.Index(trail, id); idx >= 0 && idx < len(trail)-1 {
			a.setNoteAt(id, trail[:idx+1], false)
			a.cardMenuOpen = false
		}
	}
	a.setExpanded(id, wantExpand)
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

func measureMathParagraphHeight(runs []mathfmt.InlineRun, maxW, baseFontSize float32) float32 {
	if maxW <= 8 {
		return 0
	}
	baseLineH := float32(19.6)
	var total float32
	var lineW float32
	lineH := baseLineH
	flushLine := func() {
		total += lineH
		lineW = 0
		lineH = baseLineH
	}
	for _, run := range runs {
		if run.Kind == mathfmt.InlineMath {
			availW := max(24, maxW-4)
			var w, h float32
			if layout, ok := mathfmt.PeekMathCache(run.Latex, false, baseFontSize); ok && layout.OK && layout.Width > 0 {
				w = float32(layout.Width) + 2
				h = max(baseLineH, float32(layout.Ascent+layout.Descent)+3)
			} else {
				ew, eh := mathfmt.EstimateMathSize(run.Latex, false, baseFontSize)
				w = ew + 2
				h = max(baseLineH, eh+3)
			}
			if w > availW {
				sc := availW / w
				w = availW
				h = max(baseLineH, h*sc)
			}
			if lineW > 0 && lineW+w > maxW {
				flushLine()
			}
			lineW += w
			if h > lineH {
				lineH = h
			}
			continue
		}
		parts := strings.Split(run.Text, "\n")
		for pi, part := range parts {
			if pi > 0 {
				flushLine()
			}
			if part == "" {
				continue
			}
			pw := estimateTextWidth(part, baseFontSize)
			if lineW+pw <= maxW {
				lineW += pw
				continue
			}
			if lineW > 0 {
				avail := maxW - lineW
				if pw <= avail {
					lineW += pw
					continue
				}
				rem := pw - avail
				flushLine()
				extraLines := int(math.Floor(float64(rem / maxW)))
				total += float32(extraLines) * baseLineH
				lineW = rem - float32(extraLines)*maxW
			} else {
				extraLines := int(math.Floor(float64(pw / maxW)))
				total += float32(extraLines) * baseLineH
				lineW = pw - float32(extraLines)*maxW
			}
		}
	}
	if lineW > 0 || total == 0 {
		total += lineH
	}
	return total
}

func measureMathRichBlocks(text string, maxW, baseFontSize float32) float32 {
	blocks := mathfmt.ParseBlocks(text)
	if len(blocks) == 0 {
		return 0
	}
	var total float32
	for bi, blk := range blocks {
		if bi > 0 {
			total += 6
		}
		switch blk.Kind {
		case mathfmt.BlockFigra:
			// Use fast DSL `size W H` scan rather than invoking WASM during off-screen
			// card tree measurement; full rendering runs only for visible cards.
			fw, fh := mathfmt.EstimateFigraSize(blk.Source)
			drawW := max(24, maxW-12)
			drawH := clamp(drawW*float32(fh)/max(1, float32(fw)), 48, 140)
			total += drawH + 12
		case mathfmt.BlockDisplayMath:
			var w, h float32
			if layout, ok := mathfmt.PeekMathCache(blk.Latex, true, baseFontSize*1.12); ok && layout.OK && layout.Ascent+layout.Descent > 0 {
				w = float32(layout.Width)
				h = float32(layout.Ascent + layout.Descent)
			} else {
				w, h = mathfmt.EstimateMathSize(blk.Latex, true, baseFontSize*1.12)
			}
			if h > 0 {
				sc := float32(1)
				if maxW > 24 && w > maxW-16 {
					sc = (maxW - 16) / w
				}
				total += h*sc + 8
			} else {
				total += 44
			}
		case mathfmt.BlockParagraph:
			total += measureMathParagraphHeight(blk.Inlines, maxW, baseFontSize)
		}
	}
	return total + 4
}

func measureRichTextBlock(blk notebook.ContentBlock, fallbackTxt string, maxW, baseFontSize float32) float32 {
	cleaned := cleanCardBody(fallbackTxt)
	if cleaned == "" && len(blk.Spans) > 0 {
		cleaned = cleanCardBody(blockPlainText(blk))
	}
	if mathfmt.ContainsActiveMathOrFigra(cleaned) {
		if h := measureMathRichBlocks(cleaned, maxW, baseFontSize); h > 0 {
			return h
		}
	}
	if len(blk.Spans) == 0 {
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

func forEachCardBlock(
	n notebook.Note,
	bodyText string,
	onDivider func(blockIdx int),
	onImage func(ref string),
	onText func(blk notebook.ContentBlock, fallbackTxt string),
) {
	if n.Clip != "" {
		onImage(n.Clip)
	}
	useBlocks := n.BlocksCoverBody(bodyText)
	if !useBlocks && bodyText != "" {
		onText(notebook.ContentBlock{Text: bodyText}, bodyText)
	}
	renderedBlocks := 0
	emitDivider := func(bi int) {
		if onDivider != nil && useBlocks && len(n.Blocks) > 1 && renderedBlocks > 0 {
			onDivider(bi)
		}
	}
	for bi, blk := range n.Blocks {
		if blk.Image != "" {
			emitDivider(bi)
			onImage(blk.Image)
			renderedBlocks++
		} else if useBlocks && blockPlainText(blk) != "" {
			emitDivider(bi)
			onText(blk, blk.Text)
			renderedBlocks++
		}
	}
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

	forEachCardBlock(
		n,
		bodyText,
		func(int) { h += cardBlockDividerH },
		addImg,
		addText,
	)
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

// packBalancedColumns uses parametric binary search over the maximum column
// height to split `n` items into `cols` non-empty columns minimizing the tallest
// column while preserving top-to-bottom, left-to-right sequential reading order.
func packBalancedColumns(widths, heights []float32, cols int, gapX, gapY float32) ([]packedCell, float32, float32) {
	n := len(heights)
	if n == 0 {
		return nil, 0, 0
	}
	cols = clampInt(cols, 1, n)

	gapY64 := float64(gapY)
	lo := float64(heights[0])
	hi := float64(heights[0])
	for i := 1; i < n; i++ {
		h := float64(heights[i])
		if h > lo {
			lo = h
		}
		hi += gapY64 + h
	}

	canPack := func(limit float64) bool {
		used := 1
		curH := float64(heights[0])
		for i := 1; i < n; i++ {
			h := float64(heights[i])
			if curH+gapY64+h <= limit {
				curH += gapY64 + h
			} else {
				used++
				if used > cols {
					return false
				}
				curH = h
			}
		}
		return true
	}

	limit := hi
	if cols == n {
		limit = lo
	} else if cols > 1 && lo < hi {
		for range 32 {
			mid := lo + (hi-lo)*0.5
			if canPack(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		limit = hi
	}

	// Partition items in a single O(n) pass using the optimal height limit,
	// reserving at least one item per remaining column to keep `cols` non-empty.
	cells := make([]packedCell, 0, n)
	var x, maxH float32
	col := 0
	curH := float64(heights[0])
	cells = append(cells, packedCell{idx: 0, x: 0, y: 0})
	y := heights[0]
	colW := widths[0]

	for i := 1; i < n; i++ {
		h := float64(heights[i])
		remCols := cols - 1 - col
		remItems := n - i
		if col < cols-1 && (remItems == remCols || curH+gapY64+h > limit) {
			maxH = max(maxH, y)
			x += colW
			if x > 0 {
				x += gapX
			}
			col++
			curH = h
			cells = append(cells, packedCell{idx: i, x: x, y: 0})
			y = heights[i]
			colW = widths[i]
		} else {
			y += gapY
			cells = append(cells, packedCell{idx: i, x: x, y: y})
			y += heights[i]
			colW = max(colW, widths[i])
			curH += gapY64 + h
		}
	}
	maxH = max(maxH, y)
	x += colW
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

func (a *workspace) invalidateMeasureCacheForRef(ref string) {
	if ref == "" || len(a.measureCacheByRef) == 0 {
		return
	}
	keys := a.measureCacheByRef[ref]
	if len(keys) == 0 {
		return
	}
	for _, key := range keys {
		delete(a.measureCache, key)
	}
	delete(a.measureCacheByRef, ref)
}

func (a *workspace) measureCardCached(n notebook.Note, fixedWidth float32, depth int, hasKids, noHeader bool) cardMeasure {
	hasDocs := len(a.tree.book.Documents) > 0
	if a.measureCache == nil || a.measureCacheTreeID != a.tree.id || a.measureCacheResetRev != a.media.dimsResetRev || a.measureCacheHasDocs != hasDocs {
		a.measureCache = make(map[cardMeasureKey]cardMeasure, len(a.tree.notes))
		a.measureCacheByRef = nil
		a.measureCacheTreeID = a.tree.id
		a.measureCacheResetRev = a.media.dimsResetRev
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
	if imgs := noteCardImages(n); len(imgs) > 0 {
		if a.measureCacheByRef == nil {
			a.measureCacheByRef = make(map[string][]cardMeasureKey)
		}
		for _, ref := range imgs {
			if ref == "" {
				continue
			}
			keys := a.measureCacheByRef[ref]
			if !slices.Contains(keys, key) {
				a.measureCacheByRef[ref] = append(keys, key)
			}
		}
	}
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
			a.setExpanded(fullTrail[i], true)
		}
	}
	rootID := a.activeRootID()
	if a.expanded != nil {
		a.setExpanded(rootID, true)
	}

	emptySelID := ""
	if a.selected != "" {
		if n, ok := a.tree.notes[a.selected]; ok && n.Title == "" && !hasNoteContent(n) && len(a.tree.kids[a.selected]) == 0 {
			emptySelID = a.selected
		}
	}
	hasDocs := len(a.tree.book.Documents) > 0
	expNil := a.expanded == nil
	expRev := a.expandedRev
	trailSig := strings.Join(fullTrail, "\x00")

	c := &a.layoutCache
	if c.valid &&
		c.treeID == a.tree.id &&
		c.layoutMode == layoutMode &&
		c.scope == a.scope &&
		c.mediaDimsRev == a.mediaDimsRev &&
		c.hasDocs == hasDocs &&
		c.expandedNil == expNil &&
		c.expandedRev == expRev &&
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
	c.expandedNil = a.expanded == nil
	c.expandedRev = a.expandedRev
	c.emptySelID = emptySelID
	c.selected = a.selected
	c.trailSig = trailSig
	c.nodes = nodes
	c.sections = sections
	c.nodeTrails = nodeTrails
	c.nodeTrailKey = nodeTrailKey
	c.worldBase = layoutBounds(nodes, sections)
	c.picked = picked
	c.updatePickedAndActive(a.selected, trailSig)
	c.spatial.build(nodes, sections)
	return nodes, sections, picked
}

func (c *mindmapLayoutCache) updatePickedAndActive(selected, trailSig string) {
	c.pickedNode = -1
	c.pickedSection = -1
	c.activeNodes = c.activeNodes[:0]
	for i, node := range c.nodes {
		if node.active {
			c.activeNodes = append(c.activeNodes, i)
		}
		if selected != "" && node.id == selected && i < len(c.nodeTrailKey) && c.nodeTrailKey[i] == trailSig {
			c.pickedNode = i
		}
	}
	if selected != "" && c.layoutMode == notebook.LayoutBoard {
		for i, sec := range c.sections {
			if !sec.isLeafGroup && sec.id == selected {
				c.pickedSection = i
				break
			}
		}
	}
}

func (a *workspace) refreshLayoutSelection(fullTrail []string, trailSig string) {
	c := &a.layoutCache
	c.selected = a.selected
	c.trailSig = trailSig
	c.picked = 0
	c.pickedNode = -1
	c.pickedSection = -1
	c.activeNodes = c.activeNodes[:0]
	if c.layoutMode == notebook.LayoutBoard {
		trailSet := make(map[string]bool, len(fullTrail))
		for _, id := range fullTrail {
			trailSet[id] = true
		}
		for i := range c.nodes {
			nd := &c.nodes[i]
			nd.active = trailSet[nd.id]
			if nd.active {
				c.activeNodes = append(c.activeNodes, i)
			}
			if nd.id == a.selected {
				c.picked = i
				if i < len(c.nodeTrailKey) && c.nodeTrailKey[i] == trailSig {
					c.pickedNode = i
				}
			}
		}
		for i := range c.sections {
			sec := &c.sections[i]
			sec.active = trailSet[sec.id]
			if c.pickedSection < 0 && a.selected != "" && !sec.isLeafGroup && sec.id == a.selected {
				c.pickedSection = i
			}
		}
		return
	}

	activeTrailSig := trailSig
	if rootID := a.activeRootID(); rootID != a.tree.root && !slices.Contains(fullTrail, rootID) {
		activeTrailSig = strings.Join(a.tree.resolveTrail([]string{rootID}, rootID), "\x00")
	}
	groupActive := make(map[int]bool)
	for i := range c.nodes {
		nd := &c.nodes[i]
		tk := c.nodeTrailKey[i]
		active := tk != "" && len(tk) <= len(activeTrailSig) && strings.HasPrefix(activeTrailSig, tk) &&
			(len(activeTrailSig) == len(tk) || activeTrailSig[len(tk)] == 0)
		nd.active = active
		if active {
			c.activeNodes = append(c.activeNodes, i)
		}
		if nd.inGroup && active {
			groupActive[nd.parent] = true
		}
		if tk == activeTrailSig {
			c.picked = i
		}
		if a.selected != "" && nd.id == a.selected && tk == trailSig {
			c.pickedNode = i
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
	id        string
	path      []string
	m         cardMeasure
	subH      float32
	hasKids   bool
	expanded  bool
	truncated bool
	blocks    []cardChildBlock
}

func (a *workspace) cardMapNodes() ([]mapNode, []boardSection, int) {
	fullTrail := a.currentTrail()
	a.ensureExpanded(fullTrail)
	// Keep every ancestor on the active trail expanded so the active node is always reachable.
	for i := 0; i < len(fullTrail)-1; i++ {
		a.setExpanded(fullTrail[i], true)
	}

	rootID := a.activeRootID()
	trail := a.scopedTrail(rootID)
	if a.expanded != nil {
		a.setExpanded(rootID, true)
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
		truncated := hasKids && depth >= 10
		tn := &cardTreeNode{id: id, path: path, m: m, hasKids: hasKids, expanded: exp, truncated: truncated}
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
			active: active, hasKids: tn.hasKids, expanded: tn.expanded, truncated: tn.truncated,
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
						active: leafActive, hasKids: leaf.hasKids, expanded: false, truncated: leaf.truncated, inGroup: true,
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
		id        string
		note      notebook.Note
		title     string
		depth     int
		isLeaf    bool
		hasKids   bool
		truncated bool
		m         cardMeasure
		w, h      float32
		count     int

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
		truncated := hasKids && depth >= 6

		if !exp {
			m := a.measureCardCached(n, boardCardWidth, depth+1, hasKids, false)
			return &frameBox{
				id: id, note: n, title: noteTitle(n), depth: depth,
				isLeaf: true, hasKids: hasKids, truncated: truncated,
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

	if len(looseLeaves) == 0 && len(topFrames) == 0 && len(a.tree.book.Notes) == 0 {
		return nil, nil, 0
	}
	if len(looseLeaves) > 0 || len(topFrames) == 0 {
		rootNote := a.tree.notes[rootID]
		title := noteTitle(rootNote)
		if len(topFrames) > 0 {
			title = "未归类卡片"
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

	totalNodes := 0
	for _, tf := range topFrames {
		totalNodes += tf.count
	}
	nodes := make([]mapNode, 0, totalNodes)
	sections := make([]boardSection, 0, len(topFrames))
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
				hasKids: fb.hasKids, expanded: false, truncated: fb.truncated,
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
		type skylineSeg struct{ x, y, w float32 }
		skyline := make([]skylineSeg, 1, 64)
		skyline[0] = skylineSeg{x: 0, y: 0, w: maxW}
		nextSkyline := make([]skylineSeg, 0, 64)
		for _, tf := range topFrames {
			bestX, bestY := float32(0), float32(1e18)
			for i, seg := range skyline {
				cx := seg.x
				if cx+tf.w > maxW+1 {
					break
				}
				spanEnd := cx + tf.w + gap - 1
				cy := seg.y
				if cy <= bestY+1 {
					for j := i + 1; j < len(skyline) && skyline[j].x < spanEnd; j++ {
						if skyline[j].y > cy {
							cy = skyline[j].y
							if cy > bestY+1 {
								break
							}
						}
					}
				}
				if cy < bestY-1 || (abs(cy-bestY) <= 1 && cx < bestX) {
					bestX, bestY = cx, cy
				}
			}
			emit(tf, bestX, bestY)

			newStart := bestX
			newEnd := min(bestX+tf.w+gap, maxW)
			newY := bestY + tf.h + gap
			if newEnd > newStart {
				nextSkyline = nextSkyline[:0]
				appendSeg := func(x, y, w float32) {
					if w <= 0 {
						return
					}
					if n := len(nextSkyline); n > 0 && nextSkyline[n-1].y == y {
						nextSkyline[n-1].w += w
						return
					}
					nextSkyline = append(nextSkyline, skylineSeg{x: x, y: y, w: w})
				}
				for _, seg := range skyline {
					segEnd := seg.x + seg.w
					if segEnd <= newStart || seg.x >= newEnd {
						appendSeg(seg.x, seg.y, seg.w)
						continue
					}
					if seg.x < newStart {
						appendSeg(seg.x, seg.y, newStart-seg.x)
					}
					ovStart := max(seg.x, newStart)
					ovEnd := min(segEnd, newEnd)
					if ovEnd > ovStart {
						appendSeg(ovStart, max(seg.y, newY), ovEnd-ovStart)
					}
					if segEnd > newEnd {
						appendSeg(newEnd, seg.y, segEnd-newEnd)
					}
				}
				skyline, nextSkyline = nextSkyline, skyline
			}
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
	a.selectGraphNodeAt(id, trail, time.Now())
}

func (a *workspace) selectGraphNodeAt(id string, trail []string, now time.Time) {
	if !a.tree.validTrail(trail, id) {
		trail = a.tree.trail(id)
	}
	if now.IsZero() {
		now = time.Now()
	}
	sameNode := id == a.selected && slices.Equal(trail, a.currentTrail())
	// Single-click selects and opens the action bar without jumping to detail;
	// a quick double-click opens detail, while a slow re-click closes the bar.
	if !sameNode || !a.cardMenuOpen {
		a.setNoteAt(id, trail, false)
		a.page = browse
		a.cardMenuOpen = true
		a.lastCardClickID = id
		a.lastCardClickTrail = slices.Clone(trail)
		a.lastCardClickAt = now
		hapticLight()
		a.notify()
		return
	}
	isDouble := a.lastCardClickID == id &&
		slices.Equal(a.lastCardClickTrail, trail) &&
		!a.lastCardClickAt.IsZero() &&
		now.Sub(a.lastCardClickAt) <= cardDoubleClickWindow
	a.lastCardClickAt = time.Time{}
	a.cardMenuOpen = false
	if isDouble {
		a.page = detail
	}
	a.notify()
}
