package mathfmt

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tetratelabs/wazero/api"
)

func TestParseCurrencyAndInlineMath(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantKinds []InlineKind
		wantFirst string
	}{
		{
			name:      "single currency",
			input:     "Price is $100 today",
			wantKinds: []InlineKind{InlineText},
			wantFirst: "Price is $100 today",
		},
		{
			name:      "currency range",
			input:     "Between $5-$10 per unit",
			wantKinds: []InlineKind{InlineText},
			wantFirst: "Between $5-$10 per unit",
		},
		{
			name:      "two currency amounts",
			input:     "Total is $100 + $200",
			wantKinds: []InlineKind{InlineText},
			wantFirst: "Total is $100 + $200",
		},
		{
			name:      "escaped dollar",
			input:     `Cost is \$5 and $x^2$`,
			wantKinds: []InlineKind{InlineText, InlineMath},
			wantFirst: "Cost is $5 and ",
		},
		{
			name:      "inline code protects dollar",
			input:     "Run `$x$` then $y=1$",
			wantKinds: []InlineKind{InlineText, InlineCode, InlineText, InlineMath},
			wantFirst: "Run ",
		},
		{
			name:      "euler identity",
			input:     "$e^{i\\pi}+1=0$",
			wantKinds: []InlineKind{InlineMath},
			wantFirst: `e^{i\pi}+1=0`,
		},
		{
			name:      "chinese with inline math",
			input:     `设 $f(x)=\frac{1}{x}$，则 $f'(x)<0$。`,
			wantKinds: []InlineKind{InlineText, InlineMath, InlineText, InlineMath, InlineText},
			wantFirst: "设 ",
		},
		{
			name:      "currency does not swallow following inline math",
			input:     "费用 $5，然后令 $x=1$",
			wantKinds: []InlineKind{InlineText, InlineMath},
			wantFirst: "费用 $5，然后令 ",
		},
		{
			name:      "english currency before inline math",
			input:     "Between $5 and $x=1$",
			wantKinds: []InlineKind{InlineText, InlineMath},
			wantFirst: "Between $5 and ",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runs := ParseInlines(tc.input)
			if len(runs) != len(tc.wantKinds) {
				t.Fatalf("got %d runs (%+v), want %d", len(runs), runs, len(tc.wantKinds))
			}
			for i, kind := range tc.wantKinds {
				if runs[i].Kind != kind {
					t.Errorf("run[%d].Kind = %v, want %v", i, runs[i].Kind, kind)
				}
			}
			if tc.wantKinds[0] == InlineMath {
				if runs[0].Latex != tc.wantFirst {
					t.Errorf("run[0].Latex = %q, want %q", runs[0].Latex, tc.wantFirst)
				}
			} else if runs[0].Text != tc.wantFirst {
				t.Errorf("run[0].Text = %q, want %q", runs[0].Text, tc.wantFirst)
			}
		})
	}
}

func TestParseBlocks(t *testing.T) {
	input := strings.Join([]string{
		"导数定义：",
		"",
		"$$",
		`f'(x) = \lim_{h \to 0} \frac{f(x+h)-f(x)}{h}`,
		"$$",
		"",
		"$$E=mc^2$$",
		"",
		"```figra",
		"range x -2..2 y -1..4",
		"f(x) = x^2",
		"```",
		"",
		"```figra",
		"unclosed fence stays text",
	}, "\n")

	blocks := ParseBlocks(input)
	if len(blocks) != 5 {
		t.Fatalf("got %d blocks (%+v), want 5", len(blocks), blocks)
	}
	if blocks[0].Kind != BlockParagraph {
		t.Fatalf("block 0 kind = %v, want paragraph", blocks[0].Kind)
	}
	if blocks[1].Kind != BlockDisplayMath || !strings.Contains(blocks[1].Latex, `\lim_{h \to 0}`) {
		t.Fatalf("block 1 = %+v, want multiline display math", blocks[1])
	}
	if blocks[2].Kind != BlockDisplayMath || blocks[2].Latex != "E=mc^2" {
		t.Fatalf("block 2 = %+v, want single-line display math", blocks[2])
	}
	if blocks[3].Kind != BlockFigra || !strings.Contains(blocks[3].Source, "f(x) = x^2") {
		t.Fatalf("block 3 = %+v, want figra block", blocks[3])
	}
	if blocks[4].Kind != BlockParagraph {
		t.Fatalf("block 4 kind = %v, want unclosed fence fallback to paragraph", blocks[4].Kind)
	}

	// Ordinary code fences must not extract display or inline math.
	codeSample := "```markdown\n$$\nx^2 + y^2 = 1\n$$\n```"
	codeBlocks := ParseBlocks(codeSample)
	if len(codeBlocks) != 1 || codeBlocks[0].Kind != BlockParagraph {
		t.Fatalf("expected ordinary fenced block to stay verbatim paragraph, got %+v", codeBlocks)
	}
	if ContainsActiveMathOrFigra(codeSample) {
		t.Fatalf("expected ordinary code fence not to report active math/figra")
	}
	if ContainsActiveMathOrFigra("Price is $100 and `$x$`") {
		t.Fatalf("expected currency/inline-code not to report active math/figra")
	}
	if !ContainsActiveMathOrFigra("Cost $5, then $x=1$") {
		t.Fatalf("expected active inline math detection")
	}

	w, h := EstimateFigraSize("# comment\nsize 640 480\nf(x)=x^2")
	if w != 640 || h != 480 {
		t.Fatalf("EstimateFigraSize = (%v, %v), want (640, 480)", w, h)
	}
	dw, dh := EstimateFigraSize("f(x)=x^2")
	if dw != 560 || dh != 360 {
		t.Fatalf("EstimateFigraSize default = (%v, %v), want (560, 360)", dw, dh)
	}
}

func TestEmbeddedFontsAndMapping(t *testing.T) {
	fonts := Fonts()
	if len(fonts) != 20 {
		t.Fatalf("got %d embedded KaTeX fonts, want 20", len(fonts))
	}
	if got := MapRatexFont("Math-Italic"); got != "KaTeX_Math-Italic" {
		t.Fatalf("MapRatexFont(Math-Italic) = %q, want KaTeX_Math-Italic", got)
	}
	if got := MapRatexFont("Size2-Regular"); got != "KaTeX_Size2-Regular" {
		t.Fatalf("MapRatexFont(Size2-Regular) = %q, want KaTeX_Size2-Regular", got)
	}
	if got := MapRatexFont("CJK-Regular"); got != "" {
		t.Fatalf("MapRatexFont(CJK-Regular) = %q, want empty fallback", got)
	}
}

func TestWasmRenderMathAndCache(t *testing.T) {
	cases := []struct {
		latex   string
		display bool
	}{
		{`\frac{a+b}{c}`, false},
		{`\int_0^\pi e^{-x}\sin x\,dx`, true},
		{`\sqrt{x^2+1}`, false},
		{`\ce{H2O}`, false},
		{`\color{red}{x}`, false},
	}
	for _, tc := range cases {
		res := RenderMath(tc.latex, tc.display, 16)
		if !res.OK {
			t.Fatalf("RenderMath(%q) failed: %s", tc.latex, res.Error)
		}
		if res.Width <= 0 || res.Ascent+res.Descent <= 0 || len(res.Items) == 0 {
			t.Fatalf("RenderMath(%q) returned empty bounds/items: %+v", tc.latex, res)
		}
		if strings.Contains(tc.latex, "red") {
			foundRed := false
			for _, it := range res.Items {
				if it.Color == "#ff0000" {
					foundRed = true
					break
				}
			}
			if !foundRed {
				t.Fatalf("expected #ff0000 item in %+v", res.Items)
			}
		}
	}

	// Cache hit should return identical result
	cached := RenderMath(`\frac{a+b}{c}`, false, 16)
	if !cached.OK || len(cached.Items) == 0 {
		t.Fatalf("cached RenderMath failed: %+v", cached)
	}

	bad := RenderMath(`\frac{1}{`, false, 14)
	if bad.OK || bad.Error == "" {
		t.Fatalf("expected error on invalid latex, got %+v", bad)
	}
}

func TestWasmRenderFigra(t *testing.T) {
	dsl2D := `
size 540 360
range x 0..3*pi y auto
axes grid=true x="x" y="y"
f(x) = e^{-x}\sin x on 0..3*pi, color=primary_curve, label="y=e^{-x}\\sin x"
area A1 between f and 0 on 0..pi, fill=shaded_fill, fill_opacity=0.28
`
	lightRes := RenderFigra(dsl2D, false, map[string]string{"primary_curve": "#0a66ff"})
	if !lightRes.OK {
		t.Fatalf("RenderFigra light failed: %+v", lightRes.Errors)
	}
	if lightRes.Width <= 0 || lightRes.Height <= 0 || len(lightRes.Items) < 5 {
		t.Fatalf("RenderFigra light missing geometry: %+v", lightRes)
	}
	hasMathLabel := false
	for _, it := range lightRes.Items {
		if it.Kind == "math_label" && it.Math != nil && it.Math.OK {
			hasMathLabel = true
			break
		}
	}
	if !hasMathLabel {
		t.Fatalf("expected pre-rendered RaTeX math_label in Figra output")
	}

	darkRes := RenderFigra(dsl2D, true, nil)
	if !darkRes.OK || darkRes.Background == lightRes.Background {
		t.Fatalf("expected dark theme background difference: light=%q dark=%q", lightRes.Background, darkRes.Background)
	}

	dsl3D := `
size 480 340
camera auto yaw=-52 pitch=25 proj=persp(10) axes=true
surface3d par: z = x^2 + y^2 on -1.2..1.2, grid=8x8, color=primary_curve
point P = (0, 0), label="极大值点"
`
	res3D := RenderFigra(dsl3D, false, nil)
	if !res3D.OK || !res3D.Meta.Has3D {
		t.Fatalf("expected 3D figra meta.has_3d=true, got %+v", res3D)
	}

	bad := RenderFigra("size 400 300\nsegment s = A -- B", false, nil)
	if bad.OK || len(bad.Errors) == 0 || bad.Errors[0].Line != 2 {
		t.Fatalf("expected line 2 error, got %+v", bad)
	}
}

func TestWasmSessionLifecycle2DAnd3D(t *testing.T) {
	dsl2D := `
size 520 360
range x -4..4 y -3..3
axes grid=true x="x" y="y"
param k = 1.0 in 0.5..3.0 step 0.5
f(x) = k * x^2, color=primary_curve
point P = (1, 1), interactive, color=accent
step 1 "Base" focus=f
step 2 "Point" focus=P
`
	sess, resp := OpenSession(dsl2D, false, nil)
	if !resp.OK || sess == nil || resp.State == nil || resp.Render == nil {
		t.Fatalf("OpenSession 2D failed: %+v", resp)
	}
	defer sess.Close()
	if !resp.State.HasInteractivePoints || resp.State.MaxStep != 2 || len(resp.State.Params) != 1 {
		t.Fatalf("unexpected 2D session state: %+v", resp.State)
	}

	var ptX, ptY float64
	foundPt := false
	for _, it := range resp.Render.Items {
		if it.Kind == "point_marker" {
			ptX, ptY = it.X, it.Y
			foundPt = true
			break
		}
	}
	if !foundPt {
		t.Fatalf("expected point_marker in initial render")
	}
	hit, ok := sess.HitTest(ptX, ptY, 14)
	if !ok || hit.NodeID != "P" || !hit.Interactive {
		t.Fatalf("HitTest = (%+v, %v), want interactive P", hit, ok)
	}

	if r := sess.DragPoint("P", ptX+24, ptY-16); !r.OK || !r.State.CanReset {
		t.Fatalf("DragPoint failed: %+v", r)
	}
	if r := sess.SetParam("k", 2.0); !r.OK || r.State.Params[0].Value != 2.0 {
		t.Fatalf("SetParam failed: %+v", r)
	}
	step1 := uint32(1)
	if r := sess.SetStep(&step1); !r.OK || r.State.ActiveStep == nil || *r.State.ActiveStep != 1 {
		t.Fatalf("SetStep failed: %+v", r)
	}
	if r := sess.Pan(20, -10); !r.OK {
		t.Fatalf("Pan failed: %+v", r)
	}
	if r := sess.Zoom(1.2, 260, 180); !r.OK {
		t.Fatalf("Zoom failed: %+v", r)
	}
	if r := sess.SetTheme(true, nil); !r.OK || r.Render.Background == resp.Render.Background {
		t.Fatalf("SetTheme dark failed: %+v", r)
	}
	if r := sess.Reset(); !r.OK || r.State.CanReset || r.State.Params[0].Value != 1.0 || r.State.ActiveStep != nil {
		t.Fatalf("Reset failed: %+v", r)
	}
	// Double close must be safe and subsequent actions must fail cleanly.
	sess.Close()
	sess.Close()
	if r := sess.Pan(1, 1); r.OK || r.RuntimeErr == "" {
		t.Fatalf("expected closed session error, got %+v", r)
	}

	dsl3D := `
size 480 340
camera auto yaw=-52 pitch=25 proj=persp(10) axes=true
surface3d par: z = x^2 + y^2 on -1.2..1.2, grid=6x6, color=primary_curve
`
	sess3D, resp3D := OpenSession(dsl3D, false, nil)
	if !resp3D.OK || sess3D == nil || !resp3D.State.Has3D {
		t.Fatalf("OpenSession 3D failed: %+v", resp3D)
	}
	defer sess3D.Close()
	if r := sess3D.Orbit(25, 10); !r.OK || !r.State.CanReset {
		t.Fatalf("Orbit failed: %+v", r)
	}
	if r := sess3D.Zoom(1.25, 240, 170); !r.OK {
		t.Fatalf("Zoom 3D failed: %+v", r)
	}
	if r := sess3D.Reset(); !r.OK || r.State.CanReset {
		t.Fatalf("Reset 3D failed: %+v", r)
	}
}

func TestParserFixesTildeFenceTightCurrencySizeAndLinearUnclosed(t *testing.T) {
	// 1. Tight Chinese currency followed immediately by inline math without space.
	runs := ParseInlines("费用$5，然后令$x=1$")
	if len(runs) != 2 || runs[0].Kind != InlineText || runs[0].Text != "费用$5，然后令" || runs[1].Kind != InlineMath || runs[1].Latex != "x=1" {
		t.Fatalf("unexpected tight currency parse: %+v", runs)
	}

	// 2. Tilde figra fences must trigger HasMathOrFigra & ContainsActiveMathOrFigra.
	tildeFigra := "~~~figra\nsize 1000x200\nf(x)=x\n~~~"
	if !HasMathOrFigra(tildeFigra) || !ContainsActiveMathOrFigra(tildeFigra) {
		t.Fatalf("expected tilde figra fence detected as active math/figra")
	}

	// 3. EstimateFigraSize supports WxH and keeps the last valid size directive.
	w, h := EstimateFigraSize("size 4000 1000\nsize 300 560\nf(x)=x")
	if w != 300 || h != 560 {
		t.Fatalf("expected last size directive (300, 560), got (%v, %v)", w, h)
	}
	wx, hx := EstimateFigraSize("size 1000x200\nf(x)=x")
	if wx != 1000 || hx != 200 {
		t.Fatalf("expected WxH size directive (1000, 200), got (%v, %v)", wx, hx)
	}

	// 4. Thousands of unclosed $$ blocks remain strictly linear without panicking or stalling.
	var sb strings.Builder
	for range 2000 {
		sb.WriteString("$$\nunclosed formula\n")
	}
	unclosedBlocks := ParseBlocks(sb.String())
	if len(unclosedBlocks) == 0 {
		t.Fatalf("expected fallback paragraph block for unclosed $$ lines")
	}

	// 5. EstimateMathSize reserves more height for nested fractions than plain terms.
	_, hPlain := EstimateMathSize("x", false, 12.2)
	_, hTall := EstimateMathSize(`\frac{1}{\frac{1}{\frac{1}{2}}}`, false, 12.2)
	if hTall <= hPlain {
		t.Fatalf("expected tall nested fraction estimate (%v) > plain (%v)", hTall, hPlain)
	}

	// 6. RenderMath preserves explicit \textcolor{black}{y} while omitting inherited color.
	ClearCaches()
	ml := RenderMath(`x + \textcolor{black}{y}`, false, 16)
	if !ml.OK {
		t.Fatalf("RenderMath failed: %s", ml.Error)
	}
	var sawInherited, sawBlack bool
	for _, it := range ml.Items {
		if it.Kind != "glyph" {
			continue
		}
		if it.Text == "x" && it.Color == "" {
			sawInherited = true
		}
		if it.Text == "y" && it.Color == "#000000" {
			sawBlack = true
		}
	}
	if !sawInherited || !sawBlack {
		t.Fatalf("expected inherited color for x (%v) and explicit #000000 for y (%v); items=%+v", sawInherited, sawBlack, ml.Items)
	}

	// PeekMathCache hits after RenderMath and misses for unrendered expression.
	if _, ok := PeekMathCache(`x + \textcolor{black}{y}`, false, 16); !ok {
		t.Fatalf("expected PeekMathCache hit after RenderMath")
	}
	if _, ok := PeekMathCache(`\alpha + \beta`, false, 16); ok {
		t.Fatalf("expected PeekMathCache miss for unrendered latex")
	}
}

func TestWarmupPeekFigraAndAsyncDeduplication(t *testing.T) {
	Warmup()
	Warmup()
	ClearCaches()

	dsl := "size 400 280\nrange x -2..2 y -2..2\nf(x) = x^2"
	pal := map[string]string{"primary_curve": "#0a66ff"}
	if _, ok := PeekFigraCache(dsl, false, pal); ok {
		t.Fatal("expected PeekFigraCache miss before render")
	}

	// 10 concurrent RenderMathAsync requests for the same uncached latex share 1 WASM call.
	const uncachedLatex = `\sum_{k=1}^{10} \frac{1}{k^2}`
	calls0 := WASMCallCount()
	var (
		wg        sync.WaitGroup
		delivered atomic.Int32
		widths    [10]float64
	)
	wg.Add(10)
	for i := range 10 {
		idx := i
		_, hit, _ := RenderMathAsync(uncachedLatex, true, 16, func(out MathLayout) {
			defer wg.Done()
			if !out.OK || out.Width <= 0 {
				t.Errorf("waiter %d received invalid layout: %+v", idx, out)
			}
			widths[idx] = out.Width
			delivered.Add(1)
		})
		if hit {
			t.Fatalf("expected cache miss for waiter %d", idx)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := WaitRenderQueueIdle(ctx); err != nil {
		t.Fatalf("WaitRenderQueueIdle: %v", err)
	}
	wg.Wait()
	if delivered.Load() != 10 {
		t.Fatalf("delivered = %d, want 10", delivered.Load())
	}
	if delta := WASMCallCount() - calls0; delta != 1 {
		t.Fatalf("expected 1 deduplicated WASM call for 10 identical math requests, got %d", delta)
	}
	for i := 1; i < 10; i++ {
		if widths[i] != widths[0] {
			t.Fatalf("waiter %d width %v != waiter 0 width %v", i, widths[i], widths[0])
		}
	}

	// Verify canceled waiter before worker pops task skips WASM execution.
	ClearCaches()
	calls1 := WASMCallCount()
	var canceledFired atomic.Bool
	_, _, _ = RenderFigraAsync(dsl, false, pal, func(out FigraRender) {
		if !out.OK {
			t.Errorf("expected OK figra render, got %+v", out)
		}
	})
	_, _, cancelMath := RenderMathAsync(`\int_0^5 u^3\,du`, true, 16, func(MathLayout) {
		canceledFired.Store(true)
	})
	if cancelMath != nil {
		cancelMath()
		cancelMath() // idempotent
	}
	if err := WaitRenderQueueIdle(ctx); err != nil {
		t.Fatalf("WaitRenderQueueIdle after cancel: %v", err)
	}
	if canceledFired.Load() {
		t.Fatal("canceled waiter callback must not execute")
	}
	if delta := WASMCallCount() - calls1; delta != 1 {
		t.Fatalf("expected only 1 WASM call (figra) after canceling queued math task, got %d", delta)
	}
	if _, ok := PeekFigraCache(dsl, false, pal); !ok {
		t.Fatal("expected PeekFigraCache hit after RenderFigraAsync")
	}

	// Concurrent RenderFigraAsync dedup + ClearCaches safety under -race.
	ClearCaches()
	doneClear := make(chan struct{})
	go func() {
		defer close(doneClear)
		for range 20 {
			ClearCaches()
		}
	}()
	var fwg sync.WaitGroup
	for range 6 {
		_, hit, _ := RenderFigraAsync(dsl, true, pal, func(FigraRender) {
			fwg.Done()
		})
		if !hit {
			fwg.Add(1)
		}
	}
	<-doneClear
	if err := WaitRenderQueueIdle(ctx); err != nil {
		t.Fatalf("WaitRenderQueueIdle under ClearCaches: %v", err)
	}
	fwg.Wait()
	ClearCaches()
	if _, ok := PeekFigraCache(dsl, false, pal); ok {
		t.Fatal("expected PeekFigraCache miss after ClearCaches")
	}
}

func TestAsyncRenderQueueInterleavedFIFOAndCancelIdleWakeup(t *testing.T) {
	q := newAsyncRenderQueue(
		newLRU[mathCacheKey, MathLayout](16),
		newLRU[figraCacheKey, FigraRender](16),
	)

	started := make(chan struct{})
	release := make(chan struct{})

	var (
		orderMu sync.Mutex
		order   []string
	)
	record := func(tag string) {
		orderMu.Lock()
		order = append(order, tag)
		orderMu.Unlock()
	}

	// Block the single worker on an initial math job so subsequent interleaved
	// math and Figra jobs accumulate in FIFO order before execution begins.
	_, hit, _ := q.math.enqueue(
		mathCacheKey{latex: "gate", displayMode: true, fontSizeQ: 160},
		func(MathLayout) { record("done:gate") },
		func() MathLayout {
			close(started)
			<-release
			record("run:gate")
			return MathLayout{OK: true, Width: 1}
		},
	)
	if hit {
		t.Fatal("expected cache miss for gate job")
	}
	<-started

	var (
		wg               sync.WaitGroup
		canceledRan      atomic.Bool
		canceledCallback atomic.Bool
	)
	wg.Add(3)

	_, hit, _ = q.figra.enqueue(
		figraCacheKey{dsl: "figra-1", theme: "light"},
		func(FigraRender) {
			defer wg.Done()
			record("done:figra-1")
		},
		func() FigraRender {
			record("run:figra-1")
			return FigraRender{OK: true}
		},
	)
	if hit {
		t.Fatal("expected cache miss for figra-1")
	}

	_, hit, _ = q.math.enqueue(
		mathCacheKey{latex: "math-1", displayMode: false, fontSizeQ: 140},
		func(MathLayout) {
			defer wg.Done()
			record("done:math-1")
		},
		func() MathLayout {
			record("run:math-1")
			return MathLayout{OK: true, Width: 2}
		},
	)
	if hit {
		t.Fatal("expected cache miss for math-1")
	}

	_, hit, _ = q.figra.enqueue(
		figraCacheKey{dsl: "figra-2", theme: "dark"},
		func(FigraRender) {
			defer wg.Done()
			record("done:figra-2")
		},
		func() FigraRender {
			record("run:figra-2")
			return FigraRender{OK: true}
		},
	)
	if hit {
		t.Fatal("expected cache miss for figra-2")
	}

	// Enqueue a tail job and cancel it before the worker pops it so the
	// skipped-job branch must broadcast idle to wake waitIdle.
	_, hit, cancelTail := q.math.enqueue(
		mathCacheKey{latex: "math-canceled-tail", displayMode: true, fontSizeQ: 160},
		func(MathLayout) { canceledCallback.Store(true) },
		func() MathLayout {
			canceledRan.Store(true)
			return MathLayout{OK: true}
		},
	)
	if hit {
		t.Fatal("expected cache miss for canceled tail job")
	}
	cancelTail()
	cancelTail() // idempotent

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	idleErr := make(chan error, 1)
	go func() {
		idleErr <- q.waitIdle(ctx)
	}()

	close(release)

	if err := <-idleErr; err != nil {
		t.Fatalf("waitIdle did not wake after canceled tail job: %v", err)
	}
	wg.Wait()

	if canceledRan.Load() {
		t.Fatal("canceled tail job must not execute render function")
	}
	if canceledCallback.Load() {
		t.Fatal("canceled tail job must not invoke callback")
	}

	want := []string{
		"run:gate", "done:gate",
		"run:figra-1", "done:figra-1",
		"run:math-1", "done:math-1",
		"run:figra-2", "done:figra-2",
	}
	orderMu.Lock()
	got := append([]string(nil), order...)
	orderMu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("execution order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("execution order[%d] = %q, want %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

func TestSessionWorkerCoalescingAndClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// 1. 2D Pan coalescing: 50 rapid Pan(2,-1) calls collapse well below 50 WASM calls and match single Pan(100,-50).
	dsl2D := "size 520 360\nrange x -4..4 y -3..3\naxes grid=true\nparam k = 1.0 in 0.5..3.0 step 0.5\nf(x) = k * x^2"
	var last2D SessionResp
	var mu sync.Mutex
	w2 := NewSessionWorker(dsl2D, false, nil, func(resp SessionResp, _ bool) {
		mu.Lock()
		last2D = resp
		mu.Unlock()
	})
	if err := w2.WaitIdle(ctx); err != nil {
		t.Fatalf("w2 initial WaitIdle: %v", err)
	}
	calls0 := WASMCallCount()
	for range 50 {
		w2.Pan(2, -1)
	}
	if err := w2.WaitIdle(ctx); err != nil {
		t.Fatalf("w2 pan burst WaitIdle: %v", err)
	}
	panCalls := WASMCallCount() - calls0
	if panCalls >= 15 {
		t.Fatalf("expected 50 rapid Pan calls coalesced well below 15 WASM calls, got %d", panCalls)
	}
	ref2, refResp := OpenSession(dsl2D, false, nil)
	if !refResp.OK || ref2 == nil {
		t.Fatalf("ref OpenSession 2D failed: %+v", refResp)
	}
	defer ref2.Close()
	want2D := ref2.Pan(100, -50)
	mu.Lock()
	got2D := last2D
	mu.Unlock()
	if !got2D.OK || got2D.Render == nil || want2D.Render == nil || len(got2D.Render.Items) != len(want2D.Render.Items) {
		t.Fatalf("coalesced 2D pan mismatch: gotOK=%v wantOK=%v", got2D.OK, want2D.OK)
	}
	// Reset after SetParam burst must drop stale param ops and deliver fromReset=true.
	var sawReset atomic.Bool
	wReset := NewSessionWorker(dsl2D, false, nil, func(resp SessionResp, fromReset bool) {
		if fromReset && resp.OK && resp.State != nil && !resp.State.CanReset && resp.State.Params[0].Value == 1.0 {
			sawReset.Store(true)
		}
	})
	if err := wReset.WaitIdle(ctx); err != nil {
		t.Fatalf("wReset initial WaitIdle: %v", err)
	}
	for i := range 20 {
		wReset.SetParam("k", 1.0+float64(i%4)*0.5)
	}
	wReset.Reset()
	if err := wReset.WaitIdle(ctx); err != nil {
		t.Fatalf("wReset burst WaitIdle: %v", err)
	}
	if !sawReset.Load() {
		t.Fatal("expected fromReset=true with restored param value")
	}
	wReset.Close()
	<-wReset.Done()
	w2.Close()
	<-w2.Done()

	// 2. 3D Orbit coalescing: 50 rapid Orbit(2,1) calls collapse cleanly.
	dsl3D := "size 480 340\ncamera auto yaw=-52 pitch=25 proj=persp(10) axes=true\nsurface3d par: z = x^2 + y^2 on -1.2..1.2, grid=6x6"
	var last3D SessionResp
	w3 := NewSessionWorker(dsl3D, false, nil, func(resp SessionResp, _ bool) {
		mu.Lock()
		last3D = resp
		mu.Unlock()
	})
	if err := w3.WaitIdle(ctx); err != nil {
		t.Fatalf("w3 initial WaitIdle: %v", err)
	}
	calls3 := WASMCallCount()
	for range 50 {
		w3.Orbit(2, 1)
	}
	if err := w3.WaitIdle(ctx); err != nil {
		t.Fatalf("w3 orbit burst WaitIdle: %v", err)
	}
	orbitCalls := WASMCallCount() - calls3
	if orbitCalls >= 15 {
		t.Fatalf("expected 50 rapid Orbit calls coalesced well below 15 WASM calls, got %d", orbitCalls)
	}
	mu.Lock()
	got3D := last3D
	mu.Unlock()
	if !got3D.OK || got3D.State == nil || !got3D.State.CanReset {
		t.Fatalf("expected valid 3D orbit result with CanReset=true, got %+v", got3D)
	}

	// Closing mid-burst finishes cleanly with zero hangs.
	for range 20 {
		w3.Zoom(1.05, 240, 170)
	}
	w3.Close()
	w3.Close() // idempotent
	select {
	case <-w3.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SessionWorker shutdown after Close")
	}
}

func TestFigraThemeAndCallFigraJSONErrors(t *testing.T) {
	if got := figraTheme(false); got != "light" {
		t.Fatalf("figraTheme(false) = %q, want %q", got, "light")
	}
	if got := figraTheme(true); got != "dark" {
		t.Fatalf("figraTheme(true) = %q, want %q", got, "dark")
	}

	if _, err := callFigraJSON[FigraRender](func(e *wasmEngine) api.Function { return e.dslFn }, make(chan int)); err == nil || !strings.HasPrefix(err.Error(), "figra_abi encode: ") {
		t.Fatalf("encode error = %v, want prefix %q", err, "figra_abi encode: ")
	}

	if _, err := callFigraJSON[FigraRender](func(*wasmEngine) api.Function { return nil }, figraDSLRequest{}); err == nil || !strings.HasPrefix(err.Error(), "figra_abi runtime: ") {
		t.Fatalf("runtime error = %v, want prefix %q", err, "figra_abi runtime: ")
	}

	if _, err := callFigraJSON[int](func(e *wasmEngine) api.Function { return e.dslFn }, figraDSLRequest{DSL: "size 400 300", Theme: figraTheme(false)}); err == nil || !strings.HasPrefix(err.Error(), "figra_abi decode: ") {
		t.Fatalf("decode error = %v, want prefix %q", err, "figra_abi decode: ")
	}
}
