package main

import (
	"fmt"
	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
	"math"
	"slices"
	"strings"
)

const (
	previewZoomMin       = float32(1)
	previewZoomMax       = float32(4)
	previewZoomDoubleTap = float32(2)
)

func (a *workspace) noteModal(p palette, paneW, paneH float32) {
	modalW, modalH := modalDimensions(paneW, paneH, 96, 540, 820, 64, 420, 740)
	// Translucent scrim backdrop dismisses the modal when clicked outside.
	ui.ButtonBase().Key("note-modal-scrim").Style(
		s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Background(p.scrim),
		trScrim,
	).Label("关闭笔记卡片").
		OnClick(func() {
			a.requestCloseNoteCard()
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
	mediaRevMemo := ui.NewMemo(func() uint64 {
		a.trackUI()
		return a.media.rev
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
			if ct.tinted && k.editMode != editNewChild {
				ui.Box().Style(s.Width(s.Fill), s.Height(4), s.NoShrink(true), s.Background(ct.accent))
			}
			if a.editing() {
				if !modal && !showClose {
					a.editor(p, width, max(120, height), false)
					return
				}
				barH := float32(48)
				padH := float32(14)
				if modal {
					barH = 52
					padH = 18
				}
				_, headingIcon, _ := a.editorHeading()
				ui.Row().Style(s.Height(barH), s.Width(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Padding(0, padH, 0, padH), s.Gap(8)).Children(func() {
					ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
						ui.Icon(headingIcon).Style(s.Width(16), s.Height(16), s.TextColor(p.accent), s.NoShrink(true))
						ui.Text(func() string {
							a.trackUI()
							h, _, _ := a.editorHeading()
							return h
						}).Style(s.FontSize(15), s.FontWeight(700), s.LetterSpacing(-0.2), s.TextColor(p.ink), s.SingleLine(true), s.NoShrink(true))
						ui.Show(func() bool {
							a.trackUI()
							_, _, pt := a.editorHeading()
							return pt != ""
						}, func() {
							ui.Text(func() string {
								a.trackUI()
								_, _, pt := a.editorHeading()
								return "· 上级：「" + pt + "」"
							}).Style(s.FontSize(12), s.TextColor(p.quiet), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
						})
					})
					if showClose {
						iconButton(p, icClose, "关闭笔记卡片", false, k.busy, func() {
							a.requestCloseNoteCard()
							a.notify()
						})
					}
				})
				horizontalRule(p)
				a.editor(p, width, max(120, height-barH-1), true)
				return
			}
			// Sleek 52px modal/reader toolbar with clickable breadcrumb chain + New / Edit + More + Close.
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
								pressPoseAttr(false),
							).OnClick(func() {
								a.setNoteWithTrail(ancID, ancTrail)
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
				addLabel := "新建子笔记"
				if n.ID == "" || n.ID == a.tree.root {
					addLabel = "新建笔记"
				}
				pillButton(p, addLabel, icNotePlus, false, k.busy, func() {
					a.startAddChild()
					a.notify()
				})
				pillButton(p, "编辑", icEdit, true, k.busy || n.ID == "", func() {
					a.startEditNote()
					a.notify()
				})
				moreDisabled := k.busy || n.ID == ""
				moreBtn := iconButton(p, icMore, "更多操作", false, moreDisabled, nil)
				moreBtn.PopoverMenuButton(func(m *ui.Menu) {
					styleContextMenu(m, p, a.touchUI())
					copyTxt := noteCopyText(n)
					m.Item("复制笔记").Icon(miCopy).Disabled(copyTxt == "").OnClick(func() {
						a.copyText(copyTxt)
					})
					m.Separator()
					m.Item("删除笔记").Icon(miDelete).Danger().Disabled(k.busy || n.ID == "").OnClick(func() {
						a.confirmDeleteNote()
						a.notify()
					})
				})
				if showClose {
					ui.Box().Style(s.Width(1), s.Height(18), s.Background(p.rule), s.NoShrink(true))
					iconButton(p, icClose, "关闭笔记卡片", false, k.busy, func() {
						a.requestCloseNoteCard()
						a.notify()
					})
				}
			})
			horizontalRule(p)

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
			).HighlightText(a.newSearchHighlight(p)).TrackScroll(a.readerScroll).Children(func() {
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
									touchHitSlop(a.touchUI(), 44, jumpH),
									pressPoseAttr(a.editing()),
								).Label(pageLabel + " ↗").Tooltip(fmt.Sprintf("跳回 PDF 第 %d 页", *n.Page)).Disabled(a.editing()).FocusRingColor(p.accent).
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

				ui.Text(a.reciteDisplayTitle(n.ID, a.currentTrail(), n)).Style(s.FontSize(titleSize), s.FontWeight(700), s.LetterSpacing(-0.5), s.TextColor(p.ink), s.LineHeight(1.24), s.NoShrink(true))

				if len(n.Tags) > 0 {
					a.tagPillsRow(p, n.Tags, a.applyTagFilter)
				}

				if a.reciteMode && (noteText(n) != "" || noteHasImage(n)) {
					if !a.revealedNotes[n.ID] {
						hasText := noteText(n) != ""
						hasImg := noteHasImage(n)
						maskSummary := "背诵模式：已隐藏正文"
						switch {
						case hasText && hasImg:
							maskSummary = "背诵模式：已隐藏正文与附图"
						case hasImg:
							maskSummary = "背诵模式：已隐藏附图"
						}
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
								ui.Text(maskSummary).Style(s.FontSize(13), s.FontWeight(600), s.TextColor(p.accent))
								ui.Text("点击揭晓").Style(s.FontSize(12), s.TextColor(p.secondary))
							})
						})
					} else {
						rehideH := float32(26)
						if a.touchUI() {
							rehideH = 34
						}
						ui.Column().Key("recite-detail-revealed").Style(s.Width(s.Fill), s.Gap(18), s.NoShrink(true), trCrossfade).Children(func() {
							a.noteContent(p, n, width-padX*2-2, mediaRevMemo)
							pillButton(p, "重新遮盖", icBook, false, false, func() {
								a.setNoteRevealed(n.ID, false)
								hapticLight()
								a.notify()
							}).Style(s.Height(rehideH), s.MinHeight(rehideH), touchHitSlop(a.touchUI(), 44, rehideH))
						})
					}
				} else {
					a.noteContent(p, n, width-padX*2-2, mediaRevMemo)
				}

				if n.ID != "" {
					a.readerLinksSection(p, n.ID, width, padX)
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
						sectionLabel(p, icCardTree, fmt.Sprintf("下级笔记 · %d", len(visibleChildren))).Style(s.Padding(4, 2, 4))
						for _, id := range visibleChildren {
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
						ui.Text(timeMeta).Unselectable().Style(s.FontSize(11), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.SingleLine(true))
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

func (a *workspace) noteContent(p palette, n notebook.Note, width float32, mediaRev *ui.Memo[uint64]) {
	render := func() {
		text := noteText(n)
		if n.Clip != "" {
			w, h, settled := a.imageDimsState(n.Clip)
			a.addImage(p, n.Clip, noteTitle(n)+"的原始摘录", width)
			if !settled || (w > 0 && h > 0) {
				text = n.Body
			} else if n.Body != "" && n.Excerpt != n.Body {
				copyText(p, n.Excerpt)
			}
		} else if n.Body != "" && n.Excerpt != n.Body {
			copyText(p, n.Excerpt)
		}
		useBlocks := n.BlocksCoverBody(text)
		opts := richRenderOpts{maxWidth: width, onOpenFigra: a.openFigraPreview, onCopy: a.copyText}
		if !useBlocks {
			renderNoteRichText(p, text, 14.5, 1.68, true, opts)
		}
		renderedBlocks := 0
		for bi, b := range n.Blocks {
			if b.Image != "" {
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
			renderNoteRichBlock(p, b, b.Text, 14.5, 1.68, true, opts)
			renderedBlocks++
		}
	}
	if mediaRev != nil && noteHasImage(n) {
		ui.DynamicOn(mediaRev.Get, func(_ uint64) {
			render()
		})
		return
	}
	render()
}

func copyText(p palette, text string) {
	if text != "" {
		renderPlainRichText(p, text, 14.5, 1.68, true)
	}
}

func (a *workspace) loadingMediaPlaceholder(p palette, ref, keyPrefix string, maxW float32) {
	w := max(16, min(maxW, 240))
	ui.Box().Key(keyPrefix+ref).Style(
		s.AlignSelf(s.Start), s.Width(w), s.Height(96), s.Radius(10), s.NoShrink(true),
		s.Align(s.Center), s.Justify(s.Center),
		s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.rule),
	).Children(func() {
		ui.Spinner().Style(s.Width(16), s.Height(16), s.TextColor(p.quiet))
	})
}

func (a *workspace) brokenMediaPlaceholder(p palette, ref, keyPrefix string) {
	ui.Row().Key(keyPrefix+ref).Style(
		s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(10), s.Align(s.Center), s.NoShrink(true),
		s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.rule),
	).Children(func() {
		ui.Icon(icAlert).Style(s.Width(15), s.Height(15), s.TextColor(p.quiet), s.NoShrink(true))
		ui.Text(a.mediaFailureReason(ref)).Style(s.FontSize(12.5), s.TextColor(p.secondary), s.Grow(1), s.MinWidth(0))
		pillButton(p, "重试", icUpdateRefresh, true, false, func() {
			a.retryMedia(ref)
		}).Style(s.Height(28))
	})
}

func (a *workspace) addImage(p palette, ref, label string, width float32) bool {
	if ref == "" {
		return false
	}
	w, h, settled := a.imageDimsState(ref)
	if !settled {
		a.loadingMediaPlaceholder(p, ref, "rimg-load-", max(16, width-20))
		return true
	}
	if w <= 0 || h <= 0 {
		a.brokenMediaPlaceholder(p, ref, "rimg-err-")
		return true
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
		ui.Box().Style(s.Width(imgW), s.Height(imgH)).Draw(func(pr *ui.Painter, rect ui.Rect) {
			a.paintMediaThumbnail(pr, rect, ref, p)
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
		fail   mediaFailKind
	}
	bmpKey := ui.NewMemo(func() previewBitmapKey {
		a.trackUI()
		bitmap, ready := a.originalMedia(a.preview)
		return previewBitmapKey{ref: a.preview, bitmap: bitmap, ready: ready, fail: a.media.original.fail}
	})
	maxZoomMemo := ui.NewMemo(func() float32 {
		bk := bmpKey.Get()
		_, _, maxZ := previewImageMetrics(bk.bitmap, width, height)
		return maxZ
	})

	zoomSig := ui.NewSignal(mobile.Zoom{Scale: min(a.previewZoom, previewZoomMax)})
	lastPreview := ui.NewSignal("")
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
	ui.Watch(zoomSig.Get, func(cur, _ mobile.Zoom) {
		bk := ui.Untrack(bmpKey.Get)
		maxZ := ui.Untrack(maxZoomMemo.Get)
		clamped := clampPreviewZoom(cur, bk.bitmap, width, height, maxZ)
		if math.Abs(float64(clamped.Scale-cur.Scale)) > 0.001 ||
			math.Abs(float64(clamped.X-cur.X)) > 0.001 ||
			math.Abs(float64(clamped.Y-cur.Y)) > 0.001 {
			zoomSig.Set(clamped)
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
	}
	navKey := ui.NewMemoFunc(func() previewNavKey {
		a.trackUI()
		return previewNavKey{imgs: a.previewImagesList(), current: a.preview}
	}, func(x, y previewNavKey) bool {
		return x.current == y.current && slices.Equal(x.imgs, y.imgs)
	})
	hasBitmap := ui.NewMemo(func() bool {
		return bmpKey.Get().bitmap != nil
	})
	zoomAtMin := ui.NewMemo(func() bool {
		return !hasBitmap.Get() || zoomScaleOf(zoomSig.Get()) <= previewZoomMin+0.001
	})
	zoomAtMax := ui.NewMemo(func() bool {
		return !hasBitmap.Get() || zoomScaleOf(zoomSig.Get()) >= maxZoomMemo.Get()-0.001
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
					designToolbarButton(p, icChevronLeft, "上一张", btnSz, false, false, func() { a.stepPreviewImage(-1) }).
						Style(touchHitSlop(a.touchUI(), btnSz, btnSz))
					ui.Textf("%d / %d", imgIdx+1, len(nk.imgs)).Style(s.FontSize(12.5), s.FontWeight(550), s.FontFeatures("tnum"), s.TextColor(p.secondary), s.SingleLine(true)).ContentTransition(ctNumeric)
					designToolbarButton(p, icChevronRight, "下一张", btnSz, false, false, func() { a.stepPreviewImage(1) }).
						Style(touchHitSlop(a.touchUI(), btnSz, btnSz))
				}
			})
			ui.Box().Style(s.Grow(1), s.MinWidth(0))
			ui.DynamicOn(zoomAtMin.Get, func(disabled bool) {
				designToolbarButton(p, icMinus, "缩小图片", btnSz, false, disabled, func() {
					setZoomScale(zoomScaleOf(zoomSig.Peek())/1.25, ui.Point{}, false)
				}).Style(touchHitSlop(a.touchUI(), btnSz, btnSz))
			})
			ui.ButtonBase().Key("img-zoom-reset").Style(
				s.Height(btnSz), s.MinWidth(46), s.Padding(0, 6, 0, 6), s.Radius(7), s.Align(s.Center), s.Justify(s.Center),
				s.Hover(s.Background(p.hover)),
				s.Pressed(s.Background(p.pressed)),
				s.Disabled(s.TextColor(p.quiet.Alpha(.4))),
				pressPoseAttr(false),
			).Label("重置图片缩放").Tooltip("重置为适应尺寸（双指缩放 / 双击放大 / 拖动平移）").Disabled(func() bool { return !hasBitmap.Get() }).OnClick(func() {
				setZoomScale(previewZoomMin, ui.Point{}, false)
			}).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("%d%%", int(zoomScaleOf(zoomSig.Get())*100+.5))
				}).Style(s.FontSize(12), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.secondary), s.SingleLine(true)).
					ContentTransition(ctNumeric)
			})
			ui.DynamicOn(zoomAtMax.Get, func(disabled bool) {
				designToolbarButton(p, icPlus, "放大图片", btnSz, false, disabled, func() {
					setZoomScale(zoomScaleOf(zoomSig.Peek())*1.25, ui.Point{}, false)
				}).Style(touchHitSlop(a.touchUI(), btnSz, btnSz))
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
				if !bk.ready {
					ui.Row().Key("img-loading").Style(s.Gap(8), s.Align(s.Center), trCrossfade).Children(func() {
						ui.Spinner().Style(s.Width(15), s.Height(15), s.TextColor(p.quiet), s.NoShrink(true))
						ui.Text("正在加载原图…").Style(s.FontSize(13), s.TextColor(p.quiet))
					})
					return
				}
				ui.Column().Key("img-error-card").Style(
					s.MaxWidth(360), s.Padding(24, 28), s.Gap(10), s.Radius(14), s.Align(s.Center),
					s.Background(p.surface), s.BorderWidth(1), s.BorderColor(p.border),
					s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -8, Color: p.shadow}),
					trModalCard,
				).Children(func() {
					ui.Icon(icAlert).Style(s.Width(24), s.Height(24), s.TextColor(p.danger), s.NoShrink(true))
					ui.Text("无法加载原图").Style(s.FontSize(15), s.FontWeight(650), s.TextColor(p.ink))
					ui.Text(a.mediaFailureReason(bk.ref)).Style(s.FontSize(12.5), s.TextColor(p.secondary))
					ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
						primaryButton(p, "重试", icUpdateRefresh, false, func() {
							a.retryMedia(bk.ref)
						})
						pillButton(p, "关闭", icClose, true, false, closePreview)
					})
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

func (a *workspace) editor(p palette, width, availH float32, headerShown bool) {
	a.ensureReactive()

	pad := float32(24)
	if a.touchUI() || availH < 420 {
		pad = 16
	}
	bodyH := max(96, availH-2*pad-324)

	ui.Column().Key("editor-pane").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), trCrossfade).Children(func() {
		ui.ScrollView().Key("editor").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(10), s.Padding(pad, pad, 12), trCrossfade).Children(func() {
			if !headerShown {
				ui.Show(func() bool {
					a.trackUI()
					_, _, pt := a.editorHeading()
					return pt != ""
				}, func() {
					ui.Text(func() string {
						a.trackUI()
						_, _, pt := a.editorHeading()
						return "上级笔记：「" + pt + "」"
					}).Style(s.FontSize(12), s.TextColor(p.quiet), s.SingleLine(true), s.Ellipsis("…"))
				})
			}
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
				ui.Text(func() string {
					a.trackUI()
					if !a.draftColorSet {
						return "卡片颜色 · 无色"
					}
					return "卡片颜色 · " + cardColorName(a.draftColor)
				}).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
				ui.Dynamic(func() {
					a.trackUI()
					swatches := []int{0, 1, 2, 3, 4, 7, 8, 9}
					if a.origColorSet && !slices.Contains(swatches, a.origColor) && a.origColor >= 0 && a.origColor < 16 {
						swatches = append(swatches, a.origColor)
					}
					if a.draftColorSet && !slices.Contains(swatches, a.draftColor) && a.draftColor >= 0 && a.draftColor < 16 {
						swatches = append(swatches, a.draftColor)
					}
					touch := a.touchUI()
					ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center)).Children(func() {
						selectablePill(p, "ed-col-none", "无色", "无色", 26, 10, 11.5, !a.draftColorSet, p.secondary, p.secondary, p.inputBg, p.border, func() {
							a.draftColorSet, a.draftColor = false, 0
							a.notify()
						})
						for _, ci := range swatches {
							ct := mnCardLight[ci]
							if p.dark {
								ct = mnCardDark[ci]
							}
							sel := a.draftColorSet && a.draftColor == ci
							colorSwatchDot(p, fmt.Sprintf("ed-col-%d", ci), "卡片颜色："+cardColorName(ci), 26, 18, 2.5, ct.accent, sel, func() {
								a.draftColorSet, a.draftColor = true, ci
								a.notify()
							}).Style(touchHitSlop(touch, 26, 26))
						}
					})
				})
			})
			ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
				ui.Text("标签").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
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
				tf.Placeholder("输入标签，回车或保存时自动添加…").Label("标签").
					Style(s.Width(s.Fill), s.MinHeight(36), s.Radius(8), s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border))
			})
			a.editorLinksSection(p, width, pad)
			if a.editMode == editNote || a.editMode == editNewChild {
				type parentOption struct {
					id    string
					title string
					depth int
				}
				const topParentLabel = "顶层（无上级）"
				parentOpenSig := ui.NewSignal(false)
				parentQuerySig := ui.NewSignal("")
				initParent := a.draftParent
				if initParent == a.tree.root {
					initParent = ""
				}
				parentSelSig := ui.NewSignal(initParent)
				isParentSelected := ui.NewSelector(parentSelSig)
				excludeID := ""
				if a.editMode == editNote {
					excludeID = a.selected
				}
				var allParents []parentOption
				var parentsLoaded bool
				var loadedTreeID uint64
				loadParents := func() []parentOption {
					if parentsLoaded && loadedTreeID == a.tree.id {
						return allParents
					}
					cands := a.validParentCandidates(excludeID)
					depths := a.noteDepths()
					allParents = make([]parentOption, 0, len(cands)+1)
					allParents = append(allParents, parentOption{id: "", title: topParentLabel, depth: 0})
					for _, cid := range cands {
						allParents = append(allParents, parentOption{
							id:    cid,
							title: noteTitle(a.tree.notes[cid]),
							depth: depths[cid],
						})
					}
					parentsLoaded = true
					loadedTreeID = a.tree.id
					return allParents
				}
				filteredMemo := ui.NewMemoFunc(func() []parentOption {
					if !parentOpenSig.Get() {
						return nil
					}
					opts := loadParents()
					q := strings.ToLower(strings.TrimSpace(parentQuerySig.Get()))
					if q == "" {
						return opts
					}
					var out []parentOption
					for _, opt := range opts {
						if strings.Contains(strings.ToLower(opt.title), q) {
							out = append(out, opt)
						}
					}
					return out
				}, slices.Equal)

				ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text("上级笔记").Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.secondary))
					moveBtn := ui.ButtonBase().Key("ed-move-parent").Style(
						s.Height(settingButtonHeight(a.touchUI())), s.Padding(0, 10), s.Radius(8),
						s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border),
						s.Align(s.Center), s.Justify(s.Center),
						s.Hover(s.Background(p.hover)),
						pressPoseAttr(false),
					).Label("选择上级笔记").FocusRingColor(p.accent).OnClick(func() {
						next := !parentOpenSig.Peek()
						if next {
							parentQuerySig.Set("")
						}
						parentOpenSig.Set(next)
					})
					moveBtn.Children(func() {
						ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
							ui.Icon(icCardTree).Style(s.Width(14), s.Height(14), s.TextColor(p.secondary), s.NoShrink(true))
							ui.Text(func() string {
								sel := parentSelSig.Get()
								if sel != "" && sel != a.tree.root {
									if n, ok := a.tree.notes[sel]; ok {
										return noteTitle(n)
									}
								}
								return topParentLabel
							}).Style(s.FontSize(12.5), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(min(220, max(1, width-2*pad-120))))
							ui.Icon(icChevronDown).Style(s.Width(12), s.Height(12), s.TextColor(p.quiet))
						})
					})
					ui.PopoverBase(moveBtn, parentOpenSig, func(panel ui.Element) {
						panel.Key("ed-parent-popover").Style(
							s.Width(280), s.MaxHeight(320), s.Radius(10), s.Overflow(s.Clip),
							s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
							s.Shadow(
								s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
								s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -6, Color: p.shadow},
							),
							trPopover,
						)
						rowH := float32(32)
						if a.touchUI() {
							rowH = 40
						}
						ui.Column().Style(s.Width(s.Fill), s.MaxHeight(320)).Children(func() {
							ui.Box().Style(s.Width(s.Fill), s.Padding(8), s.NoShrink(true)).Children(func() {
								ui.SearchField(parentQuerySig).Placeholder("搜索上级笔记…").Label("搜索上级笔记").
									Style(s.Width(s.Fill), s.Height(32), s.Radius(7), s.FontSize(12.5),
										s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink))
							})
							horizontalRule(p)
							ui.Show(func() bool { return len(filteredMemo.Get()) == 0 }, func() {
								ui.Box().Style(s.Width(s.Fill), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
									ui.Text("无匹配笔记").Style(s.FontSize(12.5), s.TextColor(p.quiet))
								})
							})
							list := ui.List(filteredMemo, func(opt parentOption) string { return opt.id }, func(opt parentOption, _ ui.ListRow) {
								padLeft := float32(10 + min(opt.depth, 5)*14)
								ui.ButtonBase().Key("mv-"+opt.id).Label(opt.title).Style(
									s.Width(s.Fill), s.Height(rowH), s.Padding(0, 10, 0, padLeft), s.Align(s.Center), s.Gap(6),
									s.Hover(s.Background(p.hover)),
									s.Pressed(s.Background(p.pressed)),
									s.Dynamic(func() s.Attr {
										if isParentSelected.Is(opt.id) {
											return s.Of(s.Background(p.tint), s.TextColor(p.accent))
										}
										return s.Of(s.TextColor(p.ink))
									}),
								).FocusRingColor(p.accent).OnClick(func() {
									a.draftParent = opt.id
									parentSelSig.Set(opt.id)
									parentOpenSig.Set(false)
									a.notify()
								}).Children(func() {
									ui.Icon(icCardTree).Style(s.Width(14), s.Height(14), s.NoShrink(true))
									ui.Text(opt.title).Style(s.FontSize(12.5), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
									ui.Show(func() bool { return isParentSelected.Is(opt.id) }, func() {
										ui.Icon(icCheck).Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
									})
								})
							})
							list.RowHeight(rowH).Key("ed-parent-list").Label("上级笔记列表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(260))
						})
					})
				})
			}
		})
		horizontalRule(p)
		ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(p.surface)).Children(func() {
			ui.Show(func() bool {
				a.trackUI()
				return a.discardPrompt
			}, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(10, pad, 0, pad)).Children(func() {
					direction, align := s.Horizontal, s.Center
					if width-2*pad < 450 {
						direction, align = s.Vertical, s.Start
					}
					ui.Dynamic(func() {
						a.trackUI()
						promptText, discardLabel := "有未保存的修改，确定放弃吗？", "放弃修改"
						switch a.pendingExit {
						case exitCloseWindow:
							promptText, discardLabel = "有未保存的修改，关闭窗口将丢失内容", "放弃并关闭"
						case exitQuitApp:
							promptText, discardLabel = "有未保存的修改，退出应用将丢失内容", "放弃并退出"
						}
						ui.Row().Key("editor-discard-guard").Style(
							s.Width(s.Fill), s.Padding(10, 12), s.Gap(8), s.Radius(10), s.Direction(direction), s.Align(align),
							s.Background(p.dangerWash), s.BorderWidth(1), s.BorderColor(p.danger.Alpha(.3)),
							errorShakeAttr(func() uint64 { a.trackUI(); return a.discardShakeRun }),
							trPanelSlideV,
						).Children(func() {
							ui.Row().Style(s.Grow(1), s.Gap(8), s.Align(s.Center)).Children(func() {
								ui.Icon(icAlert).Style(s.Width(15), s.Height(15), s.TextColor(p.danger), s.NoShrink(true))
								ui.Text(promptText).Style(s.FontSize(12.5), s.FontWeight(550), s.TextColor(p.danger))
							})
							ui.Row().Style(s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(func() {
								pillButton(p, "继续编辑", icEdit, true, false, a.continueEditing)
								dangerPillButton(p, discardLabel, icClose, false, a.confirmDiscardEdit)
							})
						})
					})
				})
			})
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
				saveTip := tooltipWithShortcut(ui.Current(), "保存", ui.Cmd, ui.KeyS)
				ui.Dynamic(func() {
					primaryButton(p, "保存", icCheck, saveDisabled.Get(), func() {
						a.saveEditor()
						a.notify()
					}).Tooltip(saveTip).Style(s.Height(btnH))
				})
				ui.Dynamic(func() {
					a.trackUI()
					pillButton(p, "取消", icClose, true, a.busy || a.discardPrompt, func() {
						a.requestCancelEdit()
						a.notify()
					}).Style(s.Height(btnH))
				})
			})
		})
	})
}

type linkPickerOption struct {
	id    string
	title string
}

func (a *workspace) renderLinkPickerPopover(
	p palette,
	anchor ui.Element,
	openSig *ui.Signal[bool],
	querySig *ui.Signal[string],
	popoverKey, listKey, excludeID string,
	maxW float32,
	linkedSet *ui.Set[string],
	onToggle func(id string),
) {
	popW := min(float32(280), max(float32(200), maxW))
	var allOpts []linkPickerOption
	var loaded bool
	var loadedTreeID uint64
	loadOpts := func() []linkPickerOption {
		if loaded && loadedTreeID == a.tree.id {
			return allOpts
		}
		cands := a.linkCandidates(excludeID)
		allOpts = make([]linkPickerOption, 0, len(cands))
		for _, cid := range cands {
			allOpts = append(allOpts, linkPickerOption{
				id:    cid,
				title: noteTitle(a.tree.notes[cid]),
			})
		}
		loaded = true
		loadedTreeID = a.tree.id
		return allOpts
	}
	filteredMemo := ui.NewMemoFunc(func() []linkPickerOption {
		if !openSig.Get() {
			return nil
		}
		a.trackUI()
		opts := loadOpts()
		q := strings.ToLower(strings.TrimSpace(querySig.Get()))
		if q == "" {
			return opts
		}
		var out []linkPickerOption
		for _, opt := range opts {
			if strings.Contains(strings.ToLower(opt.title), q) {
				out = append(out, opt)
			}
		}
		return out
	}, slices.Equal)

	ui.PopoverBase(anchor, openSig, func(panel ui.Element) {
		panel.Key(popoverKey).Style(
			s.Width(popW), s.MaxHeight(300), s.Radius(10), s.Overflow(s.Clip),
			s.Background(p.elevated), s.BorderWidth(1), s.BorderColor(p.border),
			s.Shadow(
				s.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
				s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -6, Color: p.shadow},
			),
			trPopover,
		)
		rowH := float32(32)
		if a.touchUI() {
			rowH = 40
		}
		ui.Column().Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(8), s.NoShrink(true)).Children(func() {
				ui.SearchField(querySig).Placeholder("搜索关联笔记…").Label("搜索关联笔记").
					Style(s.Width(s.Fill), s.Height(32), s.MinHeight(0), s.Radius(7), s.FontSize(12.5),
						s.Background(p.inputBg), s.BorderWidth(1), s.BorderColor(p.border), s.TextColor(p.ink))
			})
			horizontalRule(p)
			ui.Show(func() bool { return len(filteredMemo.Get()) == 0 }, func() {
				ui.Box().Style(s.Width(s.Fill), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					ui.Text("无匹配笔记").Style(s.FontSize(12.5), s.TextColor(p.quiet))
				})
			})
			list := ui.List(filteredMemo, func(opt linkPickerOption) string { return opt.id }, func(opt linkPickerOption, _ ui.ListRow) {
				rowID := opt.id
				ui.ButtonBase().Key(listKey+"-"+rowID).Label(opt.title).Style(
					s.Width(s.Fill), s.Height(rowH), s.Padding(0, 10), s.Align(s.Center), s.Gap(6),
					s.Hover(s.Background(p.hover)),
					s.Pressed(s.Background(p.pressed)),
					s.Dynamic(func() s.Attr {
						if linkedSet.Has(rowID) {
							return s.Of(s.Background(p.tint), s.TextColor(p.accent))
						}
						return s.Of(s.TextColor(p.ink))
					}),
				).FocusRingColor(p.accent).OnClick(func() {
					onToggle(rowID)
				}).Children(func() {
					ui.Text(opt.title).Style(s.FontSize(12.5), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
					ui.Show(func() bool { return linkedSet.Has(rowID) }, func() {
						ui.Icon(icCheck).Style(s.Width(13), s.Height(13), s.TextColor(p.accent), s.NoShrink(true))
					})
				})
			})
			list.RowHeight(rowH).Key(listKey+"-list").Label("关联笔记候选列表").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.MaxHeight(240))
		})
	})
}

func (a *workspace) readerLinksSection(p palette, noteID string, width, padX float32) {
	linkOpenSig := ui.NewSignal(false)
	linkQuerySig := ui.NewSignal("")
	outgoingMemo := ui.NewMemoFunc(func() []string {
		a.trackUI()
		return a.tree.outgoingLinks(noteID)
	}, slices.Equal)
	incomingMemo := ui.NewMemoFunc(func() []string {
		a.trackUI()
		return a.tree.incomingLinks(noteID)
	}, slices.Equal)
	hasAnyLinksMemo := ui.NewMemo(func() bool {
		return len(outgoingMemo.Get()) > 0 || len(incomingMemo.Get()) > 0
	})
	linkedSet := ui.NewSet(a.tree.outgoingLinks(noteID)...)
	ui.WatchFunc(outgoingMemo.Get, func(cur, _ []string) {
		linkedSet.Replace(cur...)
	}, slices.Equal)
	busyMemo := ui.NewMemo(func() bool {
		a.trackUI()
		return a.busy
	})

	touch := a.touchUI()
	addH := float32(28)
	chipH := float32(28)
	unlinkW := float32(24)
	if touch {
		addH = 36
		chipH = 34
		unlinkW = 30
	}
	chipMaxW := min(float32(220), max(float32(60), width-padX*2-76))

	ui.Box().Style(s.Height(2), s.NoShrink(true))
	horizontalRule(p)
	ui.Column().Key("reader-links-section").Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Row().Style(s.Gap(5), s.Align(s.Center), s.NoShrink(true), s.Padding(2, 2, 0)).Children(func() {
				ui.Icon(icLink).Style(s.Width(14), s.Height(14), s.TextColor(p.secondary), s.NoShrink(true))
				ui.Text(func() string {
					n := len(outgoingMemo.Get())
					if n == 0 {
						return "关联笔记"
					}
					return fmt.Sprintf("关联笔记 · %d", n)
				}).Style(s.FontSize(11), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.quiet), s.SingleLine(true))
			})
			addBtn := ui.ButtonBase().Key("reader-add-link").Style(
				s.Height(addH), s.Padding(0, 10), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.Gap(4), s.NoShrink(true),
				s.BorderWidth(1),
				s.Dynamic(func() s.Attr {
					if hasAnyLinksMemo.Get() {
						return s.Of(s.Background(p.tint), s.BorderColor(p.tintBorder), s.TextColor(p.accent))
					}
					return s.Of(s.Background(p.shell), s.BorderColor(p.rule), s.TextColor(p.quiet))
				}),
				s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
				s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
				touchHitSlop(touch, 44, addH),
				pressPoseAttr(false),
			).Label("添加关联").Tooltip("添加关联笔记").Disabled(busyMemo).FocusRingColor(p.accent).OnClick(func() {
				next := !linkOpenSig.Peek()
				if next {
					linkQuerySig.Set("")
				}
				linkOpenSig.Set(next)
			})
			addBtn.Children(func() {
				ui.Text("+ 添加关联").Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true))
			})
			a.renderLinkPickerPopover(
				p, addBtn, linkOpenSig, linkQuerySig,
				"reader-link-popover", "reader-link-opt", noteID, width-2*padX,
				linkedSet,
				func(id string) { a.toggleNoteLink(noteID, id) },
			)
		})

		ui.Dynamic(func() {
			outIDs := outgoingMemo.Get()
			busy := busyMemo.Get()
			if len(outIDs) == 0 {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.NoShrink(true)).Children(func() {
				for _, targetID := range outIDs {
					target, ok := a.tree.notes[targetID]
					if !ok {
						continue
					}
					tid := targetID
					targetTitle := noteTitle(target)
					ui.Row().Key("link-chip-"+tid).Style(
						s.Height(chipH), s.Radius(99), s.Align(s.Center), s.NoShrink(true), s.Overflow(s.Clip),
						s.Background(p.shell), s.BorderWidth(1), s.BorderColor(p.rule),
					).Children(func() {
						ui.ButtonBase().Key("link-"+tid).Style(
							s.Height(s.Fill), s.Padding(0, 6, 0, 11), s.Align(s.Center), s.Gap(4), s.NoShrink(true),
							s.TextColor(p.secondary),
							s.Hover(s.Background(p.tint), s.TextColor(p.accent)),
							s.Pressed(s.Background(p.pressed), s.TextColor(p.accent)),
							pressPoseAttr(busy),
						).Label("跳转到关联笔记 " + targetTitle).Disabled(busy).FocusRingColor(p.accent).
							OnClick(func() {
								a.openNote(tid)
								a.notify()
							}).Children(func() {
							ui.Text(targetTitle).Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(chipMaxW))
							ui.Icon(icExternalLink).Style(s.Width(11), s.Height(11), s.TextColor(p.accent), s.NoShrink(true))
						})
						ui.ButtonBase().Key("unlink-"+tid).Style(
							s.Width(unlinkW), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.TextColor(p.quiet),
							s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
							s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
							touchHitSlop(touch, 44, chipH),
							pressPoseAttr(busy),
						).Label("取消关联 " + targetTitle).Tooltip("取消关联").Disabled(busy).FocusRingColor(p.accent).
							OnClick(func() {
								a.removeNoteLink(noteID, tid)
							}).Children(func() {
							ui.Icon(icClose).Style(s.Width(10.5), s.Height(10.5), s.NoShrink(true))
						})
					})
				}
			})
		})
	})

	ui.Dynamic(func() {
		inIDs := incomingMemo.Get()
		if len(inIDs) == 0 {
			return
		}
		ui.Column().Key("reader-backlinks-section").Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Height(2), s.NoShrink(true))
			horizontalRule(p)
			sectionLabel(p, icBacklink, fmt.Sprintf("被引用 · %d", len(inIDs))).Style(s.Padding(2, 2, 0))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.NoShrink(true)).Children(func() {
				for _, srcID := range inIDs {
					src, ok := a.tree.notes[srcID]
					if !ok {
						continue
					}
					sid := srcID
					srcTitle := noteTitle(src)
					ui.ButtonBase().Key("backlink-"+sid).Style(
						s.Height(chipH), s.Padding(0, 11), s.Radius(99), s.Align(s.Center), s.Gap(4), s.NoShrink(true),
						s.Background(p.shell), s.BorderWidth(1), s.BorderColor(p.rule), s.TextColor(p.secondary),
						s.Hover(s.Background(p.tint), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
						s.Pressed(s.Background(p.pressed), s.BorderColor(p.tintBorder), s.TextColor(p.accent)),
						pressPoseAttr(false),
					).Label("跳转到引用笔记 " + srcTitle).FocusRingColor(p.accent).
						OnClick(func() {
							a.openNote(sid)
							a.notify()
						}).Children(func() {
						ui.Text(srcTitle).Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(chipMaxW))
						ui.Icon(icExternalLink).Style(s.Width(11), s.Height(11), s.TextColor(p.quiet), s.NoShrink(true))
					})
				}
			})
		})
	})
}

func (a *workspace) editorLinksSection(p palette, width, pad float32) {
	excludeID := ""
	if a.editMode == editNote {
		excludeID = a.selected
	}
	draftLinksSig := ui.NewSignalFunc(slices.Clone(a.draftLinks), slices.Equal)
	linkedSet := ui.NewSet(a.draftLinks...)
	linkOpenSig := ui.NewSignal(false)
	linkQuerySig := ui.NewSignal("")
	touch := a.touchUI()
	chipH := float32(28)
	unlinkW := float32(24)
	if touch {
		chipH = 34
		unlinkW = 30
	}
	chipMaxW := min(float32(220), max(float32(60), width-2*pad-76))

	toggleDraftLink := func(id string) {
		if idx := slices.Index(a.draftLinks, id); idx >= 0 {
			a.draftLinks = slices.Delete(a.draftLinks, idx, idx+1)
			linkedSet.Delete(id)
		} else {
			a.draftLinks = append(a.draftLinks, id)
			linkedSet.Add(id)
		}
		draftLinksSig.Set(slices.Clone(a.draftLinks))
		a.notify()
	}

	ui.Column().Key("editor-links-section").Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Justify(s.SpaceBetween), s.Align(s.Center), s.Gap(8)).Children(func() {
			ui.Text(func() string {
				n := len(draftLinksSig.Get())
				if n == 0 {
					return "关联笔记"
				}
				return fmt.Sprintf("关联笔记 · %d", n)
			}).Style(s.FontSize(12), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.secondary))
			addBtn := ui.ButtonBase().Key("ed-add-link").Style(
				s.Height(settingButtonHeight(touch)), s.Padding(0, 10), s.Radius(99),
				s.Background(p.tint), s.BorderWidth(1), s.BorderColor(p.tintBorder), s.TextColor(p.accent),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.Hover(s.Background(p.hover)),
				s.Pressed(s.Background(p.pressed)),
				touchHitSlop(touch, 44, settingButtonHeight(touch)),
				pressPoseAttr(false),
			).Label("添加关联").Tooltip("添加关联笔记").FocusRingColor(p.accent).OnClick(func() {
				next := !linkOpenSig.Peek()
				if next {
					linkQuerySig.Set("")
				}
				linkOpenSig.Set(next)
			})
			addBtn.Children(func() {
				ui.Text("+ 添加关联").Style(s.FontSize(12), s.FontWeight(550), s.SingleLine(true))
			})
			a.renderLinkPickerPopover(
				p, addBtn, linkOpenSig, linkQuerySig,
				"ed-link-popover", "ed-link-opt", excludeID, width-2*pad,
				linkedSet,
				toggleDraftLink,
			)
		})
		ui.Dynamic(func() {
			ids := draftLinksSig.Get()
			if len(ids) == 0 {
				return
			}
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6)).Children(func() {
				for _, targetID := range ids {
					target, ok := a.tree.notes[targetID]
					if !ok {
						continue
					}
					tid := targetID
					targetTitle := noteTitle(target)
					ui.Row().Key("ed-link-chip-"+tid).Style(
						s.Height(chipH), s.Padding(0, 2, 0, 10), s.Radius(99), s.Align(s.Center), s.Gap(2), s.NoShrink(true),
						s.Background(p.shell), s.BorderWidth(1), s.BorderColor(p.rule),
					).Children(func() {
						ui.Text(targetTitle).Style(s.FontSize(12), s.FontWeight(550), s.TextColor(p.ink), s.SingleLine(true), s.Ellipsis("…"), s.MaxWidth(chipMaxW))
						ui.ButtonBase().Key("ed-unlink-"+tid).Style(
							s.Width(unlinkW), s.Height(s.Fill), s.Radius(99), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.TextColor(p.quiet),
							s.Hover(s.Background(p.hover), s.TextColor(p.ink)),
							s.Pressed(s.Background(p.pressed), s.TextColor(p.ink)),
							touchHitSlop(touch, 44, chipH),
							pressPoseAttr(false),
						).Label("移除关联 " + targetTitle).Tooltip("移除关联").FocusRingColor(p.accent).
							OnClick(func() {
								toggleDraftLink(tid)
							}).Children(func() {
							ui.Icon(icClose).Style(s.Width(10.5), s.Height(10.5), s.NoShrink(true))
						})
					})
				}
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
