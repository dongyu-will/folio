package main

import (
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"slices"
	"strings"
)

func (a *workspace) untitledReciteCue(id string, trail []string, n notebook.Note) string {
	var parentTitle string
	parentID := ""
	if len(trail) >= 2 {
		parentID = trail[len(trail)-2]
	} else {
		parentID = a.tree.parent[id]
	}
	if parent, ok := a.tree.notes[parentID]; ok {
		parentTitle = strings.TrimSpace(parent.Title)
	}
	var firstTag string
	for _, tag := range n.Tags {
		if t := strings.TrimSpace(tag); t != "" {
			firstTag = t
			break
		}
	}
	hasImg := noteHasImage(n)
	switch {
	case parentTitle != "" && hasImg:
		return parentTitle + " · 手写 / 附图笔记"
	case parentTitle != "":
		return parentTitle
	case firstTag != "" && hasImg:
		return firstTag + " · 手写 / 附图笔记"
	case firstTag != "":
		return firstTag
	case hasImg:
		return "手写 / 附图笔记"
	default:
		return "未命名笔记"
	}
}

func (a *workspace) reciteDisplayTitle(id string, trail []string, n notebook.Note) string {
	if a.reciteMode && !a.revealedNotes[id] && isNoteMaskable(n) && strings.TrimSpace(n.Title) == "" {
		return a.untitledReciteCue(id, trail, n)
	}
	return noteTitle(n)
}

type overlayPos struct {
	x, y float32
}

func calcCardActionBarPos(box ui.Rect, width, height float32, touch, hasNote, showRehide, dockOrSplit bool) (barX, barY float32) {
	compact := width < 380
	barH := float32(34)
	estW := float32(266)
	if touch {
		barH = 42
		estW = 316
	}
	if compact {
		estW = min(estW, max(120, width-24))
	}
	if !hasNote {
		estW = min(132, max(108, width-24))
	} else if showRehide {
		if touch {
			estW += 96
		} else {
			estW += 78
		}
		if compact {
			estW = min(estW, max(120, width-24))
		}
	}
	bottomSafe := float32(12)
	if dockOrSplit {
		bottomSafe = 78
	}
	barX = clamp(box.X+(box.W-estW)/2, 12, max(12, width-estW-12))
	barY = box.Y - (barH + 8)
	if barY < 10 {
		barY = clamp(box.Y+box.H+8, 12, max(12, height-barH-bottomSafe))
	}
	return barX, barY
}

func (a *workspace) cardActionBar(p palette, node mapNode, compact bool, getBox func() (ui.Rect, float32, float32)) {
	a.cardActionBarMounts++
	n := a.tree.notes[node.id]
	hasNote := n.ID != ""
	touch := a.touchUI()
	showRehide := a.reciteMode && a.revealedNotes[node.id]
	barH, btnH, btnPadX, fontSize, icSize := float32(34), float32(26), float32(7), float32(11.5), float32(12.5)
	if touch {
		barH, btnH, btnPadX, fontSize, icSize = 42, 34, 10, 12.5, 14
	}
	if compact {
		btnPadX = 6
		fontSize = 11.5
	}
	posMemo := ui.NewMemo(func() overlayPos {
		box, width, height := getBox()
		barX, barY := calcCardActionBarPos(box, width, height, touch, hasNote, showRehide, a.drawing.dockOpen || a.mode == splitMode)
		return overlayPos{x: barX, y: barY}
	})

	ui.Row().Key("card-action-bar").Style(
		style.Position(style.Absolute),
		style.Left(func() style.Length { return style.Px(posMemo.Get().x) }),
		style.Top(func() style.Length { return style.Px(posMemo.Get().y) }),
		style.ZIndex(7),
		style.Height(barH), style.Padding(0, 6, 0, 6), style.Gap(2), style.Align(style.Center), style.Radius(10),
		style.Background(p.elevated), style.BorderWidth(1), style.BorderColor(p.border),
		style.Shadow(
			style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
			style.BoxShadow{X: 0, Y: 8, Blur: 22, Spread: -4, Color: p.modalShadow},
		),
		trFloatingBarStatic,
	).Children(func() {
		actionBtn := func(key, textLabel, a11yLabel string, icon *ui.SVG, danger, disabled bool, onClick func()) ui.Element {
			attr, fg, icFg := actionPillButtonAttrs(p, p.ink, danger, disabled)
			return ui.ButtonBase().Key(key).Style(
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

		if n.ID == "" {
			actionBtn("act-child", "+ 新建笔记", "新建笔记", icNotePlus, false, a.busy, func() {
				a.startAddChild()
				a.notify()
			})
			return
		}

		if showRehide {
			ui.ButtonBase().Key("act-rehide").Style(
				style.Height(btnH), style.Padding(0, btnPadX+2, 0, btnPadX+2), style.Gap(4), style.Radius(99),
				style.Align(style.Center), style.Justify(style.Center),
				style.Background(p.tint), style.BorderWidth(1), style.BorderColor(p.tintBorder),
				style.Hover(style.Background(p.tintBorder.Alpha(.45))),
				style.Pressed(style.Background(p.pressed)),
				pressPoseAttr(false),
			).Label("重新遮盖").Tooltip("重新遮盖此卡片").FocusRingColor(p.accent).OnClick(func() {
				a.cardMenuOpen = false
				a.setNoteRevealed(node.id, false)
				hapticLight()
				a.notify()
			}).Children(func() {
				ui.Text("重新遮盖").Style(style.FontSize(fontSize), style.FontWeight(600), style.TextColor(p.accent), style.SingleLine(true))
			})
		}

		actionBtn("act-detail", "详情", "查看笔记详情", icNote, false, false, func() {
			a.cardMenuOpen = false
			a.page = detail
			a.notify()
		})
		actionBtn("act-edit", "编辑", "编辑笔记", icEdit, false, a.busy, func() {
			a.startEditNote()
			a.notify()
		})
		childText := "+ 子笔记"
		if compact {
			childText = "+子卡"
		}
		actionBtn("act-child", childText, "新建子笔记", icNotePlus, false, a.busy, func() {
			a.startAddChild()
			a.notify()
		})
		ui.Box().Style(style.Width(1), style.Height(14), style.Background(p.rule), style.Margin(0, 2))
		moreBtn := actionBtn("act-more", "", "更多操作", icMore, false, a.busy, nil)
		moreBtn.PopoverMenuButton(func(m *ui.Menu) {
			styleContextMenu(m, p, touch)
			if len(a.visibleKids(node.id)) > 0 && a.scope != node.id {
				m.Item("聚焦此分支").Icon(miTarget).OnClick(func() {
					a.cardMenuOpen = false
					a.selectScope(node.id)
				})
			}
			if copyTxt := noteCopyText(n); copyTxt != "" {
				m.Item("复制笔记").Icon(miCopy).OnClick(func() {
					a.cardMenuOpen = false
					a.copyText(copyTxt)
				})
			}
			m.Separator()
			m.Item("删除笔记").Icon(miDelete).Danger().Disabled(a.busy).OnClick(func() {
				a.cardMenuOpen = false
				a.confirmDeleteNote()
				a.notify()
			})
		})
	})
}

func (a *workspace) richGraphNode(
	p palette,
	key string,
	node mapNode,
	trail []string,
	box ui.Rect,
	isSelected func() bool,
	lookupStateMemo *ui.Memo[lookupFilterState],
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
	linkCount := a.tree.totalLinkCount(node.id)
	hasLinks := linkCount > 0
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

	var idleAttr, matchAttr, selAttr style.Attr
	if node.isFrameHead {
		bg := p.surface.Alpha(.88)
		if p.dark {
			bg = p.surface.Alpha(.65)
		}
		idleAttr = style.Of(style.Background(bg), style.BorderColor(border))
		matchAttr = style.Of(style.Background(bg), style.BorderColor(p.accent.Alpha(.85)))
		selAttr = idleAttr
	} else {
		idleShadow := style.Shadow(style.BoxShadow{X: 0, Y: 2, Blur: 7, Spread: -1, Color: p.shadowSoft})
		matchShadow := style.Shadow(
			style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: p.accent.Alpha(.16)},
		)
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
		idleAttr = style.Of(style.Background(idleBg), style.BorderColor(border), idleShadow, style.Hover(style.BorderColor(p.accent.Alpha(.45))))
		matchAttr = style.Of(style.Background(idleBg), style.BorderColor(p.accent.Alpha(.85)), matchShadow)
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
	nodeID := node.id
	opacityAttr := style.Dynamic(func() style.Attr {
		ls := lookupStateMemo.Get()
		if !ls.active || a.isLookupMatch(nodeID) {
			return style.Opacity(1)
		}
		if isSelected() {
			return style.Opacity(0.75)
		}
		return style.Opacity(0.35)
	})
	cardStyle := style.Of(
		style.Radius(radius), style.Overflow(style.Clip),
		style.BorderWidth(borderW),
		style.Dynamic(func() style.Attr {
			ls := lookupStateMemo.Get()
			if isSelected() {
				return selAttr
			}
			if ls.active && a.isLookupMatch(nodeID) {
				return matchAttr
			}
			return idleAttr
		}),
		trCardFilter,
	)

	var host, card ui.Element
	unclippedTouchFold := canFold && a.touchUI()
	if unclippedTouchFold {
		host = ui.Box().Key(key).Style(
			style.Position(style.Absolute), style.Left(box.X), style.Top(box.Y), style.Width(box.W), style.Height(box.H),
			opacityAttr, trCardFilter,
		).IgnoreInput(ignoreCardInput)
	} else {
		card = ui.Box().Key(key).Style(
			style.Position(style.Absolute), style.Left(box.X), style.Top(box.Y), style.Width(box.W), style.Height(box.H),
			cardStyle, opacityAttr,
		).IgnoreInput(ignoreCardInput)
		host = card
	}
	nodeTrail := slices.Clone(trail)
	nodeCanFold := canFold
	nodeExpanded := node.expanded
	host.PopoverMenu(func(m *ui.Menu) {
		a.buildNoteContextMenu(m, p, nodeID, nodeTrail, nodeCanFold, nodeExpanded, noteMenuCard)
	})

	buildCardContent := func() {
		btn := ui.ButtonBase().Key("card-body").Style(style.Width(style.Fill), style.Height(style.Fill), style.Direction(style.Vertical), style.Align(style.Stretch)).
			Label(func() string {
				a.trackUI()
				return a.reciteDisplayTitle(node.id, trail, n)
			}).HighlightText(a.newSearchHighlight(p)).Disabled(editingMemo).FocusRingColor(p.accent).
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
				if !hasDocs {
					ui.Row().Key("page-badge").Label(label).Style(
						badgeHAttr, badgePadAttr, style.Radius(99),
						style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
						style.Background(badgeBg), style.BorderWidth(1), style.BorderColor(badgeBorder),
					).Children(func() {
						ui.Text(label).Style(style.FontSize(9.5), style.FontWeight(600), style.FontFeatures("tnum"), style.TextColor(badgeFg), style.SingleLine(true))
					})
					return
				}
				pb := ui.ButtonBase().Key("page-badge").Style(
					badgeHAttr, badgePadAttr, style.Radius(99),
					style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					style.Background(badgeBg), style.BorderWidth(1), style.BorderColor(badgeBorder),
					style.Hover(style.Background(p.hover)),
					pressPoseAttr(false),
				).Label(label).Tooltip(fmt.Sprintf("跳回 PDF 第 %d 页", *n.Page)).Disabled(editingMemo).FocusRingColor(p.accent).
					OnClick(func() { a.jumpToNotePDF(n) })
				a.attachCardOverlayHandlers(pb, vpEl, false)
				pb.Children(func() {
					ui.Text(label).Style(style.FontSize(9.5), style.FontWeight(600), style.FontFeatures("tnum"), style.TextColor(badgeFg), style.SingleLine(true))
				})
			})
		}

		renderLinkBadge := func() {
			if !hasLinks {
				return
			}
			ui.Show(showPageMemo, func() {
				badgeHAttr := style.Height(float32(17))
				badgePadAttr := style.Padding(0, float32(5.5), 0, float32(5.5))
				if a.touchUI() {
					badgeHAttr = style.Height(func() style.Length { return style.Px(22 * touchScaleInvMemo.Get()) })
					badgePadAttr = style.Padding(func() style.Edges { return style.Pad(0, 7*touchScaleInvMemo.Get()) })
				}
				ui.Row().Key("link-badge").Label(fmt.Sprintf("%d 条关联", linkCount)).Style(
					badgeHAttr, badgePadAttr, style.Radius(99), style.Gap(2.5),
					style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
					style.Background(p.badgeBg), style.BorderWidth(1), style.BorderColor(p.rule),
				).Children(func() {
					ui.Icon(icLink).Style(style.Width(9.5), style.Height(9.5), style.TextColor(p.quiet), style.NoShrink(true))
					ui.Text(fmt.Sprint(linkCount)).Style(style.FontSize(9.5), style.FontWeight(600), style.FontFeatures("tnum"), style.TextColor(p.quiet), style.SingleLine(true))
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
						renderLinkBadge()
					})
				})
				return
			}

			// Full MarginNote Content Card: Colored Header + Body + Inline Images (scaled cleanly via cards-layer Pose).
			if !node.isFrameHead && (rawTitle != "" || hasPage || hasLinks) {
				padR := float32(11)
				if canFold {
					padR = 46
				}
				ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Align(style.Center), style.Padding(7, padR, 7, 11), style.Gap(6), style.Background(ct.headerBg)).Children(func() {
					ui.Text(func() string {
						a.trackUI()
						return a.reciteDisplayTitle(node.id, trail, n)
					}).Style(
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
					renderLinkBadge()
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
						imgBtn := ui.ButtonBase().Key("img-"+ref).Label("放大"+title+"的附图").Disabled(editingMemo).FocusRingColor(p.accent).Style(
							style.Width(frameW), style.NoShrink(true), style.Padding(framePad), style.Radius(6),
							style.Align(style.Center), style.Justify(style.Center), style.Background(p.mediaPaper),
							style.BorderWidth(1), style.BorderColor(ct.border.Alpha(.45)),
							style.Hover(style.BorderColor(p.accent.Alpha(.65))),
							style.Pressed(style.BorderColor(p.accent)),
							pressPoseAttr(false),
						).OnClick(func() {
							if a.drawing.strokeConsumed {
								a.drawing.strokeConsumed = false
								return
							}
							a.setNoteAt(node.id, trail, false)
							a.previewDir = 0
							a.preview = ref
							a.notify()
						})
						a.attachCardOverlayHandlers(imgBtn, vpEl, true)
						imgBtn.Children(func() {
							ui.Box().Style(style.Width(imgW), style.Height(max(6, dispH))).Draw(func(pr *ui.Painter, rect ui.Rect) {
								a.paintMediaThumbnail(pr, rect, ref, p)
							})
						})
					}

					renderTextBlock := func(blk notebook.ContentBlock, fallbackTxt string) {
						cleaned := cleanCardBody(fallbackTxt)
						if cleaned == "" && len(blk.Spans) > 0 {
							cleaned = cleanCardBody(blockPlainText(blk))
						}
						if cleaned == "" {
							return
						}
						renderNoteRichBlock(p, blk, cleaned, 12.2, 1.48, false, richRenderOpts{
							maxWidth: innerW,
							compact:  true,
						})
					}

					forEachCardBlock(
						n,
						bodyText,
						func(bi int) {
							ui.Box().Key(fmt.Sprintf("div-%d", bi)).Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(ct.border.Alpha(.38)))
						},
						renderImg,
						renderTextBlock,
					)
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
					if rawTitle == "" && !hasPage && !hasLinks {
						cue := a.untitledReciteCue(node.id, trail, n)
						ui.Column().Style(
							style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Gap(3),
						).Children(func() {
							ui.Text(cue).Unselectable().Style(
								style.FontSize(10.5), style.FontWeight(550),
								style.TextColor(p.secondary), style.SingleLine(true), style.Ellipsis("…"),
								style.MaxWidth(max(40, box.W-2*padX)),
							)
							ui.Text("点击揭晓内容").Unselectable().Style(
								style.FontSize(12), style.FontWeight(600),
								style.TextColor(p.accent), style.SingleLine(true),
							)
						})
						return
					}
					ui.Text("点击揭晓内容").Unselectable().Style(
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
			toggleLabel := "展开或收起" + title
			toggleTip := ""
			toggleAction := func() { a.toggleBranch(node.id) }
			if node.truncated {
				toggleLabel = "进入分支" + title
				toggleTip = "层级较深，点击聚焦进入此分支"
				toggleAction = func() { a.selectScope(node.id) }
			}
			toggle := ui.ButtonBase().Key("toggle-"+node.id).Style(
				style.Position(style.Absolute), style.Right(7), pillTopAttr, style.ZIndex(3),
				pillHAttr, pillPadAttr, style.Gap(2.5),
				style.Radius(99), style.Align(style.Center), style.Justify(style.Center),
				style.Background(toggleBg), style.BorderWidth(1), style.BorderColor(toggleBorder),
				style.Hover(style.Background(p.hover)),
				pressPoseAttr(false),
			).Label(toggleLabel).Tooltip(toggleTip).Disabled(editingMemo).
				OnClick(toggleAction)
			a.attachCardOverlayHandlers(toggle, vpEl, false)
			toggle.Children(func() {
				ui.Icon(icChevronRight).Style(
					style.Width(10), style.Height(10),
					style.TextColor(toggleFg), style.NoShrink(true),
					chevronPoseAttr(func() bool { return node.expanded }),
				)
				ui.Text(labelTxt).Style(style.FontSize(10), style.FontWeight(650), style.FontFeatures("tnum"), style.TextColor(toggleFg), style.SingleLine(true)).
					ContentTransition(ctNumeric)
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

func calcLassoMenuPos(lassoBounds ui.Rect, camX, camY, camScale, width, height float32, touch bool) (x, y float32) {
	barH, menuW := float32(32), float32(180)
	if touch {
		barH, menuW = 42, 224
	}
	x = clamp(camX+(lassoBounds.X+lassoBounds.W/2)*camScale-menuW/2, 4, max(4, width-menuW-4))
	y = clamp(camY+lassoBounds.Y*camScale-(barH+6), 4, max(4, height-barH-4))
	return x, y
}

func (a *workspace) lassoMenu(p palette, getPose func() (float32, float32, float32, float32, float32)) {
	a.lassoMenuMounts++
	touch := a.touchUI()
	barH, btnH, btnPadX, fontSize, swSz, swDot := float32(32), float32(24), float32(6), float32(11.5), float32(20), float32(13)
	if touch {
		barH, btnH, btnPadX, fontSize, swSz, swDot = 42, 32, 10, 12.5, 28, 17
	}
	posMemo := ui.NewMemo(func() overlayPos {
		camX, camY, camScale, width, height := getPose()
		b := inkBounds(a.drawing.lasso)
		x, y := calcLassoMenuPos(b, camX, camY, camScale, width, height, touch)
		return overlayPos{x: x, y: y}
	})
	ui.Row().Key("lasso-menu").Style(
		style.Position(style.Absolute),
		style.Left(func() style.Length { return style.Px(posMemo.Get().x) }),
		style.Top(func() style.Length { return style.Px(posMemo.Get().y) }),
		style.ZIndex(6),
		style.Height(barH), style.Padding(0, 6, 0, 6), style.Gap(3), style.Align(style.Center),
		style.Background(p.elevated), style.Radius(10), style.BorderWidth(1), style.BorderColor(p.border),
		style.Shadow(style.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: p.shadow}),
		trFloatingBarStatic,
	).Children(func() {
		for i, label := range penColorLabels {
			col := strokeColor(inkStroke{Color: penColors[i]}, p)
			idx := i
			ui.ButtonBase().Key("lasso-color-"+label).Style(
				style.Width(swSz), style.Height(swSz), style.Radius(99),
				style.Align(style.Center), style.Justify(style.Center),
				style.Hover(style.Background(p.hover)),
				touchHitSlop(touch, swSz, swSz),
				pressPoseAttr(false),
			).Label("改为" + label).Tooltip("改为" + label).FocusRingColor(p.accent).OnClick(func() {
				a.recolorLasso(idx)
				a.notify()
			}).Children(func() {
				ui.Box().Style(style.Width(swDot), style.Height(swDot), style.Radius(99), style.Background(col), style.BorderWidth(1), style.BorderColor(p.border))
			})
		}
		ui.Box().Style(style.Width(1), style.Height(14), style.Background(p.rule), style.Margin(0, 2))
		attr, fg, icFg := actionPillButtonAttrs(p, p.secondary, true, false)
		ui.ButtonBase().Key("delete").Style(
			style.Height(btnH), style.Padding(0, btnPadX), style.Gap(4),
			style.Align(style.Center), style.Justify(style.Center), style.Radius(6),
			attr,
		).Label("删除").Tooltip("删除选中笔迹").FocusRingColor(p.accent).OnClick(func() {
			beforeGen := a.drawing.historyGen
			a.editLasso("delete")
			if a.drawing.historyGen != beforeGen {
				a.showUndoDrawingToast("已删除选中笔迹")
			}
			a.notify()
		}).Children(func() {
			ui.Icon(icSettingDelete).Style(style.Width(14), style.Height(14), style.TextColor(icFg), style.NoShrink(true))
			ui.Text("删除").Style(style.FontSize(fontSize), style.TextColor(fg))
		})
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
