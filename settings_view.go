package main

import (
	"fmt"
	"maps"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

func (a *workspace) saveSettings(next notebook.Settings) bool {
	if a.store != nil {
		if err := a.store.SaveSettings(next); err != nil {
			a.showError(err)
			a.notify()
			return false
		}
	}
	appearanceChanged := a.settings.Appearance != next.Appearance
	shortcutsChanged := a.settings.WheelPanMod != next.WheelPanMod ||
		a.settings.WheelZoomMod != next.WheelZoomMod ||
		!maps.Equal(a.settings.Shortcuts, next.Shortcuts)
	a.settings = next
	if shortcutsChanged {
		a.shortcutRev++
	}
	if appearanceChanged {
		syncAppTheme(next.Appearance)
		if win := a.window(); win != nil {
			_ = win.SetBackgroundColor(windowBackgroundForAppearance(next.Appearance))
		}
	}
	a.notify()
	return true
}

func (a *workspace) toggleSidebar() {
	if a.sidebarHiddenForSplit {
		a.sidebarHiddenForSplit = false
		a.recenter = true
		a.notify()
		return
	}
	next := a.settings
	next.SidebarCollapsed = !next.SidebarCollapsed
	if a.saveSettings(next) {
		a.recenter = true
		a.notify()
	}
}

func (a *workspace) openPreferences() {
	if !a.lastViewWide && a.page == libraryScreen {
		a.page = browse
	}
	a.settingsStorageHandled = a.settingsStorageReq
	a.preferencesOpen = true
	if a.settingsScroll != nil {
		a.settingsScroll.ScrollTo(0, 0)
	}
	a.loadWebDAVDraft()
	a.refreshStorageBytes()
	a.notify()
}

func (a *workspace) openPreferencesAtStorage() {
	if !a.lastViewWide && a.page == libraryScreen {
		a.page = browse
	}
	a.preferencesOpen = true
	a.settingsStorageReq++
	a.loadWebDAVDraft()
	a.refreshStorageBytes()
	a.notify()
}

func (a *workspace) openPreferencesAtUpdate() {
	if !a.lastViewWide && a.page == libraryScreen {
		a.page = browse
	}
	a.settingsStorageHandled = a.settingsStorageReq
	a.preferencesOpen = true
	if a.settingsScroll != nil {
		a.settingsScroll.ScrollTo(0, math.MaxFloat32)
	}
	a.loadWebDAVDraft()
	a.refreshStorageBytes()
	a.notify()
}

func (a *workspace) refreshStorageBytes() {
	if win := a.window(); win != nil && a.store != nil {
		go func() {
			size := a.store.StorageBytes()
			a.updateUI(func() { a.storageBytes = size })
		}()
	}
}

func designToolbarButton(p palette, icon *ui.SVG, label string, size float32, framed, disabled bool, action func()) ui.Element {
	var baseSurface style.Attr
	fg := p.quiet
	if framed {
		baseSurface = style.Of(
			style.Background(p.elevated),
			style.BorderWidth(1), style.BorderColor(p.border),
			style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft}),
		)
		fg = p.secondary
	}
	b := ui.ButtonBase().Style(
		style.Width(size), style.Height(size),
		style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center), style.Radius(8),
		style.TextColor(fg),
		baseSurface,
		style.Hover(style.Background(p.hover), style.TextColor(p.ink)),
		style.Pressed(style.Background(p.pressed), style.TextColor(p.ink)),
		style.Disabled(style.TextColor(p.quiet.Alpha(.4))),
		touchHitSlop(isMobilePlatform(), size, size),
		pressPoseAttr(disabled),
	).Label(label).Tooltip(label).Disabled(disabled).FocusRingColor(p.accent).OnClick(action)
	b.Children(func() {
		ui.Icon(icon).Style(style.Width(15), style.Height(15))
	})
	return b
}

func (a *workspace) transferButton(p palette) {
	sz := float32(28)
	if a.touchUI() {
		sz = 34
	}
	disabled := func() bool {
		a.trackUI()
		return a.editing() || a.busy
	}
	b := ui.ButtonBase().Label("导入 / 导出").Tooltip("导入或导出").Style(
		style.Width(sz), style.Height(sz),
		style.Align(style.Center), style.Justify(style.Center), style.Radius(7), style.NoShrink(true),
		style.TextColor(p.quiet),
		style.Hover(style.Background(p.hover), style.TextColor(p.ink)),
		style.Pressed(style.Background(p.pressed), style.TextColor(p.ink)),
		style.Disabled(style.TextColor(p.quiet.Alpha(.4))),
		touchHitSlop(a.touchUI(), sz, sz),
		pressPoseAttr(false),
	).Disabled(disabled).FocusRingColor(p.accent)
	b.Children(func() {
		ui.Icon(icTransfer).Style(style.Width(15), style.Height(15))
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		canExport := a.bookID != "" && len(a.tree.book.Notes) > 0
		m.ItemStyle(style.MinHeight(settingButtonHeight(a.touchUI())))
		m.Item("导入笔记或 PDF…").Icon(miImport).OnClick(func() {
			a.chooseImport()
			a.notify()
		})
		m.Item("导出 Markdown（.zip）…").Icon(miExport).Disabled(!canExport).OnClick(func() {
			a.exportMarkdown()
			a.notify()
		})
	})
}

type segment[T comparable] struct {
	title string
	value T
	icon  *ui.SVG
}

type segmentLayout struct {
	labelPrefix string
	stackIcons  bool
}

func segmentsSized[T comparable](p palette, touch bool, options []segment[T], selected T, change func(T)) {
	segmentsWithLayout(p, touch, segmentLayout{}, options, selected, change)
}

func segmentsWithLayout[T comparable](p palette, touch bool, layout segmentLayout, options []segment[T], selected T, change func(T)) {
	outerH, btnH, padX, outerR, btnR, fontSize := float32(31), float32(24), float32(10), float32(8), float32(5), float32(12)
	if touch {
		outerH, btnH, padX, outerR, btnR, fontSize = 36, 28, 12, 9, 6, 12.5
	}
	direction, iconGap := style.Direction(style.Horizontal), style.Margin(0, 4, 0, 0)
	if layout.stackIcons {
		direction, iconGap = style.Direction(style.Vertical), style.Margin(0, 0, 2, 0)
		outerH, btnH, padX, fontSize = 48, 40, 5, 11.5
	}
	labelPrefix := layout.labelPrefix
	var kb strings.Builder
	kb.WriteString(labelPrefix)
	for i, opt := range options {
		if i > 0 || labelPrefix != "" {
			kb.WriteByte('|')
		}
		kb.WriteString(opt.title)
	}
	groupKey := kb.String()
	pillTr := trSegmentPill(groupKey)
	var extraText style.Attr
	if touch {
		extraText = style.FontWeight(550)
	}
	selIdx := slices.IndexFunc(options, func(o segment[T]) bool { return o.value == selected })
	if selIdx < 0 {
		selIdx = 0
	}
	selSig := ui.NewSignal(selIdx)
	ui.Watch(selSig.Get, func(idx, _ int) {
		if idx >= 0 && idx < len(options) && options[idx].value != selected {
			change(options[idx].value)
		}
	})
	seg := ui.SegmentedBase(selSig)
	if labelPrefix != "" {
		seg.Group.Label(strings.TrimSuffix(strings.TrimSpace(labelPrefix), "："))
	}
	seg.Group.Style(
		style.Direction(style.Horizontal), style.Height(outerH), style.NoShrink(true),
		style.Padding(3), style.Gap(2), style.Radius(outerR),
		style.Align(style.Center), style.Background(p.inputBg), style.BorderWidth(1), style.BorderColor(p.rule),
	).Children(func() {
		for _, opt := range options {
			active := opt.value == selected
			padding := padX
			if opt.icon != nil && !layout.stackIcons {
				padding = 8
			}
			fg := p.quiet
			var hoverAttr, pressAttr style.Attr
			if active {
				fg = p.ink
			} else {
				hoverAttr = style.Hover(style.Background(p.hover))
				pressAttr = style.Pressed(style.Background(p.pressed), style.TextColor(p.ink))
			}
			a11yLabel := opt.title
			if labelPrefix != "" {
				a11yLabel = labelPrefix + opt.title
			}
			seg.Segment().Key(opt.title).Style(
				direction, style.Height(btnH), style.Padding(0, padding), style.Radius(btnR),
				style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
				style.TextColor(fg), hoverAttr, pressAttr,
				style.Checked(style.Background(style.Color{}), style.TextColor(p.ink)),
				pressPoseAttr(false),
			).Label(a11yLabel).FocusRingColor(p.accent).Children(func() {
				if active {
					ui.Box().Key("seg-pill-"+groupKey).Style(
						style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill),
						style.Radius(btnR), style.Background(p.elevated), style.BorderWidth(1), style.BorderColor(p.border),
						style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft}),
						pillTr,
					).IgnoreInput(true)
				}
				if opt.icon != nil {
					iconColor := fg
					if active {
						iconColor = p.accent
					}
					ui.Icon(opt.icon).Style(style.Width(16), style.Height(16), iconGap, style.TextColor(iconColor), style.NoShrink(true))
				}
				ui.Text(opt.title).Style(style.FontSize(fontSize), style.SingleLine(true), extraText)
			})
		}
	})
}

func settingSwitch(p palette, label string, active func() bool, change func()) {
	on := ui.NewSignal(ui.Untrack(active))
	ui.Watch(active, func(v, _ bool) {
		if on.Peek() != v {
			on.Set(v)
		}
	})
	ui.Watch(on.Get, func(v, _ bool) {
		if v != ui.Untrack(active) {
			change()
			if actual := ui.Untrack(active); on.Peek() != actual {
				on.Set(actual)
			}
		}
	})
	mobile.Switch(on, label).FocusRingColor(p.accent)
}

func settingGroup(p palette, icon *ui.SVG, title string, content func()) ui.Element {
	return ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(7)).Children(func() {
		sectionLabel(p, icon, title).Style(style.Padding(0, 4))
		ui.Column().Style(style.Width(style.Fill), style.Radius(12), style.Overflow(style.Clip), style.Background(p.canvas), style.BorderWidth(1), style.BorderColor(p.rule)).Children(content)
	})
}

func settingRowWithHint(p palette, compact bool, title string, hintBlock func(), control func()) {
	if compact {
		ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(12, 16), style.Gap(8)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				ui.Text(title).Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.ink), style.SingleLine(true))
				hintBlock()
			})
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(control)
		})
		return
	}
	ui.Row().Style(style.MinHeight(57), style.Width(style.Fill), style.NoShrink(true), style.Padding(8, 16), style.Gap(12), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(title).Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.ink), style.SingleLine(true), style.Ellipsis("…"))
			hintBlock()
		})
		control()
	})
}

func settingRow(p palette, compact bool, title, hint string, control func()) {
	settingRowWithHint(p, compact, title, func() {
		var lhAttr style.Attr
		if !compact {
			lhAttr = style.LineHeight(1.4)
		}
		ui.Text(hint).Style(style.FontSize(11.5), style.TextColor(p.quiet), lhAttr)
	}, control)
}

func settingButtonHeight(touch bool) float32 {
	if touch {
		return 36
	}
	return 30
}

func settingButtonWithHeight(p palette, h float32, title string, icon *ui.SVG, danger, disabled bool, action func()) ui.Element {
	fg, bg, border := p.ink, p.elevated, p.border
	hoverAttr := style.Hover(style.Background(p.hover))
	pressAttr := style.Pressed(style.Background(p.pressed))
	if danger {
		fg, bg, border = p.danger, p.dangerWash, p.danger.Alpha(.35)
		hoverAttr = style.Attr{}
		pressAttr = style.Pressed(style.Background(p.danger.Alpha(.18)))
	}
	padX := float32(10)
	if h >= 36 {
		padX = 12
	}
	button := ui.ButtonBase().Style(
		style.Height(h), style.Padding(0, padX, 0, padX), style.Gap(6),
		style.Align(style.Center), style.Justify(style.Center), style.Radius(8), style.NoShrink(true),
		style.Background(bg), style.BorderWidth(1), style.BorderColor(border),
		style.Shadow(style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft}),
		style.TextColor(fg),
		hoverAttr, pressAttr, style.Disabled(style.TextColor(p.quiet)),
		pressPoseAttr(disabled),
	).Label(title).Disabled(disabled).FocusRingColor(p.accent).OnClick(action)
	button.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(13), style.Height(13))
		}
		ui.Text(title).Style(style.FontSize(12), style.SingleLine(true))
	})
	return button
}

func (a *workspace) settingButton(p palette, title string, icon *ui.SVG, danger, disabled bool, action func()) ui.Element {
	return settingButtonWithHeight(p, settingButtonHeight(a.touchUI()), title, icon, danger, disabled, action)
}

func (a *workspace) settingPrimaryButton(p palette, title string, icon *ui.SVG, disabled bool, action func()) ui.Element {
	h := settingButtonHeight(a.touchUI())
	padX := float32(11)
	if h >= 36 {
		padX = 13
	}
	return accentButton(p, h, padX, 12, 13, title, icon, disabled, action)
}

func (a *workspace) settingsCard(p palette, width, height float32) {
	cardW, cardH := modalDimensions(width, height, 24, 0, 640, 24, 0, 746)
	if cardW < 1 || cardH < 1 {
		return
	}
	closeCard := func() {
		a.preferencesOpen = false
		a.notify()
	}
	ui.ButtonBase().Key("settings-scrim").Style(
		style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0),
		style.ZIndex(20), style.Background(p.scrim), trScrim,
	).Label("关闭设置").OnClick(closeCard)
	ui.Column().Key("settings-card").Style(
		style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0),
		style.Margin(style.AutoMargin), style.Width(cardW), style.Height(cardH), style.ZIndex(21),
		style.Radius(16), style.Overflow(style.Clip),
		style.Background(p.surface), style.BorderWidth(1), style.BorderColor(p.border),
		style.Shadow(style.BoxShadow{X: 0, Y: 24, Blur: 60, Spread: -14, Color: p.modalShadow}),
		trModalCard,
	).Children(func() {
		a.settingsContent(p, cardW, closeCard, false)
	})
}

func (a *workspace) settingsSheet(p palette, width float32, closeCard func()) {
	ui.Column().Key("settings-sheet").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).
		OverlayShortcut(0, ui.KeyBack, closeCard).
		Children(func() {
			a.settingsContent(p, width, closeCard, true)
		})
}

func (a *workspace) settingsContent(p palette, cardW float32, closeCard func(), inSheet bool) {
	headerH := float32(52)
	bodyPadV, bodyPadH := float32(18), float32(24)
	footerPadH := float32(24)
	if inSheet {
		headerH = 48
		if cardW < 540 {
			bodyPadV, bodyPadH = 14, 16
			footerPadH = 16
		}
	}
	ui.Row().Style(style.Height(headerH), style.NoShrink(true), style.Width(style.Fill), style.Padding(0, 14, 0, 20), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Icon(icSettings).Style(style.Width(15), style.Height(15), style.TextColor(p.secondary))
		ui.Text("设置").Style(style.Grow(1), style.FontSize(15), style.FontWeight(700), style.TextColor(p.ink))
		designToolbarButton(p, icClose, "关闭设置", 30, false, false, closeCard).
			Style(touchHitSlop(inSheet || a.touchUI(), 30, 30))
	})
	horizontalRule(p)
	ui.ScrollView().Key("settings-body").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(bodyPadV, bodyPadH), style.Gap(16)).TrackScroll(a.settingsScroll).
		Children(func() {
			compact := cardW < 540
			a.displaySettings(p, compact)
			if a.touchUI() {
				a.stylusSettings(p, compact)
			} else {
				a.shortcutSettings(p, compact)
			}
			a.storageSettings(p, compact)
			a.webdavSettings(p, compact)
			ui.Show(func() bool {
				a.trackUI()
				return a.bookID != ""
			}, func() {
				a.bookSettings(p, compact)
			})
			a.aboutSettings(p, compact)
		})
	horizontalRule(p)
	ui.Row().Style(style.Height(40), style.NoShrink(true), style.Width(style.Fill), style.Padding(0, footerPadH, 0, footerPadH), style.Align(style.Center), style.Background(p.canvas)).Children(func() {
		ui.Textf("Folio v%s · 所有笔记仅保存在本地", currentAppVersion()).Style(style.FontSize(11.5), style.TextColor(p.quiet), style.Grow(1))
		closeHint := "Esc 关闭"
		if inSheet {
			switch {
			case runtime.GOOS == "android":
				closeHint = "下拉或返回键关闭"
			case a.touchUI():
				closeHint = "下拉或点空白关闭"
			default:
				closeHint = "下拉或 Esc 关闭"
			}
		} else if a.touchUI() {
			if runtime.GOOS == "android" {
				closeHint = "返回键关闭"
			} else {
				closeHint = "点击空白处关闭"
			}
		}
		ui.Text(closeHint).Style(style.FontSize(11.5), style.TextColor(p.quiet))
	})
}

func (a *workspace) displaySettings(p palette, compact bool) {
	touch := a.touchUI()
	settingGroup(p, icContrast, "外观与显示", func() {
		settingRow(p, compact, "外观主题", "切换浅色、深色或跟随系统", func() {
			ui.Dynamic(func() {
				a.trackUI()
				segmentsSized(p, touch, []segment[string]{
					{"浅色", "light", icSun}, {"深色", "dark", icMoon}, {"跟随系统", "", icDisplay},
				}, a.settings.Appearance, func(value string) {
					next := a.settings
					next.Appearance = value
					a.saveSettings(next)
					a.notifyAll()
				})
			})
		})
	})
}

func (a *workspace) shortcutSettings(p palette, compact bool) {
	touch := a.touchUI()
	expanded := ui.NewSignal(false)
	btnH := settingButtonHeight(touch)
	renderRecorderRow := func(spec shortcutSpec) {
		horizontalRule(p)
		id := spec.ID
		label := spec.Label
		settingRow(p, compact, label, spec.Hint, func() {
			if sig := a.sigShortcuts[id]; sig != nil {
				ui.Box().Style(style.Width(176), style.Height(btnH), style.NoShrink(true)).Children(func() {
					c := ui.Current()
					rec := ui.ShortcutRecorder(sig).
						Label(label + " 快捷键").
						Validate(func(ks ui.KeyShortcut) error {
							if conflict := a.shortcutConflict(id, ks); conflict != "" {
								return fmt.Errorf("与「%s」冲突", conflict)
							}
							return nil
						})
					c.Post(func() {
						if rec.Valid() {
							rec.Placeholder("点击录制")
						}
					})
					rec.Key("sc-"+id).Style(style.Width(style.Fill), style.Height(style.Fill))
					ui.Show(func() bool {
						ks := sig.Get()
						return !rec.Recording() && !ks.IsZero() && ks.String() == ""
					}, func() {
						ui.Row().Style(
							style.Position(style.Absolute), style.Left(0), style.Right(0), style.Top(0), style.Bottom(0),
							style.Padding(0, 26), style.Align(style.Center), style.Justify(style.Center),
						).IgnoreInput(true).Children(func() {
							ui.Text(func() string {
								return shortcutDisplayText(sig.Get())
							}).Style(style.FontSize(13), style.TextColor(p.ink), style.SingleLine(true))
						})
					})
				})
			}
		})
	}
	settingGroup(p, icShortcut, "快捷键与手势", func() {
		var co *ui.CollapsibleParts
		ui.Row().Style(style.MinHeight(57), style.Width(style.Fill), style.NoShrink(true), style.Padding(8, 16), style.Gap(10), style.Align(style.Center)).Children(func() {
			co = ui.CollapsibleBase(expanded)
			co.Trigger.Key("shortcuts-toggle").Style(
				style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Gap(8),
				style.Padding(4, 6), style.Radius(8),
				style.Hover(style.Background(p.hover)),
				pressPoseAttr(false),
			).Label("展开或折叠快捷键设置").FocusRingColor(p.accent).Children(func() {
				ui.Icon(icChevronRight).Style(
					style.Width(12), style.Height(12), style.TextColor(p.secondary), style.NoShrink(true),
					chevronPoseAttr(expanded.Get),
				)
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text("滚轮手势与键盘快捷键").Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.ink), style.SingleLine(true))
					ui.Text(func() string {
						a.trackUI()
						return a.shortcutSummary()
					}).Style(style.FontSize(11.5), style.TextColor(p.quiet), style.SingleLine(true), style.Ellipsis("…"))
				})
			})
			ui.Dynamic(func() {
				a.trackUI()
				settingButtonWithHeight(p, 24, "恢复默认", nil, false, !a.hasCustomShortcuts(), func() {
					a.resetAllShortcuts()
				})
			})
		})
		co.Panel(func(panel ui.Element) {
			panel.Style(style.Width(style.Fill), trPanelSlideV)
			horizontalRule(p)
			settingRow(p, compact, "横向移动画布 / 窗口", "按住修饰键配合鼠标滚轮上下滚动，左右平移画布或放大的 PDF", func() {
				ui.Dynamic(func() {
					a.trackUI()
					segmentsWithLayout(p, touch, segmentLayout{labelPrefix: "横向移动："}, []segment[string]{
						{wheelModLabel(wheelModShift), wheelModShift, nil},
						{wheelModLabel(wheelModAlt), wheelModAlt, nil},
						{wheelModLabel(wheelModCtrl), wheelModCtrl, nil},
						{"关闭", wheelModOff, nil},
					}, a.wheelPanMod(), func(value string) {
						a.setWheelPanMod(value)
					})
				})
			})
			horizontalRule(p)
			settingRow(p, compact, "缩放画布 / PDF", "按住修饰键配合鼠标滚轮上下滚动，以指针位置为中心缩放", func() {
				ui.Dynamic(func() {
					a.trackUI()
					segmentsWithLayout(p, touch, segmentLayout{labelPrefix: "缩放："}, []segment[string]{
						{wheelModLabel(wheelModCtrl), wheelModCtrl, nil},
						{wheelModLabel(wheelModAlt), wheelModAlt, nil},
						{wheelModLabel(wheelModShift), wheelModShift, nil},
						{"关闭", wheelModOff, nil},
					}, a.wheelZoomMod(), func(value string) {
						a.setWheelZoomMod(value)
					})
				})
			})
			horizontalRule(p)
			settingRow(p, compact, "PDF 上一页 / 下一页", "分屏或 PDF 模式下翻页（PageUp / PageDown 无需修饰键）", func() {
				ui.Dynamic(func() {
					a.trackUI()
					cur := a.pdfPagePreset()
					opts := []segment[string]{
						{pdfPagePresetLabel(pdfPagePresetDefault), pdfPagePresetDefault, nil},
						{pdfPagePresetLabel(pdfPagePresetAltArrows), pdfPagePresetAltArrows, nil},
						{pdfPagePresetLabel(pdfPagePresetOff), pdfPagePresetOff, nil},
					}
					if cur == "" {
						opts = append(opts, segment[string]{"自定义", "", nil})
					}
					segmentsWithLayout(p, touch, segmentLayout{labelPrefix: "PDF 翻页："}, opts, cur, func(value string) {
						if value != "" {
							a.setPDFPagePreset(value)
						}
					})
				})
			})
			ui.Show(func() bool {
				a.trackUI()
				return a.pdfPagePreset() == ""
			}, func() {
				for _, id := range []string{scPrevPage, scNextPage} {
					if spec, ok := shortcutSpecOf(id); ok {
						renderRecorderRow(spec)
					}
				}
			})
			for _, spec := range shortcutCatalog {
				if spec.ID == scPrevPage || spec.ID == scNextPage {
					continue
				}
				renderRecorderRow(spec)
			}
		})
	})
}

func (a *workspace) stylusSettings(p palette, compact bool) {
	settingGroup(p, icEdit, "触控笔与平板", func() {
		settingRow(p, compact, "触控笔提笔即写", "开启时笔尖落在画布或 PDF 直接书写；关闭时笔尖优先点击卡片与按钮", func() {
			settingSwitch(p, "切换触控笔提笔即写", func() bool {
				a.trackUI()
				return !a.settings.PenTapToSelect
			}, func() {
				next := a.settings
				next.PenTapToSelect = !next.PenTapToSelect
				if a.saveSettings(next) {
					a.drawing.penBrowseMode = false
				}
				a.notifyAll()
			})
		})
	})
}

func (a *workspace) storageSettings(p palette, compact bool) {
	group := settingGroup(p, icStorage, "存储与数据", func() {
		ui.Dynamic(func() {
			a.trackUI()
			count := 0
			for _, book := range a.books {
				count += len(book.Notes)
			}
			usage := fmt.Sprintf("%d 本笔记本 · %d 条笔记", len(a.books), count)
			if a.storageBytes > 0 {
				usage += " · 已占用 " + formatByteSize(a.storageBytes)
			}
			settingRow(p, compact, "整库备份与恢复", usage+" · 打包全部笔记本、手写批注、PDF 与设置；恢复将覆盖本地数据", func() {
				ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
					a.settingButton(p, "导出整库备份", icSettingExport, false, a.busy, func() {
						a.exportBackup()
						a.notify()
					})
					a.settingButton(p, "从备份恢复", icSettingImport, true, a.busy, func() {
						a.restoreBackup()
						a.notify()
					})
				})
			})
		})
	})
	ui.Watch(func() int {
		a.trackUI()
		return a.settingsStorageReq
	}, func(req, _ int) {
		if req > a.settingsStorageHandled && group.Valid() {
			a.settingsStorageHandled = req
			group.ScrollIntoView(ui.ScrollIntoViewOptions{Align: style.Start, NearestContainer: true})
		}
	})
}

func (a *workspace) webdavSettings(p palette, compact bool) {
	settingGroup(p, icCloud, "云端同步（WebDAV）", func() {
		settingRow(p, compact, "服务器地址", "例如 https://dav.jianguoyun.com/dav/", func() {
			ui.TextInput(a.sigWebDAVURL).InputMethod(false).
				Placeholder("https://dav.example.com/dav/").Key("webdav-url").
				Style(style.Width(240), style.Height(settingButtonHeight(a.touchUI())), style.Padding(0, 10, 0, 10), style.Radius(8), style.FontSize(12), style.Background(p.inputBg), style.BorderWidth(1), style.BorderColor(p.border), style.TextColor(p.ink)).
				Label("WebDAV 服务器地址")
		})
		horizontalRule(p)
		settingRow(p, compact, "账户名", "用于基础身份认证的用户名或邮箱", func() {
			ui.TextInput(a.sigWebDAVUser).InputMethod(false).
				Placeholder("用户名").Key("webdav-user").
				Style(style.Width(240), style.Height(settingButtonHeight(a.touchUI())), style.Padding(0, 10, 0, 10), style.Radius(8), style.FontSize(12), style.Background(p.inputBg), style.BorderWidth(1), style.BorderColor(p.border), style.TextColor(p.ink)).
				Label("WebDAV 用户名")
		})
		horizontalRule(p)
		settingRow(p, compact, "应用密码", "密码加密保存在系统凭据库，不会明文写入设置文件", func() {
			ui.TextInput(a.sigWebDAVPass).Password(true).InputMethod(false).
				Placeholder("应用授权密码").Key("webdav-password").
				Style(style.Width(240), style.Height(settingButtonHeight(a.touchUI())), style.Padding(0, 10, 0, 10), style.Radius(8), style.FontSize(12), style.Background(p.inputBg), style.BorderWidth(1), style.BorderColor(p.border), style.TextColor(p.ink)).
				Label("WebDAV 密码")
		})
		horizontalRule(p)
		ui.Dynamic(func() {
			a.trackUI()
			statusText := "将笔记本、手写批注与 PDF 同步至兼容 WebDAV 的网盘（如坚果云、Nextcloud）"
			if a.webdavStatus != "" {
				statusText = a.webdavStatus
			} else if a.settings.WebDAVLastSyncUnix > 0 {
				statusText = "上次同步：" + formatSyncTime(a.settings.WebDAVLastSyncUnix)
			}
			settingRowWithHint(p, compact, "连接与同步", func() {
				statusEl := func() {
					var extra style.Attr
					if !compact {
						extra = style.Of(extra, style.LineHeight(1.4))
					}
					if a.webdavBusy {
						extra = style.Of(extra, style.Grow(1), style.MinWidth(0))
					}
					ui.Text(statusText).Style(style.FontSize(11.5), style.TextColor(p.quiet), extra).ContentTransition(ctText)
				}
				if a.webdavBusy {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Spinner().Style(style.Width(13), style.Height(13), style.TextColor(p.accent))
						statusEl()
					})
				} else {
					statusEl()
				}
				if a.webdavSessionNotice != "" {
					ui.Text(a.webdavSessionNotice).Style(style.FontSize(11), style.TextColor(p.danger), style.LineHeight(1.35))
				}
			}, func() {
				ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
					a.settingButton(p, "测试连接", icLink, false, a.webdavBusy || a.busy, func() {
						a.testWebDAVConnection()
						a.notify()
					})
					a.settingPrimaryButton(p, "立即同步", icUpdateRefresh, a.webdavBusy || a.busy, func() {
						a.syncWebDAV()
						a.notify()
					})
				})
			})
		})
	})
}

func formatSyncTime(unixSec int64) string {
	if unixSec <= 0 {
		return "尚未同步"
	}
	return time.Unix(unixSec, 0).Format("2006-01-02 15:04")
}

func (a *workspace) bookSettings(p palette, compact bool) {
	settingGroup(p, icBook, "笔记本管理", func() {
		bookTitle := func() string {
			a.trackUI()
			if a.tree.book.Title != "" {
				return a.tree.book.Title
			}
			return "未选择笔记本"
		}
		settingRowWithHint(p, compact, "删除当前笔记本", func() {
			var lhAttr style.Attr
			if !compact {
				lhAttr = style.LineHeight(1.4)
			}
			ui.Text(bookTitle).Style(style.FontSize(11.5), style.TextColor(p.quiet), lhAttr)
		}, func() {
			a.settingButton(p, "删除笔记本", icSettingDelete, true, false, func() {
				a.confirmDeleteBook()
				a.notify()
			}).Disabled(func() bool {
				a.trackUI()
				return a.busy || a.bookID == ""
			})
		})
	})
}

func (a *workspace) renameBook(title string) {
	bookID := a.bookID
	a.work(func() func() {
		book, err := a.store.RenameBook(bookID, title)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.replaceBook(book)
			a.showMessage("已重命名笔记本", false)
		}
	})
}

func (a *workspace) aboutSettings(p palette, compact bool) {
	curVer := currentAppVersion()
	type aboutControlsKey struct {
		phase      updatePhase
		hasInfo    bool
		canInstall bool
		pending    string
		releaseURL string
	}
	ctrlKey := ui.NewMemo(func() aboutControlsKey {
		a.trackUI()
		st := a.updateSnapshot()
		rel := folioReleasesURL
		var canInstall bool
		var pending string
		if st.info != nil {
			if s := strings.TrimSpace(st.info.ReleaseURL); s != "" {
				rel = s
			}
			canInstall = st.info.canDirectInstall()
			pending = st.info.PendingPath
		}
		return aboutControlsKey{
			phase:      st.phase,
			hasInfo:    st.info != nil,
			canInstall: canInstall,
			pending:    pending,
			releaseURL: rel,
		}
	})
	isDownloading := ui.NewMemo(func() bool {
		a.trackUI()
		return a.updateSnapshot().phase == updateDownloading
	})
	notesMemo := ui.NewMemo(func() string {
		a.trackUI()
		st := a.updateSnapshot()
		if st.info == nil {
			return ""
		}
		switch st.phase {
		case updateAvailable, updateRelaunchRequired, updatePermissionRequired, updateDeferredForeground:
			return formatReleaseNotesPreview(st.info.Notes)
		default:
			return ""
		}
	})

	controlsRow := func(children func()) {
		attrs := []style.Attr{style.Gap(8), style.Align(style.Center)}
		if compact {
			attrs = append(attrs, style.Width(style.Fill), style.Wrap(true))
		} else {
			attrs = append(attrs, style.NoShrink(true))
		}
		ui.Row().Style(attrs...).Children(children)
	}

	controls := func() {
		ui.Dynamic(func() {
			k := ctrlKey.Get()
			releaseURL := k.releaseURL
			switch k.phase {
			case updateChecking:
				a.settingButton(p, "检查更新", icUpdateRefresh, false, true, nil)
			case updateDownloading:
				controlsRow(func() {
					a.settingButton(p, "下载中…", icImport, false, true, nil)
					a.settingButton(p, "取消", icClose, false, false, a.cancelUpdateDownload)
				})
			case updateAvailable:
				controlsRow(func() {
					if k.canInstall {
						label := "下载更新"
						if k.pending != "" {
							label = "立即安装"
						}
						a.settingPrimaryButton(p, label, icImport, false, a.installUpdate)
						a.settingButton(p, "前往发布页", icExternalLink, false, false, func() {
							a.openExternalURL(releaseURL)
						})
					} else {
						a.settingPrimaryButton(p, "前往发布页", icExternalLink, false, func() {
							a.openExternalURL(releaseURL)
						})
						a.settingButton(p, "重新检查", icUpdateRefresh, false, false, a.checkForUpdates)
					}
				})
			case updateRelaunchRequired:
				a.settingPrimaryButton(p, "立即重启", icUpdateRefresh, false, a.relaunchApp)
			case updatePermissionRequired:
				controlsRow(func() {
					a.settingPrimaryButton(p, "立即安装", icImport, false, a.installUpdate)
					a.settingButton(p, "前往发布页", icExternalLink, false, false, func() {
						a.openExternalURL(releaseURL)
					})
				})
			case updateDeferredForeground:
				controlsRow(func() {
					if k.canInstall {
						a.settingPrimaryButton(p, "立即安装", icImport, false, a.installUpdate)
					}
					a.settingButton(p, "重新检查", icUpdateRefresh, false, false, a.checkForUpdates)
				})
			case updateInstallerLaunched:
				controlsRow(func() {
					if k.canInstall {
						a.settingButton(p, "立即安装", icImport, false, false, a.installUpdate)
					}
					a.settingButton(p, "重新检查", icUpdateRefresh, false, false, a.checkForUpdates)
				})
			case updateError:
				if k.hasInfo {
					controlsRow(func() {
						if k.canInstall {
							retryLabel := "重试下载"
							if k.pending != "" {
								retryLabel = "重试安装"
							}
							a.settingPrimaryButton(p, retryLabel, icImport, false, a.installUpdate)
						} else {
							a.settingPrimaryButton(p, "重新检查", icUpdateRefresh, false, a.checkForUpdates)
						}
						a.settingButton(p, "前往发布页", icExternalLink, false, false, func() {
							a.openExternalURL(releaseURL)
						})
					})
				} else {
					a.settingButton(p, "检查更新", icUpdateRefresh, false, false, a.checkForUpdates)
				}
			default:
				a.settingButton(p, "检查更新", icUpdateRefresh, false, false, a.checkForUpdates)
			}
		})
	}

	settingGroup(p, icInfo, "关于 Folio", func() {
		ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(12, 16), style.Gap(10)).Children(func() {
			titleBlock := func(col ui.Element) {
				col.Style(style.Gap(3)).Children(func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Text("版本与更新").Style(style.FontSize(13), style.FontWeight(550), style.TextColor(p.ink), style.SingleLine(true))
						badgePill(p, "v"+curVer)
						ui.Show(func() bool {
							a.trackUI()
							ph := a.updateSnapshot().phase
							return ph == updateChecking || ph == updateDownloading
						}, func() {
							ui.Spinner().Style(style.Width(13), style.Height(13), style.TextColor(p.accent))
						})
					})
					ui.Dynamic(func() {
						dl := isDownloading.Get()
						hintEl := ui.Text(func() string {
							a.trackUI()
							hint, _ := updateStatusPresentation(p, a.updateSnapshot(), curVer)
							return hint
						}).Style(
							style.FontSize(11.5),
							style.LineHeight(1.45),
							style.TextColor(func() style.Color {
								a.trackUI()
								_, hintColor := updateStatusPresentation(p, a.updateSnapshot(), curVer)
								return hintColor
							}),
						)
						if dl {
							hintEl.ContentTransition(ctNumeric(false))
						} else {
							hintEl.ContentTransition(ctText)
						}
					})
				})
			}
			if compact {
				titleBlock(ui.Column().Style(style.Width(style.Fill)))
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center)).Children(controls)
			} else {
				ui.Row().Style(style.Width(style.Fill), style.Gap(12), style.Align(style.Center)).Children(func() {
					titleBlock(ui.Column().Style(style.Grow(1), style.MinWidth(0)))
					controls()
				})
			}
			ui.Show(func() bool {
				a.trackUI()
				st := a.updateSnapshot()
				return st.phase == updateDownloading && st.total > 0
			}, func() {
				bar := ui.Box().Key("about-dl-bar").Style(
					style.Width(style.Fill),
					style.Height(4),
					style.Radius(99),
					style.Overflow(style.Clip),
					style.Background(p.inputBg),
					trPanelSlideV,
				)
				pct := ui.AnimateTo(func() float32 {
					a.trackUI()
					st := a.updateSnapshot()
					if st.total <= 0 {
						return 0
					}
					return clamp(float32(st.downloaded)/float32(st.total), 0, 1) * 100
				}, animControl)
				bar.Children(func() {
					ui.Box().Style(
						style.Height(style.Fill),
						style.Radius(99),
						style.Background(p.accent),
						style.Dynamic(func() style.Attr {
							return style.Width(style.Percent(clamp(pct.Get(), 0, 100)))
						}),
					)
				})
			})
			ui.Show(func() bool {
				return notesMemo.Get() != ""
			}, func() {
				ui.Column().Key("about-release-notes").Style(
					style.Width(style.Fill),
					style.Padding(8, 10),
					style.Radius(8),
					style.Background(p.inputBg),
					style.BorderWidth(1),
					style.BorderColor(p.rule),
					trPanelSlideV,
				).Children(func() {
					ui.Text(notesMemo).Style(style.Width(style.Fill), style.FontSize(11.5), style.LineHeight(1.45), style.TextColor(p.secondary))
				})
			})
		})
		horizontalRule(p)
		settingRow(p, compact, "开源仓库", "github.com/dongyu-will/folio", func() {
			a.settingButton(p, "打开 GitHub", icExternalLink, false, false, func() {
				a.openExternalURL(folioRepoURL)
			})
		})
	})
}

func (a *workspace) openExternalURL(rawURL string) {
	c := a.uiCtx
	if c == nil {
		c = ui.Current()
	}
	target := strings.TrimSpace(rawURL)
	if target == "" || !ui.SafeToOpen(target) {
		a.showMessage("无效的外部链接地址", true)
		a.notify()
		return
	}
	c.OpenURLThen(target, func(err error) {
		if err != nil {
			a.showMessage("无法打开外部链接，请检查默认浏览器设置", true)
			a.notify()
		}
	})
}

func updateStatusPresentation(p palette, st updateUIState, curVer string) (string, style.Color) {
	switch st.phase {
	case updateChecking:
		return "正在检查更新…", p.quiet
	case updateUpToDate:
		return "已是最新版本", p.quiet
	case updateNoRelease:
		return "暂未发现可用更新", p.quiet
	case updateAvailable:
		if st.info != nil && st.info.PendingPath != "" {
			if st.info.Version != "" {
				return fmt.Sprintf("新版本 v%s 已下载完成，点击即可安装", st.info.Version), p.accent
			}
			return "更新安装包已下载完成，点击即可安装", p.accent
		}
		if st.info != nil && st.info.Version != "" {
			if st.info.APKSize > 0 {
				return fmt.Sprintf("发现新版本 v%s（%s）", st.info.Version, formatByteSize(st.info.APKSize)), p.accent
			}
			return fmt.Sprintf("发现新版本 v%s", st.info.Version), p.accent
		}
		return "发现新版本", p.accent
	case updateDownloading:
		return formatUpdateProgress(st.downloaded, st.total), p.accent
	case updateRelaunchRequired:
		return "更新已就绪，重启后生效", p.accent
	case updatePermissionRequired:
		return "请在系统设置中允许 Folio 安装未知来源应用，授权后再次点击「立即安装」", p.secondary
	case updateDeferredForeground:
		return "下载已完成，返回应用将自动打开安装器", p.accent
	case updateInstallerLaunched:
		return "已打开系统安装器，请按提示完成更新", p.accent
	case updateError:
		if st.errText != "" {
			return st.errText, p.danger
		}
		return "检查更新失败，请稍后重试", p.danger
	default:
		return "已开启自动检查更新", p.quiet
	}
}

func formatUpdateProgress(downloaded, total int64) string {
	if total > 0 {
		pct := int(min(100, max(0, downloaded*100/total)))
		return fmt.Sprintf("正在下载更新… %d%%", pct)
	}
	if downloaded <= 0 {
		return "正在下载更新…"
	}
	switch {
	case downloaded >= 1<<20:
		return fmt.Sprintf("正在下载更新… %.1f MB", float64(downloaded)/(1<<20))
	case downloaded >= 1<<10:
		return fmt.Sprintf("正在下载更新… %.0f KB", float64(downloaded)/(1<<10))
	default:
		return fmt.Sprintf("正在下载更新… %d B", downloaded)
	}
}

func formatReleaseNotesPreview(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	const (
		maxLines = 4
		maxRunes = 220
	)
	var out []string
	truncated := false
	for _, ln := range lines {
		s := cleanReleaseNoteLine(ln)
		if s == "" {
			continue
		}
		if len(out) >= maxLines {
			truncated = true
			break
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return ""
	}
	joined := strings.Join(out, "\n")
	runes := []rune(joined)
	if len(runes) > maxRunes {
		return strings.TrimRight(string(runes[:maxRunes]), " \t\n") + "…"
	}
	if truncated && !strings.HasSuffix(joined, "…") {
		joined += "…"
	}
	return joined
}

func cleanReleaseNoteLine(ln string) string {
	s := strings.TrimSpace(ln)
	if s == "" || strings.HasPrefix(s, "```") {
		return ""
	}
	if strings.HasPrefix(s, "|") && strings.HasSuffix(s, "|") {
		return ""
	}
	if strings.Contains(s, "|") && strings.Trim(s, "|-: ") == "" {
		return ""
	}
	if len(s) >= 3 && (strings.Trim(s, "- ") == "" || strings.Trim(s, "* ") == "" || strings.Trim(s, "_ ") == "") {
		return ""
	}
	for strings.HasPrefix(s, "#") {
		s = strings.TrimLeft(s, "#")
		s = strings.TrimSpace(s)
	}
	for strings.HasPrefix(s, ">") {
		s = strings.TrimPrefix(s, ">")
		s = strings.TrimSpace(s)
	}
	bullet := false
	for _, prefix := range []string{"- ", "* ", "+ "} {
		if strings.HasPrefix(s, prefix) {
			bullet = true
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
			break
		}
	}
	s = stripMarkdownLinks(s)
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return ""
	}
	if bullet {
		return "• " + s
	}
	return s
}

func stripMarkdownLinks(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '[' {
			closeBracket := strings.IndexByte(s[i+1:], ']')
			if closeBracket >= 0 {
				mid := i + 1 + closeBracket
				if mid+1 < len(s) && s[mid+1] == '(' {
					closeParen := strings.IndexByte(s[mid+2:], ')')
					if closeParen >= 0 {
						b.WriteString(s[i+1 : mid])
						i = mid + 2 + closeParen + 1
						continue
					}
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}
