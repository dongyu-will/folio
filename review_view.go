package main

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *workspace) toggleReciteMode() {
	a.reciteMode = !a.reciteMode
	if !a.reciteMode {
		a.revealedMasks = nil
		a.revealedNotes = nil
	}
	hapticSelection()
}

func (a *workspace) setMaskRevealed(key string, revealed bool) {
	if a.revealedMasks == nil {
		a.revealedMasks = make(map[string]bool)
	}
	if revealed {
		a.revealedMasks[key] = true
	} else {
		delete(a.revealedMasks, key)
	}
}

func (a *workspace) setNoteRevealed(id string, revealed bool) {
	if a.revealedNotes == nil {
		a.revealedNotes = make(map[string]bool)
	}
	if revealed {
		a.revealedNotes[id] = true
	} else {
		delete(a.revealedNotes, id)
	}
}

func (a *workspace) noteHasReviewBody(n notebook.Note) bool {
	return slices.ContainsFunc([]string{n.Body, n.Excerpt}, func(s string) bool { return strings.TrimSpace(s) != "" }) ||
		n.Clip != "" || len(noteCardImages(n)) > 0 || blockHasAnyText(n)
}

func blockHasAnyText(n notebook.Note) bool {
	for _, b := range n.Blocks {
		if blockPlainText(b) != "" {
			return true
		}
	}
	return false
}

func (a *workspace) collectReviewCandidates() []string {
	var base []string
	switch {
	case a.hasActiveFilter() || a.query != "":
		base = a.searchNotes()
	case a.scope != "":
		seen := map[string]bool{}
		var walk func(id string)
		walk = func(id string) {
			if seen[id] {
				return
			}
			seen[id] = true
			if id != a.tree.root {
				base = append(base, id)
			}
			for _, cid := range a.tree.kids[id] {
				walk(cid)
			}
		}
		walk(a.scope)
	default:
		base = a.tree.order
	}
	var out []string
	for _, id := range base {
		n, ok := a.tree.notes[id]
		if !ok {
			continue
		}
		if a.noteHasReviewBody(n) {
			out = append(out, id)
		}
	}
	return out
}

func (a *workspace) startReview() {
	if a.bookID == "" || a.editing() {
		return
	}
	queue := a.collectReviewCandidates()
	if len(queue) == 0 {
		a.showMessage("当前没有可供背诵的内容卡片", false)
		a.notify()
		return
	}
	a.cardMenuOpen = false
	a.reviewQueue = queue
	a.reviewIndex = 0
	a.reviewRevealed = false
	a.reviewDir = 0
	a.reviewStep++
	a.reviewKnown = make(map[string]bool)
	a.reviewOpen = true
	hapticSelection()
	a.notify()
}

func (a *workspace) shuffleReview() {
	if len(a.reviewQueue)-a.reviewIndex <= 1 {
		return
	}
	rem := a.reviewQueue[a.reviewIndex:]
	rand.Shuffle(len(rem), func(i, j int) { rem[i], rem[j] = rem[j], rem[i] })
	a.reviewRevealed = false
	a.reviewDir = 0
	a.reviewStep++
	hapticLight()
	a.notify()
}

func (a *workspace) markReviewCard(known bool) {
	if a.reviewIndex < 0 || a.reviewIndex >= len(a.reviewQueue) {
		return
	}
	curID := a.reviewQueue[a.reviewIndex]
	if known {
		if a.reviewKnown == nil {
			a.reviewKnown = make(map[string]bool)
		}
		a.reviewKnown[curID] = true
		a.reviewIndex++
		a.reviewRevealed = false
		a.reviewDir = 1
		a.reviewStep++
		hapticSuccess()
		return
	}
	if len(a.reviewQueue)-a.reviewIndex > 1 {
		a.reviewQueue = append(append(slices.Clone(a.reviewQueue[:a.reviewIndex]), a.reviewQueue[a.reviewIndex+1:]...), curID)
	}
	a.reviewRevealed = false
	a.reviewDir = 1
	a.reviewStep++
	hapticLight()
}

func (a *workspace) reviewModal(p palette, paneW, paneH float32) {
	modalW, modalH := modalDimensions(paneW, paneH, 96, 520, 760, 56, 460, 680)
	closeReview := func() {
		a.reviewOpen = false
		a.notify()
	}

	ui.ButtonBase().Key("review-modal-scrim").Style(
		style.Position(style.Absolute), style.Left(0), style.Top(0), style.Right(0), style.Bottom(0),
		style.Background(p.scrim), trScrim,
	).Label("关闭抽卡背诵").OnClick(closeReview)
	ui.Column().Key("review-modal-card").Style(
		style.ZIndex(16), style.Width(modalW), style.Height(modalH),
		style.Radius(14), style.Overflow(style.Clip),
		style.Background(p.elevated), style.BorderWidth(1), style.BorderColor(p.border),
		style.Shadow(
			style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
			style.BoxShadow{X: 0, Y: 20, Blur: 48, Spread: -10, Color: p.modalShadow},
		),
		trModalCard,
	).Children(func() {
		ui.Row().Style(style.Height(50), style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 16, 0, 16), style.Gap(8), style.Align(style.Center), style.Background(p.surface)).Children(func() {
			ui.Icon(icBook).Style(style.Width(15), style.Height(15), style.TextColor(p.accent), style.NoShrink(true))
			ui.Text("抽卡背诵").Style(style.FontSize(14), style.FontWeight(650), style.TextColor(p.ink), style.SingleLine(true))
			ui.Dynamic(func() {
				a.trackUI()
				total := len(a.reviewQueue)
				curNum := min(a.reviewIndex+1, total)
				badgePill(p, fmt.Sprintf("第 %d / %d 张 · 已掌握 %d", curNum, total, len(a.reviewKnown)))
			})
			ui.Box().Style(style.Grow(1), style.MinWidth(0))
			ui.Show(func() bool {
				a.trackUI()
				return a.reviewIndex < len(a.reviewQueue)-1
			}, func() {
				pillButton(p, "随机打乱", icLayers, false, false, func() {
					a.shuffleReview()
					a.notify()
				}).Style(style.Height(28))
			})
			iconButton(p, icClose, "关闭抽卡背诵", false, false, closeReview)
		})
		horizontalRule(p)

		ui.Box().Key("review-stage").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.Overflow(style.Clip)).
			ChildExit(childExitSlide(float32(a.reviewDir))...).Children(func() {
			ui.DynamicOn(func() string {
				a.trackUI()
				return fmt.Sprintf("%d:%d:%v", a.reviewStep, a.reviewIndex, a.reviewRevealed)
			}, func(_ string) {
				dir := float32(a.reviewDir)
				if a.reviewIndex >= len(a.reviewQueue) {
					ui.Column().Key("review-complete").Style(
						style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill),
						style.Align(style.Center), style.Justify(style.Center), style.Padding(28), style.Gap(14),
						trPageSlide(dir),
					).Children(func() {
						ui.Icon(icCheck).Style(
							style.Width(32), style.Height(32), style.TextColor(p.accent),
							style.Enter(style.Scale(0.7), style.Opacity(0.6)),
							ui.Animate(&ui.Transition{Pose: true, Opacity: true, Animation: animControl}),
						)
						ui.Text("本轮背诵已完成").Style(style.FontSize(19), style.FontWeight(700), style.TextColor(p.ink))
						ui.Textf("共巩固 %d 张笔记卡片", len(a.reviewQueue)).Style(style.FontSize(13), style.TextColor(p.quiet))
						ui.Row().Style(style.Gap(10), style.Padding(8, 0, 0)).Children(func() {
							pillButton(p, "重新开始", icUpdateRefresh, false, false, func() {
								a.reviewIndex = 0
								a.reviewRevealed = false
								a.reviewKnown = make(map[string]bool)
								a.reviewDir = -1
								a.reviewStep++
								a.notify()
							}).Style(style.Height(34))
							primaryButton(p, "完成", nil, false, closeReview).Style(style.Height(34))
						})
					})
					return
				}

				curID := a.reviewQueue[a.reviewIndex]
				n := a.tree.notes[curID]
				cardKey := fmt.Sprintf("review-card-%d-%d", a.reviewStep, a.reviewIndex)
				ui.ScrollView().Key(cardKey).Style(
					style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill),
					style.Padding(20, 24), style.Gap(12), trPageSlide(dir),
				).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
						if pid := a.tree.parent[curID]; pid != "" && pid != a.tree.root {
							badgePill(p, noteTitle(a.tree.notes[pid]))
						}
						if n.Page != nil && *n.Page > 0 && len(a.tree.book.Documents) > 0 {
							pillButton(p, fmt.Sprintf("第 %d 页 ↗", *n.Page), icPage, false, false, func() {
								a.reviewOpen = false
								a.jumpToNotePDF(n)
								a.notify()
								a.notifyPDF()
							}).Style(style.Height(24))
						}
					})
					ui.Text(noteTitle(n)).Style(style.FontSize(20), style.FontWeight(700), style.TextColor(p.ink), style.LineHeight(1.3))
					if len(n.Tags) > 0 {
						tagPillsRowAction(p, n.Tags, nil)
					}
					horizontalRule(p)
					if !a.reviewRevealed {
						ui.ButtonBase().Key("review-reveal-box").Style(
							style.Width(style.Fill), style.MinHeight(140), style.Radius(12),
							style.Align(style.Center), style.Justify(style.Center),
							style.Background(p.tint), style.BorderWidth(1), style.BorderColor(p.tintBorder),
							trCrossfadePress,
						).Label("显示答案（空格）").FocusRingColor(p.accent).OnClick(func() {
							a.reviewRevealed = true
							hapticLight()
							a.notify()
						}).Children(func() {
							ui.Column().Style(style.Align(style.Center), style.Justify(style.Center), style.Gap(6)).Children(func() {
								ui.Text("点击显示答案").Style(style.FontSize(14), style.FontWeight(650), style.TextColor(p.accent))
								ui.Text("先回忆要点，再核对正文与附图（按空格键揭晓）").Style(style.FontSize(12), style.TextColor(p.secondary))
							})
						})
					} else {
						ui.Column().Key("review-answer-body").Style(style.Width(style.Fill), style.Gap(12), style.NoShrink(true), trCrossfade).Children(func() {
							a.noteContent(p, n, modalW-52)
						})
					}
				})
			})
		})

		ui.Show(func() bool {
			a.trackUI()
			return a.reviewIndex < len(a.reviewQueue)
		}, func() {
			horizontalRule(p)
			ui.Box().Key("review-actions-host").Style(style.Height(56), style.Width(style.Fill), style.NoShrink(true), style.Background(p.surface)).Children(func() {
				ui.Show(func() bool {
					a.trackUI()
					return !a.reviewRevealed
				}, func() {
					ui.Row().Key("review-actions-hidden").Style(style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill), style.Padding(0, 20, 0, 20), style.Gap(10), style.Align(style.Center), style.Justify(style.Center), trCrossfade).Children(func() {
						primaryButton(p, "显示答案", nil, false, func() {
							a.reviewRevealed = true
							hapticLight()
							a.notify()
						}).Style(style.Height(34))
					})
				}, func() {
					ui.Row().Key("review-actions-revealed").Style(style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill), style.Padding(0, 20, 0, 20), style.Gap(10), style.Align(style.Center), style.Justify(style.Center), trCrossfade).Children(func() {
						pillButton(p, "再记一遍", icUpdateRefresh, true, false, func() {
							a.markReviewCard(false)
							a.notify()
						}).Style(style.Height(34))
						primaryButton(p, "已掌握", icCheck, false, func() {
							a.markReviewCard(true)
							a.notify()
						}).Style(style.Height(34))
					})
				})
			})
		})
	})
}
