package main

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"slices"
	"strings"
)

func (a *workspace) sidebar(p palette, width float32, showBrandBar bool) {
	vibrant := ui.Current().Vibrancy()
	ui.Column().Style(
		s.Width(width), s.Height(s.Fill), s.NoShrink(true), s.Gap(10),
		s.Background(func() s.Color {
			if showBrandBar && vibrant.Get() {
				return s.Transparent
			}
			return p.shell
		}),
		s.Padding(12, 12, 10),
	).Children(func() {
		if showBrandBar {
			ui.Row().Style(s.Height(36), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 4, 0, 4), s.Gap(4)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
					brandMark(p, 22)
					ui.Text("Folio").Style(s.FontSize(14.5), s.FontWeight(700), s.LetterSpacing(-0.3), s.TextColor(p.ink), s.SingleLine(true))
				})
				a.transferButton(p)
				collapseSz := float32(28)
				if a.touchUI() {
					collapseSz = 34
				}
				ui.Dynamic(func() {
					a.trackUI()
					designToolbarButton(p, icCollapse, "折叠侧边栏", collapseSz, false, a.editing(), a.toggleSidebar)
				})
			})
		}

		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			b := ui.SelectBase(a.sigBookChoice)
			b.Trigger.Style(
				s.Height(38), s.Grow(1), s.MinWidth(0), s.Padding(0, 10, 0, 10), s.Gap(7), s.Align(s.Center), s.Radius(8),
				s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
				s.Shadow(
					s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
					s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft},
				),
				s.Hover(s.Background(p.hover)),
				s.Pressed(s.Background(p.pressed)),
				pressPoseAttr(false),
			).Disabled(func() bool { a.trackUI(); return a.editing() }).Label("切换笔记本").Children(func() {
				ui.Icon(icBook).Style(s.Width(14), s.Height(14), s.TextColor(p.accent), s.NoShrink(true))
				ui.Text(func() string {
					a.trackUI()
					return a.tree.book.Title
				}).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(13), s.FontWeight(650), s.LetterSpacing(-0.15), s.TextColor(p.ink))
				ui.Icon(icChevronDown).Style(s.Width(13), s.Height(13), s.TextColor(p.quiet), s.NoShrink(true))
			})
			b.Popup(func(panel ui.Element) {
				panel.Style(
					s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border), s.Radius(10), s.Padding(5), s.MaxHeight(300),
					s.Shadow(s.BoxShadow{X: 0, Y: 10, Blur: 30, Spread: -6, Color: p.shadow}),
					trPopover,
				)
				ui.ScrollView().Style(s.Shrink(1), s.Gap(2)).Children(func() {
					ui.Dynamic(func() {
						a.trackUI()
						for _, book := range a.books {
							book := book
							b.Item(book.ID).Style(
								s.MinHeight(38), s.Width(s.Fill), s.Padding(0, 10), s.Gap(8), s.Align(s.Center), s.Radius(7),
								s.TextColor(p.ink),
								s.Hover(s.Background(p.hover)),
								s.Focused(s.Background(p.hover)),
								s.Checked(s.Background(p.tint), s.TextColor(p.accent)),
							).Children(func() {
								ui.Icon(icBook).Style(s.Width(13), s.Height(13), s.NoShrink(true))
								ui.Text(book.Title).Style(s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.FontSize(13), s.FontWeight(550))
							})
						}
					})
				})
			})
		})

		shortcutMemo := ui.NewMemo(func() string {
			a.trackUI()
			return shortcutDisplayText(a.shortcutFor(scCommandPalette))
		})
		ui.ButtonBase().Key("sidebar-command-palette").Style(
			s.Height(36), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 0, 10), s.Gap(8), s.Align(s.Center), s.Radius(99),
			s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.rule), s.TextColor(p.secondary),
			s.Hover(s.Background(p.hover), s.BorderColor(p.border), s.TextColor(p.ink)),
			s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
			s.Disabled(s.TextColor(p.quiet.Alpha(.45))),
			touchHitSlop(a.touchUI(), 44, 36),
			pressPoseAttr(false),
		).Label("命令面板").Tooltip("命令面板").Disabled(func() bool { a.trackUI(); return a.editing() }).FocusRingColor(p.accent).OnClick(a.openCommandPalette).Children(func() {
			ui.Icon(icCommand).Style(s.Width(14), s.Height(14), s.TextColor(p.quiet), s.NoShrink(true))
			ui.Text("命令面板").Style(s.FontSize(12.5), s.FontWeight(550), s.LetterSpacing(-0.1), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
			ui.Show(func() bool {
				return !a.touchUI() && shortcutMemo.Get() != ""
			}, func() {
				ui.Row().Key("sidebar-command-shortcut").Style(
					s.Height(20), s.Padding(0, 6), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(p.badgeBg), s.BorderWidth(1), s.BorderColor(p.rule),
				).Children(func() {
					ui.Text(shortcutMemo).Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.quiet), s.SingleLine(true))
				})
			})
		})

		// Recessed Apple/Linear search field + filter popover button
		ui.Watch(a.sigQuery.Get, func(q, _ string) {
			if a.query != q {
				a.query = q
				a.invalidateSearch()
				a.notify()
			}
		})
		var searchEl ui.Element
		ui.Effect(func() {
			a.trackUI()
			if a.focusSearch && searchEl.Valid() {
				a.focusSearch = false
				searchEl.Focus(ui.FocusOptions{PreventScroll: true})
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.SearchField(a.sigQuery).
				Placeholder("搜索笔记…").
				Ref(&searchEl).
				Style(s.Height(36), s.Grow(1), s.MinWidth(0), s.Padding(0, 10, 0, 10), s.Radius(8), s.FontSize(12.5), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.rule), s.TextColor(p.ink)).
				Label("搜索笔记").
				Disabled(func() bool { a.trackUI(); return a.editing() })
			a.filterButton(p)
		})

		type sidebarRowsKey struct {
			treeID         uint64
			query          string
			filterColorSet bool
			filterColor    int
			filterTag      string
			filterHasImage bool
			filterHasPage  bool
			editing        bool
		}
		rowsKeyMemo := ui.NewMemo(func() sidebarRowsKey {
			a.trackUI()
			k := sidebarRowsKey{
				treeID:         a.tree.id,
				query:          a.sigQuery.Get(),
				filterColorSet: a.filterColorSet,
				filterTag:      a.filterTag,
				filterHasImage: a.filterHasImage,
				filterHasPage:  a.filterHasPage,
				editing:        a.editing(),
			}
			if a.filterColorSet {
				k.filterColor = a.filterColor
			}
			return k
		})

		type sidebarRowItem struct {
			key      string
			targetID string
			isSearch bool
			treeID   uint64
			query    string
			label    string
			icon     *ui.SVG
			count    string
			editing  bool
		}
		rowsMemo := ui.NewMemoFunc(func() []sidebarRowItem {
			k := rowsKeyMemo.Get()
			queryActive := strings.TrimSpace(k.query) != ""
			filtering := k.filterColorSet || k.filterTag != "" || k.filterHasImage || k.filterHasPage
			if queryActive || filtering {
				searchIDs := a.searchNotesFor(k.query)
				rows := make([]sidebarRowItem, 0, len(searchIDs))
				for _, id := range searchIDs {
					rows = append(rows, sidebarRowItem{
						key:      "sr-" + id,
						targetID: id,
						isSearch: true,
						treeID:   k.treeID,
						query:    k.query,
						label:    noteTitle(a.tree.notes[id]),
						editing:  k.editing,
					})
				}
				return rows
			}
			rows := []sidebarRowItem{{
				key:     "root-all",
				treeID:  k.treeID,
				label:   "全部笔记",
				icon:    icLayers,
				count:   fmt.Sprint(len(a.tree.order)),
				editing: k.editing,
			}}
			for _, id := range a.tree.kids[a.tree.root] {
				n := a.tree.notes[id]
				if n.Title == "" && len(a.tree.kids[id]) == 0 && !hasNoteContent(n) {
					continue
				}
				countLabel := ""
				if kids := len(a.tree.kids[id]); kids > 0 {
					countLabel = fmt.Sprint(kids)
				}
				rows = append(rows, sidebarRowItem{
					key:      "kid-" + id,
					targetID: id,
					treeID:   k.treeID,
					label:    noteTitle(n),
					icon:     icFolder,
					count:    countLabel,
					editing:  k.editing,
				})
			}
			return rows
		}, func(x, y []sidebarRowItem) bool { return slices.Equal(x, y) })

		kickerMemo := ui.NewMemo(func() string {
			k := rowsKeyMemo.Get()
			queryActive := strings.TrimSpace(k.query) != ""
			filtering := k.filterColorSet || k.filterTag != "" || k.filterHasImage || k.filterHasPage
			if !queryActive && !filtering {
				return "分组目录"
			}
			n := len(rowsMemo.Get())
			switch {
			case queryActive && filtering:
				return fmt.Sprintf("搜索与筛选 · %d", n)
			case filtering:
				return fmt.Sprintf("筛选结果 · %d", n)
			default:
				return fmt.Sprintf("搜索结果 · %d", n)
			}
		})

		ui.Text(kickerMemo).Style(s.FontSize(11), s.FontWeight(600), s.LetterSpacing(0.45), s.TextColor(p.quiet), s.NoShrink(true), s.Padding(8, 10, 4)).
			ContentTransition(ctNumeric(false))

		activeRowMemo := ui.NewMemo(func() string {
			a.trackUI()
			k := rowsKeyMemo.Get()
			queryActive := strings.TrimSpace(k.query) != ""
			filtering := k.filterColorSet || k.filterTag != "" || k.filterHasImage || k.filterHasPage
			if queryActive || filtering {
				return "sr-" + a.selected
			}
			if a.scope == "" {
				return "root-all"
			}
			return "kid-" + a.scope
		})
		sidebarSelSig := ui.NewSignal("")
		isRowSelected := ui.NewSelector(activeRowMemo)
		if !showBrandBar {
			// Standalone narrow library screen keeps arrow keys purely visual until Enter activates.
			isRowSelected = ui.NewSelector(sidebarSelSig)
		}

		ui.Show(func() bool { return len(rowsMemo.Get()) == 0 }, func() {
			ui.Dynamic(func() {
				k := rowsKeyMemo.Get()
				queryActive := strings.TrimSpace(k.query) != ""
				filtering := k.filterColorSet || k.filterTag != "" || k.filterHasImage || k.filterHasPage
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 10), s.Gap(10), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text("没有匹配的笔记").Style(s.FontSize(12.5), s.TextColor(p.quiet))
					clearLabel := "清空搜索"
					if filtering && !queryActive {
						clearLabel = "清空筛选"
					} else if filtering && queryActive {
						clearLabel = "清空搜索与筛选"
					}
					pillButton(p, clearLabel, icClose, true, false, func() {
						a.query = ""
						a.sigQuery.Set("")
						a.clearFilters()
						a.notify()
					}).Style(s.Height(28))
				})
			})
		}, func() {
			ui.Watch(activeRowMemo.Get, func(k, _ string) {
				if sidebarSelSig.Peek() != k {
					sidebarSelSig.Set(k)
				}
			})
			ui.Watch(sidebarSelSig.Get, func(k, prev string) {
				if !showBrandBar || k == "" || prev == "" || a.editing() || k == ui.Untrack(activeRowMemo.Get) {
					return
				}
				for _, it := range ui.Untrack(rowsMemo.Get) {
					if it.key == k {
						if it.isSearch {
							a.setNote(it.targetID)
							a.notify()
						} else {
							a.selectScope(it.targetID)
						}
						break
					}
				}
			})
			var lastSubQuery string
			var lastSubWords []string
			subtitleWords := func(q string) []string {
				if q != lastSubQuery {
					lastSubQuery = q
					lastSubWords = strings.Fields(strings.ToLower(q))
				}
				return lastSubWords
			}
			list := ui.List(rowsMemo, func(it sidebarRowItem) string { return it.key }, func(it sidebarRowItem, _ ui.ListRow) {
				subtitle := ""
				if it.isSearch {
					subtitle = a.searchResultSubtitleWords(it.targetID, subtitleWords(it.query))
				}
				row := a.sidebarRow(p, it.key, it.label, subtitle, it.icon, it.count, it.editing, func() bool {
					return isRowSelected.Is(it.key)
				}, func() {
					if it.isSearch {
						a.openNote(it.targetID)
						a.notify()
						return
					}
					a.selectScope(it.targetID)
				})
				if it.isSearch {
					row.HighlightText(a.newSearchHighlight(p))
				}
				if it.targetID != "" {
					targetID := it.targetID
					kind := noteMenuSidebarGroup
					if it.isSearch {
						kind = noteMenuSearch
					}
					row.PopoverMenu(func(m *ui.Menu) {
						a.buildNoteContextMenu(m, p, targetID, nil, false, false, kind)
					})
				}
			}).
				EstimatedRowHeight(38).
				Overscan(4).
				RowStyle(s.Padding(0, 0, 2, 0)).
				Select(sidebarSelSig).
				MenuKeepsSelection().
				SelectionColor(s.RGBA(0, 0, 0, 0)).
				SelectionTextColor(p.ink).
				OnActivate(func(it sidebarRowItem) {
					if a.editing() {
						return
					}
					if it.isSearch {
						a.openNote(it.targetID)
						a.notify()
						return
					}
					a.selectScope(it.targetID)
				}).
				Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			list.Key("sidebar-scroll").Label("侧边栏分组列表")
		})
		horizontalRule(p)
		ui.ButtonBase().Style(
			s.Height(36), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, 10, 0, 10), s.Gap(8), s.Align(s.Center), s.Radius(8),
			s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.rule),
			s.Hover(s.Background(p.hover)),
			s.Pressed(s.Background(p.pressed)),
			pressPoseAttr(false),
		).Label("设置").Disabled(func() bool { a.trackUI(); return a.editing() }).OnClick(a.openPreferences).Children(func() {
			ui.Icon(icSettings).Style(s.Width(15), s.Height(15), s.TextColor(p.quiet))
			ui.Text("设置").Style(s.FontSize(13), s.FontWeight(550), s.TextColor(p.secondary), s.Grow(1))
			ui.Show(func() bool {
				a.trackUI()
				return a.hasUpdateBadge()
			}, func() {
				ui.Box().Key("sidebar-update-dot").Style(s.Width(7), s.Height(7), s.Radius(99), s.NoShrink(true), s.Background(p.accent)).Label("有可用更新")
			})
			ui.Text("v"+currentAppVersion()).Style(s.FontSize(11), s.TextColor(p.quiet))
		})
	})
}

func (a *workspace) sidebarRow(p palette, key, label, subtitle string, icon *ui.SVG, count string, editing bool, selected func() bool, onClick func()) ui.Element {
	layoutAttr := s.Of(s.MinHeight(36), s.Padding(0, 10), s.Gap(8), s.Justify(s.Start))
	if subtitle != "" {
		layoutAttr = s.Of(s.MinHeight(46), s.Padding(6, 10), s.Gap(2), s.Justify(s.Center))
	}
	fg := func() s.Color {
		if selected() {
			return p.ink
		}
		return p.secondary
	}
	icColor := func() s.Color {
		if selected() {
			return p.accent
		}
		return p.quiet
	}
	selStateAttr := s.Dynamic(func() s.Attr {
		if selected() {
			return s.Of(
				s.Background(p.selectedBg),
				s.BorderColor(p.rule),
				s.Shadow(
					s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
					s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft},
				),
				s.TextColor(p.ink),
			)
		}
		return s.Of(
			s.Background(s.Color{}),
			s.BorderColor(s.Color{}),
			s.Shadow(s.BoxShadow{}),
			s.TextColor(p.secondary),
			s.Hover(s.Background(p.hover), s.BorderColor(s.Color{}), s.TextColor(p.ink)),
			s.Pressed(s.Background(p.pressed), s.BorderColor(s.Color{}), s.TextColor(p.ink)),
		)
	})
	weightAttr := s.Dynamic(func() s.Attr {
		if selected() {
			return s.FontWeight(s.Weight(600))
		}
		return s.FontWeight(s.Weight(500))
	})
	row := ui.ButtonBase().Key(key).Group().Style(
		s.Width(s.Fill), s.Align(s.Center), s.Radius(8),
		layoutAttr,
		s.BorderWidth(1),
		selStateAttr,
		s.Checked(s.Background(p.selectedBg), s.BorderColor(p.rule), s.TextColor(p.ink)),
		pressPoseAttr(editing),
	).Label(label).Disabled(editing).Selected(selected).FocusRingColor(p.accent).OnClick(onClick)
	row.Children(func() {
		if subtitle != "" {
			ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
				ui.Text(label).Style(s.SingleLine(true), s.Ellipsis("…"), s.FontSize(13), weightAttr, s.LetterSpacing(-0.1), s.TextColor(fg), s.GroupHover(s.TextColor(p.ink))).TooltipTruncated()
				ui.Text(subtitle).Style(s.SingleLine(true), s.Ellipsis("…"), s.FontSize(11), s.TextColor(p.quiet))
			})
			return
		}
		if icon != nil {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(icColor), s.GroupHover(s.TextColor(p.ink)), s.NoShrink(true))
		}
		ui.Text(label).Style(s.SingleLine(true), s.Ellipsis("…"), s.FontSize(13), weightAttr, s.LetterSpacing(-0.1), s.TextColor(fg), s.GroupHover(s.TextColor(p.ink)), s.Grow(1), s.MinWidth(0)).TooltipTruncated()
		if count != "" {
			ui.Text(count).Style(s.FontSize(11), s.FontWeight(550), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.NoShrink(true)).ContentTransition(ctNumeric(false))
		}
	})
	return row
}

type noteContextMenuKind uint8

const (
	noteMenuCard noteContextMenuKind = iota
	noteMenuOutline
	noteMenuSidebarGroup
	noteMenuSearch
)

func styleContextMenu(m *ui.Menu, p palette) {
	m.MaxWidth(240)
	m.Style(
		s.Radius(10),
		s.Background(p.elevated),
		s.BorderWidth(1), s.BorderColor(p.border),
		s.Shadow(
			s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
			s.BoxShadow{X: 0, Y: 10, Blur: 28, Spread: -4, Color: p.modalShadow},
		),
		trPopover,
	)
	m.ItemStyle(s.Radius(6), s.Padding(4, 10))
	m.SeparatorStyle(s.Background(p.rule), s.Margin(4, 8))
}

func (a *workspace) buildNoteContextMenu(m *ui.Menu, p palette, id string, trail []string, canFold, expanded bool, kind noteContextMenuKind) {
	if a.editing() || id == "" {
		return
	}
	if kind == noteMenuCard && a.drawing.canvasToolActive() {
		return
	}
	n, ok := a.tree.notes[id]
	if !ok {
		return
	}
	styleContextMenu(m, p)
	selectTarget := func() {
		a.cardMenuOpen = false
		a.setNoteAt(id, trail, false)
	}
	hasPDFJump := n.Page != nil && *n.Page > 0 && len(a.tree.book.Documents) > 0
	copyTxt := noteCopyText(n)

	switch kind {
	case noteMenuCard, noteMenuOutline:
		m.Item("查看详情").OnClick(func() {
			a.openNoteWithTrail(id, trail)
		})
		m.Item("编辑笔记").Disabled(a.busy).OnClick(func() {
			selectTarget()
			a.startEditNote()
		})
		m.Item("新建子笔记").Disabled(a.busy).OnClick(func() {
			selectTarget()
			a.startAddChild()
		})
		if canFold && len(a.visibleKids(id)) > 0 {
			foldLabel := "展开子节点"
			if expanded {
				foldLabel = "折叠子节点"
			}
			m.Item(foldLabel).OnClick(func() {
				a.cardMenuOpen = false
				a.toggleBranch(id)
			})
		}
		if hasPDFJump {
			m.Item(fmt.Sprintf("跳回 PDF 第 %d 页", *n.Page)).OnClick(func() {
				selectTarget()
				a.jumpToNotePDF(n)
				a.notify()
				a.notifyPDF()
			})
		}
		if copyTxt != "" {
			m.Item("复制文本").OnClick(func() { a.copyText(copyTxt) })
		}
		m.Separator()
		m.Item("删除笔记").Danger().Disabled(a.busy).OnClick(func() {
			selectTarget()
			a.confirmDeleteNote()
			a.notify()
		})
	case noteMenuSidebarGroup:
		m.Item("聚焦此分组").OnClick(func() { a.selectScope(id) })
		m.Item("查看详情").OnClick(func() { a.openNote(id) })
		m.Item("新建子笔记").Disabled(a.busy).OnClick(func() {
			a.setNoteAt(id, nil, false)
			a.startAddChild()
		})
		if hasPDFJump {
			m.Item(fmt.Sprintf("跳回 PDF 第 %d 页", *n.Page)).OnClick(func() {
				a.setNoteAt(id, nil, false)
				a.jumpToNotePDF(n)
				a.notify()
				a.notifyPDF()
			})
		}
		if copyTxt != "" {
			m.Item("复制文本").OnClick(func() { a.copyText(copyTxt) })
		}
		m.Separator()
		m.Item("删除笔记").Danger().Disabled(a.busy).OnClick(func() {
			a.setNoteAt(id, nil, false)
			a.confirmDeleteNote()
			a.notify()
		})
	case noteMenuSearch:
		m.Item("查看详情").OnClick(func() { a.openNote(id) })
		m.Item("在画布中定位").OnClick(func() { a.revealNoteInWorkspace(id) })
		if hasPDFJump {
			m.Item(fmt.Sprintf("跳回 PDF 第 %d 页", *n.Page)).OnClick(func() {
				a.setNoteAt(id, nil, false)
				a.jumpToNotePDF(n)
				a.notify()
				a.notifyPDF()
			})
		}
		if copyTxt != "" {
			m.Item("复制文本").OnClick(func() { a.copyText(copyTxt) })
		}
	}
}

func selectablePill(p palette, key, text, label string, h, padX, fontSize float32, selected bool, selFg, idleFg, idleBg, idleBorder s.Color, onClick func()) {
	fg, bg, bdr := idleFg, idleBg, idleBorder
	if selected {
		fg, bg, bdr = selFg, p.tint, p.tintBorder
	}
	ui.ButtonBase().Key(key).Style(
		s.Height(h), s.Padding(0, padX, 0, padX), s.Radius(99), s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(bdr),
		pressPoseAttr(false),
	).Label(label).OnClick(onClick).Children(func() {
		ui.Text(text).Style(s.FontSize(fontSize), s.TextColor(fg), s.SingleLine(true))
	})
}

func (a *workspace) applyTagFilter(tag string) {
	if a.filterTag == tag {
		a.filterTag = ""
	} else {
		a.filterTag = tag
	}
	a.filterPopoverOpen = false
	if a.sigFilterPopover != nil {
		a.sigFilterPopover.Set(false)
	}
	a.invalidateSearch()
	hapticSelection()
	a.notify()
}

func (a *workspace) filterButton(p palette) {
	ui.Watch(a.sigFilterPopover.Get, func(open, _ bool) {
		a.filterPopoverOpen = open
	})
	filterLabel := func() string {
		a.trackUI()
		cnt := a.activeFilterCount()
		if cnt > 0 {
			return fmt.Sprintf("筛选 · %d", cnt)
		}
		return "筛选"
	}
	isActive := func() bool {
		a.trackUI()
		return a.activeFilterCount() > 0 || a.sigFilterPopover.Get()
	}

	btn := ui.ButtonBase().Key("filter-btn").Style(
		s.Height(36), s.Padding(0, 10), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.BorderWidth(1),
		s.Dynamic(func() s.Attr {
			if isActive() {
				return s.Of(s.Background(p.tint), s.BorderColor(p.tintBorder), s.TextColor(p.accent))
			}
			return s.Of(s.Background(p.inputBg), s.BorderColor(p.rule), s.TextColor(p.secondary))
		}),
		s.Hover(s.Background(p.hover), s.BorderColor(p.rule), s.TextColor(p.ink)),
		s.Pressed(s.Background(p.pressed), s.BorderColor(p.rule), s.TextColor(p.ink)),
		pressPoseAttr(false),
	).Label(filterLabel).Tooltip("按颜色、标签或附件筛选笔记").
		Disabled(func() bool { a.trackUI(); return a.editing() }).
		FocusRingColor(p.accent).
		Selected(func() bool { a.trackUI(); return a.activeFilterCount() > 0 }).
		OnClick(func() {
			next := !a.sigFilterPopover.Get()
			a.filterPopoverOpen = next
			a.sigFilterPopover.Set(next)
		})
	btn.Children(func() {
		ui.Text(filterLabel).Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true)).ContentTransition(ctNumeric(false))
	})

	ui.PopoverBase(btn, a.sigFilterPopover, func(panel ui.Element) {
		panel.Key("filter-popover").Style(
			s.Width(252), s.MaxHeight(380), s.Radius(12), s.Overflow(s.Clip),
			s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
			s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 30, Spread: -6, Color: p.shadow}),
			trPopover,
		)
		ui.ScrollView().Key("filter-scroll").Style(s.Width(s.Fill), s.MaxHeight(380), s.Padding(12), s.Gap(10)).Children(func() {
			ui.Dynamic(func() {
				a.trackUI()
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
					ui.Text("筛选笔记").Style(s.FontSize(12.5), s.FontWeight(650), s.TextColor(p.ink), s.Grow(1))
					if a.hasActiveFilter() {
						pillButton(p, "清空筛选", icClose, true, false, func() {
							a.clearFilters()
							a.notify()
						}).Style(s.Height(24))
					}
				})
				usedColors := a.bookUsedColors()
				if len(usedColors) > 0 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Text("颜色").Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.quiet))
						ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
							selectablePill(p, "fcol-all", "全部", "全部颜色", 24, 8, 11, !a.filterColorSet, p.secondary, p.secondary, p.shell, p.rule, func() {
								a.filterColorSet, a.filterColor = false, 0
								a.invalidateSearch()
								a.notify()
							})
							for _, ci := range usedColors {
								ci := ci
								ct := mnCardLight[ci]
								if p.dark {
									ct = mnCardDark[ci]
								}
								sel := a.filterColorSet && a.filterColor == ci
								colorSwatchDot(p, fmt.Sprintf("fcol-%d", ci), "筛选颜色："+cardColorName(ci), 24, 16, 2, ct.accent, sel, func() {
									if sel {
										a.filterColorSet, a.filterColor = false, 0
									} else {
										a.filterColorSet, a.filterColor = true, ci
									}
									a.invalidateSearch()
									a.notify()
								})
							}
						})
					})
				}
				usedTags := a.bookUsedTags()
				if len(usedTags) > 0 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
						ui.Text("标签").Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.quiet))
						ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
							for _, tag := range usedTags {
								tag := tag
								selectablePill(p, "ftag-"+tag, "#"+tag, "#"+tag, 24, 8, 11, a.filterTag == tag, p.accent, p.secondary, p.shell, p.rule, func() {
									a.applyTagFilter(tag)
								})
							}
						})
					})
				}
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text("包含内容").Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.quiet))
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
						pillButton(p, "有附图", icPage, a.filterHasImage, false, func() {
							a.filterHasImage = !a.filterHasImage
							a.invalidateSearch()
							a.notify()
						}).Style(s.Height(26))
						pillButton(p, "有页码", icBook, a.filterHasPage, false, func() {
							a.filterHasPage = !a.filterHasPage
							a.invalidateSearch()
							a.notify()
						}).Style(s.Height(26))
					})
				})
			})
		})
	})
}

func (a *workspace) selectScope(id string) {
	a.pageDir = -1
	a.scope, a.query, a.page = id, "", browse
	if a.sigQuery != nil {
		a.sigQuery.Set("")
	}
	a.cardMenuOpen = false
	if a.outlineScroll != nil {
		a.outlineScroll.ScrollTo(0, 0)
	}
	a.recenter = true
	if id != "" && a.expanded != nil {
		a.setExpanded(id, true)
	}
	a.setNote(a.firstNote())
	a.notify()
}

// noteModal renders the Apple x Linear centered focus card over the live mindmap.
