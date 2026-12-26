package mathfmt

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

const (
	mathCacheCap  = 512
	figraCacheCap = 64
)

type lruCache[K comparable, V any] struct {
	cap     int
	mu      sync.Mutex
	entries map[K]*list.Element
	order   list.List
}

func (c *lruCache[K, V]) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = make(map[K]*list.Element, c.cap)
	c.order.Init()
}

type lruPair[K comparable, V any] struct {
	key K
	val V
}

func newLRU[K comparable, V any](capacity int) *lruCache[K, V] {
	return &lruCache[K, V]{
		cap:     capacity,
		entries: make(map[K]*list.Element, capacity),
	}
}

func (c *lruCache[K, V]) get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		c.order.MoveToFront(el)
		return el.Value.(lruPair[K, V]).val, true
	}
	var zero V
	return zero, false
}

func (c *lruCache[K, V]) put(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.entries[key]; ok {
		el.Value = lruPair[K, V]{key: key, val: val}
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(lruPair[K, V]{key: key, val: val})
	c.entries[key] = el
	for c.order.Len() > c.cap {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.order.Remove(back)
		delete(c.entries, back.Value.(lruPair[K, V]).key)
	}
}

type mathCacheKey struct {
	latex       string
	displayMode bool
	fontSizeQ   int32
}

type figraCacheKey struct {
	dsl        string
	theme      string
	paletteKey string
}

type wasmEngine struct {
	once             sync.Once
	initErr          error
	mu               sync.Mutex
	mod              api.Module
	alloc            api.Function
	dealloc          api.Function
	mathFn           api.Function
	dslFn            api.Function
	sessionCreateFn  api.Function
	sessionActionFn  api.Function
	sessionDestroyFn api.Function
}

var (
	engineInst    wasmEngine
	warmupOnce    sync.Once
	cacheEpoch    atomic.Uint64
	wasmCallCount atomic.Int64
	mathCache     = newLRU[mathCacheKey, MathLayout](mathCacheCap)
	figraCache    = newLRU[figraCacheKey, FigraRender](figraCacheCap)
)

// WASMCallCount returns the cumulative number of WASM ABI calls executed.
func WASMCallCount() int64 { return wasmCallCount.Load() }

// Warmup compiles and instantiates the embedded WASM module on a background goroutine.
func Warmup() {
	warmupOnce.Do(func() {
		go func() { _ = engineInst.init() }()
	})
}

func (e *wasmEngine) init() error {
	e.once.Do(func() {
		if len(wasmBytes) == 0 {
			e.initErr = errors.New("embedded figra_abi.wasm is empty")
			return
		}
		ctx := context.Background()
		// Use the pure-Go interpreter so signed Hardened Runtime / W^X targets
		// do not require JIT memory permissions.
		rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
		compiled, err := rt.CompileModule(ctx, wasmBytes)
		if err != nil {
			e.initErr = fmt.Errorf("compile figra_abi.wasm: %w", err)
			return
		}
		mod, err := rt.InstantiateModule(ctx, compiled, wazero.NewModuleConfig().WithName("figra_abi"))
		if err != nil {
			e.initErr = fmt.Errorf("instantiate figra_abi.wasm: %w", err)
			return
		}
		alloc := mod.ExportedFunction("figra_alloc")
		dealloc := mod.ExportedFunction("figra_dealloc")
		mathFn := mod.ExportedFunction("figra_render_math")
		dslFn := mod.ExportedFunction("figra_render_dsl")
		sessionCreateFn := mod.ExportedFunction("figra_session_create")
		sessionActionFn := mod.ExportedFunction("figra_session_action")
		sessionDestroyFn := mod.ExportedFunction("figra_session_destroy")
		if alloc == nil || dealloc == nil || mathFn == nil || dslFn == nil ||
			sessionCreateFn == nil || sessionActionFn == nil || sessionDestroyFn == nil {
			e.initErr = errors.New("figra_abi.wasm missing required ABI exports")
			return
		}
		e.mod = mod
		e.alloc = alloc
		e.dealloc = dealloc
		e.mathFn = mathFn
		e.dslFn = dslFn
		e.sessionCreateFn = sessionCreateFn
		e.sessionActionFn = sessionActionFn
		e.sessionDestroyFn = sessionDestroyFn
	})
	return e.initErr
}

func (e *wasmEngine) callMath(payload []byte) ([]byte, error) {
	if err := e.init(); err != nil {
		return nil, err
	}
	return e.call(e.mathFn, payload)
}

func (e *wasmEngine) callDSL(payload []byte) ([]byte, error) {
	if err := e.init(); err != nil {
		return nil, err
	}
	return e.call(e.dslFn, payload)
}

func (e *wasmEngine) callSessionCreate(payload []byte) ([]byte, error) {
	if err := e.init(); err != nil {
		return nil, err
	}
	return e.call(e.sessionCreateFn, payload)
}

func (e *wasmEngine) callSessionAction(payload []byte) ([]byte, error) {
	if err := e.init(); err != nil {
		return nil, err
	}
	return e.call(e.sessionActionFn, payload)
}

func (e *wasmEngine) destroySession(handle uint32) {
	if handle == 0 {
		return
	}
	if err := e.init(); err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	_, _ = e.sessionDestroyFn.Call(context.Background(), uint64(handle))
}

func (e *wasmEngine) call(fn api.Function, payload []byte) ([]byte, error) {
	if err := e.init(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	ctx := context.Background()
	inLen := uint64(len(payload))
	res, err := e.alloc.Call(ctx, inLen)
	if err != nil {
		return nil, fmt.Errorf("wasm alloc(%d): %w", inLen, err)
	}
	inPtr := uint32(res[0])
	if inLen > 0 && inPtr == 0 {
		return nil, fmt.Errorf("wasm alloc(%d) returned null", inLen)
	}
	defer func() {
		if inPtr != 0 && inLen != 0 {
			_, _ = e.dealloc.Call(ctx, uint64(inPtr), inLen)
		}
	}()

	if inLen > 0 {
		if !e.mod.Memory().Write(inPtr, payload) {
			return nil, fmt.Errorf("wasm memory write failed at %d (%d bytes)", inPtr, inLen)
		}
	}

	outRes, err := fn.Call(ctx, uint64(inPtr), uint64(inLen))
	wasmCallCount.Add(1)
	if err != nil {
		return nil, fmt.Errorf("wasm call failed: %w", err)
	}
	packed := outRes[0]
	outPtr := uint32(packed >> 32)
	outLen := uint32(packed)
	if outLen == 0 {
		return nil, nil
	}
	defer func() {
		if outPtr != 0 && outLen != 0 {
			_, _ = e.dealloc.Call(ctx, uint64(outPtr), uint64(outLen))
		}
	}()

	raw, ok := e.mod.Memory().Read(outPtr, outLen)
	if !ok {
		return nil, fmt.Errorf("wasm memory read failed at %d (%d bytes)", outPtr, outLen)
	}
	out := make([]byte, len(raw))
	copy(out, raw)
	return out, nil
}

func quantizeFontSize(fontSize float32) int32 {
	if fontSize <= 0 {
		return 140
	}
	return int32(math.Round(float64(fontSize) * 10))
}

// PeekMathCache checks whether the layout for (latex, displayMode, fontSize)
// is already cached without invoking the WASM engine.
func PeekMathCache(latex string, displayMode bool, fontSize float32) (MathLayout, bool) {
	q := quantizeFontSize(fontSize)
	return mathCache.get(mathCacheKey{latex: latex, displayMode: displayMode, fontSizeQ: q})
}

// RenderMath lays out a LaTeX math string via RaTeX inside the embedded WASM engine.
func RenderMath(latex string, displayMode bool, fontSize float32) MathLayout {
	q := quantizeFontSize(fontSize)
	key := mathCacheKey{latex: latex, displayMode: displayMode, fontSizeQ: q}
	if cached, ok := mathCache.get(key); ok {
		return cached
	}

	ep := cacheEpoch.Load()
	reqBytes, err := json.Marshal(struct {
		Latex       string  `json:"latex"`
		DisplayMode bool    `json:"display_mode"`
		FontSize    float64 `json:"font_size"`
	}{
		Latex:       latex,
		DisplayMode: displayMode,
		FontSize:    float64(q) / 10.0,
	})
	if err != nil {
		return MathLayout{OK: false, Error: err.Error()}
	}
	raw, err := engineInst.callMath(reqBytes)
	if err != nil {
		return MathLayout{OK: false, Error: err.Error()}
	}
	var out MathLayout
	if err := json.Unmarshal(raw, &out); err != nil {
		return MathLayout{OK: false, Error: fmt.Errorf("decode math layout: %w", err).Error()}
	}
	if cacheEpoch.Load() == ep {
		mathCache.put(key, out)
	}
	return out
}

func canonicalPaletteKey(palette map[string]string) string {
	if len(palette) == 0 {
		return ""
	}
	keys := make([]string, 0, len(palette))
	for k := range palette {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(palette[k])
		sb.WriteByte(';')
	}
	return sb.String()
}

// PeekFigraCache checks whether the Figra render for (dsl, dark, palette)
// is already cached without invoking the WASM engine.
func PeekFigraCache(dsl string, dark bool, palette map[string]string) (FigraRender, bool) {
	theme := "light"
	if dark {
		theme = "dark"
	}
	return figraCache.get(figraCacheKey{dsl: dsl, theme: theme, paletteKey: canonicalPaletteKey(palette)})
}

// ClearCaches drops cached math and Figra render outputs without blocking on WASM.
func ClearCaches() {
	cacheEpoch.Add(1)
	mathCache.clear()
	figraCache.clear()
}

// RenderFigra compiles and renders a Figra DSL source block into a vector DisplayList.
func RenderFigra(dsl string, dark bool, palette map[string]string) FigraRender {
	theme := "light"
	if dark {
		theme = "dark"
	}
	pkey := canonicalPaletteKey(palette)
	key := figraCacheKey{dsl: dsl, theme: theme, paletteKey: pkey}
	if cached, ok := figraCache.get(key); ok {
		return cached
	}

	ep := cacheEpoch.Load()
	reqBytes, err := json.Marshal(struct {
		DSL     string            `json:"dsl"`
		Theme   string            `json:"theme"`
		Palette map[string]string `json:"palette,omitempty"`
	}{
		DSL:     dsl,
		Theme:   theme,
		Palette: palette,
	})
	if err != nil {
		return FigraRender{OK: false, RuntimeErr: fmt.Sprintf("figra_abi encode: %v", err)}
	}
	raw, err := engineInst.callDSL(reqBytes)
	if err != nil {
		return FigraRender{OK: false, RuntimeErr: fmt.Sprintf("figra_abi runtime: %v", err)}
	}
	var out FigraRender
	if err := json.Unmarshal(raw, &out); err != nil {
		return FigraRender{OK: false, RuntimeErr: fmt.Sprintf("figra_abi decode: %v", err)}
	}
	if cacheEpoch.Load() == ep {
		figraCache.put(key, out)
	}
	return out
}

// Session manages a stateful interactive Figra scene inside the embedded WASM engine.
type Session struct {
	mu     sync.Mutex
	handle uint32
	closed bool
}

// OpenSession compiles dsl into a live interactive WASM SceneSession and renders its initial frame.
func OpenSession(dsl string, dark bool, palette map[string]string) (*Session, SessionResp) {
	theme := "light"
	if dark {
		theme = "dark"
	}
	reqBytes, err := json.Marshal(struct {
		DSL     string            `json:"dsl"`
		Theme   string            `json:"theme"`
		Palette map[string]string `json:"palette,omitempty"`
	}{
		DSL:     dsl,
		Theme:   theme,
		Palette: palette,
	})
	if err != nil {
		return nil, SessionResp{OK: false, RuntimeErr: fmt.Sprintf("figra_abi encode: %v", err)}
	}
	raw, err := engineInst.callSessionCreate(reqBytes)
	if err != nil {
		return nil, SessionResp{OK: false, RuntimeErr: fmt.Sprintf("figra_abi runtime: %v", err)}
	}
	var out SessionResp
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, SessionResp{OK: false, RuntimeErr: fmt.Sprintf("figra_abi decode: %v", err)}
	}
	if !out.OK || out.Handle == 0 {
		return nil, out
	}
	return &Session{handle: out.Handle}, out
}

func (s *Session) action(act any) SessionResp {
	if s == nil {
		return SessionResp{OK: false, RuntimeErr: "nil figra session"}
	}
	s.mu.Lock()
	handle := s.handle
	closed := s.closed
	s.mu.Unlock()
	if closed || handle == 0 {
		return SessionResp{OK: false, RuntimeErr: "figra session closed"}
	}
	reqBytes, err := json.Marshal(struct {
		Handle uint32 `json:"handle"`
		Action any    `json:"action"`
	}{
		Handle: handle,
		Action: act,
	})
	if err != nil {
		return SessionResp{OK: false, RuntimeErr: fmt.Sprintf("figra_abi encode: %v", err)}
	}
	raw, err := engineInst.callSessionAction(reqBytes)
	if err != nil {
		return SessionResp{OK: false, RuntimeErr: fmt.Sprintf("figra_abi runtime: %v", err)}
	}
	var out SessionResp
	if err := json.Unmarshal(raw, &out); err != nil {
		return SessionResp{OK: false, RuntimeErr: fmt.Sprintf("figra_abi decode: %v", err)}
	}
	return out
}

func (s *Session) SetTheme(dark bool, palette map[string]string) SessionResp {
	theme := "light"
	if dark {
		theme = "dark"
	}
	return s.action(struct {
		Type    string            `json:"type"`
		Theme   string            `json:"theme"`
		Palette map[string]string `json:"palette,omitempty"`
	}{Type: "set_theme", Theme: theme, Palette: palette})
}

func (s *Session) Pan(dxPx, dyPx float64) SessionResp {
	return s.action(struct {
		Type string  `json:"type"`
		DX   float64 `json:"dx_px"`
		DY   float64 `json:"dy_px"`
	}{Type: "pan", DX: dxPx, DY: dyPx})
}

func (s *Session) Zoom(factor, anchorX, anchorY float64) SessionResp {
	return s.action(struct {
		Type    string  `json:"type"`
		Factor  float64 `json:"factor"`
		AnchorX float64 `json:"anchor_x"`
		AnchorY float64 `json:"anchor_y"`
	}{Type: "zoom", Factor: factor, AnchorX: anchorX, AnchorY: anchorY})
}

func (s *Session) Orbit(dxPx, dyPx float64) SessionResp {
	return s.action(struct {
		Type string  `json:"type"`
		DX   float64 `json:"dx_px"`
		DY   float64 `json:"dy_px"`
	}{Type: "orbit", DX: dxPx, DY: dyPx})
}

func (s *Session) HitTest(x, y, radiusPx float64) (HitInfo, bool) {
	resp := s.action(struct {
		Type   string  `json:"type"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Radius float64 `json:"radius_px"`
	}{Type: "hit_test", X: x, Y: y, Radius: radiusPx})
	if !resp.OK || resp.Hit == nil {
		return HitInfo{}, false
	}
	return *resp.Hit, true
}

func (s *Session) DragPoint(id string, x, y float64) SessionResp {
	return s.action(struct {
		Type string  `json:"type"`
		ID   string  `json:"id"`
		X    float64 `json:"x"`
		Y    float64 `json:"y"`
	}{Type: "drag_point", ID: id, X: x, Y: y})
}

func (s *Session) SetParam(id string, value float64) SessionResp {
	return s.action(struct {
		Type  string  `json:"type"`
		ID    string  `json:"id"`
		Value float64 `json:"value"`
	}{Type: "set_param", ID: id, Value: value})
}

func (s *Session) SetStep(step *uint32) SessionResp {
	return s.action(struct {
		Type string  `json:"type"`
		Step *uint32 `json:"step"`
	}{Type: "set_step", Step: step})
}

func (s *Session) Reset() SessionResp {
	return s.action(struct {
		Type string `json:"type"`
	}{Type: "reset"})
}

func (s *Session) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	handle := s.handle
	s.handle = 0
	s.mu.Unlock()
	engineInst.destroySession(handle)
}
