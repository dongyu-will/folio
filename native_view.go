package main

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

const (
	previewZoomMin       = float32(1)
	previewZoomMax       = float32(4)
	previewZoomDoubleTap = float32(2)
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
		return a.preview == ""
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

	ui.Box().Style(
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
	}).Children(func() {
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
			preview     bool
			prefs       bool
			paletteOpen bool
			editing     bool
			pdfTOC      bool
			page        screen
			hasLasso    bool
			drawActive  bool
			cardMenu    bool
			hasBook     bool
			wide        bool
			mode        workspaceMode
			layout      string
			shortcutRev uint64
		}
		scKey := ui.NewMemo(func() shortcutKey {
			a.trackUI()
			a.trackInk()
			a.trackPDF()
			_, _, _, _, wide, _ := getMetrics()
			return shortcutKey{
				preview:     a.preview != "",
				prefs:       a.preferencesOpen,
				paletteOpen: a.commandPaletteOpen,
				editing:     a.editing(),
				pdfTOC:      a.pdfTOCOpen,
				page:        a.page,
				hasLasso:    len(a.drawing.selected) > 0 || len(a.drawing.lasso) > 0,
				drawActive:  a.drawing.tool != panTool,
				cardMenu:    a.cardMenuOpen,
				hasBook:     a.bookID != "",
				wide:        wide,
				mode:        a.mode,
				layout:      a.settings.LayoutMode(),
				shortcutRev: a.shortcutRev,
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
					a.previewZoom = 1
					a.notify()
				}
				ui.Shortcut(0, ui.KeyBack, closePreview)
				ui.Shortcut(0, ui.KeyEscape, closePreview)
				ui.Shortcut(0, ui.KeyLeft, func() { a.stepPreviewImage(-1); a.notify() })
				ui.Shortcut(0, ui.KeyRight, func() { a.stepPreviewImage(1); a.notify() })
			case k.prefs:
				closeSettings := func() {
					a.preferencesOpen = false
					a.notify()
				}
				ui.Shortcut(0, ui.KeyBack, closeSettings)
				ui.Shortcut(0, ui.KeyEscape, closeSettings)
			case k.editing:
				ui.Shortcut(0, ui.KeyBack, func() { a.requestCancelEdit(); a.notify() })
				ui.Shortcut(0, ui.KeyEscape, func() { a.requestCancelEdit(); a.notify() })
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
			case k.page != browse:
				back := func() {
					a.pageDir = -1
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
			if !k.preview && !k.prefs && !k.editing && !k.paletteOpen {
				bindShortcut(a.shortcutFor(scCommandPalette), a.openCommandPalette)
				bindShortcut(a.shortcutFor(scOpenSettings), a.openPreferences)
			}
			if k.hasBook && !k.preview && !k.prefs && !k.editing && !k.paletteOpen {
				bindShortcut(a.shortcutFor(scToggleSidebar), a.toggleSidebar)
				bindShortcut(a.shortcutFor(scSearchNotes), func() {
					a.focusSidebarSearch(k.wide)
				})
			}
			if k.hasBook && !k.preview && !k.prefs && !k.editing && !k.paletteOpen && k.page == browse {
				bindShortcut(a.shortcutFor(scToggleRecite), a.toggleReciteMode)
			}
			if k.hasBook && !k.preview && !k.prefs && !k.editing && !k.paletteOpen && k.page == browse {
				if k.mode != canvasMode || k.layout != notebook.LayoutOutline {
					bindShortcut(a.shortcutFor(scUndoInk), func() { a.stepDrawing(true); a.notify() })
					bindShortcut(a.shortcutFor(scRedoInk), func() { a.stepDrawing(false); a.notify() })
				}
				if k.mode != canvasMode && !k.pdfTOC {
					bindShortcut(a.shortcutFor(scPrevPage), func() { a.setPDFPage(a.pdf.page - 1) })
					bindShortcut(a.shortcutFor(scNextPage), func() { a.setPDFPage(a.pdf.page + 1) })
				}
				if k.mode == pdfMode {
					bindShortcut(a.shortcutFor(scZoomIn), func() { a.zoomPDF(1.18) })
					bindShortcut(a.shortcutFor(scZoomOut), func() { a.zoomPDF(1 / 1.18) })
					bindShortcut(a.shortcutFor(scZoomFit), func() { a.zoomPDF(0) })
				} else if k.layout != notebook.LayoutOutline {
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
					a.emptyState(p)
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
							ui.Box().Key("settings-modal-host").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(20), s.Align(s.Center), s.Justify(s.Center)).
								IgnoreInput(func() bool { a.trackUI(); return !a.preferencesOpen }).Children(func() {
								ui.Show(func() bool { a.trackUI(); return a.preferencesOpen }, func() {
									a.settingsCard(p, paneW, paneH)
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
				a.pageDir = -1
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
								designToolbarButton(p, icClose, "关闭笔记库", 32, false, false, closeDrawer)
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
				a.pageDir = -1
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

		wideEmptyPrefs := ui.NewMemo(func() bool {
			a.trackUI()
			_, _, _, _, wide, _ := getMetrics()
			return a.preferencesOpen && wide && a.bookID == ""
		})
		ui.Show(wideEmptyPrefs, func() {
			ui.Box().Key("settings-modal-host").Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(20), s.Align(s.Center), s.Justify(s.Center)).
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
				ui.Box().Key("image-modal-host").Style(s.Dynamic(func() s.Attr {
					in := safe.Get()
					return s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Padding(in.Top, in.Right, in.Bottom, in.Left))
				})).Modal().
					OverlayShortcut(0, ui.KeyEscape, closePreview).
					OverlayShortcut(0, ui.KeyBack, closePreview).
					OverlayShortcut(0, ui.KeyLeft, func() { a.stepPreviewImage(-1) }).
					OverlayShortcut(0, ui.KeyRight, func() { a.stepPreviewImage(1) }).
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

		paletteOpenSig := a.mountCommandPalette()

		a.statusToast(getMetrics, darkMemo, narrowDrawerOpen, narrowDetailOpen, narrowSettingsOpen, previewOpenMemo, paletteOpenSig)
	})
}

func (a *workspace) statusToast(getMetrics func() (w, h, width, height float32, wide, side bool), darkMemo *ui.Memo[bool], drawerOpen, detailOpen, settingsOpen *ui.Signal[bool], previewOpen *ui.Memo[bool], paletteOpen *ui.Signal[bool]) {
	c := ui.Current()
	safe := c.SafeArea()

	type toastKey struct {
		message     string
		err         bool
		pending     bool
		actionLabel string
		shake       uint64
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
			visible:     vis,
		}
	})

	type toastOverlayKey struct {
		visible         bool
		dark            bool
		width           float32
		hasMobileHeader bool
		overlayMask     uint8
		restackGen      uint64
	}
	activeOverlayMask := func() uint8 {
		var mask uint8
		if drawerOpen != nil && drawerOpen.Get() {
			mask |= 1 << 0
		}
		if detailOpen != nil && detailOpen.Get() {
			mask |= 1 << 1
		}
		if settingsOpen != nil && settingsOpen.Get() {
			mask |= 1 << 2
		}
		if previewOpen != nil && previewOpen.Get() {
			mask |= 1 << 3
		}
		if a.page == detail {
			mask |= 1 << 4
		}
		if a.preferencesOpen {
			mask |= 1 << 5
		}
		if paletteOpen != nil && paletteOpen.Get() {
			mask |= 1 << 6
		}
		return mask
	}
	toastRestackGen := ui.NewSignal(uint64(0))
	type restackWatchKey struct {
		visible bool
		mask    uint8
	}
	ui.Watch(func() restackWatchKey {
		if !tk.Get().visible {
			return restackWatchKey{}
		}
		return restackWatchKey{visible: true, mask: activeOverlayMask()}
	}, func(cur, prev restackWatchKey) {
		if cur.visible && cur.mask != 0 && cur.mask != prev.mask {
			// Post past the current reactive pass so newly pushed Sheet/Drawer overlays land underneath.
			c.Post(func() {
				toastRestackGen.Update(func(n uint64) uint64 { return n + 1 })
			})
		}
	})
	olk := ui.NewMemo(func() toastOverlayKey {
		if !tk.Get().visible {
			return toastOverlayKey{}
		}
		_, _, width, _, wide, _ := getMetrics()
		return toastOverlayKey{
			visible:         true,
			dark:            darkMemo.Get(),
			width:           width,
			hasMobileHeader: !wide || a.bookID == "",
			overlayMask:     activeOverlayMask(),
			restackGen:      toastRestackGen.Get(),
		}
	})

	ui.Dynamic(func() {
		lk := olk.Get()
		if !lk.visible {
			return
		}
		p := light
		if lk.dark {
			p = dark
		}
		topOffset := float32(14)
		if lk.hasMobileHeader {
			topOffset = 62
		}
		maxW := max(220, min(540, lk.width-24))

		ui.Overlay(func() {
			ui.Row().Key("status-toast").Style(s.Dynamic(func() s.Attr {
				in := safe.Get()
				return s.Of(s.Position(s.Absolute), s.Top(topOffset+in.Top), s.Left(in.Left), s.Right(in.Right), s.ZIndex(30), s.Align(s.Center), s.Justify(s.Center))
			})).Children(func() {
				ui.Dynamic(func() {
					k := tk.Get()
					if !k.visible {
						return
					}
					if !k.pending && !k.err {
						if left := time.Until(a.messageUntil); left > 0 {
							cancel := c.After(left, func() { a.notify() })
							ui.OnCleanup(cancel)
						}
					}
					fg, bg, borderCol, ic := p.accent, p.elevated, p.tintBorder, icCheck
					if k.err {
						fg, bg, borderCol, ic = p.danger, p.dangerWash, p.danger.Alpha(.35), icAlert
					} else if k.pending {
						fg, bg, borderCol, ic = p.accent, p.tint, p.tintBorder, icImport
					}
					var shakeAttr s.Attr
					if k.err {
						shakeAttr = errorShakeAttr(func() uint64 { return tk.Get().shake })
					}
					ui.Row().Key("status-banner").Style(
						s.MaxWidth(maxW), s.Padding(8, 14), s.Gap(8), s.Radius(12), s.Align(s.Center),
						s.Background(bg), s.BorderWidth(1), s.BorderColor(borderCol),
						s.Shadow(s.BoxShadow{X: 0, Y: 8, Blur: 22, Spread: -4, Color: p.shadow}),
						shakeAttr,
						trToast,
					).Children(func() {
						if k.pending {
							ui.Spinner().Style(s.Width(14), s.Height(14), s.TextColor(fg), s.NoShrink(true))
						} else {
							ui.Icon(ic).Style(s.Width(15), s.Height(15), s.TextColor(fg), s.NoShrink(true)).ContentTransition(ctIcon)
						}
						var txtWrap s.Attr
						if !k.err {
							txtWrap = s.Of(s.SingleLine(true), s.Ellipsis("…"))
						} else {
							txtWrap = s.LineHeight(1.35)
						}
						ui.Text(k.message).Style(s.FontSize(12.5), s.FontWeight(550), s.TextColor(fg), s.Shrink(1), s.MinWidth(0), txtWrap)
						if k.actionLabel != "" && a.toastActionFn != nil && !k.err {
							fn := a.toastActionFn
							ui.ButtonBase().Key("toast-action").Style(
								s.Height(24), s.Padding(0, 8, 0, 8), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
								s.Background(p.accent),
								s.Hover(s.Background(p.accentTop)),
								s.Pressed(s.Background(p.accentBot)),
								pressPoseAttr(false),
							).Label(k.actionLabel).FocusRingColor(p.accent).
								OnClick(func() {
									a.dismissMessage()
									fn()
									a.notify()
								}).Children(func() {
								ui.Text(k.actionLabel).Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.onAccent), s.SingleLine(true))
							})
						}
						if k.err {
							designToolbarButton(p, icClose, "关闭提示", 24, false, false, func() {
								a.dismissMessage()
								a.notify()
							})
						}
					})
				})
			})
		})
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
				pressPoseAttr(a.editing()),
			).Label(primaryLabel).Disabled(a.editing()).FocusRingColor(p.accent).OnClick(primaryFn).Children(func() {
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

func (a *workspace) emptyState(p palette) {
	ui.Column().Style(s.Grow(1), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24)).Children(func() {
		ui.Column().Style(
			s.Width(s.Fill), s.MaxWidth(600), s.Padding(34, 32), s.Radius(16), s.Align(s.Center), s.Justify(s.Center), s.Gap(14),
			s.Background(p.surface), s.BorderWidth(1), s.BorderColor(p.rule),
			s.Shadow(
				s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
				s.BoxShadow{X: 0, Y: 8, Blur: 28, Spread: -6, Color: p.shadow},
			),
		).Children(func() {
			brandMark(p, 48)
			ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
				ui.Text("开始阅读与整理").Style(s.FontSize(22), s.FontWeight(700), s.LetterSpacing(-0.4), s.TextColor(p.ink))
				ui.Text("导入 MarginNote 笔记包或 PDF 文档，桌面端可直接拖入").
					Style(s.FontSize(13), s.LineHeight(1.5), s.TextColor(p.quiet))
			})
			ui.Box().Style(s.Height(4))
			ui.Dynamic(func() {
				a.trackUI()
				primaryButton(p, "导入笔记或 PDF", icImport, a.busy, a.chooseImport).Style(s.Height(40), s.Padding(0, 18))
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
					pillButton(p, "返回", icArrowLeft, false, true, func() {})
				} else {
					pillButton(p, "笔记库", icSidebar, false, a.editing(), func() {
						a.pageDir = 1
						a.page = libraryScreen
						a.notify()
					}).Label("笔记本与搜索")
				}
			}
		})
		ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
			brandMark(p, 22)
			ui.Text("Folio").Style(s.FontSize(15), s.FontWeight(700), s.LetterSpacing(-0.3), s.TextColor(p.ink), s.SingleLine(true))
		})
		a.transferButton(p)
		a.mobileSettingsButton(p)
	})
	horizontalRule(p)
}

func (a *workspace) mobileSettingsButton(p palette) {
	ui.Dynamic(func() {
		a.trackUI()
		disabled := a.editing()
		ui.ButtonBase().Label("设置").Style(
			s.Width(34), s.Height(34), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			s.TextColor(p.quiet),
			s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
			s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
			s.Disabled(s.TextColor(p.quiet.Alpha(.4))),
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

		searchState := func() (queryActive, filtering bool, searchIDs []string, kicker string) {
			a.trackUI()
			q := a.sigQuery.Get()
			a.query = q
			queryActive = strings.TrimSpace(q) != ""
			filtering = a.hasActiveFilter()
			kicker = "分组目录"
			if queryActive || filtering {
				searchIDs = a.searchNotes()
				switch {
				case queryActive && filtering:
					kicker = fmt.Sprintf("搜索与筛选 · %d", len(searchIDs))
				case filtering:
					kicker = fmt.Sprintf("筛选结果 · %d", len(searchIDs))
				default:
					kicker = fmt.Sprintf("搜索结果 · %d", len(searchIDs))
				}
			}
			return
		}

		ui.Text(func() string {
			_, _, _, kicker := searchState()
			return kicker
		}).Style(s.FontSize(11), s.FontWeight(600), s.LetterSpacing(0.45), s.TextColor(p.quiet), s.NoShrink(true), s.Padding(8, 10, 4)).
			ContentTransition(ctNumeric(false))

		type sidebarRowItem struct {
			key      string
			targetID string
			isSearch bool
			label    string
			subtitle string
			icon     *ui.SVG
			count    string
			editing  bool
		}
		rowsMemo := ui.NewMemoFunc(func() []sidebarRowItem {
			queryActive, filtering, searchIDs, _ := searchState()
			editing := a.editing()
			if queryActive || filtering {
				rows := make([]sidebarRowItem, 0, len(searchIDs))
				for _, id := range searchIDs {
					rows = append(rows, sidebarRowItem{
						key:      "sr-" + id,
						targetID: id,
						isSearch: true,
						label:    noteTitle(a.tree.notes[id]),
						subtitle: a.searchResultSubtitle(id, a.query),
						editing:  editing,
					})
				}
				return rows
			}
			rows := []sidebarRowItem{{
				key:     "root-all",
				label:   "全部笔记",
				icon:    icLayers,
				count:   fmt.Sprint(len(a.tree.order)),
				editing: editing,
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
					label:    noteTitle(n),
					icon:     icFolder,
					count:    countLabel,
					editing:  editing,
				})
			}
			return rows
		}, func(x, y []sidebarRowItem) bool { return slices.Equal(x, y) })

		activeRowMemo := ui.NewMemo(func() string {
			queryActive, filtering, _, _ := searchState()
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
				queryActive, filtering, _, _ := searchState()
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
			list := ui.List(rowsMemo, func(it sidebarRowItem) string { return it.key }, func(it sidebarRowItem, _ ui.ListRow) {
				row := a.sidebarRow(p, it.key, it.label, it.subtitle, it.icon, it.count, func() bool {
					return isRowSelected.Is(it.key)
				}, func() {
					if it.isSearch {
						a.openNote(it.targetID)
						a.notify()
						return
					}
					a.selectScope(it.targetID)
				})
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

func (a *workspace) sidebarRow(p palette, key, label, subtitle string, icon *ui.SVG, count string, selected func() bool, onClick func()) ui.Element {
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
		pressPoseAttr(a.editing()),
	).Label(label).Disabled(a.editing()).Selected(selected).FocusRingColor(p.accent).OnClick(onClick)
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
								colorSwatchDot(p, fmt.Sprintf("fcol-%d", ci), fmt.Sprintf("筛选颜色 %d", ci), 24, 16, 2, ct.accent, sel, func() {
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
		a.expanded[id] = true
	}
	a.setNote(a.firstNote())
	a.notify()
}

// noteModal renders the Apple x Linear centered focus card over the live mindmap.
func (a *workspace) noteModal(p palette, paneW, paneH float32) {
	modalW, modalH := modalDimensions(paneW, paneH, 96, 540, 820, 64, 420, 740)
	// Translucent scrim backdrop dismisses the modal when clicked outside.
	ui.ButtonBase().Key("note-modal-scrim").Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.scrim),
		trScrim,
	).Label("关闭笔记卡片").
		OnClick(func() {
			if a.editing() {
				a.requestCancelEdit()
			} else {
				a.pageDir = -1
				a.page = browse
			}
			a.notify()
		})

	// Centered floating editorial card
	ui.Column().Key("note-modal-card").Style(
		s.ZIndex(11), s.Width(modalW), s.Height(modalH), s.Radius(16), s.Overflow(s.Clip),
		s.Background(p.surface), s.BorderWidth(1), s.BorderColor(p.border),
		s.Shadow(
			s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
			s.BoxShadow{X: 0, Y: 24, Blur: 60, Spread: -14, Color: p.modalShadow},
			s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: p.shadow},
		),
		trModalCard,
	).Children(func() {
		a.readerPanel(p, modalW, modalH, true, true, nil)
	})
}

func (a *workspace) readerPanel(p palette, width, height float32, modal, showClose bool, extraBottom *ui.Signal[float32]) {
	type readerKey struct {
		selected string
		editMode editorMode
		recite   bool
		revealed bool
		busy     bool
		trail    string
	}
	rk := ui.NewMemo(func() readerKey {
		a.trackUI()
		return readerKey{
			selected: a.selected,
			editMode: a.editMode,
			recite:   a.reciteMode,
			revealed: a.revealedNotes[a.selected],
			busy:     a.busy,
			trail:    strings.Join(a.currentTrail(), "\x00"),
		}
	})

	var sizeAttr s.Attr
	if !modal {
		sizeAttr = s.Of(s.Width(width), s.Height(s.Fill), s.NoShrink(true))
	} else {
		sizeAttr = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	}

	ui.Column().Style(sizeAttr, s.Background(p.surface)).Children(func() {
		ui.Dynamic(func() {
			k := rk.Get()
			n := a.tree.notes[k.selected]
			ct := cardThemeFor(p, n)
			if ct.tinted {
				ui.Box().Style(s.Width(s.Fill), s.Height(4), s.NoShrink(true), s.Background(ct.accent))
			}
			// Sleek 52px modal/reader toolbar with clickable breadcrumb chain + New / Edit + Close.
			barH := float32(48)
			padH := float32(14)
			if modal {
				barH = 52
				padH = 18
			}
			ui.Row().Style(s.Height(barH), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(0, padH, 0, padH), s.Gap(6)).Children(func() {
				trail := a.currentTrail()
				ancestors := trail
				if len(ancestors) > 1 {
					ancestors = trail[:len(trail)-1]
				} else {
					ancestors = nil
				}
				// Show up to the last 2 ancestors for a clean Linear-style breadcrumb path.
				startIdx := max(0, len(ancestors)-2)
				if len(ancestors) > 0 {
					ui.Row().Style(s.Align(s.Center), s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
						if startIdx > 0 {
							ui.Text("…").Style(s.FontSize(12), s.FontWeight(500), s.TextColor(p.quiet), s.Padding(0, 2))
							ui.Icon(icChevronRight).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
						}
						for i := startIdx; i < len(ancestors); i++ {
							ancID := ancestors[i]
							ancTrail := slices.Clone(trail[:i+1])
							ui.ButtonBase().Key("crumb-"+ancID).Label("跳转到"+noteTitle(a.tree.notes[ancID])).Style(
								s.Height(30), s.Padding(0, 6), s.Radius(6), s.Align(s.Center), s.Gap(4),
								s.TextColor(p.quiet),
								s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
								s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
								pressPoseAttr(a.editing()),
							).Disabled(a.editing()).OnClick(func() {
								a.setNoteWithTrail(ancID, ancTrail)
								a.pageDir = 1
								a.page = detail
								a.notify()
							}).Children(func() {
								ui.Text(noteTitle(a.tree.notes[ancID])).Style(s.FontSize(12), s.FontWeight(500), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1))
							})
							if i < len(ancestors)-1 {
								ui.Icon(icChevronRight).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
							}
						}
						ui.Box().Style(s.Grow(1), s.MinWidth(0))
					})
				} else {
					ui.Box().Style(s.Grow(1))
				}
				if !a.editing() {
					pillButton(p, "新建子笔记", icPlus, false, k.busy, func() {
						a.startAddChild()
						a.notify()
					})
					pillButton(p, "编辑", icEdit, true, k.busy || n.ID == "", func() {
						a.startEditNote()
						a.notify()
					})
					ui.Box().Style(s.Width(2), s.NoShrink(true))
					iconButton(p, icSettingDelete, "删除笔记", true, k.busy || n.ID == "", func() {
						a.confirmDeleteNote()
						a.notify()
					})
				}
				if showClose {
					ui.Box().Style(s.Width(1), s.Height(18), s.Background(p.rule), s.NoShrink(true))
					iconButton(p, icClose, "关闭笔记卡片", false, a.editing(), func() {
						a.pageDir = -1
						a.page = browse
						a.notify()
					})
				}
			})
			horizontalRule(p)
			if a.editing() {
				a.editor(p, max(120, height-barH-1))
				return
			}

			// Generous Apple-editorial reading canvas
			padX := float32(24)
			if width < 500 {
				padX = 20
			}
			titleSize := float32(23)
			if modal && width >= 600 {
				padX = 32
				titleSize = 26
			}
			if a.readerScroll == nil {
				a.readerScroll = ui.NewScrollState()
			}
			ui.ScrollView().Key("reader-scroll").Style(
				s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(18), s.Padding(26, padX, 36),
				trCrossfade,
			).TrackScroll(a.readerScroll).Children(func() {
				hasPage := n.Page != nil && *n.Page > 0
				bookTitle := strings.TrimSpace(n.BookTitle)
				if hasPage || bookTitle != "" {
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
						if hasPage {
							pageLabel := fmt.Sprintf("第 %d 页", *n.Page)
							if len(a.tree.book.Documents) > 0 {
								jumpH := float32(24)
								if a.touchUI() {
									jumpH = 30
								}
								ui.ButtonBase().Key("reader-page-jump").Style(
									s.Height(jumpH), s.Padding(0, 10), s.Radius(99), s.Align(s.Center), s.Gap(5), s.NoShrink(true),
									s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
									s.Hover(s.Background(p.hover)),
									s.Pressed(s.Background(p.pressed)),
									pressPoseAttr(a.editing()),
								).Label(pageLabel + " ↗").Disabled(a.editing()).FocusRingColor(p.accent).
									OnClick(func() { a.jumpToNotePDF(n) }).Children(func() {
									ui.Icon(icPage).Style(s.Width(11), s.Height(11), s.TextColor(p.accent))
									ui.Text(pageLabel+" ↗").Style(s.FontSize(11), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.accent), s.SingleLine(true))
								})
							} else {
								ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(5), s.Background(p.badgeBg), s.BorderWidth(1), s.BorderColor(p.rule), s.NoShrink(true)).Children(func() {
									ui.Icon(icPage).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet))
									ui.Text(pageLabel).Style(s.FontSize(11), s.FontWeight(550), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.SingleLine(true))
								})
							}
						}
						if bookTitle != "" {
							ui.Row().Style(s.Height(22), s.Padding(0, 8), s.Radius(99), s.Align(s.Center), s.Gap(5), s.Background(p.badgeBg), s.BorderWidth(1), s.BorderColor(p.rule), s.Shrink(1), s.MinWidth(0)).Children(func() {
								ui.Icon(icBook).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
								ui.Text(bookTitle).Style(s.FontSize(11), s.FontWeight(500), s.TextColor(p.secondary), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
							})
						}
					})
				}

				ui.Text(noteTitle(n)).Style(s.FontSize(titleSize), s.FontWeight(700), s.LetterSpacing(-0.5), s.TextColor(p.ink), s.LineHeight(1.24), s.NoShrink(true))

				if len(n.Tags) > 0 {
					tagPillsRowAction(p, n.Tags, a.applyTagFilter)
				}

				if a.reciteMode && (noteText(n) != "" || noteHasImage(n)) {
					if !a.revealedNotes[n.ID] {
						ui.ButtonBase().Key("recite-detail-reveal").Style(
							s.Width(s.Fill), s.MinHeight(104), s.Radius(10), s.Align(s.Center), s.Justify(s.Center),
							s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder),
							pressPoseAttr(false),
							trCrossfade,
						).Label("点击揭晓正文").OnClick(func() {
							a.setNoteRevealed(n.ID, true)
							hapticLight()
							a.notify()
						}).Children(func() {
							ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(4)).Children(func() {
								ui.Text("背诵模式：已隐藏正文与附图").Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.accent))
								ui.Text("点击此处揭晓答案").Style(s.FontSize(12), s.TextColor(p.secondary))
							})
						})
					} else {
						ui.Column().Key("recite-detail-revealed").Style(s.Width(s.Fill), s.Gap(18), s.NoShrink(true), trCrossfade).Children(func() {
							a.noteContent(p, n, width-padX*2-2)
							pillButton(p, "重新遮盖", icBook, false, false, func() {
								a.setNoteRevealed(n.ID, false)
								a.notify()
							}).Style(s.Height(26))
						})
					}
				} else {
					a.noteContent(p, n, width-padX*2-2)
				}

				if len(n.Links) > 0 {
					var linked []notebook.Note
					seen := map[string]bool{n.ID: true}
					for _, lid := range n.Links {
						if seen[lid] {
							continue
						}
						if target, ok := a.tree.notes[lid]; ok {
							seen[lid] = true
							linked = append(linked, target)
						}
					}
					if len(linked) > 0 {
						ui.Box().Style(s.Height(2), s.NoShrink(true))
						horizontalRule(p)
						ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
							ui.Textf("关联笔记 · %d", len(linked)).Style(s.FontSize(11), s.FontWeight(600), s.FontFeatures("tnum"), s.LetterSpacing(0.4), s.TextColor(p.quiet), s.Padding(2, 2, 0))
							ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.NoShrink(true)).Children(func() {
								for _, target := range linked {
									targetID := target.ID
									targetTitle := noteTitle(target)
									chipH := float32(28)
									if a.touchUI() {
										chipH = 34
									}
									ui.ButtonBase().Key("link-"+targetID).Style(
										s.Height(chipH), s.Padding(0, 11), s.Radius(8), s.Align(s.Center), s.Gap(4), s.NoShrink(true),
										s.Background(p.shell), s.BorderWidth(1), s.BorderColor(p.rule), s.TextColor(p.secondary),
										s.Hover(s.Background(p.tint), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
										s.Pressed(s.Background(p.pressed), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
										pressPoseAttr(a.editing()),
									).Label("跳转到关联笔记 " + targetTitle).Disabled(a.editing()).FocusRingColor(p.accent).
										OnClick(func() {
											a.openNote(targetID)
											a.notify()
										}).Children(func() {
										ui.Text(targetTitle).Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(260))
										ui.Text("↗").Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.accent), s.SingleLine(true))
									})
								}
							})
						})
					}
				}

				var visibleChildren []string
				for _, id := range a.tree.kids[a.selected] {
					child := a.tree.notes[id]
					if child.Title != "" || hasNoteContent(child) || len(a.tree.kids[id]) > 0 {
						visibleChildren = append(visibleChildren, id)
					}
				}
				if len(visibleChildren) > 0 {
					ui.Box().Style(s.Height(4), s.NoShrink(true))
					horizontalRule(p)
					ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.NoShrink(true)).Children(func() {
						ui.Textf("下级笔记 · %d", len(visibleChildren)).Style(s.FontSize(11), s.FontWeight(600), s.FontFeatures("tnum"), s.LetterSpacing(0.4), s.TextColor(p.quiet), s.Padding(4, 2, 4))
						for _, id := range visibleChildren {
							id := id
							a.childRow(p, "child-"+id, noteTitle(a.tree.notes[id]), func() {
								a.openChildNote(id)
								a.notify()
							})
						}
					})
				}

				created := formatNoteTime(n.CreatedAt)
				updated := formatNoteTime(n.UpdatedAt)
				var timeMeta string
				switch {
				case updated != "" && created != "" && updated != created:
					timeMeta = "创建于 " + created + " · 更新于 " + updated
				case updated != "":
					timeMeta = "更新于 " + updated
				case created != "":
					timeMeta = "创建于 " + created
				}
				if timeMeta != "" {
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.NoShrink(true), s.Padding(4, 2, 0)).Children(func() {
						ui.Text(timeMeta).Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.SingleLine(true))
					})
				}
				if extraBottom != nil {
					ui.Box().Key("reader-sheet-bottom-pad").Style(s.Dynamic(func() s.Attr {
						return s.Of(s.Width(s.Fill), s.Height(extraBottom.Get()), s.NoShrink(true))
					}))
				}
			})
		})
	})
}

func (a *workspace) childRow(p palette, key, label string, onClick func()) {
	ui.ButtonBase().Key(key).Style(
		s.Width(s.Fill), s.MinHeight(38), s.Padding(0, 12), s.Gap(8), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Radius(8),
		s.Background(p.shell), s.BorderWidth(1), s.BorderColor(p.rule),
		s.Hover(s.Background(p.hover)),
		s.Pressed(s.Background(p.pressed)),
		pressPoseAttr(a.editing()),
	).Label(label).Disabled(a.editing()).FocusRingColor(p.accent).OnClick(onClick).Children(func() {
		ui.Text(label).Style(s.SingleLine(true), s.Ellipsis("…"), s.FontSize(13), s.FontWeight(550), s.LetterSpacing(-0.1), s.TextColor(p.ink), s.Grow(1), s.MinWidth(0))
		ui.Icon(icChevronRight).Style(s.Width(13), s.Height(13), s.TextColor(p.quiet), s.NoShrink(true))
	})
}

func (a *workspace) noteContent(p palette, n notebook.Note, width float32) {
	text := noteText(n)
	if a.addImage(p, n.Clip, noteTitle(n)+"的原始摘录", width) {
		text = n.Body
	} else if n.Body != "" && n.Excerpt != n.Body {
		copyText(p, n.Excerpt)
	}
	useBlocks := n.BlocksCoverBody(text)
	if !useBlocks {
		copyText(p, text)
	}
	renderedBlocks := 0
	for bi, b := range n.Blocks {
		if b.Image != "" {
			if w, h := a.imageDims(b.Image); w <= 0 || h <= 0 {
				continue
			}
			if renderedBlocks > 0 && useBlocks && len(n.Blocks) > 1 {
				ui.Box().Key(fmt.Sprintf("ndiv-%d", bi)).Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.rule))
			}
			if a.addImage(p, b.Image, noteTitle(n)+"的笔记图片", width) {
				renderedBlocks++
			}
			continue
		}
		if !useBlocks || blockPlainText(b) == "" {
			continue
		}
		if renderedBlocks > 0 && len(n.Blocks) > 1 {
			ui.Box().Key(fmt.Sprintf("ndiv-%d", bi)).Style(s.Width(s.Fill), s.Height(1), s.NoShrink(true), s.Background(p.rule))
		}
		renderRichBlock(p, b, b.Text, 14.5, 1.68, true)
		renderedBlocks++
	}
}

func copyText(p palette, text string) {
	if text != "" {
		renderPlainRichText(p, text, 14.5, 1.68, true)
	}
}

func (a *workspace) addImage(p palette, ref, label string, width float32) bool {
	w, h := a.imageDims(ref)
	if w <= 0 || h <= 0 {
		return false
	}
	imgW := min(width-20, float32(w))
	imgH := max(8, imgW*float32(h)/float32(w))
	const maxInlineH = float32(460)
	if imgH > maxInlineH {
		imgH = maxInlineH
		imgW = max(8, imgH*float32(w)/float32(h))
	}
	ui.ButtonBase().Key(ref).Label("放大"+label).Style(
		s.AlignSelf(s.Start), s.NoShrink(true), s.Radius(10), s.Background(p.mediaPaper),
		s.BorderWidth(1), s.BorderColor(p.rule), s.Padding(10),
		s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.shadowSoft}),
		s.Hover(
			s.BorderColor(p.accent.Alpha(.5)),
			s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: p.shadow}),
		),
		pressPoseAttr(false),
	).OnClick(func() {
		a.previewDir = 0
		a.preview = ref
		a.notify()
	}).Children(func() {
		ui.Box().Style(s.Width(imgW), s.Height(imgH)).Draw(func(p *ui.Painter, rect ui.Rect) {
			a.paintMediaThumbnail(p, rect, ref)
		})
	})
	return true
}

func (a *workspace) previewImagesList() []string {
	var imgs []string
	if n, ok := a.tree.notes[a.selected]; ok {
		if n.Clip != "" {
			imgs = append(imgs, n.Clip)
		}
		for _, blk := range n.Blocks {
			if blk.Image != "" && !slices.Contains(imgs, blk.Image) {
				imgs = append(imgs, blk.Image)
			}
		}
	}
	if a.preview != "" && !slices.Contains(imgs, a.preview) {
		imgs = append([]string{a.preview}, imgs...)
	}
	return imgs
}

func (a *workspace) stepPreviewImage(delta int) {
	imgs := a.previewImagesList()
	if len(imgs) <= 1 {
		return
	}
	if delta < 0 {
		a.previewDir = -1
	} else if delta > 0 {
		a.previewDir = 1
	}
	idx := slices.Index(imgs, a.preview)
	if idx < 0 {
		idx = 0
	} else {
		idx = (idx + delta + len(imgs)) % len(imgs)
	}
	a.preview = imgs[idx]
	a.previewZoom = 1
	a.notify()
}

func previewImageMetrics(bitmap *ui.Bitmap, width, height float32) (fitW, fitH, maxZoom float32) {
	if bitmap == nil {
		return max(24, min(width-56, 300)), max(24, min(height-109, 200)), previewZoomMax
	}
	w, h := bitmap.Size()
	availW := max(1, width-56)
	availH := max(1, height-53-56)
	fitScale := min(float32(1), min(availW/max(1, float32(w)), availH/max(1, float32(h))))
	fitW = max(24, float32(w)*fitScale)
	fitH = max(24, float32(h)*fitScale)
	// Allow tall/wide images shrunk below 1:1 to fit viewport to still zoom at least to 1:1 pixels.
	maxZoom = clamp(max(previewZoomMax, float32(1)/max(0.01, fitScale)), previewZoomMax, 16)
	return fitW, fitH, maxZoom
}

func clampPreviewZoom(z mobile.Zoom, bitmap *ui.Bitmap, width, height, maxZoom float32) mobile.Zoom {
	sc := z.Scale
	if sc < previewZoomMin {
		sc = previewZoomMin
	}
	sc = clamp(sc, previewZoomMin, maxZoom)
	if bitmap == nil {
		return mobile.Zoom{Scale: sc}
	}
	fitW, fitH, _ := previewImageMetrics(bitmap, width, height)
	const framePad = float32(30) // 14*2 padding + 1*2 border on img-card-frame
	vpW := max(1, width)
	vpH := max(1, height-53)
	scaledW := (fitW + framePad) * sc
	scaledH := (fitH + framePad) * sc
	limitX := max(float32(0), (scaledW-vpW)/2)
	limitY := max(float32(0), (scaledH-vpH)/2)
	return mobile.Zoom{
		Scale:    sc,
		X:        clamp(z.X, -limitX, limitX),
		Y:        clamp(z.Y, -limitY, limitY),
		Rotation: z.Rotation,
	}
}

func (a *workspace) imageView(p palette, width, height float32) {
	a.previewZoom = clamp(a.previewZoom, previewZoomMin, 16)
	btnSz := float32(30)
	if a.touchUI() {
		btnSz = 36
	}
	closePreview := func() {
		a.preview = ""
		a.previewZoom = previewZoomMin
		a.previewDir = 0
		a.notify()
	}

	type previewBitmapKey struct {
		ref    string
		bitmap *ui.Bitmap
		ready  bool
	}
	bmpKey := ui.NewMemo(func() previewBitmapKey {
		a.trackUI()
		bitmap, ready := a.originalMedia(a.preview)
		return previewBitmapKey{ref: a.preview, bitmap: bitmap, ready: ready}
	})
	maxZoomMemo := ui.NewMemo(func() float32 {
		bk := bmpKey.Get()
		_, _, maxZ := previewImageMetrics(bk.bitmap, width, height)
		return maxZ
	})

	zoomSig := ui.NewSignal(mobile.Zoom{Scale: min(a.previewZoom, previewZoomMax)})
	lastPreview := ui.NewSignal("")
	zoomDown := ui.NewSignal(false)
	var stageEl ui.Element

	zoomScaleOf := func(z mobile.Zoom) float32 {
		if z.Scale < previewZoomMin {
			return previewZoomMin
		}
		return z.Scale
	}
	setZoomScale := func(next float32, anchor ui.Point, hasAnchor bool) {
		bk := bmpKey.Peek()
		maxZ := maxZoomMemo.Peek()
		next = clamp(next, previewZoomMin, maxZ)
		cur := zoomSig.Peek()
		curScale := zoomScaleOf(cur)
		nextZoom := mobile.Zoom{Scale: next}
		if next > previewZoomMin {
			k := next / curScale
			b := stageEl.Bounds()
			if hasAnchor && b.W > 0 && b.H > 0 {
				cx, cy := anchor.X-b.W/2, anchor.Y-b.H/2
				nextZoom.X = cx - (cx-cur.X)*k
				nextZoom.Y = cy - (cy-cur.Y)*k
			} else {
				nextZoom.X = cur.X * k
				nextZoom.Y = cur.Y * k
			}
		}
		nextZoom = clampPreviewZoom(nextZoom, bk.bitmap, width, height, maxZ)
		zoomSig.Set(nextZoom)
		a.previewZoom = nextZoom.Scale
	}

	ui.Watch(func() string {
		a.trackUI()
		return a.preview
	}, func(cur, prev string) {
		if cur != "" && cur != lastPreview.Peek() {
			lastPreview.Set(cur)
			if prev != "" {
				zoomSig.Set(mobile.Zoom{Scale: previewZoomMin})
			}
		}
	})
	ui.Watch(zoomSig.Get, func(cur, prev mobile.Zoom) {
		bk := ui.Untrack(bmpKey.Get)
		maxZ := ui.Untrack(maxZoomMemo.Get)
		clamped := clampPreviewZoom(cur, bk.bitmap, width, height, maxZ)
		if math.Abs(float64(clamped.Scale-cur.Scale)) > 0.001 ||
			math.Abs(float64(clamped.X-cur.X)) > 0.001 ||
			math.Abs(float64(clamped.Y-cur.Y)) > 0.001 {
			zoomSig.Set(clamped)
		}
		if prev.Scale > 0 {
			zoomDown.Set(clamped.Scale < prev.Scale)
		}
		a.previewZoom = clamped.Scale
	})
	ui.Watch(func() float32 {
		a.trackUI()
		return clamp(a.previewZoom, previewZoomMin, ui.Untrack(maxZoomMemo.Get))
	}, func(z, _ float32) {
		if math.Abs(float64(zoomScaleOf(zoomSig.Peek())-z)) > 0.001 {
			setZoomScale(z, ui.Point{}, false)
		}
	})

	ui.ButtonBase().Key("img-backdrop").Style(
		s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(0), s.Background(p.canvas),
		trScrim,
	).Label("关闭图片预览").OnClick(closePreview)

	type previewNavKey struct {
		imgs    []string
		current string
		dir     int8
	}
	navKey := ui.NewMemoFunc(func() previewNavKey {
		a.trackUI()
		return previewNavKey{imgs: a.previewImagesList(), current: a.preview, dir: a.previewDir}
	}, func(x, y previewNavKey) bool {
		return x.current == y.current && x.dir == y.dir && slices.Equal(x.imgs, y.imgs)
	})
	zoomAtMin := ui.NewMemo(func() bool {
		return zoomScaleOf(zoomSig.Get()) <= previewZoomMin+0.001
	})
	zoomAtMax := ui.NewMemo(func() bool {
		return zoomScaleOf(zoomSig.Get()) >= maxZoomMemo.Get()-0.001
	})

	ui.Column().Key("img-toolbar").Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.ZIndex(2),
		trScrim,
	).Children(func() {
		ui.Row().Style(s.Height(52), s.Width(s.Fill), s.Padding(0, 16, 0, 16), s.Gap(8), s.Align(s.Center), s.Background(p.surface)).Children(func() {
			pillButton(p, "返回", icArrowLeft, true, false, closePreview)
			ui.Dynamic(func() {
				nk := navKey.Get()
				if len(nk.imgs) > 1 {
					imgIdx := max(0, slices.Index(nk.imgs, nk.current))
					designToolbarButton(p, icChevronLeft, "上一张", btnSz, false, false, func() { a.stepPreviewImage(-1) })
					ui.Textf("%d / %d", imgIdx+1, len(nk.imgs)).Style(s.FontSize(12.5), s.FontWeight(550), s.FontFeatures("tnum"), s.TextColor(p.secondary), s.SingleLine(true)).ContentTransition(ctNumeric(nk.dir < 0))
					designToolbarButton(p, icChevronRight, "下一张", btnSz, false, false, func() { a.stepPreviewImage(1) })
				}
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			ui.DynamicOn(zoomAtMin.Get, func(disabled bool) {
				designToolbarButton(p, icMinus, "缩小图片", btnSz, false, disabled, func() {
					setZoomScale(zoomScaleOf(zoomSig.Peek())/1.25, ui.Point{}, false)
				})
			})
			ui.ButtonBase().Key("img-zoom-reset").Style(
				s.Height(btnSz), s.MinWidth(46), s.Padding(0, 6, 0, 6), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(p.hover)),
				s.Pressed(s.Background(p.pressed)),
				pressPoseAttr(false),
			).Label("重置图片缩放").Tooltip("重置为适应尺寸（双指缩放 / 双击放大 / 拖动平移）").OnClick(func() {
				setZoomScale(previewZoomMin, ui.Point{}, false)
			}).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", int(zoomScaleOf(zoomSig.Get())*100+.5))
				}).Style(s.FontSize(12), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.secondary), s.SingleLine(true)).
					ContentTransition(ctNumeric(zoomDown.Peek()))
			})
			ui.DynamicOn(zoomAtMax.Get, func(disabled bool) {
				designToolbarButton(p, icPlus, "放大图片", btnSz, false, disabled, func() {
					setZoomScale(zoomScaleOf(zoomSig.Peek())*1.25, ui.Point{}, false)
				})
			})
		})
		horizontalRule(p)
	})

	area := ui.Box().Key("img-preview-area").Style(s.Position(s.Absolute), s.Top(53), s.Left(0), s.Right(0), s.Bottom(0), s.ZIndex(1), s.Align(s.Center), s.Justify(s.Center)).
		OnScroll(func(ev ui.ScrollEvent) bool {
			if ev.DY != 0 {
				factor := float32(1.12)
				if ev.DY > 0 {
					factor = 1 / 1.12
				}
				setZoomScale(zoomScaleOf(zoomSig.Peek())*factor, ui.Point{X: ev.X, Y: ev.Y}, true)
				return true
			}
			return false
		})
	stageEl = area

	paperBg := p.previewPaper

	area.Children(func() {
		ui.Dynamic(func() {
			bk := bmpKey.Get()
			if bk.bitmap == nil {
				ui.Row().Key("img-loading").Style(s.Gap(8), s.Align(s.Center), trCrossfade).Children(func() {
					if !bk.ready {
						ui.Spinner().Style(s.Width(15), s.Height(15), s.TextColor(p.quiet), s.NoShrink(true))
					}
					message := "正在加载原图…"
					if bk.ready {
						message = "无法加载原图"
					}
					ui.Text(message).Style(s.FontSize(13), s.TextColor(p.quiet))
				})
				return
			}
			fitW, fitH, maxZ := previewImageMetrics(bk.bitmap, width, height)
			dir := float32(a.previewDir)
			mobile.Zoomable(zoomSig, mobile.ZoomOptions{
				Min:       previewZoomMin,
				Max:       maxZ,
				DoubleTap: previewZoomDoubleTap,
			}, func() {
				ui.Box().Key("img-zoom-center").Style(
					s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(24),
				).Children(func() {
					ui.Box().Key("img-card-frame").Style(
						s.Padding(14), s.Radius(12), s.Background(paperBg),
						s.BorderWidth(1), s.BorderColor(p.rule),
						s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -8, Color: p.shadow}),
						trModalCard,
					).Children(func() {
						ui.Box().Key("img-slide-stage").Style(
							s.Width(s.Px(fitW)), s.Height(s.Px(fitH)), s.Overflow(s.Clip),
						).ChildExit(childExitSlide(dir)...).Children(func() {
							ui.Box().Key("img-slide-"+bk.ref).Style(
								s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill),
								trPageSlide(dir),
							).Children(func() {
								ui.Image(bk.bitmap).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill)).Label("笔记原图")
							})
						})
					})
				})
			}).Key("img-zoomable").Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

func (a *workspace) editor(p palette, availH float32) {
	a.ensureReactive()

	heading := "编辑笔记"
	var parentTitle string
	if a.editMode == editNewChild {
		heading = "新建子笔记"
		if a.selected != "" {
			if parent, ok := a.tree.notes[a.selected]; ok {
				parentTitle = noteTitle(parent)
			}
		}
	}
	pad := float32(24)
	if a.touchUI() || availH < 420 {
		pad = 16
	}
	bodyH := max(96, availH-2*pad-280)

	ui.Column().Key("editor-pane").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), trCrossfade).Children(func() {
		ui.ScrollView().Key("editor").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(10), s.Padding(pad, pad, 12), trCrossfade).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				ui.Text(heading).Style(s.FontSize(19), s.FontWeight(700), s.LetterSpacing(-0.35), s.TextColor(p.ink))
				if parentTitle != "" {
					ui.Text("归属笔记：「"+parentTitle+"」").Style(s.FontSize(12), s.TextColor(p.quiet), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			ui.Show(func() bool {
				a.trackUI()
				return a.discardPrompt
			}, func() {
				ui.Row().Key("editor-discard-guard").Style(
					s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(10), s.Align(s.Center),
					s.Background(p.dangerWash), s.BorderWidth(1), s.BorderColor(p.danger.Alpha(.3)),
					errorShakeAttr(func() uint64 { a.trackUI(); return a.discardShakeRun }),
					trPanelSlideV,
				).Children(func() {
					ui.Icon(icAlert).Style(s.Width(15), s.Height(15), s.TextColor(p.danger), s.NoShrink(true))
					ui.Text("有未保存的修改，确定放弃吗？").Style(s.FontSize(12.5), s.FontWeight(550), s.TextColor(p.danger), s.Grow(1), s.MinWidth(0))
					pillButton(p, "继续编辑", nil, true, false, func() {
						a.discardPrompt = false
						a.notify()
					}).Style(s.Height(28))
					pillButton(p, "放弃修改", nil, false, false, func() {
						a.editMode = editNone
						a.discardPrompt = false
						a.flushImports()
						a.notify()
					}).Style(s.Height(28))
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text("标题").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
				ui.TextInput(a.sigDraftTitle).Placeholder("输入笔记标题（可留空）…").Label("标题").
					Style(s.Width(s.Fill), s.Height(40), s.Radius(8), s.Padding(0, 10, 0, 10), s.FontSize(14), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink))
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text("正文").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
				ui.TextArea(a.sigDraftBody).Placeholder("输入笔记正文…").Label("正文").
					Style(s.Width(s.Fill), s.Height(bodyH), s.Radius(8), s.Padding(10), s.FontSize(14), s.LineHeight(1.55), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink))
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				ui.Text("卡片颜色").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
				ui.Dynamic(func() {
					a.trackUI()
					swatches := []int{0, 1, 2, 3, 4, 7, 8, 9}
					if a.draftColorSet && !slices.Contains(swatches, a.draftColor) && a.draftColor >= 0 && a.draftColor < 16 {
						swatches = append(swatches, a.draftColor)
					}
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
						selectablePill(p, "ed-col-none", "无色", "无色", 26, 10, 11.5, !a.draftColorSet, p.secondary, p.secondary, p.inputBg, p.border, func() {
							a.draftColorSet, a.draftColor = false, 0
							a.notify()
						})
						for _, ci := range swatches {
							ci := ci
							ct := mnCardLight[ci]
							if p.dark {
								ct = mnCardDark[ci]
							}
							sel := a.draftColorSet && a.draftColor == ci
							colorSwatchDot(p, fmt.Sprintf("ed-col-%d", ci), fmt.Sprintf("卡片颜色 %d", ci), 26, 18, 2.5, ct.accent, sel, func() {
								a.draftColorSet, a.draftColor = true, ci
								a.notify()
							})
						}
					})
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text("标签（回车或逗号添加）").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
				tf := ui.TokenField(a.sigDraftTagList, func() []string {
					a.trackUI()
					tags := a.bookUsedTags()
					if a.sigDraftTagQuery == nil {
						return tags
					}
					q := strings.ToLower(strings.TrimSpace(a.sigDraftTagQuery.Get()))
					if q == "" {
						return tags
					}
					var matched []string
					for _, tag := range tags {
						if strings.Contains(strings.ToLower(tag), q) {
							matched = append(matched, tag)
						}
					}
					return matched
				})
				if a.sigDraftTagQuery != nil {
					tf.Query(a.sigDraftTagQuery)
				}
				tf.Placeholder("输入标签，回车添加…").Label("标签").
					Style(s.Width(s.Fill), s.MinHeight(36), s.Radius(8), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border))
			})
			if a.editMode == editNote {
				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text("归属分组").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
					ui.Dynamic(func() {
						a.trackUI()
						parentLabel := "顶层目录"
						if a.draftParent != "" && a.draftParent != a.tree.root {
							if pn, ok := a.tree.notes[a.draftParent]; ok {
								parentLabel = noteTitle(pn)
							}
						}
						moveBtn := ui.ButtonBase().Key("ed-move-parent").Style(
							s.Height(30), s.Padding(0, 10), s.Radius(8),
							s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border),
							s.Align(s.Center), s.Justify(s.Center),
							pressPoseAttr(false),
						).Label("移动归属：" + parentLabel)
						moveBtn.Children(func() {
							ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
								ui.Text(parentLabel).Style(s.FontSize(12.5), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(220))
								ui.Icon(icChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(p.quiet))
							})
						})
						moveBtn.PopoverMenuButton(func(m *ui.Menu) {
							m.Item("顶层目录").ID("mv-root").Radio(a.draftParent == "" || a.draftParent == a.tree.root).OnClick(func() {
								a.draftParent = ""
								a.notify()
							})
							for _, cid := range a.validParentCandidates(a.selected) {
								cid := cid
								m.Item(noteTitle(a.tree.notes[cid])).ID("mv-" + cid).Radio(a.draftParent == cid).OnClick(func() {
									a.draftParent = cid
									a.notify()
								})
							}
						})
					})
				})
			}
		})
		horizontalRule(p)
		ui.Row().Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(10, pad), s.Gap(8), s.Align(s.Center), s.Background(p.surface)).Children(func() {
			btnH := float32(34)
			if a.touchUI() {
				btnH = 38
			}
			saveDisabled := ui.NewMemo(func() bool {
				a.trackUI()
				a.draftTitle = a.sigDraftTitle.Get()
				a.draftBody = a.sigDraftBody.Get()
				_ = a.sigDraftTagList.Get()
				return a.busy || !a.canSaveEditor()
			})
			ui.Dynamic(func() {
				primaryButton(p, "保存", nil, saveDisabled.Get(), func() {
					a.saveEditor()
					a.notify()
				}).Style(s.Height(btnH))
			})
			ui.Dynamic(func() {
				a.trackUI()
				pillButton(p, "取消", nil, true, a.busy, func() {
					a.requestCancelEdit()
					a.notify()
				}).Style(s.Height(btnH))
			})
		})
	})
}

func tooltipWithShortcut(_ *ui.Context, label string, mods ui.Modifiers, key ui.Key) string {
	if sc := ui.ShortcutText(mods, key); sc != "" {
		return label + " (" + sc + ")"
	}
	return label
}
