package main

import (
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

type workspaceBar struct {
	hasDoc, tight, stacked, verticalSplit bool
	height                                float32
}

func (a *workspace) toolbarLayout(width float32, verticalSplit bool) workspaceBar {
	b := workspaceBar{hasDoc: a.pdf.document != "", verticalSplit: verticalSplit, height: 48}
	if a.touchUI() {
		b.height = 52
	}
	// Reserve the optional groups before deciding how much space is left for
	// the title, layout picker and actions. Keep the rows stable across modes.
	room := width
	if b.hasDoc {
		room -= 204 // three labeled segments
	}
	if a.lastViewWide && !a.lastViewSidebar {
		room -= 90 // sidebar toggle and settings
	}
	if a.scope != "" {
		room -= 96 // return to all notes
	}
	b.tight = room < 760
	b.stacked = room < 440 && (b.hasDoc || a.scope != "")
	if b.stacked {
		b.height = 2 * (b.height - 6)
	}
	return b
}

func (a *workspace) documentWorkspace(p palette, width, height float32) {
	studyBarH := float32(36)
	if a.touchUI() {
		studyBarH = 44
	}
	verticalSplit := width < 480 || (height > width*1.12 && width < 900)
	bar := ui.NewMemo(func() workspaceBar {
		a.trackUI()
		a.trackPDF()
		return a.toolbarLayout(width, verticalSplit)
	})
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.DynamicOn(bar.Get, func(b workspaceBar) { a.workspaceToolbar(p, width, b) })
		horizontalRule(p)
		ui.Show(func() bool {
			a.trackUI()
			return a.reciteMode
		}, func() {
			a.reciteStudyBar(p, width, studyBarH)
		})
		ui.Show(func() bool {
			a.trackUI()
			return a.mode != pdfMode && a.hasActiveLookup()
		}, func() {
			a.activeFilterSubBar(p, width, studyBarH)
		})
		showNotesPane := func(wFn, hFn func() float32) {
			if a.settings.LayoutMode() == notebook.LayoutOutline {
				a.outlineView(p, wFn)
				return
			}
			a.graph(p, wFn, hFn)
		}
		gripSize := float32(7)
		if a.touchUI() {
			gripSize = 16
		}
		type docBodyKey struct {
			mode         workspaceMode
			layout       string
			vertical     bool
			hasFilterBar bool
			height       float32
		}
		bodyKey := ui.NewMemo(func() docBodyKey {
			a.trackUI()
			b := bar.Get()
			hasFilter := a.mode != pdfMode && a.hasActiveLookup()
			bodyH := height - b.height - 1
			if a.reciteMode {
				bodyH -= studyBarH + 1
			}
			if hasFilter {
				bodyH -= studyBarH + 1
			}
			return docBodyKey{
				mode:         a.mode,
				layout:       a.settings.LayoutMode(),
				vertical:     a.mode == splitMode && verticalSplit,
				hasFilterBar: hasFilter,
				height:       max(1, bodyH),
			}
		})
		c := ui.Current()
		stopSplitSave := func() {}
		ui.OnCleanup(func() {
			stopSplitSave()
			a.splitDragging = false
			a.splitSaveMu.Lock()
			valid := a.pendingSplitSave.valid
			a.splitSaveMu.Unlock()
			if valid {
				c.Post(func() { a.flushPendingSplitSave() })
			}
		})
		ui.Dynamic(func() {
			k := bodyKey.Get()
			bodyHeight := k.height
			if k.mode == canvasMode {
				stopSplitSave()
				a.splitDragging = false
				showNotesPane(func() float32 { return width }, func() float32 { return bodyHeight })
				return
			}
			if k.mode == pdfMode {
				stopSplitSave()
				a.splitDragging = false
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					a.pdfPane(p, func() float32 { return width }, func() float32 { return bodyHeight })
				})
				return
			}

			var minPane, totalRoom, resetPct float32
			if k.vertical {
				totalRoom = bodyHeight
				minPane = min(float32(180), max(90, (bodyHeight-gripSize)*.3))
				resetPct = defaultSplitPctV
			} else {
				totalRoom = width
				minPane = min(float32(195), max(120, (width-gripSize)*.3))
				resetPct = defaultSplitPctH
			}
			avail := max(1, totalRoom-gripSize)
			limitMin := min(avail*0.5, max(minPane, avail*0.2))
			minR := clamp(limitMin/avail, 0.05, 0.5)
			maxR := 1 - minR
			initRatio := a.splitRatioH
			if k.vertical {
				initRatio = a.splitRatioV
			}
			if initRatio == 0 {
				initRatio = a.defaultSplitRatio(k.vertical)
			}
			initRatio = clamp(initRatio, minR, maxR)
			pctSig := ui.NewSignal(initRatio * 100)
			ui.Watch(pctSig.Get, func(pct, prev float32) {
				if prev == 0 {
					return
				}
				ratio := clamp(pct/100, minR, maxR)
				if k.vertical {
					a.splitRatioV = ratio
				} else {
					a.splitRatioH = ratio
				}
				a.splitDragging = true
				a.splitSaveMu.Lock()
				a.pendingSplitSave = struct {
					valid    bool
					vertical bool
					ratio    float32
				}{valid: true, vertical: k.vertical, ratio: ratio}
				a.splitSaveMu.Unlock()
				stopSplitSave()
				stopSplitSave = c.After(splitSaveDebounce, func() {
					a.splitDragging = false
					a.flushPendingSplitSave()
					a.notifyPDF()
				})
			})
			calcFirstDim := func() float32 {
				r := clamp(pctSig.Get()/100, minR, maxR)
				return clamp(avail*r, limitMin, max(limitMin, avail-limitMin))
			}

			firstPane := func() {
				if k.vertical {
					a.pdfPane(p, func() float32 { return width }, calcFirstDim)
				} else {
					a.pdfPane(p, calcFirstDim, func() float32 { return bodyHeight })
				}
			}
			secondPane := func() {
				if k.vertical {
					showNotesPane(func() float32 { return width }, func() float32 { return max(1, bodyHeight-calcFirstDim()-gripSize) })
				} else {
					showNotesPane(func() float32 { return max(1, width-calcFirstDim()-gripSize) }, func() float32 { return bodyHeight })
				}
			}

			if k.vertical {
				ui.SplitVerticalPercent(pctSig, firstPane, secondPane).
					Gap(gripSize).
					Limits(ui.SplitLimits{FirstMin: limitMin, SecondMin: limitMin}).
					Reset(resetPct).
					Key("split-v").
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(p.shell))
			} else {
				ui.SplitPercent(pctSig, firstPane, secondPane).
					Gap(gripSize).
					Limits(ui.SplitLimits{FirstMin: limitMin, SecondMin: limitMin}).
					Reset(resetPct).
					Key("split-h").
					Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(p.shell))
			}
		})
	})
}

func (a *workspace) reciteStudyBar(p palette, width, barH float32) {
	compact := width < 700
	narrow := width < 460
	touch := a.touchUI()
	padX := float32(14)
	rowGap := float32(8)
	btnGap := float32(6)
	btnH := float32(24)
	btnPadX := float32(10)
	fontSize := float32(11.5)
	progressFontSize := float32(12)
	iconSize := float32(14)
	progressGap := float32(6)
	resetText := "全部重新遮盖"
	revealText := "全部揭晓"
	exitText := "退出背诵"
	if compact {
		padX = 10
		rowGap = 6
		btnGap = 4
		btnPadX = 7
		fontSize = 11
		progressFontSize = 11.5
	}
	if narrow {
		padX = 8
		rowGap = 6
		btnGap = 4
		btnPadX = 7
		fontSize = 11
		progressFontSize = 11
		iconSize = 13
		progressGap = 4
		resetText = "重遮盖"
		revealText = "全揭晓"
		exitText = "退出"
	}
	if touch {
		btnH = 32
		if narrow {
			if btnPadX < 8 {
				btnPadX = 8
			}
		} else if btnPadX < 9 {
			btnPadX = 9
		}
	}
	progressKeyMemo := ui.NewMemo(func() reciteProgressKey {
		a.trackUI()
		a.trackPDF()
		pdfDoc := ""
		if a.mode != canvasMode {
			pdfDoc = a.pdf.document
		}
		return reciteProgressKey{
			treeID:    a.tree.id,
			scope:     a.scope,
			mode:      a.mode,
			pdfDoc:    pdfDoc,
			revealRev: a.revealRev,
		}
	})
	progressMemo := ui.NewMemo(func() [2]int {
		_ = progressKeyMemo.Get()
		rev, tot := a.reciteProgress()
		return [2]int{rev, tot}
	})
	editingMemo := ui.NewMemo(func() bool {
		a.trackUI()
		return a.editing()
	})
	ui.Column().Key("recite-study-bar").Style(s.Width(s.Fill), s.NoShrink(true), trPanelSlideV).Children(func() {
		ui.Row().Style(
			s.Height(barH), s.Width(s.Fill), s.NoShrink(true),
			s.Padding(0, padX, 0, padX), s.Gap(rowGap), s.Align(s.Center),
			s.Background(p.tint.Alpha(.75)),
		).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(progressGap), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Icon(icBook).Style(s.Width(iconSize), s.Height(iconSize), s.TextColor(p.accent), s.NoShrink(true))
				ui.Text(func() string {
					st := progressMemo.Get()
					if narrow {
						return fmt.Sprintf("%d / %d", st[0], st[1])
					}
					if st[1] == 0 {
						a.trackUI()
						if a.mode == pdfMode {
							return "当前 PDF 暂无遮罩"
						}
						return "当前范围内暂无可遮罩内容"
					}
					return fmt.Sprintf("已揭晓 %d / %d", st[0], st[1])
				}).Style(
					s.FontSize(progressFontSize), s.FontWeight(600), s.FontFeatures("tnum"),
					s.TextColor(p.accent), s.SingleLine(true), s.MinWidth(0),
				).ContentTransition(ctNumeric)
			})
			ui.Dynamic(func() {
				editing := editingMemo.Get()
				st := progressMemo.Get()
				resetDisabled := editing || st[0] == 0
				revealDisabled := editing || st[1] == 0 || st[0] >= st[1]
				resetFg := p.accent
				if resetDisabled {
					resetFg = p.quiet.Alpha(.45)
				}
				exitFg := p.secondary
				if editing {
					exitFg = p.quiet.Alpha(.45)
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(btnGap), s.NoShrink(true)).Children(func() {
					ui.ButtonBase().Key("recite-reset-all").Style(
						s.Height(btnH), s.Padding(0, btnPadX, 0, btnPadX), s.Radius(99),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.tintBorder),
						s.Hover(s.Background(p.tint)),
						s.Pressed(s.Background(p.pressed)),
						s.Disabled(s.Background(p.elevated.Alpha(.6)), s.TextColor(p.quiet.Alpha(.45))),
						touchHitSlop(touch, 44, btnH),
						pressPoseAttr(resetDisabled),
					).Label("全部重新遮盖").Tooltip("重新遮盖当前范围内的所有笔记与 PDF 遮罩").Disabled(resetDisabled).FocusRingColor(p.accent).OnClick(func() {
						a.resetReciteProgress()
					}).Children(func() {
						ui.Text(resetText).Style(s.FontSize(fontSize), s.FontWeight(550), s.TextColor(resetFg), s.SingleLine(true))
					})

					ui.ButtonBase().Key("recite-reveal-all").Style(
						s.Height(btnH), s.Padding(0, btnPadX, 0, btnPadX), s.Radius(99),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						ui.GradientFill(ui.LinearGradient{From: p.accentTop, To: p.accentBot, Angle: 180}),
						s.BorderWidth(1), s.BorderColor(p.accentBot),
						s.Pressed(s.Background(p.accentBot), ui.GradientFill(nil)),
						s.Disabled(s.Background(p.accent.Alpha(.45)), ui.GradientFill(nil), s.BorderWidth(0)),
						touchHitSlop(touch, 44, btnH),
						pressPoseAttr(revealDisabled),
					).Label("全部揭晓").Tooltip("揭晓当前范围内的所有笔记与 PDF 遮罩").Disabled(revealDisabled).FocusRingColor(p.accent).OnClick(func() {
						a.revealAllRecite()
					}).Children(func() {
						ui.Text(revealText).Style(s.FontSize(fontSize), s.FontWeight(600), s.TextColor(p.onAccent), s.SingleLine(true))
					})

					ui.ButtonBase().Key("recite-exit").Style(
						s.Height(btnH), s.Padding(0, max(6, btnPadX-2), 0, max(6, btnPadX-2)), s.Radius(6),
						s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
						s.Hover(s.Background(p.hover)),
						s.Pressed(s.Background(p.pressed)),
						touchHitSlop(touch, 44, btnH),
						pressPoseAttr(editing),
					).Label("退出背诵").Tooltip("退出背诵遮罩模式").Disabled(editing).FocusRingColor(p.accent).OnClick(func() {
						a.toggleReciteMode()
					}).Children(func() {
						ui.Text(exitText).Style(s.FontSize(fontSize), s.FontWeight(550), s.TextColor(exitFg), s.SingleLine(true))
					})
				})
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.tintBorder.Alpha(.7)))
	})
}

type activeFilterBarKey struct {
	active         bool
	query          string
	filterTag      string
	filterColorSet bool
	filterColor    int
	filterHasImage bool
	filterHasPage  bool
	matchCount     int
	totalCount     int
	showNav        bool
	editing        bool
}

func (a *workspace) activeFilterKey() activeFilterBarKey {
	active, hits, _, _ := a.searchMatchSet()
	if !active {
		return activeFilterBarKey{}
	}
	col := 0
	if a.filterColorSet {
		col = a.filterColor
	}
	return activeFilterBarKey{
		active:         true,
		query:          strings.TrimSpace(a.query),
		filterTag:      a.filterTag,
		filterColorSet: a.filterColorSet,
		filterColor:    col,
		filterHasImage: a.filterHasImage,
		filterHasPage:  a.filterHasPage,
		matchCount:     len(hits),
		totalCount:     len(a.tree.order),
		showNav:        a.mode != pdfMode && a.settings.LayoutMode() != notebook.LayoutOutline,
		editing:        a.editing(),
	}
}

func truncateRunes(str string, maxRunes int) string {
	r := []rune(str)
	if len(r) <= maxRunes {
		return str
	}
	return string(r[:maxRunes]) + "…"
}

func (a *workspace) activeFilterStripContent(p palette, k activeFilterBarKey, compact bool) {
	touch := a.touchUI()
	chipH := float32(22)
	navSize := float32(22)
	clearH := float32(22)
	chipGap := float32(6)
	ctrlGap := float32(5)
	maxRunes := 12
	if compact {
		chipGap = 4
		ctrlGap = 4
		maxRunes = 8
	}
	if touch {
		chipH = 28
		navSize = 28
		clearH = 28
	}
	clearCriterion := func(fn func()) {
		if a.editing() {
			return
		}
		fn()
		a.invalidateSearch()
		a.notify()
		a.notifyCanvas()
	}
	renderChip := func(key, text, a11yLabel string, accentFill bool, dotColor *s.Color, onRemove func()) {
		bg, fg, bdr, closeFg := p.elevated, p.ink, p.tintBorder, p.secondary
		hoverBg := p.hover
		pressBg := p.pressed
		if accentFill {
			bg, fg, bdr, closeFg = p.accent, p.onAccent, p.accent, p.onAccent.Alpha(.85)
			hoverBg = p.accentBot
			pressBg = p.accentBot
		}
		if k.editing {
			fg = p.quiet.Alpha(.45)
			closeFg = p.quiet.Alpha(.45)
		}
		ui.ButtonBase().Key(key).Style(
			s.Height(chipH), s.Padding(0, 7, 0, 8), s.Gap(4), s.Radius(99),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Background(bg), s.BorderWidth(1), s.BorderColor(bdr),
			s.Hover(s.Background(hoverBg)),
			s.Pressed(s.Background(pressBg)),
			touchHitSlop(touch, 44, chipH),
			pressPoseAttr(k.editing),
		).Label(a11yLabel).Tooltip(a11yLabel).Disabled(k.editing).FocusRingColor(p.accent).OnClick(onRemove).Children(func() {
			if dotColor != nil {
				ui.Box().Style(s.Width(7), s.Height(7), s.Radius(99), s.Background(*dotColor), s.NoShrink(true))
			}
			ui.Text(text).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(fg), s.SingleLine(true))
			ui.Icon(icClose).Style(s.Width(10.5), s.Height(10.5), s.TextColor(closeFg), s.NoShrink(true))
		})
	}

	ui.Row().Style(s.Align(s.Center), s.Gap(chipGap), s.Grow(1), s.MinWidth(0), s.Overflow(s.Clip)).Children(func() {
		if !compact {
			ui.Icon(icFilter).Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
		}
		if k.filterTag != "" {
			renderChip("af-tag", "#"+truncateRunes(k.filterTag, maxRunes), "移除筛选：#"+k.filterTag, true, nil, func() {
				clearCriterion(func() { a.filterTag = "" })
			})
		}
		if k.query != "" {
			renderChip("af-query", "“"+truncateRunes(k.query, maxRunes)+"”", "移除搜索："+k.query, k.filterTag == "", nil, func() {
				clearCriterion(func() {
					a.query = ""
					if a.sigQuery != nil {
						a.sigQuery.Set("")
					}
				})
			})
		}
		if k.filterColorSet && k.filterColor >= 0 && k.filterColor < len(mnCardLight) {
			ct := mnCardLight[k.filterColor]
			if p.dark {
				ct = mnCardDark[k.filterColor]
			}
			dot := ct.accent
			colName := cardColorName(k.filterColor)
			renderChip("af-color", colName, "移除筛选："+colName, false, &dot, func() {
				clearCriterion(func() { a.filterColorSet, a.filterColor = false, 0 })
			})
		}
		if k.filterHasImage {
			renderChip("af-img", "有附图", "移除筛选：有附图", false, nil, func() {
				clearCriterion(func() { a.filterHasImage = false })
			})
		}
		if k.filterHasPage {
			renderChip("af-page", "有页码", "移除筛选：有页码", false, nil, func() {
				clearCriterion(func() { a.filterHasPage = false })
			})
		}
	})

	ui.Row().Style(s.Align(s.Center), s.Gap(ctrlGap), s.NoShrink(true)).Children(func() {
		countTxt := fmt.Sprintf("命中 %d / %d 条", k.matchCount, k.totalCount)
		if compact {
			countTxt = fmt.Sprintf("%d / %d", k.matchCount, k.totalCount)
		}
		countFg := p.accent
		if k.matchCount == 0 {
			countFg = p.secondary
		}
		ui.Text(countTxt).Style(
			s.FontSize(11.5), s.FontWeight(600), s.FontFeatures("tnum"),
			s.TextColor(countFg), s.SingleLine(true), s.NoShrink(true), s.Padding(0, 2, 0, 2),
		).ContentTransition(ctNumeric)

		if k.showNav {
			ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.tintBorder), s.NoShrink(true))
			navDisabled := k.editing || k.matchCount == 0
			navFg := p.accent
			if navDisabled {
				navFg = p.quiet.Alpha(.45)
			}
			navBtn := func(key, label string, icon *ui.SVG, delta int) {
				ui.ButtonBase().Key(key).Style(
					s.Width(navSize), s.Height(navSize), s.Radius(6),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Hover(s.Background(p.hover)),
					s.Pressed(s.Background(p.pressed)),
					touchHitSlop(touch, 44, navSize),
					pressPoseAttr(navDisabled),
				).Label(label).Tooltip(label).Disabled(navDisabled).FocusRingColor(p.accent).OnClick(func() {
					a.stepLookupMatch(delta)
				}).Children(func() {
					ui.Icon(icon).Style(s.Width(13), s.Height(13), s.TextColor(navFg), s.NoShrink(true))
				})
			}
			navBtn("filter-prev-match", "上一个匹配", icChevronLeft, -1)
			navBtn("filter-next-match", "下一个匹配", icChevronRight, 1)
		}

		clearFg := p.secondary
		if k.editing {
			clearFg = p.quiet.Alpha(.45)
		}
		ui.ButtonBase().Key("filter-clear-all").Style(
			s.Height(clearH), s.Padding(0, 7, 0, 7), s.Radius(6),
			s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.Hover(s.Background(p.hover)),
			s.Pressed(s.Background(p.pressed)),
			touchHitSlop(touch, 44, clearH),
			pressPoseAttr(k.editing),
		).Label("清空搜索与筛选").Tooltip("清空搜索与筛选").Disabled(k.editing).FocusRingColor(p.accent).OnClick(func() {
			a.clearLookup()
			a.notify()
			a.notifyCanvas()
		}).Children(func() {
			ui.Text("清空").Style(s.FontSize(11.5), s.FontWeight(550), s.TextColor(clearFg), s.SingleLine(true))
		})
	})
}

func (a *workspace) activeFilterSubBar(p palette, width, barH float32) {
	compact := width < 520
	padX := float32(14)
	if compact {
		padX = 8
	}
	keyMemo := ui.NewMemo(func() activeFilterBarKey {
		a.trackUI()
		return a.activeFilterKey()
	})
	ui.Column().Key("active-filter-bar").Style(s.Width(s.Fill), s.NoShrink(true), trPanelSlideV).Children(func() {
		ui.Row().Style(
			s.Height(barH), s.Width(s.Fill), s.NoShrink(true),
			s.Padding(0, padX, 0, padX), s.Gap(6), s.Align(s.Center),
			s.Background(p.tint.Alpha(.75)),
		).Children(func() {
			ui.DynamicOn(keyMemo.Get, func(k activeFilterBarKey) {
				if !k.active {
					return
				}
				a.activeFilterStripContent(p, k, compact)
			})
		})
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.tintBorder.Alpha(.7)))
	})
}

func (a *workspace) workspaceToolbar(p palette, width float32, bar workspaceBar) {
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
		return a.scopedNoteCount()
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
	type rightKey struct {
		mode         workspaceMode
		layout       string
		hasNotes     bool
		recite       bool
		editing      bool
		busy         bool
		marginOpen   bool
		hasExpand    bool
		hasCollapsed bool
		showPrefs    bool
		hasBadge     bool
	}
	rtKey := ui.NewMemo(func() rightKey {
		a.trackUI()
		a.trackPDF()
		var hasExpand, hasCollapsed bool
		if a.mode != pdfMode {
			hasExpand, hasCollapsed = a.branchState()
		}
		return rightKey{
			mode:         a.mode,
			layout:       a.settings.LayoutMode(),
			hasNotes:     len(a.tree.order) > 0,
			recite:       a.reciteMode,
			editing:      a.editing(),
			busy:         a.busy,
			marginOpen:   a.pdf.marginOpen,
			hasExpand:    hasExpand,
			hasCollapsed: hasCollapsed,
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
	leading := func() {
		ui.Dynamic(func() {
			k := leftKey.Get()
			if k.showExpand {
				designToolbarButton(p, icExpand, "展开侧边栏", btnSize, true, k.editing, a.toggleSidebar)
				ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.rule))
			}
		})
		ui.Show(func() bool {
			a.trackUI()
			return a.mode != pdfMode && a.scope != ""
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
		if !bar.tight {
			ui.Dynamic(func() {
				badgePill(p, fmt.Sprintf("%d 条笔记", noteCount.Get()))
			})
		}
		ui.Dynamic(func() {
			k := backKey.Get()
			if k.show {
				if bar.tight && width < 400 {
					designToolbarButton(p, icArrowLeft, "返回全部", btnSize, false, k.editing, func() { a.selectScope("") })
				} else {
					pillButton(p, "返回全部", icArrowLeft, false, k.editing, func() { a.selectScope("") }).Style(s.Height(btnSize))
				}
			}
		})
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
	}
	newNoteButton := func(k rightKey) {
		newTip := a.tooltipFuncWithShortcutID("新建笔记", scNewNote)
		if bar.tight {
			designToolbarButton(p, icNotePlus, "新建笔记", btnSize, false, k.editing || k.busy, a.startAddNote).
				Tooltip(newTip)
		} else {
			pillButton(p, "新建笔记", icNotePlus, false, k.editing || k.busy, a.startAddNote).
				Style(s.Height(btnSize)).Tooltip(newTip)
		}
	}
	viewControls := func() {
		if bar.hasDoc {
			ui.DynamicOn(func() workspaceMode {
				a.trackUI()
				return a.mode
			}, func(mode workspaceMode) {
				splitIcon := icSplitColumns
				if bar.verticalSplit {
					splitIcon = icSplitRows
				}
				segmentsSized(p, touch, []segment[workspaceMode]{
					{"PDF", pdfMode, icWorkspacePDF}, {"分屏", splitMode, splitIcon}, {"画布", canvasMode, icCanvas},
				}, mode, a.setMode)
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
		}
		ui.Dynamic(func() {
			k := rtKey.Get()
			if k.mode != pdfMode {
				a.layoutSwitcher(p, btnSize, k.layout, k.editing)
			}
		})
	}
	actions := func() {
		ui.Dynamic(func() {
			k := rtKey.Get()
			newNoteButton(k)
			if k.hasNotes {
				if bar.tight {
					designToolbarButton(p, icBook, "背诵", btnSize, k.recite, k.editing, a.toggleReciteMode).
						Tooltip("开启或退出背诵遮罩模式")
				} else {
					pillButton(p, "背诵", icBook, k.recite, k.editing, a.toggleReciteMode).
						Style(s.Height(btnSize)).Tooltip("开启或退出背诵遮罩模式")
				}
			}
			if k.mode != canvasMode {
				marginAction := a.togglePDFMargin
				if bar.tight {
					designToolbarButton(p, icMargin, "批注留白", btnSize, k.marginOpen, k.editing, marginAction)
				} else {
					pillButton(p, "批注留白", icMargin, k.marginOpen, k.editing, marginAction).Style(s.Height(btnSize))
				}
			}
			if (!compact || k.mode == canvasMode || k.layout == notebook.LayoutOutline) && k.mode != pdfMode {
				showFoldAll := (!compact || k.layout == notebook.LayoutOutline) && (!touch || k.mode == canvasMode || width >= 960) && !(a.hasActiveFilter() && k.layout == notebook.LayoutOutline)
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
	}
	rowH, pad, gap := bar.height, float32(12), float32(8)
	if bar.stacked {
		rowH /= 2
	}
	if bar.tight {
		pad, gap = 8, 4
	}
	row := s.Of(s.Height(rowH), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, pad), s.Gap(gap), s.Align(s.Center), s.Background(p.surface))
	ui.Row().Style(row).Children(func() {
		leading()
		if !bar.stacked {
			viewControls()
		}
		actions()
	})
	if bar.stacked {
		ui.Row().Style(row).Children(viewControls)
	}
}

type layoutOption struct {
	value, title string
	icon         *ui.SVG
	menuIcon     *mygo.MenuIcon
}

func newLayoutOption(value, title string, icon *ui.SVG) layoutOption {
	return layoutOption{value: value, title: title, icon: icon, menuIcon: mustMenuIcon(value, icon)}
}

var layoutOptions = [...]layoutOption{
	newLayoutOption(notebook.LayoutCards, "卡片树", icCardTree),
	newLayoutOption(notebook.LayoutBoard, "专题框架", icBoard),
	newLayoutOption(notebook.LayoutOutline, "大纲流", icOutline),
}

func (a *workspace) layoutSwitcher(p palette, btnSize float32, mode string, editing bool) {
	active := layoutOptions[0]
	for _, opt := range layoutOptions {
		if opt.value == mode {
			active = opt
			break
		}
	}
	fg, iconColor := p.ink, p.accent
	if editing {
		fg = p.quiet.Alpha(.55)
		iconColor = fg
	}
	b := ui.ButtonBase().Key("layout-switcher").Style(
		s.Height(btnSize), s.Padding(0, 8), s.Gap(5), s.Align(s.Center), s.Justify(s.Center),
		s.Radius(8), s.NoShrink(true),
		s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
		s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft}),
		s.Hover(s.Background(p.hover)),
		s.Pressed(s.Background(p.pressed)),
		pressPoseAttr(editing),
	).Label("视图样式：" + active.title).Tooltip("切换视图样式").Disabled(editing).FocusRingColor(p.accent)
	b.Children(func() {
		ui.Icon(active.icon).Style(s.Width(16), s.Height(16), s.TextColor(iconColor), s.NoShrink(true)).ContentTransition(ctIcon)
		ui.Text(active.title).Style(s.FontSize(12), s.FontWeight(550), s.TextColor(fg), s.SingleLine(true)).ContentTransition(ctText)
		ui.Icon(icChevronDown).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		m.ItemStyle(s.MinHeight(btnSize))
		for _, opt := range layoutOptions {
			item := m.Item(opt.title).ID("layout-" + opt.value).Icon(opt.menuIcon).Radio(opt.value == mode)
			if opt.value == mode {
				item.IconColor(p.accent)
			}
			item.OnClick(func() {
				a.setLayoutMode(opt.value)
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
	a.zoomControlWithLabels(p, scaleFn, "", "", 10, 300, func() bool {
		a.trackUI()
		a.trackPDF()
		return a.zoomShortcutTarget() == zoomTargetCanvas
	}, action, setAbs)
}

func (a *workspace) zoomControlWithLabels(p palette, scaleFn func() float32, keyPrefix, suffix string, minPct, maxPct float64, showShortcuts func() bool, action func(float32), setAbs func(float32)) {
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
		zoomBtn := func(key string, icon *ui.SVG, label string, tip func() string, disabled func() bool, onClick func()) {
			ui.ButtonBase().Key(keyPrefix+key).Style(
				s.Width(btnSz), s.Height(btnSz), s.Radius(6), s.Align(s.Center), s.Justify(s.Center),
				hoverPressBgAttrs(p, false, p.secondary, p.ink),
				s.Disabled(s.TextColor(p.quiet.Alpha(.38))),
			).Label(label).Tooltip(tip).Disabled(disabled).FocusRingColor(p.accent).OnClick(onClick).Children(func() {
				ui.Icon(icon).Style(s.Width(icSz), s.Height(icSz))
			})
		}

		zoomTip := func(base, scID string) func() string {
			withShortcut := a.tooltipFuncWithShortcutID(base, scID)
			return func() string {
				if showShortcuts != nil && showShortcuts() {
					return withShortcut()
				}
				return base
			}
		}
		zoomBtn("zoom-out", icMinus, "缩小"+suffix, zoomTip("缩小"+suffix, scZoomOut), func() bool {
			return int(scaleFn()*100+.5) <= int(minPct)
		}, func() { action(1 / 1.18) })
		resetLabel := "重置为 100%" + suffix
		resetWithShortcut := a.tooltipFuncWithShortcutID(resetLabel, scZoomReset)
		resetTip := func() string {
			if showShortcuts != nil && showShortcuts() {
				return resetWithShortcut() + " · 左右拖动调节"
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
			}).Style(s.FontSize(fontSz), s.FontWeight(600), s.FontFeatures("tnum"), s.SingleLine(true)).ContentTransition(ctNumeric)
		})
		zoomBtn("zoom-in", icPlus, "放大"+suffix, zoomTip("放大"+suffix, scZoomIn), func() bool {
			return int(scaleFn()*100+.5) >= int(maxPct)
		}, func() { action(1.18) })
		ui.Box().Style(s.Width(1), s.Height(14), s.Background(p.rule), s.Margin(0, 2))
		zoomBtn("zoom-fit", icFit, "适应视图"+suffix, zoomTip("适应视图"+suffix, scZoomFit), func() bool { return false }, func() { action(0) })
	})
}

const (
	pdfThumbRailMinW    float32 = 360
	pdfSearchStepHeight float32 = 32
)

type pdfNavLayout struct {
	rowH         float32
	stacked      bool
	tiny         bool
	compact      bool
	compactTOC   bool
	showTOC      bool
	showDoc      bool
	showThumbs   bool
	showSearch   bool
	showNight    bool
	showZoom     bool
	showOverflow bool
}

func (l pdfNavLayout) height() float32 {
	if l.stacked {
		return 2 * l.rowH
	}
	return l.rowH
}

func pdfNavSizing(touch, compact, tiny bool) (btnH, navBtnSz, inputW, inputH, padX, gap, inputFont float32) {
	btnH, navBtnSz, inputW, inputH, padX, gap, inputFont = 26, 24, 44, 23, 8, 6, 11
	if touch {
		btnH, navBtnSz, inputW, inputH, padX, gap, inputFont = 34, 36, 54, 32, 8, 6, 13
	}
	if compact {
		padX, gap = 3, 2
		if touch {
			navBtnSz, inputW, inputH, inputFont = 28, 42, 30, 12
		} else {
			inputW = 40
		}
	}
	if tiny {
		padX, gap = 2, 2
		if compact {
			navBtnSz = 24
		}
		if touch {
			inputH, inputFont = min(inputH, 26), 11
		} else {
			inputH, inputFont = min(inputH, 21), 10
		}
	}
	return
}

func pdfNavCompact(paneW float32, touch bool) bool {
	if touch {
		return paneW < 280
	}
	return paneW < 240
}

func pdfNavDocMinW(compact bool) float32 {
	if compact {
		return 60
	}
	return 76
}

func calcPDFNavLayout(paneW float32, touch, hasTOC, multiDoc, dark bool, pageCount int) pdfNavLayout {
	rowH := float32(38)
	if touch {
		rowH = 46
	}
	compact := pdfNavCompact(paneW, touch)
	compactTOC := paneW < 260 || (touch && paneW < 300)
	_, navBtnSz, inputW, _, padX, gap, _ := pdfNavSizing(touch, compact, false)

	digits := len(strconv.Itoa(max(0, pageCount)))
	countW := float32(14) + float32(digits)*7.5
	if touch && !compact {
		countW = 16 + float32(digits)*8.5
	}

	// Start at 2*padX - gap so every child contributes (childW + gap), giving exact
	// padding + (N-1)*gap accounting including any Grow(1) spacer.
	mandatoryW := 2*padX - gap +
		(navBtnSz + gap) + // prev
		(inputW + gap) + // page input (NoShrink)
		(countW + gap) + // "/ N" (NoShrink)
		(navBtnSz + gap) + // next
		gap // right Grow(1) spacer

	overflowW := navBtnSz + gap
	tiny := paneW < mandatoryW+overflowW
	if tiny {
		_, navBtnSz, inputW, _, padX, gap, _ = pdfNavSizing(touch, compact, true)
		countW = float32(12) + float32(digits)*6.8
		pagerCenterW := max(inputW, countW)
		mandatoryW = 2*padX - gap +
			(navBtnSz + gap) +
			(pagerCenterW + gap) +
			(navBtnSz + gap) +
			gap
		overflowW = navBtnSz + gap
	}

	tocFullW := float32(66) + gap
	tocCompactW := navBtnSz + gap
	docW := pdfNavDocMinW(compact) + gap
	thumbsW := navBtnSz + gap
	searchW := navBtnSz + gap
	nightW := float32(0)
	if dark {
		if touch {
			nightW = 72 + gap
		} else {
			nightW = 66 + gap
		}
	}
	zoomW := float32(140) + gap
	if touch {
		zoomW = 160 + gap
	}

	layout := pdfNavLayout{
		rowH:       rowH,
		tiny:       tiny,
		compact:    compact,
		compactTOC: compactTOC,
	}

	allFitW := mandatoryW + thumbsW + searchW + nightW + zoomW
	if hasTOC {
		if compactTOC {
			allFitW += tocCompactW
		} else {
			allFitW += tocFullW
		}
	}
	if multiDoc {
		allFitW += docW
	} else if !compact {
		allFitW += gap // left Grow(1) spacer
	}
	if !tiny && paneW >= pdfThumbRailMinW && allFitW <= paneW {
		layout.showTOC = hasTOC
		layout.showDoc = multiDoc
		layout.showThumbs = true
		layout.showSearch = true
		layout.showNight = dark
		layout.showZoom = true
		layout.showOverflow = false
		return layout
	}

	layout.showOverflow = true
	rem := paneW - mandatoryW - overflowW
	if hasTOC {
		if !compactTOC && rem >= tocFullW {
			layout.showTOC = true
			rem -= tocFullW
		} else if rem >= tocCompactW {
			layout.showTOC = true
			layout.compactTOC = true
			rem -= tocCompactW
		}
	}
	if multiDoc && rem >= docW {
		layout.showDoc = true
		rem -= docW
	}
	if !compact && !layout.showDoc {
		rem -= gap // left Grow(1) spacer
	}
	if rem >= searchW {
		layout.showSearch = true
		rem -= searchW
	}
	if paneW >= pdfThumbRailMinW && rem >= thumbsW {
		layout.showThumbs = true
		rem -= thumbsW
	}
	if dark && rem >= nightW {
		layout.showNight = true
		rem -= nightW
	}
	if rem >= zoomW {
		layout.showZoom = true
	}
	return layout
}

// calcFullPDFNavLayout preserves full-document mode's direct controls and stacked/tiny
// layout on phone-sized viewports while exposing hidden secondary tools in overflow
// whenever space permits.
func calcFullPDFNavLayout(paneW float32, touch, hasTOC, multiDoc, dark bool, pageCount int) pdfNavLayout {
	l := pdfNavLayout{
		rowH:       38,
		showTOC:    hasTOC,
		showDoc:    multiDoc,
		showThumbs: paneW >= 300,
		showSearch: paneW >= 320,
		showNight:  dark && paneW >= 360,
		showZoom:   paneW >= 380,
	}
	pageW, toolW, zoomW := float32(190), float32(30), float32(146)
	if touch {
		l.rowH, pageW, toolW, zoomW = 46, 218, 42, 166
	}
	if digits := len(strconv.Itoa(max(0, pageCount))); digits > 4 {
		pageW += float32(digits-4) * 8
	}
	needed := pageW
	if hasTOC {
		needed += 70
	}
	if multiDoc {
		needed += 90
	}
	if l.showThumbs {
		needed += toolW
	}
	if l.showSearch {
		needed += toolW
	}
	if l.showNight {
		needed += 72
	}
	if l.showZoom {
		needed += zoomW
	}
	l.stacked = needed > pageW && paneW < needed
	l.tiny = paneW < pageW
	hasHidden := !l.showThumbs || !l.showSearch || (dark && !l.showNight) || !l.showZoom
	l.showOverflow = hasHidden
	return l
}

func (a *workspace) pdfNavBarLayout(paneW float32, dark bool) pdfNavLayout {
	activeDoc, hasActiveDoc := a.activePDFDocument()
	hasTOC := hasActiveDoc && len(activeDoc.TOC) > 0
	multiDoc := len(a.tree.book.Documents) > 1
	if a.mode == pdfMode {
		return calcFullPDFNavLayout(paneW, a.touchUI(), hasTOC, multiDoc, dark, a.pdfPageCount())
	}
	return calcPDFNavLayout(paneW, a.touchUI(), hasTOC, multiDoc, dark, a.pdfPageCount())
}

func pdfSearchWrapped(paneW float32, touch bool) bool {
	if touch {
		return paneW < 360
	}
	return paneW < 340
}

func pdfSearchHeaderH(paneW float32, touch bool) float32 {
	h := float32(42)
	if touch {
		h = 46
	}
	if pdfSearchWrapped(paneW, touch) {
		h += pdfSearchStepHeight
	}
	return h
}

func (a *workspace) pdfPane(p palette, widthFn, heightFn func() float32) {
	a.ensureReactive()
	bar := ui.NewMemo(func() pdfNavLayout {
		a.trackUI()
		a.trackPDF()
		return a.pdfNavBarLayout(widthFn(), p.dark)
	})
	calcSearchH := func() float32 {
		a.trackPDF()
		if !a.pdf.searchOpen {
			return 0
		}
		h := pdfSearchHeaderH(widthFn(), a.touchUI())
		if len(a.pdf.searchHits) > 0 || a.pdf.searchDone || a.pdf.searchErr != "" {
			if len(a.pdf.searchHits) > 0 {
				hitRowH := float32(32)
				if a.touchUI() {
					hitRowH = 40
				}
				h += min(132, float32(len(a.pdf.searchHits))*hitRowH+8)
				if a.pdf.searchTruncated {
					h += 28
				}
			} else if a.pdf.searchErr != "" {
				h += 36
			} else {
				h += 30
			}
		}
		return h
	}
	thumbRailAllowed := func() bool {
		w := widthFn()
		if a.mode == pdfMode {
			return w >= 300
		}
		return w >= pdfThumbRailMinW
	}
	calcThumbW := func() float32 {
		a.trackPDF()
		a.trackUI()
		if a.pdf.thumbsOpen && thumbRailAllowed() && a.pdfPageCount() > 0 {
			return min(108, widthFn()*.3)
		}
		return 0
	}
	calcSheetW := func() float32 {
		return max(1, widthFn()-calcThumbW())
	}
	calcSheetH := func() float32 {
		return max(1, heightFn()-bar.Get().height()-calcSearchH())
	}

	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.shell)).Children(func() {
		navBar := a.pdfNavigation(p, bar, widthFn)
		ui.Show(func() bool {
			a.trackPDF()
			return a.pdf.searchOpen
		}, func() {
			a.pdfSearchPanel(p, widthFn)
		})
		ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Show(func() bool { return calcThumbW() > 0 }, func() {
				a.pdfThumbRail(p, calcThumbW, calcSheetH)
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill)).Children(func() {
				type sheetState struct {
					doc         string
					page        int
					side        int
					light       *ui.Bitmap
					night       *ui.Bitmap
					ready       bool
					hasErr      bool
					nightReady  bool
					shownDoc    string
					shownPage   int
					shownLight  bool
					nightMode   bool
					excerptLock bool
				}
				var curPage renderedPDFPage
				var curReady bool
				var curRef pageRef
				excerptLockMemo := ui.NewMemo(func() bool {
					a.trackInk()
					a.trackPDF()
					a.trackUI()
					return (a.drawing.tool == excerptTool || a.touchFingerDrawActive() || a.drawing.gestureLockHold) && !a.splitDragging && !a.marginDragging
				})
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
						doc:         ref.document,
						page:        ref.page,
						side:        pg.side,
						light:       pg.light,
						night:       pg.night,
						ready:       rdy,
						hasErr:      pg.err != nil,
						nightReady:  pg.night != nil,
						shownDoc:    shown.ref.document,
						shownPage:   shown.ref.page,
						shownLight:  shown.page.light != nil,
						nightMode:   dark,
						excerptLock: excerptLockMemo.Get(),
					}
				})
				ui.Dynamic(func() {
					st := sheetKey.Get()
					ref, page, ready := curRef, curPage, curReady
					if ready && page.err == nil {
						a.pdfSheet(p, calcSheetW, calcSheetH, ref, page, false, st.excerptLock)
						return
					}
					shown := &a.pdf.displayed
					if !ready && shown.ref.document == ref.document && shown.page.light != nil {
						a.pdfSheet(p, calcSheetW, calcSheetH, shown.ref, shown.page, true, false)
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
									_, renderSide := a.pdfResolution(ref, calcSheetW(), calcSheetH())
									delete(a.pdf.cache, ref)
									a.cancelPDFForeground()
									_ = a.loadPDFPage(ref, pdfVisible, p.dark && a.settings.PDFNight, renderSide)
									a.notifyPDF()
								})
							})
						} else {
							ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Spinner().Style(s.Width(18), s.Height(18), s.TextColor(p.quiet))
								ui.Text("正在加载 PDF…").Style(s.TextColor(p.quiet), s.FontSize(13))
							})
						}
					})
				})
				showPDFDockMemo := ui.NewMemo(func() bool {
					a.trackUI()
					return a.mode == pdfMode || (a.mode == splitMode && a.settings.LayoutMode() == notebook.LayoutOutline)
				})
				ui.Show(func() bool { return showPDFDockMemo.Get() }, func() {
					a.inkDock(p, pdfMode, calcSheetW)
				})
			})
		})
		ui.Show(func() bool {
			a.trackPDF()
			a.trackUI()
			return a.pdf.thumbsOpen && !thumbRailAllowed() && a.pdfPageCount() > 0
		}, func() {
			a.pdfThumbOverlay(p, navBar, widthFn, calcSheetH)
		})
	})
}

func (a *workspace) pdfNavigation(p palette, barMemo *ui.Memo[pdfNavLayout], widthFn func() float32) ui.Element {
	touch := a.touchUI()
	tocRowH := float32(30)
	if touch {
		tocRowH = 38
	}
	getCount := func() int {
		a.trackPDF()
		return a.pdfPageCount()
	}
	type tocNavKey struct {
		hasTOC     bool
		showTOC    bool
		compactTOC bool
		compact    bool
		tiny       bool
		doc        string
		page       int
	}
	tocKey := ui.NewMemo(func() tocNavKey {
		a.trackUI()
		a.trackPDF()
		activeDoc, hasDoc := a.activePDFDocument()
		layout := barMemo.Get()
		return tocNavKey{
			hasTOC:     hasDoc && len(activeDoc.TOC) > 0,
			showTOC:    layout.showTOC,
			compactTOC: layout.compactTOC,
			compact:    layout.compact,
			tiny:       layout.tiny,
			doc:        a.pdf.document,
			page:       a.pdf.page,
		}
	})
	docsKey := ui.NewMemo(func() struct {
		count   int
		doc     string
		showDoc bool
		compact bool
		stacked bool
		fullPDF bool
	} {
		a.trackUI()
		a.trackPDF()
		layout := barMemo.Get()
		return struct {
			count   int
			doc     string
			showDoc bool
			compact bool
			stacked bool
			fullPDF bool
		}{len(a.tree.book.Documents), a.pdf.document, layout.showDoc, layout.compact, layout.stacked, a.mode == pdfMode}
	})
	type navRightKey struct {
		page       int
		count      int
		thumbsOpen bool
		searchOpen bool
		hasDoc     bool
		hasTOC     bool
		multiDoc   bool
		pdfNight   bool
		editing    bool
		layout     pdfNavLayout
	}
	rightKey := ui.NewMemo(func() navRightKey {
		a.trackUI()
		a.trackPDF()
		activeDoc, hasActiveDoc := a.activePDFDocument()
		return navRightKey{
			page:       a.pdf.page,
			count:      a.pdfPageCount(),
			thumbsOpen: a.pdf.thumbsOpen,
			searchOpen: a.pdf.searchOpen,
			hasDoc:     a.pdf.document != "",
			hasTOC:     hasActiveDoc && len(activeDoc.TOC) > 0,
			multiDoc:   len(a.tree.book.Documents) > 1,
			pdfNight:   a.settings.PDFNight,
			editing:    a.editing(),
			layout:     barMemo.Get(),
		}
	})
	type navRowStruct struct {
		rowH       float32
		stacked    bool
		tiny       bool
		compact    bool
		zoomRowTwo bool
	}
	rowStructMemo := ui.NewMemo(func() navRowStruct {
		l := barMemo.Get()
		return navRowStruct{
			rowH:       l.rowH,
			stacked:    l.stacked,
			tiny:       l.tiny,
			compact:    l.compact,
			zoomRowTwo: l.stacked && l.showZoom,
		}
	})

	navHost := ui.Column().Key("pdf-nav-bar").Label("PDF 导航栏").Style(
		s.Width(s.Fill), s.NoShrink(true), s.Background(p.surface),
	)

	documents := func() {
		ui.Dynamic(func() {
			k := tocKey.Get()
			if !k.hasTOC {
				return
			}
			activeDoc, _ := a.activePDFDocument()
			tocAnchor := navHost
			if k.showTOC {
				btnH, navBtnSz, _, _, _, _, _ := pdfNavSizing(touch, k.compact, k.tiny)
				tocSizeAttr := s.Of(s.Height(btnH), s.Padding(0, 10, 0, 10), s.Gap(4))
				if k.compactTOC {
					tocSizeAttr = s.Of(s.Width(navBtnSz), s.Height(navBtnSz), touchHitSlop(touch, navBtnSz, navBtnSz))
				}
				tocBtn := ui.ButtonBase().Key("pdf-toc-btn").Style(
					tocSizeAttr, s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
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
				).Label("目录").Tooltip("目录").Selected(a.sigPDFTOC.Get).FocusRingColor(p.accent).
					OnClick(func() { a.setPDFTOC(!a.pdfTOCOpen) })
				tocBtn.Children(func() {
					ui.Icon(icOutline).Style(s.Width(15), s.Height(15), s.NoShrink(true))
					if !k.compactTOC {
						ui.Text("目录").Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true))
					}
				})
				tocAnchor = tocBtn
			}
			tocW := min(300, max(172, widthFn()-16))
			ui.PopoverBase(tocAnchor, a.sigPDFTOC, func(panel ui.Element) {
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
					type tocRowItem struct {
						idx   int
						title string
						page  int
						level int
					}
					curPage := k.page + 1
					activeTOCIdx := -1
					tocItems := make([]tocRowItem, len(activeDoc.TOC))
					for idx, entry := range activeDoc.TOC {
						tocItems[idx] = tocRowItem{idx: idx, title: entry.Title, page: entry.Page, level: entry.Level}
						if entry.Page > 0 && entry.Page <= curPage {
							activeTOCIdx = idx
						}
					}
					tocItemsMemo := ui.NewMemoFunc(func() []tocRowItem { return tocItems }, func(x, y []tocRowItem) bool { return len(x) == len(y) })
					tocListH := min(364, max(tocRowH+12, float32(len(tocItems))*(tocRowH+2)+12))
					tocList := ui.List(tocItemsMemo, func(it tocRowItem) int { return it.idx }, func(it tocRowItem, _ ui.ListRow) {
						indent := float32(min(max(0, it.level), 4)) * 14
						active := it.idx == activeTOCIdx
						fg, weight := p.secondary, 500
						if it.level == 0 {
							fg, weight = p.ink, 600
						}
						if it.page <= 0 {
							ui.Row().Key(fmt.Sprintf("toc-head-%d", it.idx)).Style(
								s.Width(s.Fill), s.MinHeight(tocRowH), s.Padding(4, 8, 4, 8+indent), s.Align(s.Center),
							).Children(func() {
								ui.Text(it.title).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.quiet), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							})
							return
						}
						var activeBgAttr s.Attr
						if active {
							activeBgAttr = s.Background(p.tint)
							weight = 600
						}
						ui.ButtonBase().Key(fmt.Sprintf("toc-%d", it.idx)).Style(
							s.Width(s.Fill), s.MinHeight(tocRowH), s.Padding(4, 8, 4, 8+indent), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Radius(6),
							activeBgAttr,
							hoverPressBgAttrs(p, active, fg, p.accent),
						).Label(it.title).Selected(active).FocusRingColor(p.accent).OnClick(func() {
							a.setPDFPage(it.page - 1)
							a.setPDFTOC(false)
						}).Children(func() {
							ui.Text(it.title).Style(s.FontSize(12.5), s.FontWeight(s.Weight(weight)), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
							ui.Textf("P.%d", it.page).Style(s.FontSize(11), s.FontWeight(550), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.NoShrink(true))
						})
					}).RowHeight(tocRowH+2).Overscan(6).RowStyle(s.Padding(0, 6, 2, 6)).Style(s.Width(s.Fill), s.Height(tocListH))
					tocList.Key("pdf-toc-scroll")
					if a.pdf.tocNeedScroll && activeTOCIdx >= 0 {
						a.pdf.tocNeedScroll = false
						idxToScroll := activeTOCIdx
						ui.Current().Post(func() {
							tocList.ScrollTo(idxToScroll, s.Center)
						})
					}
				})
			})
		})
		ui.Dynamic(func() {
			dk := docsKey.Get()
			docs := a.tree.book.Documents
			if dk.showDoc && len(docs) > 1 {
				btnH, _, _, _, _, _, _ := pdfNavSizing(touch, dk.compact, false)
				title := "PDF"
				for _, doc := range docs {
					if doc.ID == a.pdf.document {
						title = doc.Title
					}
				}
				padX, minDocW, maxDocW := float32(6), float32(46), float32(160)
				if !dk.fullPDF {
					minDocW = pdfNavDocMinW(dk.compact)
					if dk.compact {
						padX, maxDocW = 4, 60
					}
				}
				b := ui.ButtonBase().Style(
					s.Height(btnH), s.Padding(0, padX), s.Gap(4), s.Radius(7), s.Align(s.Center), s.MinWidth(minDocW), s.Shrink(1),
					s.Hover(s.Background(p.hover)), s.Pressed(s.Background(p.pressed)), pressPoseAttr(false),
				).Label("切换 PDF").Tooltip(title).FocusRingColor(p.accent)
				b.Children(func() {
					ui.Icon(icWorkspacePDF).Style(s.Width(15), s.Height(15), s.TextColor(p.secondary), s.NoShrink(true))
					ui.Text(title).Style(s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Shrink(1), s.MaxWidth(maxDocW), s.FontSize(12), s.TextColor(p.secondary))
					ui.Icon(icChevronDown).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
				})
				b.PopoverMenuButton(func(m *ui.Menu) {
					m.ItemStyle(s.MinHeight(settingButtonHeight(touch)))
					for _, doc := range docs {
						item := m.Item(doc.Title).ID(doc.ID).Icon(miPDF).Radio(doc.ID == a.pdf.document)
						if doc.ID == a.pdf.document {
							item.IconColor(p.accent)
						}
						item.OnClick(func() {
							a.setPDFDocument(doc.ID)
						})
					}
				})
			} else if !dk.stacked && !dk.compact {
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
			}
		})
	}

	pager := func(rs navRowStruct) {
		_, navBtnSz, inputW, inputH, _, _, inputFont := pdfNavSizing(touch, rs.compact, rs.tiny)
		ui.Dynamic(func() {
			a.trackPDF()
			designToolbarButton(p, icChevronLeft, "上一页", navBtnSz, false, a.pdf.page == 0, func() { a.setPDFPage(a.pdf.page - 1) }).
				Tooltip(a.tooltipFuncWithShortcutID("上一页", scPrevPage)).
				Style(touchHitSlop(touch, navBtnSz, navBtnSz))
		})
		if a.pdf.jumpPageText == "" {
			jump := strconv.Itoa(a.pdf.page + 1)
			a.pdf.jumpPageText = jump
			ui.Current().Post(func() { a.syncPDFJump(jump) })
		}
		inPad := float32(6)
		if rs.compact || rs.tiny {
			inPad = 4
		}
		pageNumber := func() {
			ui.TextInput(a.sigPDFJump).InputMethod(false).OnSubmit(func() {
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
			}).OnFocusLeave(func() {
				raw := a.sigPDFJump.Peek()
				c := getCount()
				if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && c > 0 {
					clamped := max(1, min(c, n))
					if clamped-1 != a.pdf.page {
						a.setPDFPage(clamped - 1)
					} else {
						a.syncPDFJump(strconv.Itoa(clamped))
					}
					return
				}
				a.syncPDFJump(strconv.Itoa(a.pdf.page + 1))
			}).Key("pdf-page-number").Style(
				s.Width(inputW), s.MinWidth(36), s.MinHeight(0), s.NoShrink(true), s.Height(inputH), s.Padding(0, inPad), s.Radius(6), s.FontSize(inputFont),
				errorShakeAttr(func() uint64 { a.trackPDF(); return a.pdfPageShakeRun }),
			).Label("页码")
			ui.Text(func() string {
				return fmt.Sprintf("/ %d", getCount())
			}).Style(s.SingleLine(true), s.FontSize(inputFont), s.TextColor(p.quiet), s.NoShrink(true)).
				ContentTransition(ctNumeric)
		}
		if rs.tiny {
			ui.Column().Style(s.Align(s.Center), s.NoShrink(true)).Children(pageNumber)
		} else {
			pageNumber()
		}
		ui.Dynamic(func() {
			k := rightKey.Get()
			designToolbarButton(p, icChevronRight, "下一页", navBtnSz, false, k.count == 0 || k.page+1 >= k.count, func() { a.setPDFPage(a.pdf.page + 1) }).
				Tooltip(a.tooltipFuncWithShortcutID("下一页", scNextPage)).
				Style(touchHitSlop(touch, navBtnSz, navBtnSz))
		})
	}

	tools := func() {
		ui.Dynamic(func() {
			k := rightKey.Get()
			btnH, navBtnSz, _, _, _, _, _ := pdfNavSizing(touch, k.layout.compact, k.layout.tiny)
			if k.layout.showThumbs {
				designToolbarButton(p, icThumbnails, "缩略图", navBtnSz, k.thumbsOpen, k.editing || k.count == 0, a.togglePDFThumbs).
					Style(touchHitSlop(touch, navBtnSz, navBtnSz))
			}
			if k.layout.showSearch {
				designToolbarButton(p, icPDFSearch, "搜全文", navBtnSz, k.searchOpen, k.editing || !k.hasDoc, a.togglePDFSearch).
					Style(touchHitSlop(touch, navBtnSz, navBtnSz))
			}
			if p.dark && k.layout.showNight {
				pillButton(p, "夜间反色", icContrast, k.pdfNight, k.editing, a.togglePDFNight).Style(s.Height(btnH)).Tooltip("切换深色模式下 PDF 反色显示")
			}
			if k.layout.showZoom {
				if k.layout.stacked {
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
				}
				a.zoomControlWithLabels(p, func() float32 {
					a.trackPDF()
					return max(1, a.pdf.zoom)
				}, "pdf-", " PDF", 100, 400, func() bool {
					a.trackUI()
					a.trackPDF()
					return a.zoomShortcutTarget() == zoomTargetPDF
				}, a.zoomPDF, a.setPDFZoom)
			}
			if k.layout.showOverflow {
				overflowOpen := ui.NewSignal(false)
				btn := ui.ButtonBase().Key("pdf-nav-overflow").Style(
					s.Width(navBtnSz), s.Height(navBtnSz), s.NoShrink(true),
					s.Align(s.Center), s.Justify(s.Center), s.Radius(8),
					s.Dynamic(func() s.Attr {
						if overflowOpen.Get() {
							return s.Of(s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent))
						}
						return s.Of(s.TextColor(p.quiet))
					}),
					s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
					s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
					touchHitSlop(touch, navBtnSz, navBtnSz),
					pressPoseAttr(false),
				).Label("更多 PDF 操作").Tooltip("更多 PDF 操作").Selected(overflowOpen.Get).FocusRingColor(p.accent)
				btn.Children(func() {
					ui.Icon(icMore).Style(s.Width(15), s.Height(15))
				})
				layout := k.layout
				hasTOC := k.hasTOC
				multiDoc := k.multiDoc
				btn.PopoverMenuButton(func(m *ui.Menu) {
					m.MaxWidth(min(240, max(168, widthFn()-16)))
					hasHiddenTOC := hasTOC && !layout.showTOC
					hasHiddenDoc := multiDoc && !layout.showDoc && len(a.tree.book.Documents) > 1
					hasMiddle := (p.dark && !layout.showNight) || !layout.showSearch || !layout.showThumbs || hasHiddenTOC
					if !layout.showZoom {
						pct := fmt.Sprintf("%d%%", int(max(1, a.pdf.zoom)*100+.5))
						m.Item("放大 PDF").ID("pdf-overflow-zoom-in").Trailing(pct).OnClick(func() { a.zoomPDF(1.18) })
						m.Item("缩小 PDF").ID("pdf-overflow-zoom-out").OnClick(func() { a.zoomPDF(1 / 1.18) })
						m.Item("适应页宽").ID("pdf-overflow-zoom-fit").OnClick(func() { a.zoomPDF(0) })
						m.Item("重置为 100%").ID("pdf-overflow-zoom-reset").OnClick(func() { a.zoomPDF(-1) })
						if hasMiddle || hasHiddenDoc {
							m.Separator()
						}
					}
					if p.dark && !layout.showNight {
						m.Item("夜间反色").ID("pdf-overflow-night").Checked(a.settings.PDFNight).Disabled(k.editing).OnClick(a.togglePDFNight)
					}
					if !layout.showSearch {
						m.Item("搜全文").ID("pdf-overflow-search").Checked(a.pdf.searchOpen).Disabled(k.editing || a.pdf.document == "").OnClick(a.togglePDFSearch)
					}
					if !layout.showThumbs {
						m.Item("缩略图").ID("pdf-overflow-thumbs").Checked(a.pdf.thumbsOpen).Disabled(k.editing || a.pdf.document == "" || a.pdfPageCount() == 0).OnClick(a.togglePDFThumbs)
					}
					if hasHiddenTOC {
						m.Item("目录").ID("pdf-overflow-toc").Checked(a.pdfTOCOpen).OnClick(func() { a.setPDFTOC(!a.pdfTOCOpen) })
					}
					if hasHiddenDoc {
						if hasMiddle {
							m.Separator()
						}
						docs := a.tree.book.Documents
						addDocItems := func(target *ui.Menu) {
							for _, doc := range docs {
								item := target.Item(doc.Title).ID("pdf-overflow-doc-" + doc.ID).Icon(miPDF).Radio(doc.ID == a.pdf.document)
								if doc.ID == a.pdf.document {
									item.IconColor(p.accent)
								}
								item.OnClick(func() {
									a.setPDFDocument(doc.ID)
								})
							}
						}
						if len(docs) <= 6 {
							addDocItems(m)
						} else {
							m.Submenu("切换 PDF", addDocItems)
						}
					}
				}, ui.PopoverMenuButtonOptions{
					Placement: ui.Placement{Align: s.End},
					Open:      overflowOpen,
				})
			}
		})
	}

	navHost.Children(func() {
		ui.DynamicOn(rowStructMemo.Get, func(rs navRowStruct) {
			_, _, _, _, padX, gap, _ := pdfNavSizing(touch, rs.compact, rs.tiny)
			row := s.Of(s.Height(rs.rowH), s.Padding(0, padX), s.Gap(gap), s.Align(s.Center), s.NoShrink(true), s.Width(s.Fill), s.Background(p.surface))
			rule := s.Of(s.BorderColor(p.rule), s.BorderWidth(0, 0, 1, 0))
			first := ui.Row().Style(row)
			first.Children(func() {
				documents()
				if rs.stacked {
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
				}
				if !rs.stacked || rs.zoomRowTwo {
					pager(rs)
				}
				if !rs.stacked {
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
					tools()
				} else if !rs.zoomRowTwo {
					tools()
				}
			})
			if !rs.stacked {
				first.Style(rule)
			} else if rs.zoomRowTwo {
				ui.Row().Style(row, rule).Children(tools)
			} else {
				ui.Row().Style(row, rule, s.Justify(s.Center)).Children(func() { pager(rs) })
			}
		})
	})
	return navHost
}

func (a *workspace) pdfSearchPanel(p palette, widthFn func() float32) {
	touch := a.touchUI()
	wrappedMemo := ui.NewMemo(func() bool {
		return pdfSearchWrapped(widthFn(), touch)
	})
	type searchRowKey struct {
		wrapped   bool
		busy      bool
		canStart  bool
		hitCount  int
		hitIdx    int
		truncated bool
	}
	rowKey := ui.NewMemo(func() searchRowKey {
		a.trackPDF()
		return searchRowKey{
			wrapped:   wrappedMemo.Get(),
			busy:      a.pdf.searchBusy,
			canStart:  strings.TrimSpace(a.sigPDFSearch.Get()) != "",
			hitCount:  len(a.pdf.searchHits),
			hitIdx:    a.pdf.searchIndex,
			truncated: a.pdf.searchTruncated,
		}
	})
	type resultsKey struct {
		err       string
		done      bool
		hitCount  int
		truncated bool
		seq       uint64
	}
	resKey := ui.NewMemo(func() resultsKey {
		a.trackPDF()
		return resultsKey{
			err:       a.pdf.searchErr,
			done:      a.pdf.searchDone,
			hitCount:  len(a.pdf.searchHits),
			truncated: a.pdf.searchTruncated,
			seq:       a.pdf.searchSeq,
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

	navBtnSz := float32(24)
	row1H := float32(42)
	inputH := float32(28)
	hitRowH := float32(32)
	if touch {
		row1H, inputH, hitRowH = 46, 30, 40
	}
	cancelSearch := func() {
		a.cancelPDFSearch()
		a.pdf.searchBusy = false
		a.pdf.searchSeq++
		a.notifyPDF()
	}
	ui.Watch(a.sigPDFSearch.Get, func(v, prev string) {
		if strings.TrimSpace(prev) != "" && strings.TrimSpace(v) == "" && (len(a.pdf.searchHits) > 0 || a.pdf.searchDone || a.pdf.searchErr != "" || a.pdf.searchBusy) {
			a.clearPDFSearch()
		}
	})
	var searchInputEl ui.Element
	ui.Effect(func() {
		a.trackPDF()
		if a.pdf.focusSearch {
			a.pdf.focusSearch = false
			ui.Current().Post(func() {
				if searchInputEl.Valid() {
					searchInputEl.Focus()
				}
			})
		}
	})
	steps := func(k searchRowKey) {
		count := fmt.Sprintf("%d/%d", k.hitIdx+1, k.hitCount)
		if k.truncated {
			count += "+"
		}
		ui.Text(count).Style(s.FontSize(11.5), s.TextColor(p.quiet), s.SingleLine(true), s.NoShrink(true)).
			ContentTransition(ctNumeric)
		designToolbarButton(p, icChevronLeft, "上一处", navBtnSz, false, k.hitCount <= 1, func() { a.jumpPDFSearchHit(a.pdf.searchIndex - 1) }).
			Style(touchHitSlop(touch, navBtnSz, navBtnSz))
		designToolbarButton(p, icChevronRight, "下一处", navBtnSz, false, k.hitCount <= 1, func() { a.jumpPDFSearchHit(a.pdf.searchIndex + 1) }).
			Style(touchHitSlop(touch, navBtnSz, navBtnSz))
	}
	searchHL := &ui.TextHighlight{
		Terms: func() []string { return strings.Fields(a.sigPDFSearch.Get()) },
		Color: p.searchHit,
	}

	ui.Column().Key("pdf-search-panel").Style(
		s.Width(s.Fill), s.NoShrink(true),
		s.Background(p.surface), s.BorderColor(p.rule), s.BorderWidth(0, 0, 1, 0),
		trPanelSlideV,
	).Children(func() {
		ui.Row().Style(s.Height(row1H), s.Padding(0, 6), s.Gap(4), s.Align(s.Center), s.Width(s.Fill)).Children(func() {
			ui.TextInput(a.sigPDFSearch).
				Placeholder("搜索 PDF 全文关键词…").
				OnSubmit(func() { a.startPDFSearch() }).
				Ref(&searchInputEl).
				Key("pdf-search-input").
				Style(s.Grow(1), s.MinWidth(48), s.Height(inputH), s.Padding(0, 8), s.Radius(7), s.FontSize(12.5), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink)).
				Label("搜索 PDF 全文")
			ui.Show(func() bool {
				return strings.TrimSpace(a.sigPDFSearch.Get()) != ""
			}, func() {
				designToolbarButton(p, icClose, "清空搜索词", navBtnSz, false, false, func() {
					a.pdf.searchQuery = ""
					a.sigPDFSearch.Set("")
					a.clearPDFSearch()
				}).Style(touchHitSlop(touch, navBtnSz, navBtnSz))
			})
			ui.DynamicOn(rowKey.Get, func(k searchRowKey) {
				if k.wrapped {
					return
				}
				if k.busy {
					ui.Spinner().Label("搜索中…").Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
					ui.Text("搜索中…").Style(s.FontSize(12), s.TextColor(p.quiet))
					pillButton(p, "取消", nil, false, false, cancelSearch).Style(s.Height(24))
				} else {
					pillButton(p, "搜索", icPDFSearch, false, !k.canStart, a.startPDFSearch).Style(s.Height(26))
				}
				if k.hitCount > 0 {
					steps(k)
				}
			})
			designToolbarButton(p, icClose, "关闭全文搜索", navBtnSz, false, false, a.togglePDFSearch).
				Style(touchHitSlop(touch, navBtnSz, navBtnSz))
		})
		ui.DynamicOn(rowKey.Get, func(k searchRowKey) {
			if !k.wrapped {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Height(pdfSearchStepHeight), s.Padding(0, 6), s.Gap(4), s.Align(s.Center)).Children(func() {
				if k.busy {
					ui.Spinner().Label("搜索中…").Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
					ui.Text("搜索中…").Style(s.FontSize(11.5), s.TextColor(p.quiet), s.SingleLine(true))
					pillButton(p, "取消", nil, false, false, cancelSearch).Style(s.Height(22))
				} else {
					designToolbarButton(p, icPDFSearch, "搜索", navBtnSz, false, !k.canStart, a.startPDFSearch).
						Style(touchHitSlop(touch, navBtnSz, navBtnSz))
				}
				ui.Box().Style(s.Grow(1), s.MinWidth(0))
				if k.hitCount > 0 {
					steps(k)
				}
			})
		})
		ui.Dynamic(func() {
			k := resKey.Get()
			if k.err != "" {
				ui.Row().Key("pdf-search-error").Style(
					s.Width(s.Fill), s.Height(36), s.Padding(4, 10, 8, 12), s.Gap(8), s.Align(s.Center),
				).Children(func() {
					ui.Text(k.err).Style(s.FontSize(11.5), s.TextColor(p.danger), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					pillButton(p, "重试", icUpdateRefresh, true, false, a.startPDFSearch).Style(s.Height(24))
				})
			} else if k.done && k.hitCount == 0 {
				ui.Text("未找到匹配内容（纯图片扫描版 PDF 暂不支持全文检索）").
					Style(s.Padding(4, 12, 8), s.FontSize(11.5), s.TextColor(p.quiet))
			} else if k.hitCount > 0 {
				if k.truncated {
					ui.Box().Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 10, 4, 10)).Children(func() {
						ui.Row().Key("pdf-search-truncated").Style(
							s.Width(s.Fill), s.Height(24), s.Padding(0, 8, 0, 8),
							s.Radius(6), s.Align(s.Center),
							s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
						).Children(func() {
							ui.Textf("仅显示前 %d 处匹配，可输入更精确关键词缩小范围", k.hitCount).
								Style(s.FontSize(11), s.TextColor(p.accent), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
						})
					})
				}
				listH := min(132, float32(k.hitCount)*hitRowH+8)
				var hitList *ui.ListElement[pdfHitRow, int]
				hitList = ui.List(hitsMemo, func(h pdfHitRow) int { return h.idx }, func(h pdfHitRow, _ ui.ListRow) {
					activeFn := func() bool { return isActiveHit.Is(h.idx) }
					ui.ButtonBase().Key(fmt.Sprintf("pdf-hit-%d", h.idx)).Style(
						s.Width(s.Fill), s.Height(hitRowH-4), s.Padding(0, 8, 0, 8), s.Radius(6), s.Gap(8), s.Align(s.Center),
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
						ui.Text(h.snippet).HighlightText(searchHL).Style(s.FontSize(11.5), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					})
				}).
					RowHeight(hitRowH).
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
	a.pdfThumbList(p, "pdf-thumb-rail", railWFn, railHFn, true, func(pageIdx int) {
		a.setPDFPage(pageIdx)
	})
}

func (a *workspace) pdfThumbOverlay(p palette, anchor ui.Element, widthFn, sheetHFn func() float32) {
	overlayW := func() float32 {
		return clamp(widthFn()-16, 124, 168)
	}
	const headerH = float32(34)
	listH := func() float32 {
		return clamp(sheetHFn()-headerH-16, 140, 360)
	}
	ui.AttachTo(anchor, ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4, EdgeMargin: 6}, func(panel ui.Element) {
		panel.Key("pdf-thumb-overlay").Style(
			s.Width(func() s.Length { return s.Px(overlayW()) }),
			s.Radius(10), s.Overflow(s.Clip),
			s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
			s.Shadow(
				s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
				s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -6, Color: p.shadow},
			),
			trPopover,
		).Label("PDF 缩略图浮层").
			OnPressOutside(func() { a.setPDFThumbsOpen(false) }).
			OverlayShortcut(0, ui.KeyEscape, func() { a.setPDFThumbsOpen(false) }).
			OverlayShortcut(0, ui.KeyBack, func() { a.setPDFThumbsOpen(false) })
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			ui.Row().Style(
				s.Width(s.Fill), s.Height(headerH), s.Padding(0, 8, 0, 10), s.Gap(6),
				s.Align(s.Center), s.NoShrink(true),
				s.Background(p.shell), s.BorderColor(p.rule), s.BorderWidth(0, 0, 1, 0),
			).Children(func() {
				ui.Text("缩略图").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary), s.Grow(1), s.SingleLine(true))
				ui.Text(func() string {
					a.trackPDF()
					return fmt.Sprintf("%d 页", a.pdfPageCount())
				}).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.SingleLine(true), s.NoShrink(true))
				designToolbarButton(p, icClose, "关闭缩略图", 24, false, false, func() { a.setPDFThumbsOpen(false) })
			})
			a.pdfThumbList(p, "pdf-thumb-overlay-list", overlayW, listH, false, func(pageIdx int) {
				a.setPDFPage(pageIdx)
				a.setPDFThumbsOpen(false)
			})
		})
	})
}

func (a *workspace) pdfThumbList(p palette, key string, listWFn, listHFn func() float32, asRail bool, onSelect func(pageIdx int)) {
	const (
		itemH   = float32(132)
		itemGap = float32(6)
		stride  = itemH + itemGap
	)
	ts := ensurePDFScroll(&a.pdf.thumbScroll)
	if a.pdf.thumbNeedScroll {
		a.pdf.thumbNeedScroll = false
		targetPage := a.pdf.page
		ui.Current().Post(func() {
			railH := listHFn()
			targetY := max(0, float32(targetPage)*stride-(railH-itemH)/2)
			ts.ScrollTo(0, targetY)
		})
	}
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
		count := a.pdfPageCount()
		railH := listHFn()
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
	var railChrome s.Attr
	if asRail {
		railChrome = s.Of(s.Background(p.surface), s.BorderColor(p.rule), s.BorderWidth(0, 1, 0, 0), trPanelSlideH)
	} else {
		railChrome = s.Background(p.elevated)
	}
	listLabel := "PDF 缩略图侧栏"
	if !asRail {
		listLabel = "PDF 缩略图列表"
	}
	ui.ScrollView().Key(key).Style(
		s.Width(func() s.Length { return s.Px(listWFn()) }),
		s.Height(func() s.Length { return s.Px(listHFn()) }),
		s.NoShrink(true),
		s.Padding(6, 6), s.Gap(itemGap),
		railChrome,
	).TrackScroll(ts).Label(listLabel).Children(func() {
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
				thumbPaper := p.mediaPaper
				if k.dark {
					thumbPaper = p.pdfNightPaper
				}
				ui.ButtonBase().Key(fmt.Sprintf("thumb-%d", pageIdx)).Style(
					s.Width(s.Fill), s.Height(itemH), s.NoShrink(true), s.Padding(4), s.Radius(8),
					s.BorderWidth(1.5),
					hoverPressSurfaceAttrs(p, active, p.canvas, p.rule, p.selectedBg, p.accent),
				).Label(fmt.Sprintf("第 %d 页", pageIdx+1)).OnClick(func() { onSelect(pageIdx) }).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(3)).Children(func() {
						ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Radius(5), s.Overflow(s.Clip), s.Background(thumbPaper), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							if ready && thumb.err == nil && thumb.light != nil {
								img := thumb.light
								if k.dark && thumb.night != nil {
									img = thumb.night
								}
								ui.Image(img).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
							} else if ready && thumb.err != nil {
								ui.Icon(icAlert).Style(s.Width(18), s.Height(18), s.TextColor(p.danger))
							} else {
								ui.Spinner().Style(s.Width(16), s.Height(16), s.TextColor(p.quiet))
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

func (a *workspace) pdfSheet(p palette, widthFn, heightFn func() float32, ref pageRef, page renderedPDFPage, pending, excerptLock bool) {
	c := ui.Current()
	d := &a.pdf
	d.now = c.Now()
	image := page.light
	paper, marginPaper := p.mediaPaper, p.pdfMargin
	if p.dark && a.settings.PDFNight && page.night != nil {
		image = page.night
		paper, marginPaper = p.pdfNightPaper, p.elevated
		if !pending && page.raster != nil && !page.nightReleased && a.window() != nil {
			if cur, ok := d.cache[ref]; ok && cur.night == page.night {
				cur.nightReleased = true
				d.cache[ref] = cur
			}
			if d.displayed.ref == ref && d.displayed.page.night == page.night {
				d.displayed.page.nightReleased = true
			}
			pageCopy := page
			c.Post(func() { releasePDFNightPixels(pageCopy) })
		}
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
	// The page's scroll padding belongs inside the viewport. It must not push
	// the floating pen controls below the pane when navigation takes two rows.
	ui.Box().Key("pdf-sheet-host").Style(
		s.Grow(1), s.MinHeight(0), s.MaxHeight(func() s.Length { return s.Px(heightFn()) }),
		s.Width(s.Fill), s.Overflow(s.Clip),
	).Children(func() {
		sv := ui.ScrollView().Style(
			s.Overflow(s.ScrollBoth), s.Width(s.Fill), s.Height(s.Fill),
			s.Dynamic(func() s.Attr {
				a.trackInk()
				_, _, _, _, _, _, _, hPad := geom()
				bPad := float32(28)
				if a.mode == pdfMode || (a.mode == splitMode && a.settings.LayoutMode() == notebook.LayoutOutline) {
					bPad = a.dockBottomReserve()
				} else if a.touchUI() {
					bPad = 56
				}
				return s.Padding(pad, hPad, bPad)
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
						canTapMask := a.drawing.tool == panTool || (ev.Pointer == ui.PointerTouch && a.drawing.tool != excerptTool && !a.touchFingerDrawActive())
						if ev.Button == 0 && canTapMask && a.reciteMode && a.toggleMaskAt(ref.document, ref.page, ui.Rect{W: pw, H: ph}, ev.X, ev.Y) {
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
				if excerptLock {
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
					if aw >= 56 && !pageHasMarginInk(a.drawing.strokes(key)) {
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
						s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorResizeEW),
						s.Left(func() s.Length {
							_, _, _, _, pw, _, aw, _ := geom()
							return s.Px(min(pw-marginGripW/2, max(0, pw+aw-2-marginGripW)))
						}),
					).Label("拖动调整留白宽度").Tooltip("拖动调整留白宽度").Role(ui.RoleSeparator).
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
		pdfHintKey := ui.NewMemo(func() struct {
			showHint   bool
			stylusDraw bool
		} {
			a.trackUI()
			a.trackPDF()
			if pending || a.mode == pdfMode || (a.mode == splitMode && a.settings.LayoutMode() == notebook.LayoutOutline) {
				return struct {
					showHint   bool
					stylusDraw bool
				}{}
			}
			w := widthFn()
			showHint := w > 235 && a.touchUI()
			return struct {
				showHint   bool
				stylusDraw bool
			}{showHint: showHint, stylusDraw: showHint && a.stylusDrawsOnPDF()}
		})
		ui.Dynamic(func() {
			hk := pdfHintKey.Get()
			if hk.showHint {
				hint := "手指导航 · 触控笔书写"
				if !hk.stylusDraw {
					hint = "手指导航 · 触控笔选择"
				}
				ui.Row().Style(s.Position(s.Absolute), s.Bottom(16), s.Left(16), s.Height(26), s.Padding(0, 10, 0, 10), s.Align(s.Center), s.Radius(13), s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.rule)).IgnoreInput(true).Children(func() {
					ui.Text(hint).Style(s.FontSize(11), s.TextColor(p.quiet), s.SingleLine(true))
				})
			}
		})
		if !pending {
			ui.Dynamic(func() {
				a.trackPDF()
				a.trackInk()
				if d.marginOpen || !pageHasMarginInk(a.drawing.strokes(key)) {
					return
				}
				hintH := float32(26)
				if a.touchUI() {
					hintH = 34
				}
				ui.ButtonBase().Key("pdf-margin-hint").Style(
					s.Position(s.Absolute), s.Top(10), s.Left(14), s.ZIndex(3),
					s.Height(hintH), s.Padding(0, 10), s.Gap(5), s.Radius(99), s.Align(s.Center),
					s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.tintBorder),
					s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.shadowSoft}),
					s.Hover(s.Background(p.tint)),
					s.Pressed(s.Background(p.pressed)),
					trFloatingBarStatic,
				).Label("含留白批注 · 展开").Tooltip("当前页在留白区有批注，点击展开").FocusRingColor(p.accent).
					OnClick(a.togglePDFMargin).Children(func() {
					ui.Icon(icMargin).Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
					ui.Text("含留白批注 · 展开").Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.accent), s.SingleLine(true))
				})
			})
		}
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

func (a *workspace) pdfHighlights(paint *ui.Painter, p palette, original ui.Rect, ref pageRef, key string) {
	amber := p.reciteMask
	if a.reciteMode {
		pageNo := ref.page + 1
		for _, n := range a.tree.book.Notes {
			if !a.noteMatchesPDFDoc(n, ref.document) {
				continue
			}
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
				prog, active := a.maskFades.progress(maskKey, paint.Now(), animFade.Duration, paint.Preferences().ReduceMotion)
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
