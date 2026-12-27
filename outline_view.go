package main

import (
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type outlineItem struct {
	id    string
	depth int
}

func (a *workspace) outlineItems() []outlineItem {
	if a.hasActiveLookup() {
		matched := a.searchNotes()
		var allowed map[string]bool
		if a.scope != "" {
			allowed = make(map[string]bool)
			var mark func(id string)
			mark = func(id string) {
				if allowed[id] {
					return
				}
				allowed[id] = true
				for _, cid := range a.tree.kids[id] {
					mark(cid)
				}
			}
			mark(a.scope)
		}
		var items []outlineItem
		for _, id := range matched {
			if allowed == nil || allowed[id] {
				items = append(items, outlineItem{id: id, depth: 0})
			}
		}
		return items
	}
	a.ensureExpanded(a.currentTrail())
	rootID := a.tree.root
	if a.scope != "" {
		if _, ok := a.tree.notes[a.scope]; ok {
			rootID = a.scope
		}
	}
	var items []outlineItem
	seen := map[string]bool{rootID: true}
	var walk func(id string, depth int)
	walk = func(id string, depth int) {
		for _, cid := range a.visibleKids(id) {
			if seen[cid] {
				continue
			}
			seen[cid] = true
			items = append(items, outlineItem{id: cid, depth: depth})
			if len(a.tree.kids[cid]) > 0 && a.expanded[cid] {
				walk(cid, depth+1)
			}
		}
	}
	walk(rootID, 0)
	return items
}

func (a *workspace) setAllExpanded(expand bool) {
	rootID := a.activeRootID()
	next := map[string]bool{a.tree.root: true}
	if a.scope != "" {
		next[a.scope] = true
	}
	if expand {
		for _, id := range a.tree.order {
			if len(a.tree.kids[id]) > 0 {
				next[id] = true
			}
		}
	} else {
		trail := a.currentTrail()
		if rootIdx := slices.Index(trail, rootID); rootIdx >= 0 && rootIdx+1 < len(trail)-1 {
			a.setNoteAt(trail[rootIdx+1], trail[:rootIdx+2], false)
			a.cardMenuOpen = false
		}
	}
	a.replaceExpanded(next)
}

type outlineRowItem struct {
	id        string
	depth     int
	expanded  bool
	filtered  bool
	editing   bool
	recite    bool
	kidCount  int
	title     string
	body      string
	tagsSig   string
	blocksSig string
	colorSet  bool
	colorVal  int
	hasPage   bool
	pageVal   int64
	clip      string
	hasDocs   bool
	animate   bool
}

type outlineRowCache struct {
	valid       bool
	treeID      uint64
	scope       string
	expandedNil bool
	expandedRev uint64
	query       string
	filterSig   string
	editing     bool
	recite      bool
	hasDocs     bool
	emptySelID  string
	threshold   int
	items       []outlineRowItem
}

func (a *workspace) outlineRowItems(animateThreshold int) []outlineRowItem {
	expNil := a.expanded == nil
	expRev := a.expandedRev
	filterSig := a.filterSignature()
	editing := a.editing()
	hasDocs := len(a.tree.book.Documents) > 0
	emptySelID := ""
	if a.selected != "" {
		if n, ok := a.tree.notes[a.selected]; ok && n.Title == "" && !hasNoteContent(n) && len(a.tree.kids[a.selected]) == 0 {
			emptySelID = a.selected
		}
	}
	oc := &a.outlineCache
	if oc.valid &&
		oc.treeID == a.tree.id &&
		oc.scope == a.scope &&
		oc.expandedNil == expNil &&
		oc.expandedRev == expRev &&
		oc.query == a.query &&
		oc.filterSig == filterSig &&
		oc.editing == editing &&
		oc.recite == a.reciteMode &&
		oc.hasDocs == hasDocs &&
		oc.emptySelID == emptySelID &&
		oc.threshold == animateThreshold {
		return oc.items
	}

	raw := a.outlineItems()
	expNil = a.expanded == nil
	expRev = a.expandedRev
	filtered := a.hasActiveLookup()
	animate := len(raw) <= animateThreshold
	out := make([]outlineRowItem, 0, len(raw))
	for _, it := range raw {
		n := a.tree.notes[it.id]
		var colorSet bool
		var colorVal int
		if n.Color != nil {
			colorSet = true
			colorVal = *n.Color
		}
		var hasPage bool
		var pageVal int64
		if n.Page != nil {
			hasPage = true
			pageVal = *n.Page
		}
		var bsig strings.Builder
		for _, blk := range n.Blocks {
			bsig.WriteString(blk.Image)
			bsig.WriteByte(0)
			bsig.WriteString(blk.Text)
			bsig.WriteByte(1)
		}
		out = append(out, outlineRowItem{
			id:        it.id,
			depth:     it.depth,
			expanded:  a.expanded != nil && a.expanded[it.id],
			filtered:  filtered,
			editing:   editing,
			recite:    a.reciteMode,
			kidCount:  len(a.visibleKids(it.id)),
			title:     noteTitle(n),
			body:      n.Body,
			tagsSig:   strings.Join(n.Tags, "\x00"),
			blocksSig: bsig.String(),
			colorSet:  colorSet,
			colorVal:  colorVal,
			hasPage:   hasPage,
			pageVal:   pageVal,
			clip:      n.Clip,
			hasDocs:   hasDocs,
			animate:   animate,
		})
	}
	*oc = outlineRowCache{
		valid:       true,
		treeID:      a.tree.id,
		scope:       a.scope,
		expandedNil: expNil,
		expandedRev: expRev,
		query:       a.query,
		filterSig:   filterSig,
		editing:     editing,
		recite:      a.reciteMode,
		hasDocs:     hasDocs,
		emptySelID:  emptySelID,
		threshold:   animateThreshold,
		items:       out,
	}
	return out
}

func (a *workspace) outlineView(p palette, widthFn func() float32) {
	a.outlineViewMounts++
	padXMemo := ui.NewMemo(func() float32 {
		if widthFn() < 520 {
			return 14
		}
		return 28
	})
	streamWMemo := ui.NewMemo(func() float32 {
		w := widthFn()
		padX := padXMemo.Get()
		return min(800, max(240, w-2*padX))
	})

	itemsMemo := ui.NewMemoFunc(func() []outlineRowItem {
		a.trackUI()
		return a.outlineRowItems(60)
	}, func(x, y []outlineRowItem) bool { return slices.Equal(x, y) })
	selectedMemo := ui.NewMemo(func() string {
		a.trackUI()
		return a.selected
	})
	isSelected := ui.NewSelector(selectedMemo)
	mediaRevMemo := ui.NewMemo(func() uint64 {
		a.trackUI()
		return a.media.rev
	})

	ui.Column().Key("outline-scroll").Style(
		s.Width(s.Fill), s.Height(s.Fill),
		s.Background(p.canvas), s.Align(s.Center),
		s.Padding(20, 0, 0, 0),
	).Children(func() {
		ui.Show(func() bool { return len(itemsMemo.Get()) == 0 }, func() {
			ui.Dynamic(func() {
				a.trackUI()
				ui.Box().Style(s.Width(func() s.Length { return s.Px(streamWMemo.Get()) }), s.Padding(28), s.Radius(12), s.Background(p.surface), s.BorderWidth(1), s.BorderColor(p.rule), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					switch {
					case a.hasActiveLookup():
						ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(8)).Children(func() {
							ui.Text("当前搜索或筛选条件下暂无笔记").Style(s.FontSize(13), s.TextColor(p.quiet))
							pillButton(p, "清空筛选", icClose, true, false, func() {
								a.clearLookup()
								a.notify()
								a.notifyCanvas()
							}).Style(s.Height(28))
						})
					case a.scope != "":
						scopeID := a.scope
						ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
							ui.Text(fmt.Sprintf("「%s」下暂无子笔记", noteTitle(a.tree.notes[scopeID]))).Style(s.FontSize(13), s.TextColor(p.secondary))
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								primaryButton(p, "新建子笔记", icNotePlus, a.busy || a.editing(), func() {
									a.startNewNote(scopeID)
								})
								pillButton(p, "返回全部", icArrowLeft, true, false, func() {
									a.selectScope("")
								})
							})
						})
					default:
						hint := "点击下方按钮新建第一条笔记"
						if len(a.tree.book.Documents) > 0 {
							hint = "可在 PDF 中框选摘录，或直接新建笔记"
						}
						ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(10)).Children(func() {
							ui.Text("还没有笔记").Style(s.FontSize(14), s.FontWeight(650), s.TextColor(p.ink))
							ui.Text(hint).Style(s.FontSize(12.5), s.TextColor(p.secondary))
							primaryButton(p, "新建笔记", icNotePlus, a.busy || a.editing(), func() {
								a.startNewNote("")
							})
						})
					}
				})
			})
		}, func() {
			outlineSelSig := ui.NewSignal("")
			ui.Watch(selectedMemo.Get, func(id, _ string) {
				if outlineSelSig.Peek() != id {
					outlineSelSig.Set(id)
				}
			})
			ui.Watch(outlineSelSig.Get, func(id, prev string) {
				if id == "" || prev == "" || a.editing() || id == a.selected {
					return
				}
				a.setNoteAt(id, nil, false)
				a.notify()
			})
			list := ui.List(itemsMemo, func(it outlineRowItem) string { return it.id }, func(it outlineRowItem, _ ui.ListRow) {
				a.outlineCard(p, outlineItem{id: it.id, depth: it.depth}, streamWMemo.Get, padXMemo.Get, it.animate, isSelected, mediaRevMemo)
			}).
				EstimatedRowHeight(110).
				Overscan(4).
				RowStyle(s.Of(s.Align(s.Center), s.Padding(0, 0, 10, 0))).
				Select(outlineSelSig).
				MenuKeepsSelection().
				SelectionColor(s.RGBA(0, 0, 0, 0)).
				SelectionTextColor(p.ink).
				OnActivate(func(it outlineRowItem) {
					if !a.editing() {
						a.openNote(it.id)
					}
				}).
				Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			list.Key("outline-list").Label("大纲笔记列表").TrackScroll(a.outlineScroll)
			ui.Watch(func() uint64 {
				a.trackUI()
				return a.outlineFocusRev
			}, func(rev, prev uint64) {
				if rev == 0 || rev == prev || a.outlineFocusID == "" {
					return
				}
				target := a.outlineFocusID
				items := ui.Untrack(itemsMemo.Get)
				for idx, it := range items {
					if it.id == target {
						list.ScrollTo(idx, s.Center)
						a.outlineFocusID = ""
						break
					}
				}
			})
		})
	})
}

func (a *workspace) outlineCard(p palette, item outlineItem, streamWFn, padXFn func() float32, animateRow bool, isSelected *ui.Selector[string], mediaRev *ui.Memo[uint64]) {
	n := a.tree.notes[item.id]
	title := noteTitle(n)
	rawTitle := strings.TrimSpace(n.Title)
	bodyText := noteCardText(n)
	imgs := noteCardImages(n)
	ct := cardThemeFor(p, n)
	kids := a.visibleKids(item.id)
	filtered := a.hasActiveLookup()
	hasKids := len(kids) > 0 && !filtered
	selectedFn := func() bool { return isSelected.Is(item.id) }
	indent := float32(min(item.depth, 4)) * 22
	expanded := a.expanded != nil && a.expanded[item.id]
	canMask := isNoteMaskable(n)
	hasBody := bodyText != "" || len(imgs) > 0 || len(n.Tags) > 0

	var rowAnim s.Attr
	if animateRow && !a.reciteMode {
		rowAnim = trPanelSlideV
	}
	ui.Row().Key("orow-"+item.id).Style(
		s.Width(func() s.Length { return s.Px(streamWFn()) }),
		s.Margin(func() s.Edges { return s.Pad(0, padXFn()) }),
		s.NoShrink(true), s.Padding(0, 0, 0, indent), s.Gap(8), s.Align(s.Stretch), rowAnim,
	).Children(func() {
		if item.depth > 0 {
			baseRail := ct.accent.Alpha(.45)
			if !ct.tinted {
				baseRail = p.rule
			}
			ui.Box().Style(
				s.Width(2.5), s.Radius(1.5),
				s.Background(func() s.Color {
					if selectedFn() {
						return p.accent
					}
					return baseRail
				}),
				s.Margin(6, 0), s.NoShrink(true), trColorMicro,
			)
		}

		cardBg := ct.bodyBg
		if !hasBody {
			cardBg = ct.headerBg
		}
		imgMaxWMemo := ui.NewMemo(func() float32 {
			cardW := max(180, streamWFn()-indent-10)
			return max(140, cardW-44)
		})
		idleShadow := s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 6, Spread: -1, Color: p.shadowSoft})
		selShadow := s.Shadow(
			s.BoxShadow{X: 0, Y: 0, Blur: 0, Spread: .85, Color: p.accent},
			s.BoxShadow{X: 0, Y: 3, Blur: 10, Spread: -2, Color: p.accent.Alpha(.18)},
		)
		ui.Column().Style(
			s.Grow(1), s.MinWidth(0), s.Radius(12), s.Overflow(s.Clip),
			s.Background(cardBg), s.BorderWidth(1.2),
			s.Dynamic(func() s.Attr {
				if selectedFn() {
					return s.Of(s.BorderColor(p.accent), selShadow)
				}
				return s.Of(s.BorderColor(ct.border), idleShadow)
			}),
			trColorMicro,
		).PopoverMenu(func(m *ui.Menu) {
			canFold := len(a.visibleKids(item.id)) > 0 && !a.hasActiveLookup()
			curExpanded := a.expanded != nil && a.expanded[item.id]
			a.buildNoteContextMenu(m, p, item.id, nil, canFold, curExpanded, noteMenuOutline)
		}).Children(func() {
			// Header row with optional fold button on the left + clickable title area.
			headerBg := ct.headerBg
			if !ct.tinted && hasBody {
				headerBg = p.shell
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Background(headerBg), s.Padding(9, 12, 9, 10), s.Gap(6)).Children(func() {
				if hasKids {
					foldSz := float32(24)
					if a.touchUI() {
						foldSz = 34
					}
					ui.ButtonBase().Key("fold-"+item.id).Style(
						s.Width(foldSz), s.Height(foldSz),
						s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
						s.Hover(s.Background(p.hover)),
						s.Pressed(s.Background(p.pressed)),
						touchHitSlop(a.touchUI(), foldSz, foldSz),
						pressPoseAttr(a.editing()),
					).Label("展开或收起" + title).Disabled(a.editing()).OnClick(func() {
						a.toggleBranch(item.id)
						a.notify()
					}).Children(func() {
						ui.Icon(icChevronRight).Key("chevron").Style(
							s.Width(13), s.Height(13),
							s.TextColor(ct.headerInk.Alpha(.75)),
							chevronPoseAttr(func() bool { return expanded }),
						)
					})
				} else if ct.tinted {
					ui.Box().Style(s.Width(7), s.Height(7), s.Radius(99), s.Background(ct.accent), s.Margin(0, 2, 0, 4), s.NoShrink(true))
				}

				baseTitle := title
				if rawTitle == "" && bodyText == "" && len(imgs) > 0 {
					baseTitle = "手写 / 附图笔记"
				}
				titleColor := func() s.Color {
					if selectedFn() {
						return p.accent
					}
					return ct.headerInk
				}
				titleStyle := s.Of(s.FontSize(14.5), s.FontWeight(650), s.LetterSpacing(-0.15), s.TextColor(titleColor), s.GroupHover(s.TextColor(p.accent)), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
				titleBtn := ui.ButtonBase().Key("open-"+item.id).Group().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(8)).
					HighlightText(a.newSearchHighlight(p)).
					Disabled(a.editing()).FocusRingColor(p.accent).
					OnClick(func() {
						a.openNote(item.id)
						a.notify()
					})
				if a.reciteMode && canMask && rawTitle == "" {
					untitledCue := a.untitledReciteCue(item.id, nil, n)
					displayTitleFn := func() string {
						a.trackUI()
						if a.reciteMode && !a.revealedNotes[item.id] {
							return untitledCue
						}
						return baseTitle
					}
					titleBtn.Label(displayTitleFn).Children(func() {
						ui.Text(displayTitleFn).Style(titleStyle)
					})
				} else {
					titleBtn.Label(baseTitle).Children(func() {
						ui.Text(baseTitle).Style(titleStyle)
					})
				}
				if n.Page != nil && *n.Page > 0 {
					pageLabel := fmt.Sprintf("第 %d 页", *n.Page)
					if len(a.tree.book.Documents) > 0 {
						pageBtnH := float32(22)
						if a.touchUI() {
							pageBtnH = 30
						}
						ui.ButtonBase().Key("opage-"+item.id).Style(
							s.Height(pageBtnH), s.Padding(0, 10), s.Radius(99),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
							s.Hover(s.Background(p.hover)),
							s.Pressed(s.Background(p.pressed)),
							touchHitSlop(a.touchUI(), 44, pageBtnH),
							pressPoseAttr(a.editing()),
						).Label(pageLabel + " ↗").Tooltip(fmt.Sprintf("跳回 PDF 第 %d 页", *n.Page)).Disabled(a.editing()).FocusRingColor(p.accent).OnClick(func() {
							a.jumpToNotePDF(n)
							a.notify()
							a.notifyPDF()
						}).Children(func() {
							ui.Text(pageLabel+" ↗").Style(s.FontSize(11), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.accent), s.SingleLine(true))
						})
					} else {
						badgePill(p, pageLabel)
					}
				}
				linkCountMemo := ui.NewMemo(func() int {
					a.trackUI()
					return a.tree.totalLinkCount(item.id)
				})
				ui.Dynamic(func() {
					if lc := linkCountMemo.Get(); lc > 0 {
						linkBadgePill(p, "olink-"+item.id, lc)
					}
				})
				if hasKids {
					badgePill(p, fmt.Sprintf("%d 项", len(kids)))
				}
				if a.touchUI() {
					ui.Show(selectedFn, func() {
						moreBtn := iconButton(p, icMore, "更多操作", false, a.editing(), nil)
						moreBtn.PopoverMenuButton(func(m *ui.Menu) {
							canFold := len(a.visibleKids(item.id)) > 0 && !a.hasActiveFilter()
							curExpanded := a.expanded != nil && a.expanded[item.id]
							a.buildNoteContextMenu(m, p, item.id, nil, canFold, curExpanded, noteMenuOutline)
						})
					})
				}
			})

			if hasBody {
				ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(ct.border.Alpha(.45)))
				renderBody := func() {
					ui.Column().Key("obody-"+item.id).Style(s.Width(s.Fill), s.Gap(10), s.Padding(12, 16, 14), trCrossfade).HighlightText(a.newSearchHighlight(p)).Children(func() {
						renderOutlineImg := func(ref string) bool {
							if ref == "" {
								return false
							}
							render := func() {
								iw, ih, settled := a.imageDimsState(ref)
								if !settled {
									a.loadingMediaPlaceholder(p, ref, "oimg-load-", ui.Untrack(imgMaxWMemo.Get))
									return
								}
								if iw <= 0 || ih <= 0 {
									a.brokenMediaPlaceholder(p, ref, "oimg-err-")
									return
								}
								type imgDims struct{ w, h float32 }
								dispDims := ui.NewMemo(func() imgDims {
									dispW := min(imgMaxWMemo.Get(), float32(iw))
									dispH := max(16, dispW*float32(ih)/float32(max(1, iw)))
									if dispH > 340 {
										dispH = 340
										dispW = max(16, dispH*float32(iw)/float32(max(1, ih)))
									}
									return imgDims{w: dispW, h: dispH}
								})
								ui.ButtonBase().Key("oimg-"+ref).Style(
									s.AlignSelf(s.Start), s.Radius(8), s.Padding(8),
									s.Background(p.mediaPaper), s.BorderWidth(1), s.BorderColor(ct.border.Alpha(.5)),
									s.Hover(s.BorderColor(p.accent.Alpha(.65))),
									s.Pressed(s.BorderColor(p.accent)),
									pressPoseAttr(false),
								).Label("放大" + title + "的附图").OnClick(func() {
									a.setNoteAt(item.id, nil, false)
									a.previewDir = 0
									a.preview = ref
									a.notify()
								}).Children(func() {
									ui.Box().Style(
										s.Width(func() s.Length { return s.Px(dispDims.Get().w) }),
										s.Height(func() s.Length { return s.Px(dispDims.Get().h) }),
									).Draw(func(pr *ui.Painter, rect ui.Rect) {
										a.paintMediaThumbnail(pr, rect, ref, p)
									})
								})
							}
							if mediaRev != nil {
								ui.DynamicOn(mediaRev.Get, func(_ uint64) {
									render()
								})
							} else {
								render()
							}
							return true
						}

						if n.Clip != "" {
							renderOutlineImg(n.Clip)
						}
						useBlocks := n.BlocksCoverBody(bodyText)
						opts := richRenderOpts{maxWidth: ui.Untrack(imgMaxWMemo.Get), onOpenFigra: a.openFigraPreview, onCopy: a.copyText}
						if !useBlocks && bodyText != "" {
							renderNoteRichText(p, bodyText, 13.5, 1.62, true, opts)
						}
						renderedBlocks := 0
						addBlockDivider := func(bi int) {
							if renderedBlocks > 0 && useBlocks && len(n.Blocks) > 1 {
								ui.Box().Key(fmt.Sprintf("odiv-%d", bi)).Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(ct.border.Alpha(.38)))
							}
						}
						for bi, blk := range n.Blocks {
							if blk.Image != "" {
								addBlockDivider(bi)
								if renderOutlineImg(blk.Image) {
									renderedBlocks++
								}
							} else if useBlocks && blockPlainText(blk) != "" {
								addBlockDivider(bi)
								renderNoteRichBlock(p, blk, blk.Text, 13.5, 1.62, true, opts)
								renderedBlocks++
							}
						}
						if len(n.Tags) > 0 {
							a.tagPillsRow(p, n.Tags, func(tag string) {
								a.applyTagFilter(tag)
							})
						}
						if a.reciteMode && canMask {
							ui.Show(func() bool {
								a.trackUI()
								return a.reciteMode && a.revealedNotes[item.id]
							}, func() {
								btnH := float32(26)
								if a.touchUI() {
									btnH = 34
								}
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
									pillButton(p, "重新遮盖", icBook, false, false, func() {
										a.setNoteRevealed(item.id, false)
										hapticLight()
										a.notify()
									}).Key("orehide-"+item.id).Style(s.Height(btnH), s.MinHeight(btnH), touchHitSlop(a.touchUI(), 44, btnH))
								})
							})
						}
					})
				}
				if !canMask || !a.reciteMode {
					renderBody()
					return
				}
				ui.Show(func() bool {
					a.trackUI()
					return a.reciteMode && !a.revealedNotes[item.id]
				}, func() {
					ui.ButtonBase().Key("orec-"+item.id).Style(
						s.Width(s.Fill), s.Padding(14), s.Align(s.Center), s.Justify(s.Center),
						s.Background(p.tint.Alpha(.7)),
						s.Hover(s.Background(p.tint)),
						s.Pressed(s.Background(p.pressed)),
						trCrossfadePress,
					).Label("点击揭晓内容").Disabled(a.editing()).FocusRingColor(p.accent).OnClick(func() {
						a.setNoteRevealed(item.id, true)
						hapticLight()
						a.notify()
					}).Children(func() {
						ui.Text("点击揭晓内容").Style(s.FontSize(12.5), s.FontWeight(600), s.TextColor(p.accent))
					})
				}, renderBody)
			}
		})
	})
}

func (a *workspace) tagPillsRow(p palette, tags []string, onTag func(string)) {
	tagPillsRowActionWithState(p, tags, a.filterTag, a.touchUI(), onTag)
}

func tagPillsRowAction(p palette, tags []string, onTag func(string)) {
	tagPillsRowActionWithState(p, tags, "", false, onTag)
}

func tagPillsRowActionWithState(p palette, tags []string, activeTag string, touch bool, onTag func(string)) {
	if len(tags) == 0 {
		return
	}
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.NoShrink(true)).Children(func() {
		for i, raw := range tags {
			clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "#"))
			if clean == "" {
				continue
			}
			label := "#" + clean
			key := fmt.Sprintf("tag-%d", i)
			active := activeTag != "" && clean == activeTag
			bg, border, fg := p.tint, p.tintBorder.Alpha(.7), p.accent
			tip := "按标签筛选"
			if active {
				bg, border, fg = p.accent, p.accent, p.onAccent
				tip = "取消「" + label + "」筛选"
			}
			pillStyle := s.Of(
				s.Height(21), s.Padding(0, 8), s.Radius(99),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(bg), s.BorderWidth(1), s.BorderColor(border),
				touchHitSlop(touch, 44, 21),
			)
			var pill ui.Element
			if onTag != nil {
				pill = ui.ButtonBase().Key(key).Style(pillStyle, s.Hover(s.Background(p.hover)), pressPoseAttr(false)).
					Label(label).Tooltip(tip).
					OnClick(func() { onTag(clean) })
			} else {
				pill = ui.Row().Key(key).Style(pillStyle)
			}
			pill.Children(func() {
				ui.Text(label).Style(s.FontSize(11), s.FontWeight(550), s.TextColor(fg), s.SingleLine(true))
			})
		}
	})
}
