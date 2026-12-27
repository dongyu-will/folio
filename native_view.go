package main

import (
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
	"math"
	"runtime"
	"strings"
	"time"
)

func (a *workspace) view() {
	a.ensureReactive()
	c := ui.Current()

	ui.Watch(a.sigBookChoice.Get, func(choice, _ string) {
		if choice != "" && choice != a.bookID && !a.editing() {
			a.setLibrary(notebook.Library{Books: a.books}, choice)
		}
	})
	ui.Watch(func() bool {
		a.trackUI()
		return a.preview == "" && a.figraPreview == ""
	}, func(empty, _ bool) {
		if empty {
			a.media.original = mediaOriginal{}
		}
	})

	applyFolioPalette := func(th *ui.Theme, p palette) {
		th.Background = p.shell
		th.Surface = p.surface
		th.SurfaceHover = p.hover
		th.SurfacePressed = p.pressed
		th.Border = p.border
		th.Text = p.ink
		th.TextMuted = p.quiet
		th.Accent = p.accent
		th.AccentText = p.onAccent
		th.TooltipDelay = 350 * time.Millisecond
	}
	lightTh := *ui.LightTheme()
	applyFolioPalette(&lightTh, light)
	darkTh := *ui.DarkTheme()
	applyFolioPalette(&darkTh, dark)

	applyTheme := func(appearance string, prefs ui.Preferences) {
		lt := lightTh.WithPreferences(prefs)
		dt := darkTh.WithPreferences(prefs)
		switch appearance {
		case "light":
			c.SetTheme(lt)
		case "dark":
			c.SetTheme(dt)
		default:
			c.SetThemes(lt, dt)
		}
	}
	c.Post(func() {
		applyTheme(a.settings.Appearance, c.Preferences())
	})
	c.SetTooltipStyle(s.Of(s.Radius(8), s.Padding(5, 9), s.FontSize(11.5)))
	vibrant := c.Vibrancy()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Attr{}
	}))

	darkMemo := ui.NewMemo(func() bool {
		a.trackUI()
		switch a.settings.Appearance {
		case "light":
			return false
		case "dark":
			return true
		default:
			return c.Theme().Dark
		}
	})
	type themeSpec struct {
		appearance string
		prefs      ui.Preferences
	}
	ui.Watch(func() themeSpec {
		a.trackUI()
		return themeSpec{
			appearance: a.settings.Appearance,
			prefs:      c.Preferences(),
		}
	}, func(sp, _ themeSpec) {
		applyTheme(sp.appearance, sp.prefs)
	})

	fileDragOver := ui.NewSignal(false)
	rootBox := ui.Box().Style(
		s.Width(s.Fill),
		s.Height(s.Fill),
		s.Background(func() s.Color {
			if vibrant.Get() {
				return s.Transparent
			}
			if darkMemo.Get() {
				return dark.shell
			}
			return light.shell
		}),
	).Draw(func(paint *ui.Painter, _ ui.Rect) {
		if scale := paint.Scale(); scale != a.pdfDensity {
			a.pdfDensity = scale
			if a.mode != canvasMode {
				c.Post(func() { a.notifyPDF() })
			}
		}
	})
	if !isMobilePlatform() {
		rootBox.OnFileDragHover(func(over bool) {
			fileDragOver.Set(over)
		})
	}
	rootBox.Children(func() {
		a.disablePenZones()

		getMetrics := func() (w, h, width, height float32, wide, side bool) {
			sz := c.Size().Get()
			in := c.SafeArea().Get()
			w, h = sz.Width, sz.Height
			width = w - in.Left - in.Right
			height = h - in.Top - in.Bottom
			wide = width >= 700
			side = wide && !a.settings.SidebarCollapsed && !a.sidebarHiddenForSplit
			return
		}

		ui.Effect(func() {
			a.trackUI()
			sz := c.Size().Get()
			if sz.Width > 0 && sz.Height > 0 {
				a.markAndroidFramePainted()
			}
		})

		type shortcutKey struct {
			preview      bool
			figraPreview bool
			prefs        bool
			paletteOpen  bool
			editing      bool
			pdfTOC       bool
			pdfSearch    bool
			page         screen
			hasLasso     bool
			drawActive   bool
			cardMenu     bool
			hasBook      bool
			hasDoc       bool
			wide         bool
			mode         workspaceMode
			layout       string
			shortcutRev  uint64
		}
		scKey := ui.NewMemo(func() shortcutKey {
			a.trackUI()
			a.trackInk()
			a.trackPDF()
			_, _, _, _, wide, _ := getMetrics()
			return shortcutKey{
				preview:      a.preview != "",
				figraPreview: a.figraPreview != "",
				prefs:        a.preferencesOpen,
				paletteOpen:  a.commandPaletteOpen,
				editing:      a.editing(),
				pdfTOC:       a.pdfTOCOpen,
				pdfSearch:    a.pdf.searchOpen && a.mode != canvasMode,
				page:         a.page,
				hasLasso:     len(a.drawing.selected) > 0 || len(a.drawing.lasso) > 0,
				drawActive:   a.drawing.tool != panTool,
				cardMenu:     a.cardMenuOpen,
				hasBook:      a.bookID != "",
				hasDoc:       a.pdf.document != "",
				wide:         wide,
				mode:         a.mode,
				layout:       a.settings.LayoutMode(),
				shortcutRev:  a.shortcutRev,
			}
		})
		ui.Dynamic(func() {
			k := scKey.Get()
			bindShortcut := func(ks ui.KeyShortcut, fn func()) {
				if ks.Key != 0 {
					ui.Shortcut(ks.Mods, ks.Key, fn)
				}
			}
			switch {
			case k.preview:
				closePreview := func() {
					a.preview = ""
					a.previewZoom = previewZoomMin
					a.previewDir = 0
					a.notify()
				}
				zoomPreview := func(factor float32) {
					if factor <= 0 {
						a.previewZoom = previewZoomMin
					} else {
						a.previewZoom = clamp(max(previewZoomMin, a.previewZoom)*factor, previewZoomMin, 16)
					}
					a.notify()
				}
				ui.Shortcut(0, ui.KeyBack, closePreview)
				ui.Shortcut(0, ui.KeyEscape, closePreview)
				ui.Shortcut(0, ui.KeyLeft, func() { a.stepPreviewImage(-1); a.notify() })
				ui.Shortcut(0, ui.KeyRight, func() { a.stepPreviewImage(1); a.notify() })
				ui.Shortcut(0, ui.KeyEqual, func() { zoomPreview(1.25) })
				ui.Shortcut(ui.Shift, ui.KeyEqual, func() { zoomPreview(1.25) })
				ui.Shortcut(0, ui.KeyMinus, func() { zoomPreview(1 / 1.25) })
				ui.Shortcut(0, ui.Key0, func() { zoomPreview(0) })
			case k.figraPreview:
				ui.Shortcut(0, ui.KeyBack, a.closeFigraPreview)
				ui.Shortcut(0, ui.KeyEscape, a.closeFigraPreview)
			case k.prefs:
				closeSettings := func() {
					a.preferencesOpen = false
					a.notify()
				}
				ui.Shortcut(0, ui.KeyBack, closeSettings)
				ui.Shortcut(0, ui.KeyEscape, closeSettings)
			case k.editing:
				ui.Shortcut(0, ui.KeyBack, a.handleEditEscape)
				ui.Shortcut(0, ui.KeyEscape, a.handleEditEscape)
				ui.Shortcut(ui.Cmd, ui.KeyS, func() {
					if (a.editMode == editNote || a.editMode == editNewChild) && !a.busy {
						a.saveEditor()
						a.notify()
					}
				})
			case k.paletteOpen:
				closePalette := func() {
					a.commandPaletteOpen = false
					a.notify()
				}
				ui.Shortcut(0, ui.KeyBack, closePalette)
				ui.Shortcut(0, ui.KeyEscape, closePalette)
			case k.pdfTOC:
				closeTOC := func() { a.setPDFTOC(false); a.notifyPDF() }
				ui.Shortcut(0, ui.KeyBack, closeTOC)
				ui.Shortcut(0, ui.KeyEscape, closeTOC)
			case k.pdfSearch:
				closeSearch := func() { a.togglePDFSearch() }
				ui.Shortcut(0, ui.KeyBack, closeSearch)
				ui.Shortcut(0, ui.KeyEscape, closeSearch)
			case k.page != browse:
				back := func() {
					a.page = browse
					a.notify()
				}
				ui.Shortcut(0, ui.KeyBack, back)
				ui.Shortcut(0, ui.KeyEscape, back)
			case k.hasLasso:
				clearLasso := func() { a.drawing.lasso, a.drawing.selected = nil, nil; a.notifyInk() }
				ui.Shortcut(0, ui.KeyBack, clearLasso)
				ui.Shortcut(0, ui.KeyEscape, clearLasso)
			case k.drawActive:
				exitDraw := func() {
					a.drawing.tool, a.drawing.toolPrefs, a.drawing.penBrowseMode = panTool, false, true
					a.notifyInk()
				}
				ui.Shortcut(0, ui.KeyBack, exitDraw)
				ui.Shortcut(0, ui.KeyEscape, exitDraw)
			case k.cardMenu:
				dismiss := func() { a.cardMenuOpen = false; a.notify() }
				ui.Shortcut(0, ui.KeyBack, dismiss)
				ui.Shortcut(0, ui.KeyEscape, dismiss)
			}
			if !k.preview && !k.figraPreview && !k.prefs && !k.editing && !k.paletteOpen {
				bindShortcut(a.shortcutFor(scCommandPalette), a.openCommandPalette)
				bindShortcut(a.shortcutFor(scOpenSettings), a.openPreferences)
			}
			if k.hasBook && !k.preview && !k.figraPreview && !k.prefs && !k.editing && !k.paletteOpen {
				bindShortcut(a.shortcutFor(scNewNote), a.startAddNote)
				bindShortcut(a.shortcutFor(scToggleSidebar), a.toggleSidebar)
				bindShortcut(a.shortcutFor(scSearchNotes), func() {
					if k.mode == pdfMode && a.pdf.document != "" && k.page == browse {
						a.openPDFSearchAndFocus()
						return
					}
					a.focusSidebarSearch(k.wide)
				})
			}
			if k.hasBook && !k.preview && !k.figraPreview && !k.prefs && !k.editing && !k.paletteOpen && k.page == browse {
				bindShortcut(a.shortcutFor(scToggleRecite), a.toggleReciteMode)
			}
			if k.hasBook && !k.preview && !k.figraPreview && !k.prefs && !k.editing && !k.paletteOpen && k.page == browse {
				if k.mode != canvasMode || k.layout != notebook.LayoutOutline {
					bindShortcut(a.shortcutFor(scUndoInk), func() { a.stepDrawing(true); a.notify() })
					bindShortcut(a.shortcutFor(scRedoInk), func() { a.stepDrawing(false); a.notify() })
				}
				if k.mode != canvasMode && !k.pdfTOC {
					bindShortcut(a.shortcutFor(scPrevPage), func() { a.setPDFPage(a.pdf.page - 1) })
					bindShortcut(a.shortcutFor(scNextPage), func() {
						if count := a.pdf.counts[a.pdf.document]; count > 0 && a.pdf.page+1 >= count {
							return
						}
						a.setPDFPage(a.pdf.page + 1)
					})
				}
				switch zoomShortcutTargetFor(k.mode, k.layout, k.hasDoc) {
				case zoomTargetPDF:
					bindShortcut(a.shortcutFor(scZoomIn), func() { a.zoomPDF(1.18) })
					bindShortcut(a.shortcutFor(scZoomOut), func() { a.zoomPDF(1 / 1.18) })
					bindShortcut(a.shortcutFor(scZoomFit), func() { a.zoomPDF(0) })
					bindShortcut(a.shortcutFor(scZoomReset), func() { a.zoomPDF(-1) })
				case zoomTargetCanvas:
					bindShortcut(a.shortcutFor(scZoomIn), func() {
						a.zoomAt(a.scale*1.18, a.canvasWidth/2, a.canvasHeight/2)
					})
					bindShortcut(a.shortcutFor(scZoomOut), func() {
						a.zoomAt(a.scale/1.18, a.canvasWidth/2, a.canvasHeight/2)
					})
					bindShortcut(a.shortcutFor(scZoomFit), func() { a.zoom(0) })
					bindShortcut(a.shortcutFor(scZoomReset), func() {
						a.zoomAt(1, a.canvasWidth/2, a.canvasHeight/2)
					})
				}
			}
		})

		type mainShellKey struct {
			width      float32
			height     float32
			wide       bool
			side       bool
			bookID     string
			dark       bool
			showBanner bool
		}
		shellKey := ui.NewMemo(func() mainShellKey {
			a.trackUI()
			_, _, width, height, wide, side := getMetrics()
			a.lastViewW = width
			a.lastViewWide, a.lastViewSidebar = wide, side
			return mainShellKey{
				width:      width,
				height:     height,
				wide:       wide,
				side:       side,
				bookID:     a.bookID,
				dark:       darkMemo.Get(),
				showBanner: a.showsUpdateBanner(),
			}
		})

		ui.Column().Key("main-shell-col").Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Dynamic(func() {
				k := shellKey.Get()
				p := light
				if k.dark {
					p = dark
				}
				availableH := k.height
				if !k.wide || k.bookID == "" {
					a.mobileHeader(p, k.wide)
					availableH -= 55
				}
				if k.showBanner && a.updateBanner(p) {
					availableH -= a.updateBannerHeight()
				}
				if k.bookID == "" {
					a.emptyState(p, availableH)
					return
				}
				if !k.wide {
					stage := ui.Box().Key("mobile-stage").Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0), s.Overflow(s.Clip))
					prevEdit := a.page == detail && a.editing()
					mobEditKey := ui.NewMemo(func() bool {
						a.trackUI()
						return a.page == detail && a.editing()
					})
					stage.Children(func() {
						ui.Dynamic(func() {
							editing := mobEditKey.Get()
							dir := float32(-1)
							if editing {
								dir = 1
							} else if prevEdit {
								dir = -1
							}
							prevEdit = editing
							stage.ChildExit(childExitSlide(dir)...)
							if editing {
								ui.Box().Key("mob-detail").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), trPageSlide(dir)).Children(func() {
									a.readerPanel(p, k.width, availableH, false, false, nil)
								})
								return
							}
							ui.Box().Key("mob-workspace").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), trPageSlide(dir)).Children(func() {
								surface := ui.Box().Key("main-surface").Style(s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip), s.Background(p.surface))
								surface.Children(func() {
									a.documentWorkspace(p, k.width, max(1, availableH))
								})
							})
						})
					})
					return
				}

				ui.Row().Key("desktop-row").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
					var sideWidth float32
					if k.side {
						sideWidth = 240
						ui.Box().Key("desktop-sidebar").Style(s.NoShrink(true), s.Height(s.Fill), s.ZIndex(2), trPanelSlideH).Children(func() {
							a.sidebar(p, sideWidth, true)
						})
					}
					inset := float32(8)
					leftInset := inset
					if k.side {
						leftInset = 0
					}
					paneW := k.width - sideWidth - inset - leftInset
					paneH := max(1, availableH-2*inset)
					pane := ui.Box().Key("main-pane").Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.Padding(inset, inset, inset, leftInset))
					pane.Children(func() {
						surface := ui.Box().Key("main-surface").Style(
							s.Width(s.Fill), s.Height(s.Fill), s.Overflow(s.Clip),
							s.Background(p.surface), s.Radius(12), s.BorderWidth(1), s.BorderColor(p.rule),
							s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 10, Spread: -2, Color: p.shadow}),
						)
						surface.Children(func() {
							a.documentWorkspace(p, paneW, paneH)
							ui.Box().Key("note-modal-host").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(10), s.Align(s.Center), s.Justify(s.Center)).
								IgnoreInput(func() bool { a.trackUI(); return a.page != detail }).Children(func() {
								ui.Show(func() bool { a.trackUI(); return a.page == detail }, func() {
									a.noteModal(p, paneW, paneH)
								})
							})
						})
					})
				})
			})
		})

		type overlayDimsKey struct {
			width, height float32
			dark          bool
		}
		dimsKey := ui.NewMemo(func() overlayDimsKey {
			_, _, width, height, _, _ := getMetrics()
			return overlayDimsKey{width: width, height: height, dark: darkMemo.Get()}
		})
		isCurrentlyWide := func() bool {
			return ui.Untrack(func() bool {
				_, _, _, _, wide, _ := getMetrics()
				return wide
			})
		}

		safe := c.SafeArea()
		trackOverlayMount := func() {
			a.activeOverlayDepth++
			a.disablePenZones()
			ui.OnCleanup(func() {
				a.activeOverlayDepth = max(0, a.activeOverlayDepth-1)
				a.disablePenZones()
				if runtime.GOOS == "android" {
					c.Post(func() {
						a.notifyCanvas()
						a.notifyPDF()
					})
				}
			})
		}

		// Narrow (< 700dp) overlays use persistent top-level Drawer and Sheet hosts so
		// internal drag/detent state and timers survive a.notify() and theme updates cleanly.
		narrowDrawerHost := ui.NewMemo(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return !wide && a.bookID != "" && a.page != detail && !a.preferencesOpen
		})
		narrowDrawerOpen := ui.NewSignal(false)
		ui.Watch(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return !wide && a.bookID != "" && a.page == libraryScreen && !a.preferencesOpen
		}, func(want, _ bool) {
			if narrowDrawerOpen.Peek() != want {
				narrowDrawerOpen.Set(want)
			}
		})
		ui.Watch(narrowDrawerOpen.Get, func(open, prev bool) {
			if !open && prev && a.page == libraryScreen {
				a.page = browse
				a.notify()
			}
		})
		ui.Dynamic(func() {
			if !narrowDrawerHost.Get() {
				return
			}
			rtl := c.Direction() == ui.RightToLeft
			closeDrawer := func() { narrowDrawerOpen.Set(false) }
			mobile.Drawer(narrowDrawerOpen, mobile.DrawerOptions{Width: 300}, func() {
				trackOverlayMount()
				ui.Column().Key("mob-library-drawer").Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					padL, padR := in.Left, float32(0)
					if rtl {
						padL, padR = 0, in.Right
					}
					return s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, padR, 0, padL))
				})).
					OverlayShortcut(0, ui.KeyBack, closeDrawer).
					Children(func() {
						ui.Dynamic(func() {
							in := safe.Get()
							sideInset := in.Left
							if rtl {
								sideInset = in.Right
							}
							p := light
							if darkMemo.Get() {
								p = dark
							}
							ui.Row().Style(s.Height(42), s.Width(s.Fill), s.NoShrink(true), s.Padding(4, 12, 0, 14), s.Gap(8), s.Align(s.Center)).Children(func() {
								brandMark(p, 18)
								ui.Text("笔记库").Style(s.FontSize(14), s.FontWeight(700), s.TextColor(p.ink), s.Grow(1), s.SingleLine(true))
								designToolbarButton(p, icClose, "关闭笔记库", 32, false, false, closeDrawer).
									Style(touchHitSlop(a.touchUI(), 32, 32))
							})
							ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
								a.sidebar(p, max(180, 300-sideInset), false)
							})
						})
					})
			})
		})

		narrowDetailHost := ui.NewMemo(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return !wide && a.bookID != "" && !a.editing() && !a.preferencesOpen
		})
		narrowDetailOpen := ui.NewSignal(false)
		ui.Watch(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return !wide && a.bookID != "" && !a.editing() && !a.preferencesOpen && a.page == detail
		}, func(want, _ bool) {
			if narrowDetailOpen.Peek() != want {
				narrowDetailOpen.Set(want)
			}
		})
		ui.Watch(narrowDetailOpen.Get, func(open, prev bool) {
			if !open && prev && !isCurrentlyWide() && a.page == detail && !a.editing() && !a.preferencesOpen {
				a.page = browse
				a.notify()
			}
		})
		ui.Show(narrowDetailHost, func() {
			closeDetail := func() { narrowDetailOpen.Set(false) }
			mobile.Sheet(narrowDetailOpen, mobile.SheetOptions{
				Detents:    []float32{0.58, 0.92},
				Background: s.Palette.Surface,
				Label:      "笔记详情",
			}, func() {
				trackOverlayMount()
				sheetBottomPad := ui.NewSignal(float32(0))
				var sheetHostEl ui.Element
				ui.Column().Key("mob-detail-sheet").Ref(&sheetHostEl).Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					return s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, in.Right, 0, in.Left))
				})).
					OverlayShortcut(0, ui.KeyBack, closeDetail).
					Draw(func(_ *ui.Painter, _ ui.Rect) {
						b := sheetHostEl.Bounds()
						sz := c.Size().Peek()
						in := safe.Peek()
						visBottom := sz.Height - in.Bottom
						want := float32(0)
						if b.H > 0 && visBottom > 0 {
							want = max(0, (b.Y+b.H)-visBottom)
						}
						if math.Abs(float64(want-sheetBottomPad.Peek())) > 1 {
							c.Post(func() { sheetBottomPad.Set(want) })
						}
					}).
					Children(func() {
						ui.Dynamic(func() {
							dk := dimsKey.Get()
							p := light
							if dk.dark {
								p = dark
							}
							a.readerPanel(p, dk.width, max(120, dk.height*0.92), true, true, sheetBottomPad)
						})
					})
			})
		})

		narrowSettingsHost := ui.NewMemo(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return !wide
		})
		narrowSettingsOpen := ui.NewSignal(false)
		ui.Watch(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return !wide && a.preferencesOpen
		}, func(want, _ bool) {
			if narrowSettingsOpen.Peek() != want {
				narrowSettingsOpen.Set(want)
			}
		})
		ui.Watch(narrowSettingsOpen.Get, func(open, prev bool) {
			if !open && prev && !isCurrentlyWide() && a.preferencesOpen {
				a.preferencesOpen = false
				a.notify()
			}
		})
		ui.Show(narrowSettingsHost, func() {
			closeSettings := func() { narrowSettingsOpen.Set(false) }
			mobile.Sheet(narrowSettingsOpen, mobile.SheetOptions{
				Detents:    []float32{0.92},
				Background: s.Palette.Surface,
				Label:      "设置",
			}, func() {
				trackOverlayMount()
				ui.Column().Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					return s.Of(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, in.Right, 0, in.Left))
				})).Children(func() {
					ui.Dynamic(func() {
						dk := dimsKey.Get()
						p := light
						if dk.dark {
							p = dark
						}
						a.settingsSheet(p, dk.width, closeSettings)
					})
				})
			})
		})

		wideSettingsOpen := ui.NewMemo(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return wide && a.preferencesOpen
		})
		ui.Show(wideSettingsOpen, func() {
			closeSettings := func() {
				a.preferencesOpen = false
				a.notify()
			}
			ui.Overlay(func() {
				trackOverlayMount()
				ui.Box().Key("settings-modal-host").Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					return s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Padding(in.Top, in.Right, in.Bottom, in.Left))
				})).Modal().
					OverlayShortcut(0, ui.KeyEscape, closeSettings).
					OverlayShortcut(0, ui.KeyBack, closeSettings).
					Children(func() {
						ui.Dynamic(func() {
							dk := dimsKey.Get()
							p := light
							if dk.dark {
								p = dark
							}
							a.settingsCard(p, dk.width, dk.height)
						})
					})
			})
		})

		previewOpenMemo := ui.NewMemo(func() bool {
			a.trackUI()
			return a.preview != ""
		})
		ui.Show(previewOpenMemo, func() {
			closePreview := func() {
				a.preview = ""
				a.previewZoom = previewZoomMin
				a.previewDir = 0
				a.notify()
			}
			ui.Overlay(func() {
				zoomPreview := func(factor float32) {
					if factor <= 0 {
						a.previewZoom = previewZoomMin
					} else {
						a.previewZoom = clamp(max(previewZoomMin, a.previewZoom)*factor, previewZoomMin, 16)
					}
					a.notify()
				}
				ui.Box().Key("image-modal-host").Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					return s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Padding(in.Top, in.Right, in.Bottom, in.Left))
				})).Modal().
					OverlayShortcut(0, ui.KeyEscape, closePreview).
					OverlayShortcut(0, ui.KeyBack, closePreview).
					OverlayShortcut(0, ui.KeyLeft, func() { a.stepPreviewImage(-1) }).
					OverlayShortcut(0, ui.KeyRight, func() { a.stepPreviewImage(1) }).
					OverlayShortcut(0, ui.KeyEqual, func() { zoomPreview(1.25) }).
					OverlayShortcut(ui.Shift, ui.KeyEqual, func() { zoomPreview(1.25) }).
					OverlayShortcut(0, ui.KeyMinus, func() { zoomPreview(1 / 1.25) }).
					OverlayShortcut(0, ui.Key0, func() { zoomPreview(0) }).
					Children(func() {
						ui.Dynamic(func() {
							dk := dimsKey.Get()
							p := light
							if dk.dark {
								p = dark
							}
							a.imageView(p, dk.width, dk.height)
						})
					})
			})
		})

		figraOpenMemo := ui.NewMemo(func() bool {
			a.trackUI()
			return a.figraPreview != ""
		})
		ui.Show(figraOpenMemo, func() {
			getDims := func() (float32, float32, bool) {
				dk := dimsKey.Get()
				return dk.width, dk.height, dk.dark
			}
			var stepPrev, stepNext func()
			ui.Overlay(func() {
				ui.Box().Key("figra-modal-host").Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					return s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Padding(in.Top, in.Right, in.Bottom, in.Left))
				})).Modal().
					OverlayShortcut(0, ui.KeyEscape, a.closeFigraPreview).
					OverlayShortcut(0, ui.KeyBack, a.closeFigraPreview).
					OverlayShortcut(0, ui.KeyLeft, func() {
						if stepPrev != nil {
							stepPrev()
						}
					}).
					OverlayShortcut(0, ui.KeyRight, func() {
						if stepNext != nil {
							stepNext()
						}
					}).
					Children(func() {
						stepPrev, stepNext = a.figraPreviewView(getDims, ui.Untrack(func() string { return a.figraPreview }), a.closeFigraPreview)
					})
			})
		})

		a.mountCommandPalette()

		if !isMobilePlatform() {
			ui.Show(fileDragOver.Get, func() {
				p := light
				if darkMemo.Peek() {
					p = dark
				}
				ui.Box().Key("file-drop-overlay").Style(
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.ZIndex(30),
					s.Align(s.Center), s.Justify(s.Center), s.Padding(24),
					s.Background(p.scrim), trScrim,
				).IgnoreInput(true).Children(func() {
					ui.Column().Key("file-drop-card").Style(
						s.MaxWidth(420), s.Padding(28, 34), s.Gap(10), s.Radius(16),
						s.Align(s.Center), s.Justify(s.Center),
						s.Background(p.elevated), s.BorderWidth(2), s.BorderColor(p.accent),
						s.Shadow(
							s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
							s.BoxShadow{X: 0, Y: 20, Blur: 48, Spread: -12, Color: p.modalShadow},
						),
						trModalCard,
					).IgnoreInput(true).Children(func() {
						ui.Box().Style(
							s.Width(44), s.Height(44), s.Radius(12),
							s.Align(s.Center), s.Justify(s.Center),
							s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
						).Children(func() {
							ui.Icon(icImport).Style(s.Width(22), s.Height(22), s.TextColor(p.accent))
						})
						ui.Text("松开即可导入").Style(s.FontSize(16), s.FontWeight(700), s.TextColor(p.ink))
						ui.Text("支持 .marginpkg、.marginnotes 笔记包与 .pdf 文档（可批量拖入）").Style(
							s.FontSize(12.5), s.LineHeight(1.45), s.TextColor(p.secondary),
						)
					})
				})
			})
		}

		a.statusToast(getMetrics, darkMemo)
	})
}

func (a *workspace) statusToast(getMetrics func() (w, h, width, height float32, wide, side bool), darkMemo *ui.Memo[bool]) {
	c := ui.Current()
	safe := c.SafeArea()

	type toastKey struct {
		message     string
		err         bool
		pending     bool
		actionLabel string
		shake       uint64
		gen         uint64
		visible     bool
	}
	tk := ui.NewMemo(func() toastKey {
		a.trackUI()
		vis := a.message != ""
		if vis && !a.messagePending && !a.messageError {
			if time.Until(a.messageUntil) <= 0 {
				vis = false
			}
		}
		return toastKey{
			message:     a.message,
			err:         a.messageError,
			pending:     a.messagePending,
			actionLabel: a.toastActionLabel,
			shake:       a.toastShakeRun,
			gen:         a.toastGen,
			visible:     vis,
		}
	})

	type viewportSpec struct {
		topOffset float32
		maxW      float32
	}
	vpMemo := ui.NewMemo(func() viewportSpec {
		a.trackUI()
		_, _, width, _, wide, _ := getMetrics()
		topOffset := float32(14)
		if !wide || a.bookID == "" {
			topOffset = 62
		}
		return viewportSpec{
			topOffset: topOffset,
			maxW:      max(220, min(540, width-24)),
		}
	})

	const statusToastID = "folio-status"
	syncToast := func(k toastKey) {
		if !k.visible {
			c.CloseToast(statusToastID)
			return
		}
		kind := "info"
		timeout := 4 * time.Second
		if k.err {
			kind = "error"
			timeout = -1
		} else if k.pending {
			kind = "pending"
			timeout = -1
		} else if k.actionLabel != "" {
			timeout = 5 * time.Second
		}
		actionFn := a.toastActionFn
		if k.actionLabel == "" || actionFn == nil {
			actionFn = nil
		}
		gen := k.gen
		c.AddToast(ui.Toast{
			ID:       statusToastID,
			Title:    k.message,
			Type:     kind,
			Timeout:  timeout,
			Action:   k.actionLabel,
			OnAction: actionFn,
			OnClose: func() {
				if a.toastGen == gen {
					a.dismissMessage()
					a.notify()
				}
			},
		})
	}

	ui.ToastViewportBase(func(v ui.Element) {
		v.Key("status-toast").KeepFocus().Style(s.Dynamic(func() s.Attr {
			in := safe.Get()
			vp := vpMemo.Get()
			return s.Of(
				s.AlignSelf(s.Center),
				s.Align(s.Center),
				s.Margin(vp.topOffset+in.Top, in.Right, 0, in.Left),
			)
		}))
	}, func(t ui.ToastParts) {
		isErr := t.Type == "error"
		isPending := t.Type == "pending"
		var shakeAttr s.Attr
		if isErr {
			shakeAttr = errorShakeAttr(func() uint64 { return tk.Get().shake })
		}
		t.Root.Key("status-banner").Style(
			s.Direction(s.Horizontal),
			s.Padding(8, 14), s.Gap(8), s.Radius(12), s.Align(s.Center),
			s.BorderWidth(1),
			s.Dynamic(func() s.Attr {
				p := light
				if darkMemo.Get() {
					p = dark
				}
				vp := vpMemo.Get()
				bg, borderCol := p.elevated, p.tintBorder
				if isErr {
					bg, borderCol = p.dangerWash, p.danger.Alpha(.35)
				} else if isPending {
					bg, borderCol = p.tint, p.tintBorder
				}
				return s.Of(
					s.MaxWidth(vp.maxW),
					s.Background(bg),
					s.BorderColor(borderCol),
					s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 22, Spread: -4, Color: p.shadow}),
				)
			}),
			shakeAttr,
			trToast,
		)

		ui.Dynamic(func() {
			p := light
			if darkMemo.Get() {
				p = dark
			}
			fg, ic := p.accent, icCheck
			if isErr {
				fg, ic = p.danger, icAlert
			} else if isPending {
				fg, ic = p.accent, icImport
			}
			if isPending {
				ui.Spinner().Style(s.Width(14), s.Height(14), s.TextColor(fg), s.NoShrink(true))
			} else {
				ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(fg), s.NoShrink(true)).ContentTransition(ctIcon)
			}
			var txtWrap s.Attr
			if !isErr {
				txtWrap = s.Of(s.SingleLine(true), s.Ellipsis("…"))
			} else {
				txtWrap = s.LineHeight(1.35)
			}
			ui.Text(t.Title).Style(s.FontSize(12.5), s.FontWeight(550), s.TextColor(fg), s.Shrink(1), s.MinWidth(0), txtWrap)
			if t.Action != "" && t.OnAction != nil {
				btnBg, btnHover, btnPress := p.accent, p.accentTop, p.accentBot
				if isErr {
					btnBg, btnHover, btnPress = p.danger, p.danger.Alpha(.88), p.danger.Alpha(.78)
				}
				t.ActionButton().Key("toast-action").Style(
					s.Height(24), s.Padding(0, 8, 0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.Background(btnBg),
					s.Hover(s.Background(btnHover)),
					s.Pressed(s.Background(btnPress)),
					pressPoseAttr(false),
				).FocusRingColor(btnBg).Children(func() {
					ui.Text(t.Action).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.onAccent), s.SingleLine(true))
				})
			}
			if isErr {
				t.CloseButton().Style(
					s.Width(24), s.Height(24),
					s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(8),
					s.TextColor(p.quiet),
					s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
					s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
					touchHitSlop(a.touchUI(), 24, 24),
					pressPoseAttr(false),
				).Label("关闭提示").Tooltip("关闭提示").FocusRingColor(p.accent).Children(func() {
					ui.Icon(icClose).Style(s.Width(15), s.Height(15))
				})
			}
		})
	})

	ui.Watch(tk.Get, func(cur, _ toastKey) {
		syncToast(cur)
	})
	c.Post(func() {
		syncToast(tk.Peek())
	})
}

func (a *workspace) updateBannerHeight() float32 {
	if a.touchUI() {
		return 45
	}
	return 37
}

func (a *workspace) showsUpdateBanner() bool {
	if a.preferencesOpen || a.editing() || a.page == detail {
		return false
	}
	st, dismissed := a.updateViewState()
	return !dismissed && st.showsBanner()
}

func (a *workspace) updateBanner(p palette) bool {
	if !a.showsUpdateBanner() {
		return false
	}
	st, _ := a.updateViewState()

	ver := ""
	if st.info != nil {
		ver = strings.TrimSpace(st.info.Version)
	}
	var (
		icon         = icUpdateRefresh
		bannerText   string
		primaryLabel string
		primaryFn    func()
	)
	switch {
	case st.phase == updateRelaunchRequired:
		if ver != "" {
			bannerText = fmt.Sprintf("新版本 v%s 已就绪，重启后生效", ver)
		} else {
			bannerText = "更新已就绪，重启后生效"
		}
		primaryLabel = "立即重启"
		primaryFn = a.relaunchApp
	case st.phase == updateAvailable && st.info != nil && st.info.PendingPath != "":
		icon = icImport
		if ver != "" {
			bannerText = fmt.Sprintf("新版本 v%s 安装包已就绪", ver)
		} else {
			bannerText = "更新安装包已就绪"
		}
		primaryLabel = "立即安装"
		primaryFn = a.installUpdate
	case st.phase == updatePermissionRequired && st.info != nil && st.info.PendingPath != "":
		icon = icImport
		if ver != "" {
			bannerText = fmt.Sprintf("新版本 v%s 已下载，请开启安装权限", ver)
		} else {
			bannerText = "更新已下载，请开启安装权限"
		}
		primaryLabel = "查看更新"
		primaryFn = a.openPreferencesAtUpdate
	default:
		if ver != "" {
			bannerText = fmt.Sprintf("发现新版本 v%s", ver)
		} else {
			bannerText = "发现新版本"
		}
		primaryLabel = "查看更新"
		primaryFn = a.openPreferencesAtUpdate
	}

	barH := float32(36)
	btnH := float32(26)
	padX := float32(16)
	if a.touchUI() {
		barH = 44
		btnH = 32
		padX = 12
	}
	ui.Column().Key("update-banner-wrap").Style(s.Width(s.Fill), s.NoShrink(true), trPanelSlideV).Children(func() {
		ui.Row().Key("update-banner").Style(s.Height(barH), s.Width(s.Fill), s.NoShrink(true), s.Padding(0, padX), s.Gap(8), s.Align(s.Center), s.Background(p.tint)).Children(func() {
			ui.Icon(icon).Style(s.Width(14), s.Height(14), s.TextColor(p.accent), s.NoShrink(true)).ContentTransition(ctIcon)
			ui.Text(bannerText).Style(s.FontSize(12.5), s.FontWeight(550), s.TextColor(p.accent), s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Ellipsis("…"))
			ui.ButtonBase().Key("update-banner-action").Style(
				s.Height(btnH), s.Padding(0, 10, 0, 10), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Background(p.accent),
				s.Hover(s.Background(p.accentTop)),
				s.Pressed(s.Background(p.accentBot)),
				s.Disabled(s.Background(p.accent.Alpha(.45))),
				pressPoseAttr(a.editing() || (st.phase == updateRelaunchRequired && a.busy)),
			).Label(primaryLabel).Disabled(a.editing() || (st.phase == updateRelaunchRequired && a.busy)).FocusRingColor(p.accent).OnClick(primaryFn).Children(func() {
				ui.Text(primaryLabel).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.onAccent), s.SingleLine(true))
			})
			ui.ButtonBase().Key("update-banner-dismiss").Style(
				s.Height(btnH), s.Padding(0, 8, 0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Hover(s.Background(p.hover)),
				s.Pressed(s.Background(p.pressed)),
				pressPoseAttr(false),
			).Label("稍后").FocusRingColor(p.accent).OnClick(func() {
				a.dismissUpdateBanner()
				a.notify()
			}).Children(func() {
				ui.Text("稍后").Style(s.FontSize(11.5), s.FontWeight(550), s.TextColor(p.secondary), s.SingleLine(true))
			})
		})
		horizontalRule(p)
	})
	return true
}

func (a *workspace) emptyState(p palette, availableH float32) {
	touch := a.touchUI()
	subtitle := "导入 MarginNote 笔记包或 PDF 文档，桌面端可直接拖入"
	if touch {
		subtitle = "从设备选择 MarginNote 笔记包或 PDF 文档开始阅读"
	}
	linkH := settingButtonHeight(touch)
	outerPad := float32(24)
	cardPadV, cardPadH := float32(34), float32(32)
	cardGap := float32(14)
	if availableH > 0 && availableH < 400 {
		outerPad = 14
		cardPadV, cardPadH = 20, 24
		cardGap = 10
	}
	if availableH < 0 {
		availableH = 0
	}
	ui.ScrollView().Key("empty-state-scroll").Style(
		s.Grow(1), s.MinHeight(0), s.Width(s.Fill),
	).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.MinHeight(availableH), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Padding(outerPad),
		).Children(func() {
			ui.Column().Style(
				s.Width(s.Fill), s.MaxWidth(600), s.Padding(cardPadV, cardPadH), s.Radius(16), s.Align(s.Center), s.Justify(s.Center), s.Gap(cardGap),
				s.Background(p.surface), s.BorderWidth(1), s.BorderColor(p.rule),
				s.Shadow(
					s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
					s.BoxShadow{X: 0, Y: 8, Blur: 28, Spread: -6, Color: p.shadow},
				),
			).Children(func() {
				brandMark(p, 48)
				ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
					ui.Text("开始阅读与整理").Style(s.FontSize(22), s.FontWeight(700), s.LetterSpacing(-0.4), s.TextColor(p.ink), s.TextAlign(s.Center))
					ui.Text(subtitle).
						Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(p.secondary), s.TextAlign(s.Center))
					ui.Text("支持格式：.marginpkg · .marginnotes · .pdf").
						Style(s.FontSize(11.5), s.LineHeight(1.4), s.TextColor(p.quiet), s.TextAlign(s.Center))
				})
				ui.Box().Style(s.Height(4))
				ui.Dynamic(func() {
					a.trackUI()
					primaryButton(p, "导入笔记或 PDF", icImport, a.busy, a.chooseImport).Style(s.Height(40), s.Padding(0, 18))
				})
				ui.ButtonBase().Key("empty-settings-link").Style(
					s.MinHeight(linkH), s.Padding(6, 10), s.Radius(8), s.Gap(4),
					s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
					s.TextColor(p.accent),
					s.Hover(s.Background(p.hover)),
					s.Pressed(s.Background(p.pressed)),
					pressPoseAttr(false),
				).Label("已有备份？前往设置恢复笔记库").FocusRingColor(p.accent).OnClick(a.openPreferencesAtStorage).Children(func() {
					ui.Text("已有备份？前往设置恢复笔记库").Style(s.FontSize(12.5), s.FontWeight(550), s.TextAlign(s.Center))
					ui.Icon(icChevronRight).Style(s.Width(13), s.Height(13), s.NoShrink(true))
				})
			})
		})
	})
}

func (a *workspace) mobileHeader(p palette, side bool) {
	ui.Row().Style(s.Height(54), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 14), s.Gap(8), s.Background(p.surface)).Children(func() {
		ui.Dynamic(func() {
			a.trackUI()
			if a.bookID != "" && !side {
				if a.page == detail && a.editing() {
					pillButton(p, "返回", icArrowLeft, false, a.busy, func() {
						a.requestCancelEdit()
						a.notify()
					}).Style(touchHitSlop(a.touchUI(), 44, 38))
				} else {
					pillButton(p, "笔记库", icSidebar, false, a.editing(), func() {
						a.page = libraryScreen
						a.notify()
					}).Label("笔记本与搜索").Style(touchHitSlop(a.touchUI(), 44, 38))
				}
			}
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.Dynamic(func() {
				a.trackUI()
				if a.bookID != "" && !side && a.page == detail && a.editing() {
					heading, headingIcon, _ := a.editorHeading()
					ui.Icon(headingIcon).Style(s.Width(17), s.Height(17), s.TextColor(p.accent), s.NoShrink(true))
					ui.Text(heading).Style(s.FontSize(15), s.FontWeight(700), s.LetterSpacing(-0.3), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"))
					return
				}
				brandMark(p, 22)
				ui.Text("Folio").Style(s.FontSize(15), s.FontWeight(700), s.LetterSpacing(-0.3), s.TextColor(p.ink), s.SingleLine(true))
			})
		})
		ui.Show(func() bool {
			a.trackUI()
			return !(a.bookID != "" && !side && a.page == detail && a.editing())
		}, func() {
			a.transferButton(p)
			a.mobileSettingsButton(p)
		})
	})
	horizontalRule(p)
}

func (a *workspace) mobileSettingsButton(p palette) {
	ui.Dynamic(func() {
		a.trackUI()
		disabled := a.editing()
		ui.ButtonBase().Label("设置").Tooltip("设置").Style(
			s.Width(34), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.TextColor(p.quiet),
			s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
			s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
			s.Disabled(s.TextColor(p.quiet.Alpha(.4))),
			touchHitSlop(a.touchUI(), 34, 34),
			pressPoseAttr(disabled),
		).Disabled(disabled).FocusRingColor(p.accent).OnClick(a.openPreferences).Children(func() {
			ui.Icon(icSettings).Style(s.Width(15), s.Height(15))
			if a.hasUpdateBadge() {
				ui.Box().Key("mobile-update-dot").Style(
					s.Position(s.Absolute), s.Top(5), s.Right(5), s.Width(7), s.Height(7),
					s.Radius(99), s.Background(p.accent), s.BorderWidth(1), s.BorderColor(p.surface),
				).Label("有可用更新")
			}
		})
	})
}
