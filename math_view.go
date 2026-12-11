package main

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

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

func emitInlineMathBox(key string, latex string, fontSize float32, ink, errInk s.Color, opts richRenderOpts) {
	layout := mathfmt.RenderMath(latex, false, fontSize)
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

func renderDisplayMathBlock(p palette, latex string, fontSize float32, selectable bool, opts richRenderOpts) {
	mathFS := fontSize * 1.12
	layout := mathfmt.RenderMath(latex, true, mathFS)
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
			src := "$$\n" + latex + "\n$$"
			ui.ButtonBase().Label("复制 LaTeX").Style(
				s.NoShrink(true), s.Padding(3, 8), s.Radius(6),
				s.Background(p.badgeBg), s.BorderWidth(1), s.BorderColor(p.rule),
				s.Hover(s.BorderColor(p.accent.Alpha(.5)), s.Background(p.inputBg)),
			).OnClick(func() {
				opts.onCopy(src)
			}).Children(func() {
				ui.Text("复制 LaTeX").Style(s.FontSize(11), s.FontWeight(550), s.TextColor(p.secondary), s.SingleLine(true))
			})
		}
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

func renderFigraBlock(p palette, dsl string, opts richRenderOpts) {
	fig := mathfmt.RenderFigra(dsl, p.dark, figraPalette(p))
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

	if opts.compact {
		availW := opts.maxWidth
		if availW <= 0 {
			availW = 220
		}
		drawW := max(24, availW-12)
		drawH := clamp(drawW*float32(fig.Height)/max(1, float32(fig.Width)), 48, 140)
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

	availW := opts.maxWidth
	if availW <= 0 {
		availW = 540
	}
	drawW := min(max(80, availW-22), float32(fig.Width))
	drawH := max(48, drawW*float32(fig.Height)/max(1, float32(fig.Width)))
	const maxInlineH = float32(380)
	if drawH > maxInlineH {
		drawH = maxInlineH
		drawW = max(48, drawH*float32(fig.Width)/max(1, float32(fig.Height)))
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

func figraStageHint(st mathfmt.SessionState) string {
	switch {
	case st.Has3D:
		return "拖拽旋转 · 滚轮缩放"
	case st.HasInteractivePoints:
		return "拖拽点或画布 · 滚轮缩放"
	default:
		return "拖拽平移 · 滚轮缩放"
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
	sess, initResp := mathfmt.OpenSession(dsl, initDark, figraPalette(initPal))
	ui.OnCleanup(func() {
		if sess != nil {
			sess.Close()
		}
	})

	renderSig := ui.NewSignalFunc(figraRenderFromSessionResp(initResp), nil)
	renderRev := ui.NewSignal(0)
	stateSig := ui.NewSignalFunc(figraStateFromSessionResp(initResp), nil)
	initState := stateSig.Peek()

	paramSigs := make(map[string]*ui.Signal[float64], len(initState.Params))
	syncedParams := make(map[string]float64, len(initState.Params))
	for _, prm := range initState.Params {
		paramSigs[prm.ID] = ui.NewSignal(prm.Value)
		syncedParams[prm.ID] = prm.Value
	}
	syncedDark := initDark

	var canvasEl ui.Element
	hasCanvas := false

	applyResp := func(resp mathfmt.SessionResp) {
		if resp.OK {
			if resp.Render != nil {
				renderSig.Set(*resp.Render)
				renderRev.Update(func(v int) int { return v + 1 })
			}
			if resp.State != nil {
				stateSig.Set(*resp.State)
			}
		} else {
			renderSig.Set(figraRenderFromSessionResp(resp))
			renderRev.Update(func(v int) int { return v + 1 })
		}
	}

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
		if sess == nil || isDark == syncedDark {
			return
		}
		syncedDark = isDark
		pal := light
		if isDark {
			pal = dark
		}
		applyResp(sess.SetTheme(isDark, figraPalette(pal)))
	})

	for _, prm := range initState.Params {
		pid := prm.ID
		psig := paramSigs[pid]
		ui.Watch(psig.Get, func(val, _ float64) {
			if sess == nil || math.Abs(val-syncedParams[pid]) <= 1e-9 {
				return
			}
			syncedParams[pid] = val
			applyResp(sess.SetParam(pid, val))
		})
	}

	doReset := func() {
		if sess == nil {
			return
		}
		resp := sess.Reset()
		if resp.OK && resp.State != nil {
			for _, prm := range resp.State.Params {
				syncedParams[prm.ID] = prm.Value
				if psig, ok := paramSigs[prm.ID]; ok {
					psig.Set(prm.Value)
				}
			}
		}
		applyResp(resp)
	}

	doZoomCenter := func(factor float64) {
		if sess == nil {
			return
		}
		fig := renderSig.Peek()
		applyResp(sess.Zoom(factor, fig.Width/2, fig.Height/2))
	}

	stepBack := func() {
		if sess == nil {
			return
		}
		st := stateSig.Peek()
		if st.MaxStep == 0 || st.ActiveStep == nil {
			return
		}
		cur := *st.ActiveStep
		if cur <= 1 {
			applyResp(sess.SetStep(nil))
			return
		}
		next := cur - 1
		applyResp(sess.SetStep(&next))
	}

	stepForward := func() {
		if sess == nil {
			return
		}
		st := stateSig.Peek()
		if st.MaxStep == 0 {
			return
		}
		if st.ActiveStep == nil {
			s1 := uint32(1)
			applyResp(sess.SetStep(&s1))
			return
		}
		if *st.ActiveStep < st.MaxStep {
			next := *st.ActiveStep + 1
			applyResp(sess.SetStep(&next))
		}
	}

	showAllSteps := func() {
		if sess == nil {
			return
		}
		applyResp(sess.SetStep(nil))
	}

	paletteNow := func() palette {
		if isDarkMemo.Get() {
			return dark
		}
		return light
	}

	hasControlsBar := len(initState.Params) > 0 || initState.MaxStep > 0

	// Interactive stage
	type stageBoxKey struct {
		w, h   float32
		figW   float64
		figH   float64
		figOK  bool
		hasErr bool
		dark   bool
	}
	stageKeyMemo := ui.NewMemo(func() stageBoxKey {
		w, h, d := getDims()
		fig := renderSig.Get()
		return stageBoxKey{
			w:      w,
			h:      h,
			figW:   fig.Width,
			figH:   fig.Height,
			figOK:  fig.OK,
			hasErr: !fig.OK,
			dark:   d,
		}
	})

	var dragMode uint8 // 0=none, 1=pan, 2=orbit, 3=point
	var dragPointID string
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
				touch    bool
			}
			bkMemo := ui.NewMemo(func() barKey {
				st := stateSig.Get()
				return barKey{
					dark:     isDarkMemo.Get(),
					has3D:    st.Has3D,
					hasPts:   st.HasInteractivePoints,
					canReset: st.CanReset,
					touch:    a.touchUI(),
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
					pillButton(p, "返回", icArrowLeft, true, false, onClose)
					ui.Text("Figra 图表").Style(s.FontSize(13.5), s.FontWeight(650), s.TextColor(p.ink), s.SingleLine(true))
					ui.Text("· "+figraStageHint(st)).Style(s.FontSize(12), s.TextColor(p.quiet), s.SingleLine(true))
					ui.Box().Style(s.Grow(1), s.MinWidth(0))
					designToolbarButton(p, icMinus, "缩小图表", btnSz, false, sess == nil, func() {
						doZoomCenter(1 / 1.2)
					})
					designToolbarButton(p, icPlus, "放大图表", btnSz, false, sess == nil, func() {
						doZoomCenter(1.2)
					})
					pillButton(p, "重置视角", icUpdateRefresh, false, !bk.canReset || sess == nil, doReset)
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
				s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: -8, Color: initPal.modalShadow}),
				trModalCard,
			).Children(func() {
				stageBox := ui.Box().Key("figra-interactive-canvas").Style(s.Dynamic(func() s.Attr {
					sk := stageKeyMemo.Get()
					ctrlReserve := float32(0)
					if hasControlsBar {
						ctrlReserve = clamp(sk.h*0.32, 72, 160)
					}
					availW := max(160, sk.w-64)
					availH := max(120, sk.h-53-ctrlReserve-64)
					cardW, cardH := availW, availH
					if sk.figOK && sk.figW > 0 && sk.figH > 0 {
						sc := min(availW/float32(sk.figW), availH/float32(sk.figH))
						cardW = max(120, float32(sk.figW)*sc)
						cardH = max(90, float32(sk.figH)*sc)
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
				}).OnScroll(func(ev ui.ScrollEvent) bool {
					if sess == nil || ev.DY == 0 {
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
					applyResp(sess.Zoom(factor, dx, dy))
					return true
				}).OnPointer(func(ev ui.PointerEvent) {
					if sess == nil {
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
						lastLocalX, lastLocalY = ev.X, ev.Y
						st := stateSig.Peek()
						if !st.Has3D && st.HasInteractivePoints {
							if dx, dy, _, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig); ok {
								if hit, found := sess.HitTest(dx, dy, 16); found && hit.Interactive {
									dragMode = 3
									dragPointID = hit.NodeID
									return
								}
							}
						}
						if st.Has3D {
							dragMode = 2
						} else {
							dragMode = 1
						}
					case ui.PointerMove:
						if dragMode == 0 {
							return
						}
						deltaX := ev.X - lastLocalX
						deltaY := ev.Y - lastLocalY
						if math.Abs(float64(deltaX)) < 0.5 && math.Abs(float64(deltaY)) < 0.5 {
							return
						}
						lastLocalX, lastLocalY = ev.X, ev.Y
						switch dragMode {
						case 1:
							_, _, sc, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig)
							if ok && sc > 0 {
								applyResp(sess.Pan(float64(deltaX)/float64(sc), float64(deltaY)/float64(sc)))
							}
						case 2:
							applyResp(sess.Orbit(float64(deltaX), float64(deltaY)))
						case 3:
							if dx, dy, _, ok := screenToFigraCoords(ev.X, ev.Y, canvasEl.Bounds(), fig); ok {
								applyResp(sess.DragPoint(dragPointID, dx, dy))
							}
						}
					case ui.PointerRelease, ui.PointerCancel:
						dragMode = 0
						dragPointID = ""
					}
				})
				canvasEl = stageBox
				hasCanvas = true

				// Render error state overlay when compile/runtime fails
				errOpenMemo := ui.NewMemo(func() bool {
					return !renderSig.Get().OK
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
						ui.Column().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Padding(16), s.Gap(6), s.Justify(s.Center)).Children(func() {
							ui.Text(title).Style(s.FontSize(14), s.FontWeight(650), s.TextColor(p.danger))
							if msg != "" {
								ui.Text(msg).Style(s.FontSize(13), s.TextColor(p.secondary))
							}
						})
					})
				})
			})
		})

		// Bottom interactive bar for steps & parameters (bounded & scrollable outside ui.Dynamic so slider drags never drop)
		if hasControlsBar {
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
						if initState.MaxStep > 0 {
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

						for _, prm := range initState.Params {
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
		}
	})

	return stepBack, stepForward
}
