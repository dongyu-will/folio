package main

import (
	"context"
	"image"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func waitTester(t *testing.T, tester *ui.Tester, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; texts=%v", desc, tester.Texts())
}

func accessEnabled(tester *ui.Tester, label string) bool {
	info, ok := tester.AccessNamed(label)
	return ok && !info.Disabled
}

func accessDisabled(tester *ui.Tester, label string) bool {
	info, ok := tester.AccessNamed(label)
	return ok && info.Disabled
}

func TestMathGlyphShapingWithKaTeXFonts(t *testing.T) {
	ensureMathFontsRegistered()

	samples := []struct {
		latex string
	}{
		{`\int_0^\pi \sin x\,dx`},
		{`\sum_{i=1}^n i`},
		{`\theta + \alpha`},
		{`\sqrt{x^2+1}`},
		{`\left(\frac{a}{b}\right)`},
	}
	for _, tc := range samples {
		layout := mathfmt.RenderMath(tc.latex, true, 16)
		if !layout.OK {
			t.Fatalf("RenderMath(%q) failed: %s", tc.latex, layout.Error)
		}
		glyphChecked := 0
		for _, it := range layout.Items {
			if it.Kind != "glyph" || it.Text == "" {
				continue
			}
			family := mathfmt.MapRatexFont(it.Font)
			sz := float32(layout.FontSize * it.Scale)
			gs := shapeMathGlyph(family, it.Text, sz)
			if len(gs) == 0 {
				t.Fatalf("shapeMathGlyph(%q, %q, %v) returned empty glyphs for %q", family, it.Text, sz, tc.latex)
			}
			glyphChecked++
		}
		if glyphChecked == 0 {
			t.Fatalf("expected at least 1 glyph item for %q", tc.latex)
		}
	}
}

func TestMathAndFigraRenderInLightAndDarkModes(t *testing.T) {
	body := strings.Join([]string{
		"欧拉公式是 $e^{i\\pi}+1=0$，价格是 $100。",
		"",
		"$$",
		`\int_0^\pi \sin x\,dx = 2`,
		"$$",
		"",
		"```figra",
		"size 540 360",
		"range x 0..3*pi y auto",
		`axes grid=true x="x" y="y"`,
		`f(x) = e^{-x}\sin x on 0..3*pi, color=primary_curve, label="y=e^{-x}\\sin x"`,
		"```",
	}, "\n")

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "math-book",
		Title: "微积分笔记",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "欧拉公式与衰减正弦", Body: body},
		},
	}

	app := &workspace{store: store}
	app.settings.Appearance = "light"
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	waitTester(t, tester, "initial math and Figra render", func() bool {
		return !tester.HasText("图表加载中…")
	})

	if !tester.HasText("欧拉公式与衰减正弦") {
		t.Fatalf("expected note title visible; texts=%v", tester.Texts())
	}
	if tester.HasText("Figra 图表语法有误") {
		t.Fatalf("did not expect figra syntax error; texts=%v", tester.Texts())
	}

	// Click the inline Figra block to open the full vector preview overlay.
	if err := tester.Click("放大 Figra 图表"); err != nil {
		t.Fatalf("click 放大 Figra 图表: %v", err)
	}
	waitTester(t, tester, "Figra preview session ready", func() bool {
		return accessEnabled(tester, "放大图表")
	})
	if app.figraPreview == "" || !tester.HasText("Figra 图表") {
		t.Fatalf("expected figra preview overlay open; figraPreview=%q texts=%v", app.figraPreview, tester.Texts())
	}

	// Switch to dark mode while preview is open and ensure clean render.
	app.settings.Appearance = "dark"
	app.notify()
	waitTester(t, tester, "Figra dark mode overlay visible", func() bool {
		return tester.HasText("Figra 图表") && accessEnabled(tester, "放大图表")
	})

	// Escape closes figra preview overlay cleanly.
	tester.Key(0, ui.KeyEscape)
	if app.figraPreview != "" {
		t.Fatalf("expected figra preview closed on Escape, got %q", app.figraPreview)
	}

	// Check mindmap card mode and outline mode with math/figra content.
	app.page = browse
	app.settings.GraphLayout = notebook.LayoutOutline
	app.notify()
	tester.Frame()

	app.settings.GraphLayout = notebook.LayoutCards
	app.notify()
	tester.Frame()
	waitTester(t, tester, "outline and card async renders settled", func() bool {
		return mathfmt.WaitRenderQueueIdle(context.Background()) == nil
	})

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestInvalidFigraDSLRendersErrorCardSafely(t *testing.T) {
	body := strings.Join([]string{
		"```figra",
		"size 400 300",
		"segment s = A -- B",
		"```",
	}, "\n")

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "err-figra-book",
		Title: "错误提示测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "语法错误", Body: body},
		},
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	waitTester(t, tester, "Figra syntax error card", func() bool {
		return tester.HasText("Figra 图表语法有误")
	})
}

func TestBookMarkdownPreservesMathAndFigra(t *testing.T) {
	body := "公式 $e^{i\\pi}+1=0$。\n\n$$\n\\int_0^1 x^2\\,dx = \\frac{1}{3}\n$$\n\n```figra\nrange x -2..2 y -1..4\nf(x) = x^2\n```"
	book := notebook.Book{
		ID:    "md-book",
		Title: "数学导论",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "微积分", Body: body},
		},
	}

	md := string(book.Markdown())
	for _, want := range []string{
		"$e^{i\\pi}+1=0$",
		"\\int_0^1 x^2\\,dx = \\frac{1}{3}",
		"```figra",
		"f(x) = x^2",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("exported markdown missing %q:\n%s", want, md)
		}
	}
}

func TestCurrencyRichSpansPreserveFormattingAndTallMathMeasure(t *testing.T) {
	store := notebook.NewStore(t.TempDir())
	blk := notebook.ContentBlock{
		Text: "费用 $100",
		Spans: []notebook.TextSpan{
			{Text: "费用 ", Bold: true},
			{Text: "$100", Bold: true, Color: "#d9383a"},
		},
	}
	book := notebook.Book{
		ID:    "span-book",
		Title: "富文本保留测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{
				ID:     "n1",
				Title:  "价格卡片",
				Body:   "费用 $100",
				Blocks: []notebook.ContentBlock{blk},
			},
		},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()
	if !tester.HasText("费用 $100") {
		t.Fatalf("expected styled currency text preserved; texts=%v", tester.Texts())
	}

	// Tall nested fraction inside mindmap card must reserve more height than a plain 1-line row.
	plainH := measureRichTextBlock(notebook.ContentBlock{}, "x", 280, 12.2)
	tallH := measureRichTextBlock(notebook.ContentBlock{}, `$\frac{1}{\frac{1}{\frac{1}{2}}}$`, 280, 12.2)
	if tallH <= plainH {
		t.Fatalf("expected tall nested fraction height (%v) > single line height (%v)", tallH, plainH)
	}
}

func TestInteractiveFigraSessionOverlayControls(t *testing.T) {
	body := strings.Join([]string{
		"交互函数与教学分步演示：",
		"",
		"```figra",
		"size 600 400",
		"range x -4..4 y -4..4",
		"param k = 1.5 in 0.5..3 step 0.5",
		"f(x) = k * x",
		"point P = (1, 1), interactive",
		`step 1 "作图" focus=f`,
		`step 2 "点" focus=P`,
		"```",
	}, "\n")

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "interactive-figra-book",
		Title: "Figra 交互测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "参数与分步", Body: body},
		},
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	waitTester(t, tester, "interactive inline hint", func() bool {
		return tester.HasText("参数与分步 · 点击交互")
	})

	if err := tester.Click("放大 Figra 图表"); err != nil {
		t.Fatalf("click 放大 Figra 图表: %v", err)
	}
	waitTester(t, tester, "interactive Figra controls ready", func() bool {
		return tester.HasText("参数 k") && accessEnabled(tester, "放大图表")
	})

	for _, want := range []string{
		"Figra 图表",
		"拖拽点或画布 · 滚轮缩放",
		"参数 k",
		"全部",
		"重置视角",
	} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in interactive Figra overlay; texts=%v", want, tester.Texts())
		}
	}

	// Step navigation forward via control button.
	if err := tester.Click("下一步"); err != nil {
		t.Fatalf("click 下一步 (1): %v", err)
	}
	waitTester(t, tester, "step 1 active", func() bool {
		return tester.HasText("步骤 1 / 2 · 作图")
	})

	if err := tester.Click("下一步"); err != nil {
		t.Fatalf("click 下一步 (2): %v", err)
	}
	waitTester(t, tester, "step 2 active", func() bool {
		return tester.HasText("步骤 2 / 2 · 点")
	})

	// Return to showing all steps.
	if err := tester.Click("全部显示"); err != nil {
		t.Fatalf("click 全部显示: %v", err)
	}
	waitTester(t, tester, "step filter cleared", func() bool {
		return tester.HasText("全部")
	})

	// Zoom in and reset viewport.
	if err := tester.Click("放大图表"); err != nil {
		t.Fatalf("click 放大图表: %v", err)
	}
	waitTester(t, tester, "reset enabled after zoom", func() bool {
		return accessEnabled(tester, "重置视角")
	})
	if err := tester.Click("重置视角"); err != nil {
		t.Fatalf("click 重置视角: %v", err)
	}
	waitTester(t, tester, "reset disabled after reset", func() bool {
		return accessDisabled(tester, "重置视角")
	})

	// Toggle Dark theme while overlay stays open (session preserves state).
	app.settings.Appearance = "dark"
	app.notify()
	tester.Frame()
	if !tester.HasText("Figra 图表") {
		t.Fatalf("expected Figra overlay to remain open after theme switch; texts=%v", tester.Texts())
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.figraPreview != "" {
		t.Fatalf("expected Escape to close Figra overlay, got %q", app.figraPreview)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestInteractiveFigra3DOverlayZoomAndReset(t *testing.T) {
	body := strings.Join([]string{
		"三维曲面交互示例：",
		"",
		"```figra",
		"size 600 400",
		"camera auto",
		"surface3d z = x^2 - y^2 on x=-2..2, y=-2..2",
		"```",
	}, "\n")

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "figra-3d-book",
		Title: "3D 测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "马鞍面", Body: body},
		},
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	waitTester(t, tester, "3D inline hint", func() bool {
		return tester.HasText("3D · 点击交互")
	})

	if err := tester.Click("放大 Figra 图表"); err != nil {
		t.Fatalf("click 放大 Figra 图表: %v", err)
	}
	waitTester(t, tester, "3D orbit overlay ready", func() bool {
		return tester.HasText("拖拽旋转 · 滚轮缩放") && accessEnabled(tester, "放大图表")
	})

	if err := tester.Click("放大图表"); err != nil {
		t.Fatalf("click 放大图表: %v", err)
	}
	waitTester(t, tester, "3D reset enabled after zoom", func() bool {
		return accessEnabled(tester, "重置视角")
	})
	if err := tester.Click("重置视角"); err != nil {
		t.Fatalf("click 重置视角: %v", err)
	}
	waitTester(t, tester, "3D reset disabled after reset", func() bool {
		return accessDisabled(tester, "重置视角")
	})

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.figraPreview != "" {
		t.Fatalf("expected Escape to close 3D Figra overlay, got %q", app.figraPreview)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestStyledSpansWithMathAndDisplayCopyAndOffscreenCache(t *testing.T) {
	mathfmt.ClearCaches()

	// 1. Off-screen measureRichTextBlock must not populate mathfmt WASM cache.
	uncachedLatex := `\frac{a+b+c+d+e+f}{g+h+i+j}`
	_ = measureRichTextBlock(notebook.ContentBlock{}, `$$`+"\n"+uncachedLatex+"\n"+`$$`, 280, 12.2)
	if _, ok := mathfmt.PeekMathCache(uncachedLatex, true, 12.2*1.12); ok {
		t.Fatalf("expected measureRichTextBlock to avoid synchronous WASM call on cache miss")
	}

	// 2. Imported ContentBlock with styled spans + inline math + display math + wide inline math.
	blk := notebook.ContentBlock{
		Text: "重点提示：公式 $x^2+1=0$，价格 $100。",
		Spans: []notebook.TextSpan{
			{Text: "重点提示：", Bold: true, Color: "#d9383a", Bg: "#fef08a"},
			{Text: "公式 $x^2+1=0$，价格 $100。", Italic: true},
		},
	}
	displayBody := "公式推导：\n\n$$\n\\int_0^1 x^2\\,dx = \\frac{1}{3}\n$$\n\n超宽行内公式：$a+b+c+d+e+f+g+h+i+j+k+l+m+n+o+p+q+r+s+t+u+v+w+x+y+z$"
	store := notebook.NewStore(t.TempDir())
	var copied string
	book := notebook.Book{
		ID:    "styled-copy-book",
		Title: "样式与复制测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{
				ID:    "n1",
				Title: "混合公式与样式",
				Body:  blk.Text + "\n\n" + displayBody,
				Blocks: []notebook.ContentBlock{
					blk,
					{Text: displayBody},
				},
			},
		},
	}

	app := &workspace{
		store: store,
		writeClipboardFn: func(s string) {
			copied = s
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	tester.Frame()

	for _, want := range []string{"重点提示：", "，价格 $100。", "复制 LaTeX"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in rendered styled math note; texts=%v", want, tester.Texts())
		}
	}

	if err := tester.Click("复制 LaTeX"); err != nil {
		t.Fatalf("click 复制 LaTeX: %v", err)
	}
	waitTester(t, tester, "styled math background renders settled", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		return mathfmt.WaitRenderQueueIdle(ctx) == nil
	})
	if !strings.Contains(copied, `\int_0^1 x^2\,dx = \frac{1}{3}`) || !strings.HasPrefix(copied, "$$") {
		t.Fatalf("unexpected copied display LaTeX: %q", copied)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestFigraOverlayInitialResetDisabledAndNarrowMobileLayout(t *testing.T) {
	body := strings.Join([]string{
		"```figra",
		"size 560 400",
		"range x -4..4 y -4..4",
		"param a = 1.5 in -2..3 step 0.5",
		"param b = 0.5 in -2..3 step 0.5",
		"param c = 1 in 0..4 step 0.5",
		"param d = 2 in 0..5 step 0.5",
		"f(x) = a * x + b",
		"```",
	}, "\n")

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "mobile-figra-book",
		Title: "多参数窄屏测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{
			{ID: "n1", Title: "四参数", Body: body},
		},
	}

	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	// Narrow mobile viewport (390x600) forces controls bar wrapping + scrolling.
	tester := ui.NewTester(app.view, 390, 600)
	tester.Frame()
	settleMobileOverlay(tester)

	if err := tester.Click("放大 Figra 图表"); err != nil {
		t.Fatalf("click 放大 Figra 图表: %v", err)
	}
	waitTester(t, tester, "mobile overlay controls ready", func() bool {
		_, ok := tester.AccessByRole(ui.RoleSlider, "参数 a")
		return ok && accessEnabled(tester, "放大图表")
	})

	// On initial open (with non-zero initial param values), Reset must stay disabled
	// (no spurious ui.Watch writeback marking session dirty).
	info, ok := tester.AccessNamed("重置视角")
	if !ok || !info.Disabled {
		t.Fatalf("expected 重置视角 disabled on initial open; ok=%v info=%+v", ok, info)
	}

	// Dragging slider mutates session -> Reset becomes enabled; click Reset -> returns disabled after settle.
	slInfo, ok := tester.AccessByRole(ui.RoleSlider, "参数 a")
	if !ok || slInfo.Bounds.W <= 0 || slInfo.Bounds.Y+slInfo.Bounds.H > 600 {
		t.Fatalf("expected visible bounded slider 参数 a within 390x600 viewport; ok=%v info=%+v", ok, slInfo)
	}
	tester.Drag(
		ui.Point{X: slInfo.Bounds.X + slInfo.Bounds.W*0.5, Y: slInfo.Bounds.Y + slInfo.Bounds.H*0.5},
		ui.Point{X: slInfo.Bounds.X + slInfo.Bounds.W*0.9, Y: slInfo.Bounds.Y + slInfo.Bounds.H*0.5},
	)
	waitTester(t, tester, "重置视角 enabled after slider drag", func() bool {
		return accessEnabled(tester, "重置视角")
	})

	if err := tester.Click("重置视角"); err != nil {
		t.Fatalf("click 重置视角 after slider drag: %v", err)
	}
	waitTester(t, tester, "重置视角 disabled again after reset", func() bool {
		return accessDisabled(tester, "重置视角")
	})

	for _, want := range []string{"参数 a", "参数 b", "参数 c", "参数 d"} {
		if !tester.HasText(want) {
			t.Fatalf("expected %q in mobile scrollable controls bar; texts=%v", want, tester.Texts())
		}
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.figraPreview != "" {
		t.Fatalf("expected Escape to close mobile overlay, got %q", app.figraPreview)
	}

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestColdCacheRichBlockAsyncPlaceholderAndSettle(t *testing.T) {
	mathfmt.ClearCaches()
	const (
		inlineExpr  = `\sum_{m=1}^{7} m^2`
		displayExpr = `\int_0^2 t^3\,dt = 4`
		figraDSL    = "size 520 340\nrange x -2..2 y -1..4\nparam k = 1 in 0.5..3 step 0.5\nf(x) = k * x^2"
	)
	body := "推导 $" + inlineExpr + "$：\n\n$$\n" + displayExpr + "\n$$\n\n```figra\n" + figraDSL + "\n```"
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "cold-math-book",
		Title: "冷缓存公式笔记",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "冷启动异步渲染", Body: body}},
	}
	app := &workspace{store: store}
	app.settings.Appearance = "light"
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	start := time.Now()
	tester.Frame()
	elapsed := time.Since(start)
	if elapsed >= 250*time.Millisecond {
		t.Fatalf("initial cold-cache UI build stalled on WASM: %v", elapsed)
	}
	if !tester.HasText("复制 LaTeX") || !tester.HasText("图表加载中…") {
		t.Fatalf("expected immediate placeholder + 复制 LaTeX on cold cache; texts=%v", tester.Texts())
	}

	waitTester(t, tester, "cold-cache math and Figra settled", func() bool {
		_, okI := mathfmt.PeekMathCache(inlineExpr, false, 14.5)
		_, okD := mathfmt.PeekMathCache(displayExpr, true, 14.5*1.12)
		_, okF := mathfmt.PeekFigraCache(figraDSL, false, figraPalette(light))
		return okI && okD && okF && tester.HasText("可调参数 · 点击交互") && !tester.HasText("图表加载中…")
	})

	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func TestFigraOverlayAsyncPointerBurstAndUnmountCleanup(t *testing.T) {
	const dsl = "size 560 360\nrange x -4..4 y -3..3\naxes grid=true\nparam k = 1 in 0.5..3 step 0.5\nf(x) = k * x^2"
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "burst-figra-book",
		Title: "突发拖拽测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "拖拽", Body: "```figra\n" + dsl + "\n```"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail
	app.openFigraPreview(dsl)

	tester := ui.NewTester(app.view, 1280, 800)
	waitTester(t, tester, "Figra overlay session ready for drag burst", func() bool {
		return accessEnabled(tester, "放大图表")
	})

	calls0 := mathfmt.WASMCallCount()
	pt := ui.Point{X: 640, Y: 380}
	start := time.Now()
	tester.PressButton(pt, 0, 1)
	for i := range 50 {
		tester.MoveTo(ui.Point{X: pt.X + float32(i+1)*2, Y: pt.Y + float32(i%3)})
	}
	tester.ReleaseButton(ui.Point{X: pt.X + 100, Y: pt.Y}, 0)
	burstElapsed := time.Since(start)
	if burstElapsed >= 250*time.Millisecond {
		t.Fatalf("50 rapid PointerMove events stalled UI thread: %v", burstElapsed)
	}

	waitTester(t, tester, "reset enabled after coalesced pointer burst", func() bool {
		return accessEnabled(tester, "重置视角")
	})
	if delta := mathfmt.WASMCallCount() - calls0; delta >= 25 {
		t.Fatalf("expected 50 rapid drags coalesced (<25 WASM calls), got %d", delta)
	}

	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if app.figraPreview != "" {
		t.Fatalf("expected Escape to close overlay, got %q", app.figraPreview)
	}
	if u := tester.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected untracked reads: %v", u)
	}
	if ow := tester.OwnedWrites(); len(ow) > 0 {
		t.Fatalf("unexpected owned writes: %v", ow)
	}
	if se := tester.StaticEffects(); len(se) > 0 {
		t.Fatalf("unexpected static effects: %v", se)
	}
}

func BenchmarkColdMathFigraInitialBuild(b *testing.B) {
	const dsl = "size 520 340\nrange x -2..2 y -1..4\nf(x) = x^2"
	body := `公式 $\int_0^\pi \sin x\,dx$ 和 $$\sum_{n=1}^{\infty} \frac{1}{n^2} = \frac{\pi^2}{6}$$` + "\n\n```figra\n" + dsl + "\n```"
	book := notebook.Book{
		ID:    "bench-math-book",
		Title: "公式基准",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "冷启动", Body: body}},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		b.StopTimer()
		mathfmt.ClearCaches()
		app := &workspace{store: notebook.NewStore(b.TempDir())}
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
		app.selected = "n1"
		app.page = detail
		tester := ui.NewTester(app.view, 1280, 800)
		b.StartTimer()
		tester.Frame()
	}
}

func BenchmarkFigraOverlayPointerBurst(b *testing.B) {
	const dsl = "size 560 360\nrange x -4..4 y -3..3\naxes grid=true\nf(x) = x^2"
	book := notebook.Book{
		ID:    "bench-figra-book",
		Title: "拖拽基准",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "交互", Body: "```figra\n" + dsl + "\n```"}},
	}
	app := &workspace{store: notebook.NewStore(b.TempDir())}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail
	app.openFigraPreview(dsl)
	tester := ui.NewTester(app.view, 1280, 800)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		tester.Frame()
		if accessEnabled(tester, "放大图表") {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	pt := ui.Point{X: 640, Y: 380}
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		tester.PressButton(pt, 0, 1)
		for j := range 20 {
			tester.MoveTo(ui.Point{X: pt.X + float32(j+1), Y: pt.Y + float32((i+j)%3)})
		}
		tester.ReleaseButton(ui.Point{X: pt.X + 20, Y: pt.Y}, 0)
	}
}

func TestBatch4ClipNoFlashAndFigraNarrowToolbar(t *testing.T) {
	// 1. Pending clip image dims do NOT flash Excerpt text before clip settles.
	store := notebook.NewStore(t.TempDir())
	clipRef := strings.Repeat("b", 64) + ".png"
	book := notebook.Book{
		ID:    "clip-book",
		Title: "摘录测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:      "n1",
			Title:   "带摘录卡片",
			Clip:    clipRef,
			Excerpt: "不应闪现的 OCR 摘录文本",
			Body:    "正式正文说明",
		}},
	}
	app := &workspace{store: store}
	app.postUI = func(func()) {} // keep async probe pending
	app.media.probeDimsFn = func(string) (image.Point, mediaFailKind) {
		return image.Pt(200, 100), mediaFailNone
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail
	tester := ui.NewTester(app.view, 900, 700)
	defer tester.Close()
	tester.Frame()
	if tester.HasText("不应闪现的 OCR 摘录文本") {
		t.Fatalf("expected pending clip image not to flash excerpt text; texts=%v", tester.Texts())
	}
	if !tester.HasText("正式正文说明") {
		t.Fatalf("expected body text visible while clip loads; texts=%v", tester.Texts())
	}

	// 2. Narrow (<500px) Figra overlay toolbar hides desktop hint and keeps controls visible.
	dsl := "size 540 360\nrange x 0..3*pi y auto\naxes grid=true x=\"x\" y=\"y\"\nf(x) = e^{-x}\\sin x on 0..3*pi, color=primary_curve\n"
	app.openFigraPreview(dsl)
	narrow := ui.NewTester(app.view, 400, 760)
	defer narrow.Close()
	narrow.Frame()
	waitTester(t, narrow, "narrow Figra controls ready", func() bool {
		return accessEnabled(narrow, "放大图表")
	})
	if narrow.HasText("拖拽平移 · 滚轮缩放") || narrow.HasText("拖拽平移 · 双指缩放") {
		t.Fatalf("expected narrow Figra toolbar to hide stage hint; texts=%v", narrow.Texts())
	}
	for _, label := range []string{"缩小图表", "放大图表", "重置视角", "关闭图表预览"} {
		r, ok := narrow.Find(label)
		if !ok || r.X+r.W > 401 {
			t.Fatalf("expected narrow Figra toolbar button %q within 400px: ok=%v rect=%+v", label, ok, r)
		}
	}
}

func TestFigraStageHintTouchAndDesktop(t *testing.T) {
	cases := []struct {
		name  string
		state mathfmt.SessionState
		touch bool
		want  string
	}{
		{"2d desktop", mathfmt.SessionState{}, false, "拖拽平移 · 滚轮缩放"},
		{"2d touch", mathfmt.SessionState{}, true, "拖拽平移 · 双指缩放"},
		{"points desktop", mathfmt.SessionState{HasInteractivePoints: true}, false, "拖拽点或画布 · 滚轮缩放"},
		{"points touch", mathfmt.SessionState{HasInteractivePoints: true}, true, "拖拽点或画布 · 双指缩放"},
		{"3d desktop", mathfmt.SessionState{Has3D: true}, false, "拖拽旋转 · 滚轮缩放"},
		{"3d touch", mathfmt.SessionState{Has3D: true}, true, "拖拽旋转 · 双指缩放"},
	}
	for _, tc := range cases {
		if got := figraStageHint(tc.state, tc.touch); got != tc.want {
			t.Errorf("%s: figraStageHint() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFigraToolbarResponsiveSingleCloseAndTouchHint(t *testing.T) {
	const dsl = "size 540 360\nrange x -4..4 y -4..4\naxes grid=true\nf(x) = x^2\npoint P = (1, 1), interactive"
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "figra-responsive-book",
		Title: "响应式测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "图", Body: "```figra\n" + dsl + "\n```"}},
	}

	app := &workspace{store: store, forceTouchUI: true}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail
	app.openFigraPreview(dsl)

	// Narrow breakpoint (<700px): 650px should use compact icon controls and hide inline hint.
	tester := ui.NewTester(app.view, 650, 760)
	defer tester.Close()
	tester.Frame()
	waitTester(t, tester, "narrow 650px Figra controls ready", func() bool {
		return accessEnabled(tester, "放大图表")
	})

	if _, ok := tester.AccessNamed("返回"); ok {
		t.Fatalf("expected duplicate 返回 close button removed from Figra toolbar")
	}
	if tester.HasText("拖拽点或画布 · 双指缩放") || tester.HasText("拖拽点或画布 · 滚轮缩放") {
		t.Fatalf("expected inline hint hidden at 650px (<700px); texts=%v", tester.Texts())
	}
	narrowReset, ok := tester.Find("重置视角")
	if !ok || narrowReset.W > 42 {
		t.Fatalf("expected 重置视角 rendered as compact icon button at 650px: ok=%v rect=%+v", ok, narrowReset)
	}
	for _, label := range []string{"缩小图表", "放大图表", "重置视角", "关闭图表预览"} {
		r, ok := tester.Find(label)
		if !ok || r.X < 0 || r.X+r.W > 651 {
			t.Fatalf("expected %q visible inside 650px toolbar: ok=%v rect=%+v", label, ok, r)
		}
	}

	// Resize to wide (>=700px): inline touch hint and pill text appear, still single close button.
	tester.Resize(900, 760)
	tester.Frame()
	if _, ok := tester.AccessNamed("返回"); ok {
		t.Fatalf("expected no duplicate 返回 close button at wide width")
	}
	if !tester.HasText("拖拽点或画布 · 双指缩放") {
		t.Fatalf("expected touch hint copy (双指缩放) at 900px with touchUI; texts=%v", tester.Texts())
	}
	wideReset, ok := tester.Find("重置视角")
	if !ok || wideReset.W <= narrowReset.W+20 {
		t.Fatalf("expected 重置视角 pill button wider than narrow icon button: narrow=%+v wide=%+v", narrowReset, wideReset)
	}

	assertReactiveClean(t, tester)
}

func TestFigraPinchZoomAndInvalidScaleGuard(t *testing.T) {
	const dsl = "size 560 360\nrange x -4..4 y -3..3\naxes grid=true\nf(x) = x^2"
	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "pinch-figra-book",
		Title: "双指缩放测试",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "缩放", Body: "```figra\n" + dsl + "\n```"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail
	app.openFigraPreview(dsl)

	tester := ui.NewTester(app.view, 1000, 720)
	defer tester.Close()
	tester.Frame()
	waitTester(t, tester, "Figra session ready for pinch", func() bool {
		return accessEnabled(tester, "放大图表") && accessDisabled(tester, "重置视角")
	})

	center := ui.Point{X: 500, Y: 380}
	// Non-positive pinch scales must be ignored.
	tester.Pinch(center, 0)
	tester.Pinch(center, -1.2)
	tester.Frame()
	if !accessDisabled(tester, "重置视角") {
		t.Fatalf("expected non-positive pinch scale to be ignored")
	}

	// Positive pinch scale zooms canvas and enables reset.
	tester.Pinch(center, 1.5)
	waitTester(t, tester, "reset enabled after pinch zoom", func() bool {
		return accessEnabled(tester, "重置视角")
	})

	if err := tester.Click("重置视角"); err != nil {
		t.Fatalf("click 重置视角: %v", err)
	}
	waitTester(t, tester, "reset disabled after reset", func() bool {
		return accessDisabled(tester, "重置视角")
	})

	assertReactiveClean(t, tester)
}

func TestFigraRuntimeErrorRetryAndSyntaxErrorNoRetry(t *testing.T) {
	const validDSL = "size 540 360\nrange x -4..4 y -3..3\naxes grid=true\nf(x) = x^2"
	origFactory := newFigraSessionWorker
	defer func() { newFigraSessionWorker = origFactory }()

	attempts := 0
	newFigraSessionWorker = func(dsl string, dark bool, pal map[string]string, onResult func(mathfmt.SessionResp, bool)) *mathfmt.SessionWorker {
		attempts++
		if attempts == 1 {
			go onResult(mathfmt.SessionResp{
				OK:         false,
				RuntimeErr: "figra wasm init failed",
			}, false)
			return nil
		}
		return origFactory(dsl, dark, pal, onResult)
	}

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "retry-figra-book",
		Title: "恢复测试本",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "恢复测试卡片", Body: "```figra\n" + validDSL + "\n```"}},
	}
	app := &workspace{store: store}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail
	app.openFigraPreview(validDSL)

	tester := ui.NewTester(app.view, 900, 700)
	defer tester.Close()
	tester.Frame()
	waitTester(t, tester, "runtime error overlay with retry button", func() bool {
		return tester.HasText("Figra 渲染器暂不可用") && tester.HasText("重试")
	})

	if err := tester.Click("重试"); err != nil {
		t.Fatalf("click 重试: %v", err)
	}
	waitTester(t, tester, "retried Figra session recovered", func() bool {
		return attempts >= 2 && accessEnabled(tester, "放大图表") && !tester.HasText("Figra 渲染器暂不可用") && !tester.HasText("重试")
	})

	// Syntax error must NOT show the runtime retry button.
	app.closeFigraPreview()
	tester.Frame()
	const badDSL = "size 400 300\nsegment s = A -- B"
	app.openFigraPreview(badDSL)
	tester.Frame()
	waitTester(t, tester, "syntax error overlay without retry", func() bool {
		return tester.HasText("Figra 图表语法有误")
	})
	if tester.HasText("重试") {
		t.Fatalf("expected no 重试 button on DSL syntax error; texts=%v", tester.Texts())
	}

	assertReactiveClean(t, tester)
}

func TestFigraCardShadowTracksThemeToggle(t *testing.T) {
	const dsl = "size 540 360\nrange x -4..4 y -3..3\naxes grid=true\nf(x) = x^2"
	makeApp := func(appearance string) (*workspace, *ui.Tester) {
		store := notebook.NewStore(t.TempDir())
		book := notebook.Book{
			ID:    "shadow-figra-book",
			Title: "阴影主题测试",
			Roots: []string{"n1"},
			Notes: []notebook.Note{{ID: "n1", Title: "主题", Body: "```figra\n" + dsl + "\n```"}},
		}
		app := &workspace{store: store}
		app.settings.Appearance = appearance
		app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
		app.selected = "n1"
		app.page = detail
		app.openFigraPreview(dsl)
		tester := ui.NewTester(app.view, 900, 700)
		tester.Frame()
		waitTester(t, tester, "Figra preview ready ("+appearance+")", func() bool {
			return accessEnabled(tester, "放大图表")
		})
		settleFrames(tester, time.Second)
		return app, tester
	}

	// Open in light mode, then toggle to dark mode while modal stays mounted.
	app, toggledTester := makeApp("light")
	defer toggledTester.Close()
	app.settings.Appearance = "dark"
	app.notify()
	settleFrames(toggledTester, time.Second)
	toggledImg := toggledTester.Image()

	// Open directly in dark mode as reference.
	_, directDarkTester := makeApp("dark")
	defer directDarkTester.Close()
	directDarkImg := directDarkTester.Image()

	// Compare the bottom shadow band below the card frame (y=672..690, x=450).
	for y := 672; y <= 690; y += 2 {
		got := toggledImg.RGBAAt(450, y)
		want := directDarkImg.RGBAAt(450, y)
		if got != want {
			t.Fatalf("shadow pixel mismatch at (450,%d) after light->dark toggle: got=%+v want=%+v", y, got, want)
		}
	}

	assertReactiveClean(t, toggledTester)
}

func TestDarkModeInlineFigraCardsUseSurfaceToken(t *testing.T) {
	mathfmt.ClearCaches()
	const dsl = "size 520 340\nrange x -2..2 y -1..4\naxes grid=true\nparam k = 1 in 0.5..3 step 0.5\nf(x) = k * x^2"
	wantRGBA := func(c style.Color) color.RGBA {
		return color.RGBA{R: c.R, G: c.G, B: c.B, A: c.A}
	}

	store := notebook.NewStore(t.TempDir())
	book := notebook.Book{
		ID:    "dark-figra-surface-book",
		Title: "暗色 Figra 卡片",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{
			ID:    "n1",
			Title: "谐波函数",
			Body:  "```figra\n" + dsl + "\n```",
		}},
	}

	app := &workspace{store: store}
	app.settings.Appearance = "dark"
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.selected = "n1"
	app.page = detail

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()

	// 1. Reader-mode loading placeholder renders on dark.surface, not dark.mediaPaper.
	// Inspect immediately after NewTester (before tester.Frame drains async c.Post callbacks).
	if !tester.HasText("图表加载中…") {
		t.Fatalf("expected immediate loading placeholder on cold cache; texts=%v", tester.Texts())
	}
	loadRect, ok := tester.Find("放大 Figra 图表")
	if !ok {
		t.Fatalf("missing reader Figra loading button; texts=%v", tester.Texts())
	}
	if got := tester.Image().RGBAAt(int(loadRect.X+5), int(loadRect.Y+5)); got != wantRGBA(dark.surface) {
		t.Fatalf("reader Figra loading card frame = %v, want dark.surface %v (mediaPaper=%v)", got, wantRGBA(dark.surface), wantRGBA(dark.mediaPaper))
	}

	// 2. Reader-mode resolved Figra card renders its frame padding on dark.surface.
	waitTester(t, tester, "dark-mode inline Figra settled", func() bool {
		return tester.HasText("可调参数 · 点击交互") && !tester.HasText("图表加载中…")
	})
	resolvedRect, ok := tester.Find("放大 Figra 图表")
	if !ok {
		t.Fatalf("missing resolved reader Figra button; texts=%v", tester.Texts())
	}
	if got := tester.Image().RGBAAt(int(resolvedRect.X+5), int(resolvedRect.Y+5)); got != wantRGBA(dark.surface) {
		t.Fatalf("reader Figra resolved card frame = %v, want dark.surface %v (mediaPaper=%v)", got, wantRGBA(dark.surface), wantRGBA(dark.mediaPaper))
	}

	// 3. Compact-mode loading placeholder and resolved card both use dark.surface.
	mathfmt.ClearCaches()
	compactTester := ui.NewTester(func() {
		ui.Box().Style(
			style.Width(style.Fill), style.Height(style.Fill),
			style.Background(dark.canvas), style.Padding(12),
		).Children(func() {
			renderFigraBlock(dark, dsl, richRenderOpts{compact: true, maxWidth: 220})
		})
	}, 320, 260)
	defer compactTester.Close()

	// Inside the compact card's 5dp padding (offset 12dp outer padding + 3dp inside 1px border).
	if got := compactTester.Image().RGBAAt(15, 15); got != wantRGBA(dark.surface) {
		t.Fatalf("compact Figra loading card frame = %v, want dark.surface %v (mediaPaper=%v)", got, wantRGBA(dark.surface), wantRGBA(dark.mediaPaper))
	}
	waitTester(t, compactTester, "compact dark Figra settled", func() bool {
		_, ok := mathfmt.PeekFigraCache(dsl, true, figraPalette(dark))
		return ok
	})
	compactTester.Frame()
	if got := compactTester.Image().RGBAAt(15, 15); got != wantRGBA(dark.surface) {
		t.Fatalf("compact Figra resolved card frame = %v, want dark.surface %v (mediaPaper=%v)", got, wantRGBA(dark.surface), wantRGBA(dark.mediaPaper))
	}

	assertReactiveClean(t, tester)
	assertReactiveClean(t, compactTester)
}
