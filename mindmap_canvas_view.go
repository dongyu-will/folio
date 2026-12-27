package main

import (
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"time"
)

type canvasPointer struct {
	active, dragged bool
	startX, startY  float32
	left, top       float32
}

type lookupFilterState struct {
	active bool
	gen    uint64
}

func (a *workspace) graph(p palette, widthFn, heightFn func() float32) {
	a.graphMounts++
	a.ensureReactive()
	c := ui.Current()
	curWidth := func() float32 { return max(1, widthFn()) }
	curHeight := func() float32 { return max(1, heightFn()) }
	ui.Untrack(func() struct{} {
		a.canvasWidth, a.canvasHeight = curWidth(), curHeight()
		return struct{}{}
	})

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
	var lastRecomputeW, lastRecomputeH float32
	recompute := func() {
		width, height := curWidth(), curHeight()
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
		if lastRecomputeValid && lastRecomputeUI == uRev && lastRecomputeCanvas == cRev && lastRecomputeInk == iRev && lastRecomputeW == width && lastRecomputeH == height {
			return
		}
		lastRecomputeValid = true
		lastRecomputeUI, lastRecomputeCanvas, lastRecomputeInk = uRev, cRev, iRev
		lastRecomputeW, lastRecomputeH = width, height
		a.canvasWidth, a.canvasHeight = width, height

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
		if a.focusSelected {
			focused := false
			if picked >= 0 && picked < len(nodes) && nodes[picked].id == a.selected {
				nd := nodes[picked]
				a.panX = width/2 - (nd.x+nd.w/2)*a.scale
				a.panY = height/2 - nd.y*a.scale
				focused = true
			} else if si := a.layoutCache.pickedSection; si >= 0 && si < len(sections) && sections[si].id == a.selected {
				sec := sections[si]
				a.panX = width/2 - (sec.x+sec.w/2)*a.scale
				a.panY = mapInset - sec.y*a.scale
				focused = true
			}
			a.focusSelected = false
			if focused {
				if world.W*a.scale < width-2*mapInset {
					a.panX = (width-world.W*a.scale)/2 - world.X*a.scale
				}
				if world.H*a.scale < height-2*mapInset {
					a.panY = (height-world.H*a.scale)/2 - world.Y*a.scale
				}
				a.recenter, a.canvasReady = false, true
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
				if si := a.layoutCache.pickedSection; si >= 0 && si < len(sections) {
					sec := sections[si]
					headerH := float32(boardHeaderH)
					if sec.depth > 0 {
						headerH = boardSubHeaderH
					}
					box := ui.Rect{X: x + sec.x*scale, Y: y + sec.y*scale, W: sec.w * scale, H: headerH * scale}
					if onScreen(box, width, height) {
						selectedBox = box
						selectedNode = mapNode{
							id: sec.id, x: sec.x, y: sec.y + headerH/2, w: sec.w, h: headerH,
							depth: sec.depth + 1, hasKids: true, expanded: true,
						}
						hasSelectedBox = true
					}
				}
			}
			if ni := a.layoutCache.pickedNode; ni >= 0 && ni < len(nodes) {
				node := nodes[ni]
				if !node.isFrameHead || !hasSelectedBox {
					box := ui.Rect{X: x + node.x*scale, Y: y + (node.y-node.h/2)*scale, W: node.w * scale, H: node.h * scale}
					if onScreen(box, width, height) {
						selectedBox = box
						selectedNode = node
						hasSelectedBox = true
					}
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
	ui.Untrack(func() struct{} {
		recompute()
		return struct{}{}
	})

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
			a.drawMapEdges(paint, rect, p, st.nodes, st.sections, st.x, st.y, st.scale)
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

			lookupStateMemo := ui.NewMemo(func() lookupFilterState {
				a.trackUI()
				active, _, _, gen := a.searchMatchSet()
				return lookupFilterState{active: active, gen: gen}
			})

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
				width, height := curWidth(), curHeight()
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
				for _, i := range a.layoutCache.spatial.queryNodes(mountedWorld, st.nodes) {
					nd := st.nodes[i]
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
					for _, i := range a.layoutCache.spatial.querySections(mountedWorld, st.sections) {
						sec := st.sections[i]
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
						style.Dynamic(func() style.Attr {
							ls := lookupStateMemo.Get()
							if !ls.active || a.isLookupMatch(secID) {
								return style.Opacity(1)
							}
							if secID != "" && isIDSelected.Is(secID) {
								return style.Opacity(0.75)
							}
							return style.Opacity(0.45)
						}),
						trCardFilter,
					).IgnoreInput(ignoreCardsInput).Children(func() {
						hdrBtn := ui.ButtonBase().Key("sec-title-"+secID).Group().Style(
							style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Align(style.Center),
						).Label("框架 " + secTitle).Disabled(editingMemo).FocusRingColor(p.accent).
							OnClick(func() {
								if a.drawing.strokeConsumed {
									a.drawing.strokeConsumed = false
									return
								}
								if secID != "" {
									a.selectGraphNodeAt(secID, a.tree.trail(secID), c.Now())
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
									if ls := lookupStateMemo.Get(); ls.active && a.isLookupMatch(secID) {
										return p.accent
									}
									return ct.headerInk
								}),
								style.GroupHover(style.TextColor(p.accent)),
								style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0),
							)
						})
						if secID != "" && secID != a.activeRootID() {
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
									).ContentTransition(ctNumeric)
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
						lookupStateMemo,
						editingMemo, showFoldMemo, showPageMemo, touchScaleInvMemo, vpEl,
						func() { a.selectGraphNodeAt(nodeID, nodePath, c.Now()) },
					)
				})
			})
		})

		type actionBarKey struct {
			showBar    bool
			showLasso  bool
			showRehide bool
			selectedID string
			compactBar bool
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
				k.showRehide = a.reciteMode && a.revealedNotes[st.selectedNode.id]
				k.selectedID = st.selectedNode.id
				k.compactBar = curWidth() < 380
			}
			return k
		})
		ui.Dynamic(func() {
			ak := actionKey.Get()
			if ak.showBar {
				a.cardActionBar(p, st.selectedNode, ak.compactBar, func() (ui.Rect, float32, float32) {
					a.trackCanvas()
					a.trackUI()
					a.trackInk()
					recompute()
					return st.selectedBox, curWidth(), curHeight()
				})
			}
			if ak.showLasso {
				a.lassoMenu(p, func() (float32, float32, float32, float32, float32) {
					a.trackCanvas()
					a.trackUI()
					a.trackInk()
					recompute()
					return st.x, st.y, st.scale, curWidth(), curHeight()
				})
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
				a.inkDock(p, a.mode, curWidth)
			} else {
				ui.Column().Style(
					style.Position(style.Absolute), style.Bottom(16), style.Left(16), style.ZIndex(5),
					style.Align(style.Start), style.Gap(8), trFloatingBarStatic,
				).Children(func() {
					a.renderInkRetryPills(p)
					ui.Box().Key("ink-fab").Children(func() {
						icons := dockIcons[0]
						if dk.dark {
							icons = dockIcons[1]
						}
						fabSize := float32(34)
						if a.touchUI() {
							fabSize = 44
						}
						designToolbarButton(p, icons[dockPen], "打开笔盒", fabSize, true, dk.editing, func() {
							nextTool := a.drawing.effectiveLastWriteTool()
							a.drawing.dockOpen, a.drawing.tool, a.drawing.penBrowseMode = true, nextTool, false
							a.drawing.syncBrushForTool(nextTool)
							a.notifyInk()
						})
					})
				})
			}
		})
		ui.Show(func() bool {
			a.trackUI()
			if len(a.tree.book.Notes) == 0 {
				return true
			}
			return a.scope != "" && len(a.visibleKids(a.scope)) == 0 && !hasNoteContent(a.tree.notes[a.scope])
		}, func() {
			ui.Dynamic(func() {
				a.trackUI()
				isScoped := a.scope != "" && len(a.tree.book.Notes) > 0
				title := "还没有笔记"
				hint := "点击下方按钮新建第一条笔记"
				btnLabel := "新建笔记"
				if isScoped {
					title = fmt.Sprintf("「%s」下暂无子笔记", noteTitle(a.tree.notes[a.scope]))
					hint = "可在当前分组下新建子笔记，或返回全部笔记"
					btnLabel = "新建子笔记"
				} else if len(a.tree.book.Documents) > 0 {
					hint = "可在 PDF 中框选摘录，或直接新建笔记"
				}
				ui.Box().Style(
					style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
					style.ZIndex(3), style.Align(style.Center), style.Justify(style.Center), style.Padding(20),
				).Children(func() {
					ui.Column().Key("canvas-empty-state").Style(
						style.MaxWidth(380), style.Padding(24, 28), style.Gap(10), style.Radius(14),
						style.Align(style.Center), style.Justify(style.Center),
						style.Background(p.surface), style.BorderWidth(1), style.BorderColor(p.rule),
						style.Shadow(style.BoxShadow{X: 0, Y: 8, Blur: 24, Spread: -6, Color: p.shadow}),
					).Children(func() {
						ui.Icon(icNotePlus).Style(style.Width(28), style.Height(28), style.TextColor(p.accent))
						ui.Text(title).Style(style.FontSize(15), style.FontWeight(700), style.TextColor(p.ink), style.TextAlign(style.Center))
						ui.Text(hint).Style(style.FontSize(12.5), style.LineHeight(1.45), style.TextColor(p.secondary), style.TextAlign(style.Center))
						targetParent := ""
						if isScoped {
							targetParent = a.scope
						}
						ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
							primaryButton(p, btnLabel, icNotePlus, a.busy || a.editing(), func() {
								a.startNewNote(targetParent)
							})
							if isScoped {
								pillButton(p, "返回全部", icArrowLeft, true, false, func() {
									a.selectScope("")
								})
							}
						})
					})
				})
			})
		})
		a.minimap(p, curWidth, curHeight, func() ([]mapNode, []boardSection, ui.Rect, uint64, float32, float32, float32) {
			return st.nodes, st.sections, st.world, st.layoutGen, st.x, st.y, st.scale
		})
	})
}

func (a *workspace) drawBoardSections(paint *ui.Painter, rect ui.Rect, p palette, sections []boardSection, selectedID string, layoutGen uint64, ox, oy, scale float32) {
	// Cache shaped section titles across pan frames in overview zoom.
	if a.secTitleCacheGen != layoutGen {
		a.secTitleCache = nil
		a.secTitleCacheGen = layoutGen
	}
	sc := max(scale, .01)
	vis := ui.Rect{X: -ox / sc, Y: -oy / sc, W: rect.W / sc, H: rect.H / sc}
	lookupActive, _, hitSet, _ := a.searchMatchSet()
	for _, idx := range a.layoutCache.spatial.querySections(vis, sections) {
		sec := sections[idx]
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
		} else if lookupActive && hitSet[sec.id] {
			frameBorder = p.accent.Alpha(.85)
			strokeW = max(1.3, 1.75*scale)
		} else if lookupActive {
			frameBorder = ct.border.Alpha(.55)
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
			if a.cardMenuOpen {
				a.cardMenuOpen = false
				a.notify()
			}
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
				handleHit := func(hitID string, hitPath []string) {
					if a.scale < lodOverviewScale || (a.settings.LayoutMode() == notebook.LayoutBoard && a.scale < 0.35) {
						a.setNoteAt(hitID, hitPath, false)
						a.cardMenuOpen = false
						a.scale = max(a.scale, 0.78)
						a.focusSelected = true
						a.notify()
						a.notifyCanvas()
						return
					}
					a.selectGraphNodeAt(hitID, hitPath, now)
				}
				pt := ui.Point{X: point.X, Y: point.Y}
				useSpatial := a.layoutCache.spatial.valid &&
					len(nodes) == len(a.layoutCache.nodes) &&
					len(sections) == len(a.layoutCache.sections)
				if useSpatial {
					nodeIDs := a.layoutCache.spatial.queryNodes(ui.Rect{X: point.X, Y: point.Y}, nodes)
					for _, i := range slices.Backward(nodeIDs) {
						n := nodes[i]
						if (ui.Rect{X: n.x, Y: n.y - n.h/2, W: n.w, H: n.h}).Contains(pt) {
							var path []string
							if i < len(a.layoutCache.nodeTrails) {
								path = a.layoutCache.nodeTrails[i]
							} else {
								path = mapNodeTrail(nodes, i)
							}
							handleHit(n.id, path)
							return
						}
					}
					secIDs := a.layoutCache.spatial.querySections(ui.Rect{X: point.X, Y: point.Y}, sections)
					for _, secID := range slices.Backward(secIDs) {
						sec := sections[secID]
						if sec.isLeafGroup || sec.id == "" {
							continue
						}
						headerH := float32(boardHeaderH)
						if sec.depth > 0 {
							headerH = boardSubHeaderH
						}
						if (ui.Rect{X: sec.x, Y: sec.y, W: sec.w, H: headerH}).Contains(pt) {
							handleHit(sec.id, a.tree.trail(sec.id))
							return
						}
					}
				} else {
					for i, n := range slices.Backward(nodes) {
						if (ui.Rect{X: n.x, Y: n.y - n.h/2, W: n.w, H: n.h}).Contains(pt) {
							var path []string
							if i < len(a.layoutCache.nodeTrails) {
								path = a.layoutCache.nodeTrails[i]
							} else {
								path = mapNodeTrail(nodes, i)
							}
							handleHit(n.id, path)
							return
						}
					}
					for _, sec := range slices.Backward(sections) {
						if sec.isLeafGroup || sec.id == "" {
							continue
						}
						headerH := float32(boardHeaderH)
						if sec.depth > 0 {
							headerH = boardSubHeaderH
						}
						if (ui.Rect{X: sec.x, Y: sec.y, W: sec.w, H: headerH}).Contains(pt) {
							handleHit(sec.id, a.tree.trail(sec.id))
							return
						}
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

const (
	bezierStepsMed  = 12
	bezierStepsTall = 16
)

var (
	bezierMedX, bezierMedY   [bezierStepsMed + 1]float32
	bezierTallX, bezierTallY [bezierStepsTall + 1]float32
)

func init() {
	for i := 0; i <= bezierStepsMed; i++ {
		t := float32(i) / bezierStepsMed
		bezierMedX[i] = t*t*t - 1.5*t*t + 1.5*t
		bezierMedY[i] = 3*t*t - 2*t*t*t
	}
	for i := 0; i <= bezierStepsTall; i++ {
		t := float32(i) / bezierStepsTall
		bezierTallX[i] = t*t*t - 1.5*t*t + 1.5*t
		bezierTallY[i] = 3*t*t - 2*t*t*t
	}
}

func strokeMapEdge(paint *ui.Painter, rect ui.Rect, x1, y1, x2, y2 float32, straight bool, width float32, col style.Color) {
	if !onScreen(ui.Rect{X: min(x1, x2), Y: min(y1, y2), W: max(2, abs(x2-x1)), H: max(2, abs(y1-y2))}, rect.W, rect.H) {
		return
	}
	dx, dy := x2-x1, y2-y1
	if abs(dx) < 0.01 && abs(dy) < 0.01 {
		return
	}
	sx, sy := rect.X+x1, rect.Y+y1
	if straight || abs(dy) < 0.5 {
		pts := [2][2]float32{{sx, sy}, {rect.X + x2, rect.Y + y2}}
		paint.StrokePolyline(pts[:], width, col)
		return
	}
	var pts [bezierStepsTall + 1][2]float32
	if abs(dy) <= 300 {
		for i := 0; i <= bezierStepsMed; i++ {
			pts[i] = [2]float32{sx + dx*bezierMedX[i], sy + dy*bezierMedY[i]}
		}
		paint.StrokePolyline(pts[:bezierStepsMed+1], width, col)
		return
	}
	for i := 0; i <= bezierStepsTall; i++ {
		pts[i] = [2]float32{sx + dx*bezierTallX[i], sy + dy*bezierTallY[i]}
	}
	paint.StrokePolyline(pts[:bezierStepsTall+1], width, col)
}

func (a *workspace) drawMapEdges(paint *ui.Painter, rect ui.Rect, p palette, nodes []mapNode, sections []boardSection, ox, oy, scale float32) {
	baseW := max(.85, 1.4*scale)
	activeW := max(1.3, 2.2*scale)
	matchW := max(1.1, 1.65*scale)
	lookupActive, _, hitSet, _ := a.searchMatchSet()
	idleCol := p.edge
	if lookupActive {
		idleCol = p.edge.Alpha(.45)
	}
	matchCol := p.accent.Alpha(.55)
	sc := max(scale, .01)
	visRect := ui.Rect{
		X: -ox/sc - 16,
		Y: -oy/sc - 16,
		W: rect.W/sc + 32,
		H: rect.H/sc + 32,
	}
	straight := scale < lodOverviewScale
	sp := &a.layoutCache.spatial
	if !sp.valid || len(nodes) != len(a.layoutCache.nodes) || len(sections) != len(a.layoutCache.sections) {
		var activeNodes []int
		for i, node := range nodes {
			if node.parent < 0 || node.inGroup {
				continue
			}
			parent := nodes[node.parent]
			px, py := parent.x+parent.w, parent.y
			if !spatialOverlaps(min(px, node.x), min(py, node.y), max(px, node.x), max(py, node.y), visRect) {
				continue
			}
			if node.active {
				activeNodes = append(activeNodes, i)
				continue
			}
			col, w := idleCol, baseW
			if lookupActive && hitSet[node.id] {
				col, w = matchCol, matchW
			}
			strokeMapEdge(paint, rect, ox+px*scale, oy+py*scale, ox+node.x*scale, oy+node.y*scale, straight, w, col)
		}
		var activeSecs []int
		for i, sec := range sections {
			if !sec.isLeafGroup || sec.parentNode < 0 || sec.parentNode >= len(nodes) {
				continue
			}
			parent := nodes[sec.parentNode]
			px, py := parent.x+parent.w, parent.y
			sx, sy := sec.x, sec.y+sec.h/2
			if !spatialOverlaps(min(px, sx), min(py, sy), max(px, sx), max(py, sy), visRect) {
				continue
			}
			if sec.active {
				activeSecs = append(activeSecs, i)
				continue
			}
			strokeMapEdge(paint, rect, ox+px*scale, oy+py*scale, ox+sx*scale, oy+sy*scale, straight, baseW, idleCol)
		}
		for _, i := range activeNodes {
			node := nodes[i]
			parent := nodes[node.parent]
			strokeMapEdge(paint, rect, ox+(parent.x+parent.w)*scale, oy+parent.y*scale, ox+node.x*scale, oy+node.y*scale, straight, activeW, p.accent)
		}
		for _, i := range activeSecs {
			sec := sections[i]
			parent := nodes[sec.parentNode]
			strokeMapEdge(paint, rect, ox+(parent.x+parent.w)*scale, oy+parent.y*scale, ox+sec.x*scale, oy+(sec.y+sec.h/2)*scale, straight, activeW, p.accent)
		}
		return
	}

	edgeIDs := sp.queryEdges(visRect)
	activeEdges := sp.activeEdgeScratch[:0]
	for _, ei := range edgeIDs {
		e := sp.edges[ei]
		active := false
		matched := false
		if e.nodeIdx >= 0 {
			active = nodes[e.nodeIdx].active
			if lookupActive {
				matched = hitSet[nodes[e.nodeIdx].id]
			}
		} else if e.secIdx >= 0 {
			active = sections[e.secIdx].active
		}
		if active {
			activeEdges = append(activeEdges, ei)
			continue
		}
		col, w := idleCol, baseW
		if matched {
			col, w = matchCol, matchW
		}
		strokeMapEdge(paint, rect, ox+e.x1*scale, oy+e.y1*scale, ox+e.x2*scale, oy+e.y2*scale, straight, w, col)
	}
	for _, ei := range activeEdges {
		e := sp.edges[ei]
		strokeMapEdge(paint, rect, ox+e.x1*scale, oy+e.y1*scale, ox+e.x2*scale, oy+e.y2*scale, straight, activeW, p.accent)
	}
	sp.activeEdgeScratch = activeEdges
}

// drawOverviewNodes renders ultra-fast level-of-detail cards directly on the canvas
// when large mindmaps are zoomed out into overview panorama mode.
func (a *workspace) drawOverviewNodes(paint *ui.Painter, rect ui.Rect, p palette, nodes []mapNode, selectedID string, ox, oy, scale float32) {
	sc := max(scale, .01)
	visRect := ui.Rect{
		X: -ox/sc - 40,
		Y: -oy/sc - 40,
		W: rect.W/sc + 80,
		H: rect.H/sc + 80,
	}
	trailSig := a.layoutCache.trailSig
	lookupActive, _, hitSet, _ := a.searchMatchSet()

	for _, i := range a.layoutCache.spatial.queryNodes(visRect, nodes) {
		node := nodes[i]
		nt := node.y - node.h/2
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
		matched := lookupActive && hitSet[node.id]
		dimmed := lookupActive && !matched
		alphaMul := float32(1)
		if dimmed {
			if selected {
				alphaMul = 0.75
			} else {
				alphaMul = 0.35
			}
		}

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
		} else if matched {
			border = p.accent.Alpha(.85)
			bw = max(1.3, 1.8*scale)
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
		if alphaMul < 1 {
			bg = bg.Alpha(alphaMul)
			border = border.Alpha(alphaMul)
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
			if alphaMul < 1 {
				accentBar = accentBar.Alpha(alphaMul)
			}
			paint.Fill(ui.Rect{X: box.X, Y: box.Y, W: max(1.5, 4.5*scale), H: box.H}, accentBar, 0)
			if box.W > 14 && box.H > 6 {
				barH := max(1.5, 4*scale)
				barW := max(4, (box.W-10)*0.68)
				paint.Fill(ui.Rect{X: box.X + max(3, 8*scale), Y: box.Y + (box.H-barH)/2, W: barW, H: barH}, ct.headerInk.Alpha(.45*alphaMul), 1)
			}
		} else {
			headerH := min(box.H*0.35, max(2, 26*scale))
			if !node.isFrameHead && (strings.TrimSpace(n.Title) != "" || (n.Page != nil && *n.Page > 0)) {
				hdrBg := ct.headerBg
				if alphaMul < 1 {
					hdrBg = hdrBg.Alpha(alphaMul)
				}
				paint.Fill(ui.Rect{X: box.X, Y: box.Y, W: box.W, H: headerH}, hdrBg, radius)
				if box.W > 14 && headerH > 3 {
					titleH := max(1.2, 3.2*scale)
					paint.Fill(ui.Rect{X: box.X + max(2, 8*scale), Y: box.Y + (headerH-titleH)/2, W: (box.W - 12) * 0.55, H: titleH}, ct.headerInk.Alpha(.45*alphaMul), 1)
				}
			} else if !node.isFrameHead {
				headerH = max(1.5, 4*scale)
				paint.Fill(ui.Rect{X: box.X, Y: box.Y, W: box.W, H: headerH}, ct.accent.Alpha(.8*alphaMul), 0)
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
				barCol := p.ink.Alpha(.18 * alphaMul)
				for li := range maxLines {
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

func (a *workspace) minimap(p palette, widthFn, heightFn func() float32, getState func() ([]mapNode, []boardSection, ui.Rect, uint64, float32, float32, float32)) {
	miniDims := func(w float32) (miniW, miniH, inset float32) {
		if w < 700 {
			return 104, 66, 7
		}
		return 126, 82, 9
	}
	computeGeom := func() (nodes []mapNode, sections []boardSection, worldExtent, extent, cam ui.Rect, layoutGen uint64, camX, camY, camScale, k, x0, y0, miniW, miniH, inset float32) {
		width, height := max(1, widthFn()), max(1, heightFn())
		miniW, miniH, inset = miniDims(width)
		var world ui.Rect
		nodes, sections, world, layoutGen, camX, camY, camScale = getState()
		if camScale <= 0 {
			camScale = 1
		}
		cam = ui.Rect{X: -camX / camScale, Y: -camY / camScale, W: width / camScale, H: height / camScale}
		worldExtent = a.withInkBounds(world)
		if worldExtent.W <= 0 && worldExtent.H <= 0 {
			extent = cam
		} else {
			extent = unionRect(worldExtent, cam)
		}
		k = min((miniW-2*inset)/max(1, extent.W), (miniH-2*inset)/max(1, extent.H))
		x0, y0 = (miniW-extent.W*k)/2, (miniH-extent.H*k)/2
		return
	}
	center := func(x, y float32) {
		width, height := max(1, widthFn()), max(1, heightFn())
		_, _, _, extent, _, _, _, _, _, k, x0, y0, _, _, _ := computeGeom()
		if k <= 0 {
			return
		}
		a.panX = width/2 - (extent.X+(x-x0)/k)*a.scale
		a.panY = height/2 - (extent.Y+(y-y0)/k)*a.scale
		a.cancelCameraAnim()
		a.notifyCanvas()
	}

	type miniCacheKey struct {
		layoutGen   uint64
		dark        bool
		inkRev      uint64
		inkCount    int
		worldExtent ui.Rect
		miniW       float32
		miniH       float32
		dpi         float32
	}
	var cachedKey miniCacheKey
	var cachedBmp *ui.Bitmap

	ui.Show(func() bool {
		a.trackCanvas()
		a.trackInk()
		a.trackUI()
		width, height := max(1, widthFn()), max(1, heightFn())
		if (width < 520 && a.drawing.dockOpen) || (width < 380 && a.mode == splitMode) {
			return false
		}
		_, _, world, _, _, _, camScale := getState()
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
				a.trackUI()
				if a.drawing.dockOpen || a.mode == splitMode {
					return style.Px(78)
				}
				return style.Px(16)
			}),
			style.ZIndex(5),
			style.Width(func() style.Length {
				mw, _, _ := miniDims(max(1, widthFn()))
				return style.Px(mw)
			}),
			style.Height(func() style.Length {
				_, mh, _ := miniDims(max(1, widthFn()))
				return style.Px(mh)
			}),
			style.Radius(10),
			style.Background(p.elevated), style.BorderWidth(1), style.BorderColor(p.border),
			style.Shadow(style.BoxShadow{X: 0, Y: 3, Blur: 12, Spread: -2, Color: p.shadow}),
			ui.Animate(&ui.Transition{Animation: animLayout, Position: true, Colors: true, Shadow: true}),
		).Label("导航缩略图").Tooltip("拖动或点击缩略图快速跳转").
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
			_ = widthFn()
			_ = heightFn()
			if miniEl.Valid() {
				miniEl.Repaint()
			}
		})

		button.Draw(func(paint *ui.Painter, rect ui.Rect) {
			nodes, sections, worldExtent, extent, cam, layoutGen, _, _, _, k, x0, y0, miniW, miniH, inset := computeGeom()
			ink := &a.drawing.canvas.bounds
			dpi := max(float32(1), paint.Scale())
			key := miniCacheKey{
				layoutGen:   layoutGen,
				dark:        p.dark,
				inkRev:      ink.revision,
				inkCount:    len(ink.boxes),
				worldExtent: worldExtent,
				miniW:       miniW,
				miniH:       miniH,
				dpi:         dpi,
			}
			if cachedBmp == nil || cachedKey != key {
				cachedKey = key
				if worldExtent.W <= 0 || worldExtent.H <= 0 {
					cachedBmp = nil
				} else {
					baseK := min((miniW-2*inset)/max(1, worldExtent.W), (miniH-2*inset)/max(1, worldExtent.H))
					bmpW := max(1, int(math.Ceil(float64(worldExtent.W*baseK*dpi))))
					bmpH := max(1, int(math.Ceil(float64(worldExtent.H*baseK*dpi))))
					scaleX := float32(bmpW) / max(1, worldExtent.W)
					scaleY := float32(bmpH) / max(1, worldExtent.H)
					rgba := image.NewRGBA(image.Rect(0, 0, bmpW, bmpH))
					drawBitmapRect := func(r ui.Rect, col style.Color) {
						px0 := int(math.Floor(float64((r.X - worldExtent.X) * scaleX)))
						py0 := int(math.Floor(float64((r.Y - worldExtent.Y) * scaleY)))
						px1 := max(px0+1, int(math.Ceil(float64((r.X+r.W-worldExtent.X)*scaleX))))
						py1 := max(py0+1, int(math.Ceil(float64((r.Y+r.H-worldExtent.Y)*scaleY))))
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
						drawBitmapRect(ui.Rect{X: n.x, Y: n.y - n.h/2, W: n.w, H: n.h}, col)
					}
					for _, bounds := range ink.boxes {
						drawBitmapRect(bounds, p.quiet.Alpha(.4))
					}
					cachedBmp = ui.NewBitmap(rgba)
					a.minimapBuilds++
				}
			}
			if cachedBmp != nil && worldExtent.W > 0 && worldExtent.H > 0 {
				worldDst := ui.Rect{
					X: rect.X + x0 + (worldExtent.X-extent.X)*k,
					Y: rect.Y + y0 + (worldExtent.Y-extent.Y)*k,
					W: max(1, worldExtent.W*k),
					H: max(1, worldExtent.H*k),
				}
				paint.ImageRegion(cachedBmp, ui.Rect{}, worldDst, ui.ImageOptions{})
			}
			accent := p.accent.Alpha(.82)
			for _, idx := range a.layoutCache.activeNodes {
				if idx < 0 || idx >= len(nodes) {
					continue
				}
				n := nodes[idx]
				paint.Fill(ui.Rect{
					X: rect.X + x0 + (n.x-extent.X)*k,
					Y: rect.Y + y0 + (n.y-n.h/2-extent.Y)*k,
					W: max(1, n.w*k),
					H: max(1, n.h*k),
				}, accent, 0)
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
