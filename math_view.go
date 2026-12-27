package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/dongyu-will/folio/internal/notebook"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type richRenderOpts struct {
	maxWidth    float32
	compact     bool
	onOpenFigra func(dsl string)
	onCopy      func(text string)
}

func renderRichContent(p palette, text string, fontSize, lineHeight float32, selectable bool, opts richRenderOpts) {
	if strings.TrimSpace(text) == "" {
		return
	}
	if !mathfmt.HasMathOrFigra(text) {
		renderPlainTextOnly(p, text, fontSize, lineHeight, selectable)
		return
	}
	ensureMathFontsRegistered()
	blocks := mathfmt.ParseBlocks(text)
	if len(blocks) == 0 {
		renderPlainTextOnly(p, text, fontSize, lineHeight, selectable)
		return
	}
	if len(blocks) == 1 && blocks[0].Kind == mathfmt.BlockParagraph && !paragraphHasSpecialRuns(blocks[0].Inlines) {
		renderPlainTextOnly(p, text, fontSize, lineHeight, selectable)
		return
	}

	gap := float32(10)
	if opts.compact {
		gap = 6
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(gap)).Children(func() {
		for _, blk := range blocks {
			switch blk.Kind {
			case mathfmt.BlockParagraph:
				renderRichParagraph(p, blk.Inlines, fontSize, lineHeight, selectable, opts)
			case mathfmt.BlockDisplayMath:
				renderDisplayMathBlock(p, blk.Latex, fontSize, selectable, opts)
			case mathfmt.BlockFigra:
				renderFigraBlock(p, blk.Source, opts)
			}
		}
	})
}

type styledSpanRange struct {
	start int
	end   int
	span  notebook.TextSpan
}

func renderStyledRichContent(p palette, blk notebook.ContentBlock, fontSize, lineHeight float32, selectable bool, opts richRenderOpts) {
	ranges := make([]styledSpanRange, 0, len(blk.Spans))
	var sb strings.Builder
	pos := 0
	for _, sp := range blk.Spans {
		if sp.Text == "" {
			continue
		}
		norm := strings.ReplaceAll(sp.Text, "\r\n", "\n")
		sb.WriteString(norm)
		ranges = append(ranges, styledSpanRange{start: pos, end: pos + len(norm), span: sp})
		pos += len(norm)
	}
	fullText := sb.String()
	if strings.TrimSpace(fullText) == "" {
		return
	}
	if !mathfmt.HasMathOrFigra(fullText) {
		if uiSpans := buildUISpans(p, blk.Spans, fontSize); len(uiSpans) > 0 {
			el := ui.Spans(uiSpans).Style(s.Width(s.Fill), s.NoShrink(true), s.FontSize(fontSize), s.LineHeight(lineHeight), s.TextColor(p.ink))
			if selectable {
				el.Selectable()
			}
			return
		}
		renderPlainTextOnly(p, fullText, fontSize, lineHeight, selectable)
		return
	}
	ensureMathFontsRegistered()
	blocks := mathfmt.ParseBlocks(fullText)
	if len(blocks) == 0 {
		renderPlainTextOnly(p, fullText, fontSize, lineHeight, selectable)
		return
	}
	dominant := dominantSpanFontSize(blk.Spans)
	gap := float32(10)
	if opts.compact {
		gap = 6
	}
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(gap)).Children(func() {
		for _, mb := range blocks {
			switch mb.Kind {
			case mathfmt.BlockParagraph:
				renderStyledRichParagraph(p, ranges, dominant, mb, fontSize, lineHeight, selectable, opts)
			case mathfmt.BlockDisplayMath:
				renderDisplayMathBlock(p, mb.Latex, fontSize, selectable, opts)
			case mathfmt.BlockFigra:
				renderFigraBlock(p, mb.Source, opts)
			}
		}
	})
}

func sliceSpanRanges(ranges []styledSpanRange, start, end int) []notebook.TextSpan {
	if end <= start {
		return nil
	}
	var out []notebook.TextSpan
	for _, sr := range ranges {
		if sr.end <= start || sr.start >= end {
			continue
		}
		cs := max(sr.start, start) - sr.start
		ce := min(sr.end, end) - sr.start
		norm := strings.ReplaceAll(sr.span.Text, "\r\n", "\n")
		if cs >= ce || ce > len(norm) {
			continue
		}
		sub := sr.span
		sub.Text = norm[cs:ce]
		out = append(out, sub)
	}
	return out
}

func spanAtOffset(ranges []styledSpanRange, offset int) (notebook.TextSpan, bool) {
	for _, sr := range ranges {
		if offset >= sr.start && offset < sr.end {
			return sr.span, true
		}
	}
	return notebook.TextSpan{}, false
}

func emitStyledInlineTextRuns(p palette, text string, sp notebook.TextSpan, sz float32) {
	txt := normalizeEmojiText(text)
	fg := richTextColor(p, sp.Color)
	hasBg := sp.Bg != ""
	var bgColor s.Color
	if hasBg {
		bgColor = richBgColor(p, sp.Bg)
	}
	buildAttr := func(emojiFont bool) s.Attr {
		attrs := make([]s.Attr, 0, 7)
		attrs = append(attrs, s.FontSize(sz), s.Underline(sp.Underline), s.TextColor(fg))
		if emojiFont {
			attrs = append(attrs, s.Font("Segoe UI Emoji"))
		} else {
			attrs = append(attrs, s.Italic(sp.Italic))
			if sp.Bold {
				attrs = append(attrs, s.FontWeight(650))
			}
		}
		if hasBg {
			attrs = append(attrs, s.Background(bgColor), s.Radius(max(2, sz*0.2)))
		}
		return s.Of(attrs...)
	}
	if parts := splitWindowsEmojiParts(txt); len(parts) > 0 {
		for _, part := range parts {
			ui.Text(part.text).Style(buildAttr(part.emojiFont))
		}
		return
	}
	ui.Text(txt).Style(buildAttr(false))
}

type asyncMathState struct {
	ready  bool
	layout mathfmt.MathLayout
}

type asyncFigraState struct {
	ready bool
	fig   mathfmt.FigraRender
}

func emitInlineMathCopyNode(latex string) {
	// Keep raw LaTeX source in a zero-sized invisible text node so MyGo's
	// inline text selection/copy preserves "$...$" verbatim.
	ui.Text("$"+latex+"$").Style(
		s.Position(s.Absolute),
		s.Left(0),
		s.Top(0),
		s.Width(0),
		s.Height(0),
		s.Opacity(0),
		s.Overflow(s.Clip),
	)
}

func emitResolvedInlineMath(key, latex string, layout mathfmt.MathLayout, ink, errInk s.Color, opts richRenderOpts) {
	if !layout.OK || layout.Width <= 0 {
		ui.Text("$" + latex + "$").Style(s.TextColor(errInk))
		return
	}
	sc := float32(1)
	if opts.maxWidth > 24 && float32(layout.Width) > opts.maxWidth-4 {
		sc = (opts.maxWidth - 4) / float32(layout.Width)
	}
	asc := max(float32(layout.Ascent)*sc, 1)
	desc := max(float32(layout.Descent)*sc, 0)
	w := max(float32(layout.Width)*sc, 2)
	h := asc + desc
	ui.Box().Key(key).Style(
		s.Width(w),
		s.Height(h),
		s.BaselineShift(-desc),
		s.Margin(0, 1),
	).Label(latex).Draw(func(pr *ui.Painter, rect ui.Rect) {
		paintMathLayout(pr, rect.X, rect.Y+asc, layout, ink, sc)
	}).Children(func() {
		emitInlineMathCopyNode(latex)
	})
}

func emitInlineMathBox(key string, latex string, fontSize float32, ink, errInk s.Color, opts richRenderOpts) {
	if cached, ok := mathfmt.PeekMathCache(latex, false, fontSize); ok {
		emitResolvedInlineMath(key, latex, cached, ink, errInk, opts)
		return
	}
	c := ui.Current()
	resSig := ui.NewSignalFunc(asyncMathState{}, nil)
	var canceled atomic.Bool
	cached, hit, cancelTask := mathfmt.RenderMathAsync(latex, false, fontSize, func(out mathfmt.MathLayout) {
		if canceled.Load() || c == nil {
			return
		}
		c.Post(func() {
			if canceled.Load() {
				return
			}
			resSig.Set(asyncMathState{ready: true, layout: out})
		})
	})
	if hit {
		emitResolvedInlineMath(key, latex, cached, ink, errInk, opts)
		return
	}
	ui.OnCleanup(func() {
		canceled.Store(true)
		if cancelTask != nil {
			cancelTask()
		}
	})
	ui.Dynamic(func() {
		st := resSig.Get()
		if st.ready {
			emitResolvedInlineMath(key, latex, st.layout, ink, errInk, opts)
			return
		}
		ew, eh := mathfmt.EstimateMathSize(latex, false, fontSize)
		if opts.maxWidth > 24 && ew > opts.maxWidth-4 {
			sc := (opts.maxWidth - 4) / ew
			ew *= sc
			eh *= sc
		}
		w := max(ew, 8)
		h := max(eh, fontSize*1.1)
		ui.Box().Key(key+"-ph").Style(
			s.Width(w),
			s.Height(h),
			s.BaselineShift(-h*0.2),
			s.Margin(0, 1),
			s.Radius(4),
			s.Background(ink.Alpha(.08)),
		).Label(latex).Children(func() {
			emitInlineMathCopyNode(latex)
		})
	})
}

func paragraphHasSpecialRuns(runs []mathfmt.InlineRun) bool {
	for _, r := range runs {
		if r.Kind == mathfmt.InlineMath || r.Kind == mathfmt.InlineCode {
			return true
		}
	}
	return false
}

func renderRichParagraph(p palette, runs []mathfmt.InlineRun, fontSize, lineHeight float32, selectable bool, opts richRenderOpts) {
	if len(runs) == 0 {
		return
	}
	if !paragraphHasSpecialRuns(runs) {
		var sb strings.Builder
		for _, r := range runs {
			sb.WriteString(r.Text)
		}
		renderPlainTextOnly(p, sb.String(), fontSize, lineHeight, selectable)
		return
	}

	el := ui.RichText(func() {
		for i, run := range runs {
			switch run.Kind {
			case mathfmt.InlineText:
				if run.Text != "" {
					ui.Text(normalizeEmojiText(run.Text))
				}
			case mathfmt.InlineCode:
				ui.Text(run.Text).Style(
					s.Background(p.inputBg),
					s.Radius(4),
					s.Padding(0, 4),
				)
			case mathfmt.InlineMath:
				emitInlineMathBox(fmt.Sprintf("imath-%d", i), run.Latex, fontSize, p.ink, p.danger, opts)
			}
		}
	}).Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.FontSize(fontSize),
		s.LineHeight(lineHeight),
		s.TextColor(p.ink),
	)
	if selectable {
		el.Selectable()
	}
}

func renderStyledRichParagraph(
	p palette,
	ranges []styledSpanRange,
	dominant float32,
	mb mathfmt.Block,
	fontSize, lineHeight float32,
	selectable bool,
	opts richRenderOpts,
) {
	if len(mb.Inlines) == 0 {
		return
	}
	if !paragraphHasSpecialRuns(mb.Inlines) {
		subSpans := sliceSpanRanges(ranges, mb.Start, mb.End)
		if uiSpans := buildUISpans(p, subSpans, fontSize); len(uiSpans) > 0 {
			el := ui.Spans(uiSpans).Style(s.Width(s.Fill), s.NoShrink(true), s.FontSize(fontSize), s.LineHeight(lineHeight), s.TextColor(p.ink))
			if selectable {
				el.Selectable()
			}
			return
		}
	}

	el := ui.RichText(func() {
		for i, run := range mb.Inlines {
			absStart := mb.Start + run.Start
			absEnd := mb.Start + run.End
			switch run.Kind {
			case mathfmt.InlineText:
				if run.Text == "" {
					continue
				}
				subSpans := sliceSpanRanges(ranges, absStart, absEnd)
				if absEnd-absStart == len(run.Text) && len(subSpans) > 0 {
					for _, sp := range subSpans {
						if sp.Text == "" {
							continue
						}
						emitStyledInlineTextRuns(p, sp.Text, sp, fontSize*spanFontScale(sp, dominant))
					}
				} else if sp, ok := spanAtOffset(ranges, absStart); ok {
					emitStyledInlineTextRuns(p, run.Text, sp, fontSize*spanFontScale(sp, dominant))
				} else {
					ui.Text(normalizeEmojiText(run.Text))
				}
			case mathfmt.InlineCode:
				ui.Text(run.Text).Style(
					s.Background(p.inputBg),
					s.Radius(4),
					s.Padding(0, 4),
				)
			case mathfmt.InlineMath:
				fg := p.ink
				sz := fontSize
				if sp, ok := spanAtOffset(ranges, absStart); ok {
					fg = richTextColor(p, sp.Color)
					sz = fontSize * spanFontScale(sp, dominant)
				}
				emitInlineMathBox(fmt.Sprintf("simath-%d", i), run.Latex, sz, fg, p.danger, opts)
			}
		}
	}).Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.FontSize(fontSize),
		s.LineHeight(lineHeight),
		s.TextColor(p.ink),
	)
	if selectable {
		el.Selectable()
	}
}

func renderDisplayCopyButton(p palette, latex string, onCopy func(string)) {
	src := "$$\n" + latex + "\n$$"
	ui.ButtonBase().Label("复制 LaTeX").Style(
		s.NoShrink(true), s.Padding(3, 8), s.Radius(6),
		s.Background(p.badgeBg), s.BorderWidth(1), s.BorderColor(p.rule),
		s.Hover(s.BorderColor(p.accent.Alpha(.5)), s.Background(p.inputBg)),
		touchHitSlop(isMobilePlatform(), 44, 24),
		pressPoseAttr(false),
	).OnClick(func() {
		onCopy(src)
	}).Children(func() {
		ui.Text("复制 LaTeX").Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.secondary), s.SingleLine(true))
	})
}

func renderResolvedDisplayMathBlock(p palette, latex string, layout mathfmt.MathLayout, selectable bool, opts richRenderOpts) {
	if !layout.OK || layout.Width <= 0 {
		ui.Column().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 10), s.Radius(8),
			s.Background(p.dangerWash), s.BorderWidth(1), s.BorderColor(p.danger.Alpha(.35)),
			s.Gap(3),
		).Children(func() {
			ui.Text("公式解析失败").Style(s.FontSize(11.5), s.FontWeight(600), s.TextColor(p.danger))
			ui.Text(latex).Style(s.FontSize(12), s.TextColor(p.secondary))
		})
		return
	}
	showCopy := selectable && !opts.compact && opts.onCopy != nil
	availW := opts.maxWidth
	if showCopy && availW > 120 {
		availW -= 76
	}
	sc := float32(1)
	if availW > 24 && float32(layout.Width) > availW-16 {
		sc = (availW - 16) / float32(layout.Width)
	}
	w := max(float32(layout.Width)*sc, 2)
	asc := max(float32(layout.Ascent)*sc, 1)
	desc := max(float32(layout.Descent)*sc, 0)
	h := max(asc+desc, 4)

	padV := float32(4)
	if opts.compact {
		padV = 2
	}
	ui.Row().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Align(s.Center),
		s.Gap(8),
		s.Padding(padV, 0),
	).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(w), s.Height(h)).Label(latex).Draw(func(pr *ui.Painter, rect ui.Rect) {
				paintMathLayout(pr, rect.X, rect.Y+asc, layout, p.ink, sc)
			})
		})
		if showCopy {
			renderDisplayCopyButton(p, latex, opts.onCopy)
		}
	})
}

func renderDisplayMathBlock(p palette, latex string, fontSize float32, selectable bool, opts richRenderOpts) {
	mathFS := fontSize * 1.12
	if cached, ok := mathfmt.PeekMathCache(latex, true, mathFS); ok {
		renderResolvedDisplayMathBlock(p, latex, cached, selectable, opts)
		return
	}
	c := ui.Current()
	resSig := ui.NewSignalFunc(asyncMathState{}, nil)
	var canceled atomic.Bool
	cached, hit, cancelTask := mathfmt.RenderMathAsync(latex, true, mathFS, func(out mathfmt.MathLayout) {
		if canceled.Load() || c == nil {
			return
		}
		c.Post(func() {
			if canceled.Load() {
				return
			}
			resSig.Set(asyncMathState{ready: true, layout: out})
		})
	})
	if hit {
		renderResolvedDisplayMathBlock(p, latex, cached, selectable, opts)
		return
	}
	ui.OnCleanup(func() {
		canceled.Store(true)
		if cancelTask != nil {
			cancelTask()
		}
	})
	ui.Dynamic(func() {
		st := resSig.Get()
		if st.ready {
			renderResolvedDisplayMathBlock(p, latex, st.layout, selectable, opts)
			return
		}
		showCopy := selectable && !opts.compact && opts.onCopy != nil
		ew, eh := mathfmt.EstimateMathSize(latex, true, fontSize)
		availW := opts.maxWidth
		if showCopy && availW > 120 {
			availW -= 76
		}
		if availW > 24 && ew > availW-16 {
			sc := (availW - 16) / ew
			ew *= sc
			eh *= sc
		}
		padV := float32(4)
		if opts.compact {
			padV = 2
		}
		ui.Row().Style(
			s.Width(s.Fill),
			s.NoShrink(true),
			s.Align(s.Center),
			s.Gap(8),
			s.Padding(padV, 0),
		).Children(func() {
			ui.Box().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center)).Children(func() {
				ui.Box().Style(
					s.Width(max(ew, 32)),
					s.Height(max(eh, fontSize*1.6)),
					s.Radius(6),
					s.Background(p.ink.Alpha(.06)),
				).Label(latex)
			})
			if showCopy {
				renderDisplayCopyButton(p, latex, opts.onCopy)
			}
		})
	})
}

func figraInlineHint(meta mathfmt.FigraMeta) string {
	switch {
	case meta.Has3D:
		return "3D · 点击交互"
	case meta.ParamCount > 0 && meta.StepCount > 0:
		return "参数与分步 · 点击交互"
	case meta.ParamCount > 0:
		return "可调参数 · 点击交互"
	case meta.StepCount > 0:
		return "分步演示 · 点击交互"
	default:
		return ""
	}
}

func figraInlineDims(figW, figH float64, opts richRenderOpts) (drawW, drawH float32) {
	if opts.compact {
		availW := opts.maxWidth
		if availW <= 0 {
			availW = 220
		}
		drawW = max(24, availW-12)
		drawH = clamp(drawW*float32(figH)/max(1, float32(figW)), 48, 140)
		return drawW, drawH
	}
	availW := opts.maxWidth
	if availW <= 0 {
		availW = 540
	}
	drawW = min(max(80, availW-22), float32(figW))
	drawH = max(48, drawW*float32(figH)/max(1, float32(figW)))
	const maxInlineH = float32(380)
	if drawH > maxInlineH {
		drawH = maxInlineH
		drawW = max(48, drawH*float32(figW)/max(1, float32(figH)))
	}
	return drawW, drawH
}

func renderResolvedFigraBlock(p palette, dsl string, fig mathfmt.FigraRender, opts richRenderOpts) {
	if !fig.OK {
		isRuntime := fig.RuntimeErr != ""
		title := "Figra 图表语法有误"
		errMsg := "请检查 Figra 语法"
		if isRuntime {
			title = "Figra 渲染器暂不可用"
			errMsg = friendlyError(errors.New(fig.RuntimeErr))
		} else if len(fig.Errors) > 0 {
			e := fig.Errors[0]
			errMsg = fmt.Sprintf("第 %d 行：%s", e.Line, e.Message)
		}
		if opts.compact {
			ui.Row().Style(
				s.AlignSelf(s.Start), s.Padding(3, 8), s.Radius(6),
				s.Background(p.dangerWash), s.BorderWidth(1), s.BorderColor(p.danger.Alpha(.35)),
			).Children(func() {
				ui.Text(title).Style(s.FontSize(11), s.FontWeight(600), s.TextColor(p.danger))
			})
			return
		}
		ui.Column().Style(
			s.Width(s.Fill), s.NoShrink(true), s.Padding(8, 12), s.Radius(8),
			s.Background(p.dangerWash), s.BorderWidth(1), s.BorderColor(p.danger.Alpha(.35)),
			s.Gap(3),
		).Children(func() {
			ui.Text(title).Style(s.FontSize(12), s.FontWeight(600), s.TextColor(p.danger))
			ui.Text(errMsg).Style(s.FontSize(11.5), s.TextColor(p.secondary))
		})
		return
	}

	drawW, drawH := figraInlineDims(fig.Width, fig.Height, opts)
	if opts.compact {
		availW := opts.maxWidth
		if availW <= 0 {
			availW = 220
		}
		ui.Box().Style(
			s.Width(availW), s.NoShrink(true), s.Padding(5), s.Radius(6),
			s.Align(s.Center), s.Justify(s.Center),
			s.Background(p.mediaPaper), s.BorderWidth(1), s.BorderColor(p.rule),
		).Children(func() {
			ui.Box().Style(s.Width(drawW), s.Height(drawH)).Draw(func(pr *ui.Painter, rect ui.Rect) {
				paintFigraDiagram(pr, rect, fig, p.ink)
			})
		})
		return
	}

	hint := figraInlineHint(fig.Meta)
	frame := ui.ButtonBase().Label("放大 Figra 图表").Style(
		s.AlignSelf(s.Start), s.NoShrink(true), s.Radius(10), s.Background(p.mediaPaper),
		s.BorderWidth(1), s.BorderColor(p.rule), s.Padding(10),
		s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.shadowSoft}),
		s.Hover(
			s.BorderColor(p.accent.Alpha(.5)),
			s.Shadow(s.BoxShadow{X: 0, Y: 4, Blur: 14, Spread: -2, Color: p.shadow}),
		),
		pressPoseAttr(opts.onOpenFigra == nil),
	).Disabled(opts.onOpenFigra == nil)
	if opts.onOpenFigra != nil {
		source := dsl
		frame.OnClick(func() {
			opts.onOpenFigra(source)
		})
	}
	frame.Children(func() {
		ui.Column().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Width(drawW), s.Height(drawH)).Draw(func(pr *ui.Painter, rect ui.Rect) {
				paintFigraDiagram(pr, rect, fig, p.ink)
			})
			if hint != "" {
				ui.Text(hint).Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.quiet), s.SingleLine(true))
			}
		})
	})
}

func renderFigraBlock(p palette, dsl string, opts richRenderOpts) {
	pal := figraPalette(p)
	if cached, ok := mathfmt.PeekFigraCache(dsl, p.dark, pal); ok {
		renderResolvedFigraBlock(p, dsl, cached, opts)
		return
	}
	c := ui.Current()
	resSig := ui.NewSignalFunc(asyncFigraState{}, nil)
	var canceled atomic.Bool
	cached, hit, cancelTask := mathfmt.RenderFigraAsync(dsl, p.dark, pal, func(out mathfmt.FigraRender) {
		if canceled.Load() || c == nil {
			return
		}
		c.Post(func() {
			if canceled.Load() {
				return
			}
			resSig.Set(asyncFigraState{ready: true, fig: out})
		})
	})
	if hit {
		renderResolvedFigraBlock(p, dsl, cached, opts)
		return
	}
	ui.OnCleanup(func() {
		canceled.Store(true)
		if cancelTask != nil {
			cancelTask()
		}
	})
	ui.Dynamic(func() {
		st := resSig.Get()
		if st.ready {
			renderResolvedFigraBlock(p, dsl, st.fig, opts)
			return
		}
		estW, estH := mathfmt.EstimateFigraSize(dsl)
		drawW, drawH := figraInlineDims(estW, estH, opts)
		if opts.compact {
			availW := opts.maxWidth
			if availW <= 0 {
				availW = 220
			}
			ui.Box().Style(
				s.Width(availW), s.NoShrink(true), s.Padding(5), s.Radius(6),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(p.mediaPaper), s.BorderWidth(1), s.BorderColor(p.rule),
			).Children(func() {
				ui.Box().Style(s.Width(drawW), s.Height(drawH), s.Radius(4), s.Background(p.ink.Alpha(.04)))
			})
			return
		}
		frame := ui.ButtonBase().Label("放大 Figra 图表").Style(
			s.AlignSelf(s.Start), s.NoShrink(true), s.Radius(10), s.Background(p.mediaPaper),
			s.BorderWidth(1), s.BorderColor(p.rule), s.Padding(10),
			s.Shadow(s.BoxShadow{X: 0, Y: 2, Blur: 8, Spread: -2, Color: p.shadowSoft}),
			pressPoseAttr(opts.onOpenFigra == nil),
		).Disabled(opts.onOpenFigra == nil)
		if opts.onOpenFigra != nil {
			source := dsl
			frame.OnClick(func() {
				opts.onOpenFigra(source)
			})
		}
		frame.Children(func() {
			ui.Row().Style(
				s.Width(drawW), s.Height(drawH), s.Radius(6), s.Gap(6),
				s.Align(s.Center), s.Justify(s.Center),
				s.Background(p.ink.Alpha(.03)),
			).Children(func() {
				ui.Spinner().Style(s.Width(13), s.Height(13), s.TextColor(p.quiet), s.NoShrink(true))
				ui.Text("图表加载中…").Style(s.FontSize(12), s.TextColor(p.quiet), s.SingleLine(true))
			})
		})
	})
}

func figraRenderFromSessionResp(resp mathfmt.SessionResp) mathfmt.FigraRender {
	if resp.OK && resp.Render != nil {
		return *resp.Render
	}
	return mathfmt.FigraRender{
		OK:         false,
		RuntimeErr: resp.RuntimeErr,
		Errors:     resp.Errors,
	}
}

func figraStateFromSessionResp(resp mathfmt.SessionResp) mathfmt.SessionState {
	if resp.State != nil {
		return *resp.State
	}
	return mathfmt.SessionState{}
}

func formatParamValue(v float64) string {
	s := strconv.FormatFloat(v, 'f', 2, 64)
	if strings.ContainsRune(s, '.') {
		s = strings.TrimRight(s, "0")
		s = strings.TrimRight(s, ".")
	}
	if s == "-0" {
		return "0"
	}
	return s
}

func figraStageHint(st mathfmt.SessionState, touch bool) string {
	zoomHint := "滚轮缩放"
	if touch {
		zoomHint = "双指缩放"
	}
	switch {
	case st.Has3D:
		return "拖拽旋转 · " + zoomHint
	case st.HasInteractivePoints:
		return "拖拽点或画布 · " + zoomHint
	default:
		return "拖拽平移 · " + zoomHint
	}
}

func screenToFigraCoords(localX, localY float32, stageBounds ui.Rect, fig mathfmt.FigraRender) (float64, float64, float32, bool) {
	localRect := ui.Rect{W: stageBounds.W, H: stageBounds.H}
	ox, oy, sc, _, _ := figraFittedRect(localRect, fig)
	if sc <= 0 {
		return 0, 0, 0, false
	}
	return float64(localX-ox) / float64(sc), float64(localY-oy) / float64(sc), sc, true
}

var newFigraSessionWorker = mathfmt.NewSessionWorker

func (a *workspace) figraPreviewView(
	getDims func() (float32, float32, bool),
	dsl string,
	onClose func(),
) (stepPrevFn, stepNextFn func()) {
	initDark := ui.Untrack(func() bool {
		_, _, d := getDims()
		return d
	})
	initPal := light
	if initDark {
		initPal = dark
	}
	initFigPal := figraPalette(initPal)
	estW, estH := mathfmt.EstimateFigraSize(dsl)
	initFig := mathfmt.FigraRender{Width: estW, Height: estH}
	if cached, ok := mathfmt.PeekFigraCache(dsl, initDark, initFigPal); ok {
		initFig = cached
	}

	renderSig := ui.NewSignalFunc(initFig, nil)
	renderRev := ui.NewSignal(0)
	stateSig := ui.NewSignalFunc(mathfmt.SessionState{}, nil)
	sessionReadySig := ui.NewSignal(false)
	sessionActiveSig := ui.NewSignal(false)

	var (
		paramSigs    map[string]*ui.Signal[float64]
		syncedParams map[string]float64
		canvasEl     ui.Element
		hasCanvas    bool
		closed       atomic.Bool
	)
	syncedDark := initDark

	applyResp := func(resp mathfmt.SessionResp, fromReset bool) {
		if !sessionReadySig.Peek() {
			sessionReadySig.Set(true)
			if resp.OK {
				sessionActiveSig.Set(true)
			}
		}
		if resp.OK {
			if resp.State != nil {
				stateSig.Set(*resp.State)
				if fromReset {
					for _, prm := range resp.State.Params {
						if syncedParams != nil {
							syncedParams[prm.ID] = prm.Value
						}
						if psig, ok := paramSigs[prm.ID]; ok {
							psig.Set(prm.Value)
						}
					}
				}
			}
			if resp.Render != nil {
				renderSig.Set(*resp.Render)
				renderRev.Update(func(v int) int { return v + 1 })
			}
		} else {
			renderSig.Set(figraRenderFromSessionResp(resp))
			renderRev.Update(func(v int) int { return v + 1 })
		}
	}

	c := ui.Current()
	var (
		worker     *mathfmt.SessionWorker
		sessionGen uint64
	)
	spawnWorker := func(isDark bool) {
		if closed.Load() {
			return
		}
		if worker != nil {
			worker.Close()
			worker = nil
		}
		sessionGen++
		gen := sessionGen
		syncedDark = isDark
		pal := light
		if isDark {
			pal = dark
		}
		worker = newFigraSessionWorker(dsl, isDark, figraPalette(pal), func(resp mathfmt.SessionResp, fromReset bool) {
			if closed.Load() || c == nil {
				return
			}
			c.Post(func() {
				if closed.Load() || gen != sessionGen {
					return
				}
				applyResp(resp, fromReset)
			})
		})
	}
	retrySession := func() {
		if closed.Load() {
			return
		}
		if worker != nil {
			worker.Close()
			worker = nil
		}
		sessionReadySig.Set(false)
		sessionActiveSig.Set(false)
		stateSig.Set(mathfmt.SessionState{})
		renderSig.Set(mathfmt.FigraRender{Width: estW, Height: estH})
		renderRev.Update(func(v int) int { return v + 1 })
		isDark := ui.Untrack(func() bool {
			_, _, d := getDims()
			return d
		})
		spawnWorker(isDark)
	}
	spawnWorker(initDark)
	ui.OnCleanup(func() {
		closed.Store(true)
		if worker != nil {
			worker.Close()
			worker = nil
		}
	})

	ui.Watch(renderRev.Get, func(_, _ int) {
		if hasCanvas {
			canvasEl.Repaint()
		}
	})

	isDarkMemo := ui.NewMemo(func() bool {
		_, _, d := getDims()
		return d
	})
	ui.Watch(isDarkMemo.Get, func(isDark, _ bool) {
		if isDark == syncedDark {
			return
		}
		syncedDark = isDark
		pal := light
		if isDark {
			pal = dark
		}
		worker.SetTheme(isDark, figraPalette(pal))
	})

	doReset := func() {
		if !sessionActiveSig.Peek() {
			return
		}
		worker.Reset()
	}

	doZoomCenter := func(factor float64) {
		if !sessionActiveSig.Peek() {
			return
		}
		fig := renderSig.Peek()
		worker.Zoom(factor, fig.Width/2, fig.Height/2)
	}

	stepBack := func() {
		if !sessionActiveSig.Peek() {
			return
		}
		st := stateSig.Peek()
		if st.MaxStep == 0 || st.ActiveStep == nil {
			return
		}
		cur := *st.ActiveStep
		if cur <= 1 {
			worker.SetStep(nil)
			return
		}
		next := cur - 1
		worker.SetStep(&next)
	}

	stepForward := func() {
		if !sessionActiveSig.Peek() {
			return
		}
		st := stateSig.Peek()
		if st.MaxStep == 0 {
			return
		}
		if st.ActiveStep == nil {
			s1 := uint32(1)
			worker.SetStep(&s1)
			return
		}
		if *st.ActiveStep < st.MaxStep {
			next := *st.ActiveStep + 1
			worker.SetStep(&next)
		}
	}

	showAllSteps := func() {
		if !sessionActiveSig.Peek() {
			return
		}
		worker.SetStep(nil)
	}

	paletteNow := func() palette {
		if isDarkMemo.Get() {
			return dark
		}
		return light
	}

	controlsReadyMemo := ui.NewMemo(func() bool {
		if !sessionActiveSig.Get() {
			return false
		}
		st := stateSig.Peek()
		return len(st.Params) > 0 || st.MaxStep > 0
	})

	// Interactive stage
	type stageBoxKey struct {
		w, h    float32
		figW    float64
		figH    float64
		figOK   bool
		ready   bool
		hasCtrl bool
		dark    bool
	}
	stageKeyMemo := ui.NewMemo(func() stageBoxKey {
		w, h, d := getDims()
		fig := renderSig.Get()
		return stageBoxKey{
			w:       w,
			h:       h,
			figW:    fig.Width,
			figH:    fig.Height,
			figOK:   fig.OK,
			ready:   sessionReadySig.Get(),
			hasCtrl: controlsReadyMemo.Get(),
			dark:    d,
		}
	})

	var pointerDown bool
	var lastLocalX, lastLocalY float32

	// Backdrop scrim (non-clickable background; blank stage margins handle click-to-dismiss so clicks on toolbar/controls never fall through)
	ui.Box().Key("figra-backdrop").Style(
		s.Position(s.Absolute), s.Width(s.Fill), s.Height(s.Fill), s.ZIndex(0),
		s.Background(func() s.Color { return paletteNow().canvas }),
		trScrim,
	)

	ui.Column().Key("figra-overlay-shell").Style(
		s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.ZIndex(1),
	).Children(func() {
		// Top toolbar (rebuilds cleanly when theme or state changes without touching WASM session)
		ui.Column().Key("figra-toolbar").Style(
			s.Width(s.Fill), s.NoShrink(true),
			trScrim,
		).Children(func() {
			type barKey struct {
				dark     bool
				has3D    bool
				hasPts   bool
				canReset bool
				ready    bool
				touch    bool
				narrow   bool
			}
			bkMemo := ui.NewMemo(func() barKey {
				w, _, isDark := getDims()
				st := stateSig.Get()
				return barKey{
					dark:     isDark,
					has3D:    st.Has3D,
					hasPts:   st.HasInteractivePoints,
					canReset: st.CanReset,
					ready:    sessionActiveSig.Get(),
					touch:    a.touchUI(),
					narrow:   w < 700,
				}
			})
			ui.Dynamic(func() {
				bk := bkMemo.Get()
				p := light
				if bk.dark {
					p = dark
				}
				btnSz := float32(30)
				if bk.touch {
					btnSz = 36
				}
				st := mathfmt.SessionState{Has3D: bk.has3D, HasInteractivePoints: bk.hasPts}
				ui.Row().Style(s.Height(52), s.Width(s.Fill), s.Padding(0, 16, 0, 16), s.Gap(8), s.Align(s.Center), s.Background(p.surface)).Children(func() {
					ui.Text("Figra 图表").Style(s.FontSize(13.5), s.FontWeight(650), s.TextColor(p.ink), s.SingleLine(true), s.MinWidth(0), s.Shrink(1), s.Ellipsis("…"))
					if !bk.narrow {
						ui.Text("· "+figraStageHint(st, bk.touch)).Style(s.FontSize(12), s.TextColor(p.quiet), s.SingleLine(true), s.MinWidth(0), s.Shrink(1), s.Ellipsis("…"))
					}
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
					designToolbarButton(p, icMinus, "缩小图表", btnSz, false, !bk.ready, func() {
						doZoomCenter(1 / 1.2)
					})
					designToolbarButton(p, icPlus, "放大图表", btnSz, false, !bk.ready, func() {
						doZoomCenter(1.2)
					})
					if bk.narrow {
						designToolbarButton(p, icUpdateRefresh, "重置视角", btnSz, false, !bk.canReset || !bk.ready, doReset)
					} else {
						pillButton(p, "重置视角", icUpdateRefresh, false, !bk.canReset || !bk.ready, doReset)
					}
					iconButton(p, icClose, "关闭图表预览", false, false, onClose)
				})
				horizontalRule(p)
			})
		})

		ui.Box().Key("figra-preview-stage").Style(
			s.Grow(1), s.MinHeight(120), s.Width(s.Fill), s.Overflow(s.Clip),
			s.Align(s.Center), s.Justify(s.Center), s.Padding(16),
		).Children(func() {
			ui.ButtonBase().Key("figra-stage-dismiss").Style(
				s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.ZIndex(0),
			).Label("空白区域关闭图表").OnClick(onClose)

			ui.Box().Key("figra-card-frame").Style(
				s.ZIndex(1), s.Padding(14), s.Radius(12),
				s.Background(func() s.Color { return paletteNow().surface }),
				s.BorderWidth(1),
				s.BorderColor(func() s.Color { return paletteNow().rule }),
				s.Dynamic(func() s.Attr {
					return s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -8, Color: paletteNow().modalShadow})
				}),
				trModalCard,
			).Children(func() {
				stageBox := ui.Box().Key("figra-interactive-canvas").Style(s.Dynamic(func() s.Attr {
					sk := stageKeyMemo.Get()
					ctrlReserve := float32(0)
					if sk.hasCtrl {
						ctrlReserve = clamp(sk.h*0.32, 72, 160)
					}
					availW := max(160, sk.w-64)
					availH := max(120, sk.h-53-ctrlReserve-64)
					cardW, cardH := availW, availH
					figW, figH := sk.figW, sk.figH
					if !sk.figOK && !sk.ready {
						figW, figH = estW, estH
					}
					if (sk.figOK || !sk.ready) && figW > 0 && figH > 0 {
						sc := min(availW/float32(figW), availH/float32(figH))
						cardW = max(120, float32(figW)*sc)
						cardH = max(90, float32(figH)*sc)
					}
					return s.Of(s.Width(cardW), s.Height(cardH))
				})).Draw(func(pr *ui.Painter, rect ui.Rect) {
					fig := renderSig.Peek()
					if !fig.OK {
						return
					}
					pal := light
					if ui.Untrack(isDarkMemo.Get) {
						pal = dark
					}
					paintFigraDiagram(pr, rect, fig, pal.ink)
				}).OnPinch(func(ev ui.Pinch) {
					if !sessionActiveSig.Peek() || ev.Scale <= 0 {
						return
					}
					fig := renderSig.Peek()
					if !fig.OK {
						return
					}
					dx, dy, _, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig)
					if !ok {
						dx, dy = fig.Width/2, fig.Height/2
					}
					worker.Zoom(float64(ev.Scale), dx, dy)
				}).OnScroll(func(ev ui.ScrollEvent) bool {
					if !sessionActiveSig.Peek() || ev.DY == 0 {
						return false
					}
					fig := renderSig.Peek()
					if !fig.OK {
						return false
					}
					factor := 1.12
					if ev.DY > 0 {
						factor = 1.0 / 1.12
					}
					dx, dy, _, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig)
					if !ok {
						dx, dy = fig.Width/2, fig.Height/2
					}
					worker.Zoom(factor, dx, dy)
					return true
				}).OnPointer(func(ev ui.PointerEvent) {
					if !sessionActiveSig.Peek() {
						return
					}
					fig := renderSig.Peek()
					if !fig.OK {
						return
					}
					switch ev.Kind {
					case ui.PointerPress:
						if ev.Button != 0 {
							return
						}
						pointerDown = true
						lastLocalX, lastLocalY = ev.X, ev.Y
						st := stateSig.Peek()
						dx, dy, _, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig)
						if !ok {
							dx, dy = 0, 0
						}
						worker.PointerDown(st.Has3D, st.HasInteractivePoints, dx, dy, 16)
					case ui.PointerMove:
						if !pointerDown {
							return
						}
						deltaX := ev.X - lastLocalX
						deltaY := ev.Y - lastLocalY
						if math.Abs(float64(deltaX)) < 0.5 && math.Abs(float64(deltaY)) < 0.5 {
							return
						}
						lastLocalX, lastLocalY = ev.X, ev.Y
						dx, dy, sc, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig)
						var panDX, panDY float64
						if ok && sc > 0 {
							panDX = float64(deltaX) / float64(sc)
							panDY = float64(deltaY) / float64(sc)
						}
						worker.PointerMove(panDX, panDY, float64(deltaX), float64(deltaY), dx, dy, ok)
					case ui.PointerRelease, ui.PointerCancel:
						if pointerDown {
							pointerDown = false
							worker.PointerUp()
						}
					}
				})
				canvasEl = stageBox
				hasCanvas = true

				loadingMemo := ui.NewMemo(func() bool {
					return !sessionReadySig.Get() && !renderSig.Get().OK
				})
				ui.Show(loadingMemo, func() {
					ui.Row().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Gap(8), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Spinner().Style(s.Width(14), s.Height(14), s.TextColor(func() s.Color { return paletteNow().quiet }), s.NoShrink(true))
						ui.Text("图表加载中…").Style(s.FontSize(13), s.TextColor(func() s.Color { return paletteNow().quiet }), s.SingleLine(true))
					})
				})

				// Render error state overlay only after async session open finishes with an error
				errOpenMemo := ui.NewMemo(func() bool {
					return sessionReadySig.Get() && !renderSig.Get().OK
				})
				ui.Show(errOpenMemo, func() {
					ui.Dynamic(func() {
						fig := renderSig.Get()
						p := paletteNow()
						title := "Figra 图表语法有误"
						msg := ""
						if fig.RuntimeErr != "" {
							title = "Figra 渲染器暂不可用"
							msg = friendlyError(errors.New(fig.RuntimeErr))
						} else if len(fig.Errors) > 0 {
							e := fig.Errors[0]
							msg = fmt.Sprintf("第 %d 行：%s", e.Line, e.Message)
						}
						ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Padding(16), s.Gap(6), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
							ui.Text(title).Style(s.FontSize(14), s.FontWeight(650), s.TextColor(p.danger))
							if msg != "" {
								ui.Text(msg).Style(s.FontSize(13), s.TextColor(p.secondary))
							}
							if fig.RuntimeErr != "" {
								ui.Row().Style(s.Margin(6, 0, 0, 0), s.Align(s.Center)).Children(func() {
									primaryButton(p, "重试", icUpdateRefresh, false, retrySession)
								})
							}
						})
					})
				})
			})
		})

		// Bottom interactive bar mounts once session reports params or steps (never rebuilding sliders during drags)
		ui.Show(controlsReadyMemo, func() {
			readyState := stateSig.Peek()
			paramSigs = make(map[string]*ui.Signal[float64], len(readyState.Params))
			syncedParams = make(map[string]float64, len(readyState.Params))
			for _, prm := range readyState.Params {
				pid := prm.ID
				psig := ui.NewSignal(prm.Value)
				paramSigs[pid] = psig
				syncedParams[pid] = prm.Value
				ui.Watch(psig.Get, func(val, _ float64) {
					if math.Abs(val-syncedParams[pid]) <= 1e-9 {
						return
					}
					syncedParams[pid] = val
					worker.SetParam(pid, val)
				})
			}

			ui.Column().Key("figra-controls-bar").Style(
				s.Width(s.Fill), s.NoShrink(true),
				s.Background(func() s.Color { return paletteNow().surface }),
			).Children(func() {
				ui.Box().Style(
					s.Width(s.Fill), s.Height(1), s.NoShrink(true),
					s.Background(func() s.Color { return paletteNow().rule }),
				)
				ui.Box().Style(
					s.Width(s.Fill),
					s.MaxHeight(func() float32 {
						_, h, _ := getDims()
						return clamp(h*0.32, 72, 160)
					}),
					s.Overflow(s.Scroll),
				).Children(func() {
					ui.Row().Style(
						s.MinHeight(64), s.Width(s.Fill), s.Padding(8, 16), s.Gap(16),
						s.Align(s.Center), s.Wrap(true),
					).Children(func() {
						if readyState.MaxStep > 0 {
							type stepUIKey struct {
								dark   bool
								active int
								max    uint32
								title  string
								touch  bool
							}
							stepKeyMemo := ui.NewMemo(func() stepUIKey {
								st := stateSig.Get()
								act := -1
								title := ""
								if st.ActiveStep != nil {
									act = int(*st.ActiveStep)
									for _, si := range st.Steps {
										if si.Step == *st.ActiveStep {
											title = si.Title
											break
										}
									}
								}
								return stepUIKey{
									dark:   isDarkMemo.Get(),
									active: act,
									max:    st.MaxStep,
									title:  title,
									touch:  a.touchUI(),
								}
							})
							ui.Dynamic(func() {
								sk := stepKeyMemo.Get()
								p := light
								if sk.dark {
									p = dark
								}
								btnSz := float32(30)
								if sk.touch {
									btnSz = 36
								}
								ui.Row().Style(s.Align(s.Center), s.Gap(6), s.NoShrink(true)).Children(func() {
									designToolbarButton(p, icChevronLeft, "上一步", btnSz, false, sk.active < 0, stepBack)
									label := "全部"
									if sk.active >= 0 {
										label = fmt.Sprintf("步骤 %d / %d", sk.active, sk.max)
										if sk.title != "" {
											label += " · " + sk.title
										}
									}
									ui.Row().Style(
										s.Height(btnSz), s.Padding(0, 10), s.Radius(99), s.Align(s.Center),
										s.Background(p.badgeBg), s.BorderWidth(1), s.BorderColor(p.rule),
									).Children(func() {
										ui.Text(label).Style(s.FontSize(12), s.FontWeight(600), s.FontFeatures("tnum"), s.TextColor(p.ink), s.SingleLine(true))
									})
									atMax := sk.active >= 0 && uint32(sk.active) >= sk.max
									designToolbarButton(p, icChevronRight, "下一步", btnSz, false, atMax, stepForward)
									if sk.active >= 0 {
										pillButton(p, "全部显示", icLayers, false, false, showAllSteps)
									}
								})
							})
						}

						for _, prm := range readyState.Params {
							pSpec := prm
							psig := paramSigs[pSpec.ID]
							ui.Row().Key("param-ctrl-"+pSpec.ID).Style(s.Align(s.Center), s.Gap(8), s.NoShrink(true)).Children(func() {
								ui.Text("参数 "+pSpec.Label).Style(
									s.FontSize(12.5), s.FontWeight(600),
									s.TextColor(func() s.Color { return paletteNow().secondary }),
									s.SingleLine(true),
								)
								var sl ui.Element
								if pSpec.Step > 0 {
									sl = ui.StepSlider(psig, pSpec.Min, pSpec.Max, pSpec.Step)
								} else {
									sl = ui.Slider(psig, pSpec.Min, pSpec.Max)
								}
								sl.Label("参数 " + pSpec.ID).Style(s.Width(132))
								ui.Text(func() string {
									return formatParamValue(psig.Get())
								}).Style(
									s.MinWidth(34), s.FontSize(12), s.FontWeight(600), s.FontFeatures("tnum"),
									s.TextColor(func() s.Color { return paletteNow().ink }),
									s.SingleLine(true),
								)
							})
						}
					})
				})
			})
		})
	})

	return stepBack, stepForward
}
