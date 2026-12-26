package mathfmt

import (
	"context"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
)

type mathWaiter struct {
	fn       func(MathLayout)
	canceled atomic.Bool
}

type figraWaiter struct {
	fn       func(FigraRender)
	canceled atomic.Bool
}

type renderTaskKind uint8

const (
	taskMath renderTaskKind = iota
	taskFigra
)

type renderTask struct {
	kind     renderTaskKind
	mathKey  mathCacheKey
	figraKey figraCacheKey
	dsl      string
	dark     bool
	palette  map[string]string
}

type asyncRenderQueue struct {
	startOnce     sync.Once
	mu            sync.Mutex
	cond          *sync.Cond
	queue         []renderTask
	mathWaiters   map[mathCacheKey][]*mathWaiter
	figraWaiters  map[figraCacheKey][]*figraWaiter
	inFlightMath  map[mathCacheKey]bool
	inFlightFigra map[figraCacheKey]bool
}

var renderQueue = func() *asyncRenderQueue {
	q := &asyncRenderQueue{
		mathWaiters:   make(map[mathCacheKey][]*mathWaiter),
		figraWaiters:  make(map[figraCacheKey][]*figraWaiter),
		inFlightMath:  make(map[mathCacheKey]bool),
		inFlightFigra: make(map[figraCacheKey]bool),
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}()

func (q *asyncRenderQueue) start() {
	q.startOnce.Do(func() {
		go q.run()
	})
}

func (q *asyncRenderQueue) run() {
	for {
		q.mu.Lock()
		for len(q.queue) == 0 {
			q.cond.Wait()
		}
		task := q.queue[0]
		q.queue[0] = renderTask{}
		q.queue = q.queue[1:]
		if len(q.queue) == 0 {
			q.queue = nil
		}

		switch task.kind {
		case taskMath:
			key := task.mathKey
			if len(q.mathWaiters[key]) == 0 {
				if len(q.queue) == 0 && len(q.inFlightMath) == 0 && len(q.inFlightFigra) == 0 {
					q.cond.Broadcast()
				}
				q.mu.Unlock()
				continue
			}
			q.inFlightMath[key] = true
			q.mu.Unlock()

			out := RenderMath(key.latex, key.displayMode, float32(key.fontSizeQ)/10.0)

			q.mu.Lock()
			waiters := q.mathWaiters[key]
			delete(q.mathWaiters, key)
			delete(q.inFlightMath, key)
			if len(q.queue) == 0 && len(q.inFlightMath) == 0 && len(q.inFlightFigra) == 0 {
				q.cond.Broadcast()
			}
			q.mu.Unlock()

			for _, w := range waiters {
				if w != nil && w.fn != nil && !w.canceled.Load() {
					w.fn(out)
				}
			}

		case taskFigra:
			key := task.figraKey
			if len(q.figraWaiters[key]) == 0 {
				if len(q.queue) == 0 && len(q.inFlightMath) == 0 && len(q.inFlightFigra) == 0 {
					q.cond.Broadcast()
				}
				q.mu.Unlock()
				continue
			}
			q.inFlightFigra[key] = true
			q.mu.Unlock()

			out := RenderFigra(task.dsl, task.dark, task.palette)

			q.mu.Lock()
			waiters := q.figraWaiters[key]
			delete(q.figraWaiters, key)
			delete(q.inFlightFigra, key)
			if len(q.queue) == 0 && len(q.inFlightMath) == 0 && len(q.inFlightFigra) == 0 {
				q.cond.Broadcast()
			}
			q.mu.Unlock()

			for _, w := range waiters {
				if w != nil && w.fn != nil && !w.canceled.Load() {
					w.fn(out)
				}
			}
		}
	}
}

// RenderMathAsync returns the cached layout immediately on hit, or schedules a
// deduplicated background render on miss. The returned cancel function suppresses
// onDone and skips WASM execution if all waiters cancel before work starts.
func RenderMathAsync(latex string, displayMode bool, fontSize float32, onDone func(MathLayout)) (MathLayout, bool, func()) {
	if cached, ok := PeekMathCache(latex, displayMode, fontSize); ok {
		return cached, true, nil
	}
	q := renderQueue
	q.start()
	key := mathCacheKey{latex: latex, displayMode: displayMode, fontSizeQ: quantizeFontSize(fontSize)}

	q.mu.Lock()
	if cached, ok := mathCache.get(key); ok {
		q.mu.Unlock()
		return cached, true, nil
	}
	w := &mathWaiter{fn: onDone}
	q.mathWaiters[key] = append(q.mathWaiters[key], w)
	if !q.inFlightMath[key] && len(q.mathWaiters[key]) == 1 {
		q.queue = append(q.queue, renderTask{kind: taskMath, mathKey: key})
		q.cond.Signal()
	}
	q.mu.Unlock()

	cancel := func() {
		if !w.canceled.CompareAndSwap(false, true) {
			return
		}
		q.mu.Lock()
		list := q.mathWaiters[key]
		if idx := slices.Index(list, w); idx >= 0 {
			list = slices.Delete(list, idx, idx+1)
			if len(list) == 0 {
				delete(q.mathWaiters, key)
			} else {
				q.mathWaiters[key] = list
			}
		}
		q.mu.Unlock()
	}
	return MathLayout{}, false, cancel
}

// RenderFigraAsync returns the cached Figra render immediately on hit, or schedules a
// deduplicated background render on miss. palette is cloned before enqueuing.
func RenderFigraAsync(dsl string, dark bool, palette map[string]string, onDone func(FigraRender)) (FigraRender, bool, func()) {
	theme := "light"
	if dark {
		theme = "dark"
	}
	palCopy := maps.Clone(palette)
	key := figraCacheKey{dsl: dsl, theme: theme, paletteKey: canonicalPaletteKey(palCopy)}
	if cached, ok := figraCache.get(key); ok {
		return cached, true, nil
	}

	q := renderQueue
	q.start()
	q.mu.Lock()
	if cached, ok := figraCache.get(key); ok {
		q.mu.Unlock()
		return cached, true, nil
	}
	w := &figraWaiter{fn: onDone}
	q.figraWaiters[key] = append(q.figraWaiters[key], w)
	if !q.inFlightFigra[key] && len(q.figraWaiters[key]) == 1 {
		q.queue = append(q.queue, renderTask{
			kind:     taskFigra,
			figraKey: key,
			dsl:      dsl,
			dark:     dark,
			palette:  palCopy,
		})
		q.cond.Signal()
	}
	q.mu.Unlock()

	cancel := func() {
		if !w.canceled.CompareAndSwap(false, true) {
			return
		}
		q.mu.Lock()
		list := q.figraWaiters[key]
		if idx := slices.Index(list, w); idx >= 0 {
			list = slices.Delete(list, idx, idx+1)
			if len(list) == 0 {
				delete(q.figraWaiters, key)
			} else {
				q.figraWaiters[key] = list
			}
		}
		q.mu.Unlock()
	}
	return FigraRender{}, false, cancel
}

// WaitRenderQueueIdle blocks until the background render queue has no queued or
// in-flight tasks, or until ctx is canceled.
func WaitRenderQueueIdle(ctx context.Context) error {
	q := renderQueue
	stop := context.AfterFunc(ctx, func() {
		q.mu.Lock()
		q.cond.Broadcast()
		q.mu.Unlock()
	})
	defer stop()

	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.queue) > 0 || len(q.inFlightMath) > 0 || len(q.inFlightFigra) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		q.cond.Wait()
	}
	return nil
}

type sessionOpKind uint8

const (
	opOpen sessionOpKind = iota
	opSetTheme
	opSetParam
	opSetStep
	opReset
	opZoom
	opPan
	opOrbit
	opDragPoint
	opPointerDown
	opPointerMove
	opPointerUp
)

type sessionOp struct {
	kind                 sessionOpKind
	dark                 bool
	palette              map[string]string
	id                   string
	value                float64
	step                 *uint32
	factor               float64
	anchorX, anchorY     float64
	dx, dy               float64
	x, y                 float64
	has3D                bool
	hasInteractivePoints bool
	radiusPx             float64
	panDX, panDY         float64
	orbitDX, orbitDY     float64
	hasFigPos            bool
}

// SessionWorker runs a stateful Figra Session on a dedicated background goroutine,
// coalescing rapid pan/orbit/zoom/drag/param events so the UI thread never stalls.
type SessionWorker struct {
	dsl         string
	initDark    bool
	initPalette map[string]string
	onResult    func(resp SessionResp, fromReset bool)

	mu     sync.Mutex
	cond   *sync.Cond
	ops    []sessionOp
	active bool
	closed bool
	done   chan struct{}
}

// NewSessionWorker creates a background worker and asynchronously opens the Figra session.
func NewSessionWorker(dsl string, dark bool, palette map[string]string, onResult func(resp SessionResp, fromReset bool)) *SessionWorker {
	w := &SessionWorker{
		dsl:         dsl,
		initDark:    dark,
		initPalette: maps.Clone(palette),
		onResult:    onResult,
		ops:         []sessionOp{{kind: opOpen}},
		done:        make(chan struct{}),
	}
	w.cond = sync.NewCond(&w.mu)
	go w.run()
	return w
}

func (w *SessionWorker) emit(resp SessionResp, fromReset bool) {
	if w.onResult == nil {
		return
	}
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return
	}
	w.onResult(resp, fromReset)
}

func (w *SessionWorker) run() {
	var (
		sess     *Session
		dragMode uint8 // 0=none, 1=pan, 2=orbit, 3=point
		dragPtID string
	)
	defer func() {
		if sess != nil {
			sess.Close()
		}
		w.mu.Lock()
		w.active = false
		w.cond.Broadcast()
		w.mu.Unlock()
		close(w.done)
	}()

	for {
		w.mu.Lock()
		for !w.closed && len(w.ops) == 0 {
			w.active = false
			w.cond.Broadcast()
			w.cond.Wait()
		}
		if w.closed {
			w.mu.Unlock()
			return
		}
		op := w.ops[0]
		w.ops[0] = sessionOp{}
		w.ops = w.ops[1:]
		if len(w.ops) == 0 {
			w.ops = nil
		}
		w.active = true
		w.mu.Unlock()

		switch op.kind {
		case opOpen:
			s, resp := OpenSession(w.dsl, w.initDark, w.initPalette)
			sess = s
			w.emit(resp, false)
		case opSetTheme:
			if sess != nil {
				w.emit(sess.SetTheme(op.dark, op.palette), false)
			}
		case opSetParam:
			if sess != nil {
				w.emit(sess.SetParam(op.id, op.value), false)
			}
		case opSetStep:
			if sess != nil {
				w.emit(sess.SetStep(op.step), false)
			}
		case opReset:
			if sess != nil {
				dragMode = 0
				dragPtID = ""
				w.emit(sess.Reset(), true)
			}
		case opZoom:
			if sess != nil {
				w.emit(sess.Zoom(op.factor, op.anchorX, op.anchorY), false)
			}
		case opPan:
			if sess != nil {
				w.emit(sess.Pan(op.dx, op.dy), false)
			}
		case opOrbit:
			if sess != nil {
				w.emit(sess.Orbit(op.dx, op.dy), false)
			}
		case opDragPoint:
			if sess != nil {
				w.emit(sess.DragPoint(op.id, op.x, op.y), false)
			}
		case opPointerDown:
			dragMode = 0
			dragPtID = ""
			if sess == nil {
				continue
			}
			if !op.has3D && op.hasInteractivePoints {
				if hit, found := sess.HitTest(op.x, op.y, op.radiusPx); found && hit.Interactive {
					dragMode = 3
					dragPtID = hit.NodeID
					continue
				}
			}
			if op.has3D {
				dragMode = 2
			} else {
				dragMode = 1
			}
		case opPointerMove:
			if sess == nil {
				continue
			}
			switch dragMode {
			case 1:
				if op.panDX != 0 || op.panDY != 0 {
					w.emit(sess.Pan(op.panDX, op.panDY), false)
				}
			case 2:
				if op.orbitDX != 0 || op.orbitDY != 0 {
					w.emit(sess.Orbit(op.orbitDX, op.orbitDY), false)
				}
			case 3:
				if op.hasFigPos && dragPtID != "" {
					w.emit(sess.DragPoint(dragPtID, op.x, op.y), false)
				}
			}
		case opPointerUp:
			dragMode = 0
			dragPtID = ""
		}
	}
}

func (w *SessionWorker) enqueue(op sessionOp) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	n := len(w.ops)
	switch op.kind {
	case opSetTheme:
		if n > 0 && w.ops[n-1].kind == opSetTheme {
			w.ops[n-1] = op
			return
		}
	case opSetParam:
		for i := n - 1; i >= 0 && w.ops[i].kind == opSetParam; i-- {
			if w.ops[i].id == op.id {
				w.ops[i].value = op.value
				return
			}
		}
	case opSetStep:
		if n > 0 && w.ops[n-1].kind == opSetStep {
			w.ops[n-1].step = op.step
			return
		}
	case opReset:
		for len(w.ops) > 0 {
			tail := w.ops[len(w.ops)-1].kind
			switch tail {
			case opPan, opOrbit, opZoom, opDragPoint, opPointerMove, opSetParam, opSetStep:
				w.ops[len(w.ops)-1] = sessionOp{}
				w.ops = w.ops[:len(w.ops)-1]
			default:
				goto resetDone
			}
		}
	resetDone:
		if len(w.ops) > 0 && w.ops[len(w.ops)-1].kind == opReset {
			return
		}
	case opZoom:
		if n > 0 && w.ops[n-1].kind == opZoom {
			w.ops[n-1].factor *= op.factor
			w.ops[n-1].anchorX = op.anchorX
			w.ops[n-1].anchorY = op.anchorY
			return
		}
	case opPan:
		if n > 0 && w.ops[n-1].kind == opPan {
			w.ops[n-1].dx += op.dx
			w.ops[n-1].dy += op.dy
			return
		}
	case opOrbit:
		if n > 0 && w.ops[n-1].kind == opOrbit {
			w.ops[n-1].dx += op.dx
			w.ops[n-1].dy += op.dy
			return
		}
	case opDragPoint:
		if n > 0 && w.ops[n-1].kind == opDragPoint && w.ops[n-1].id == op.id {
			w.ops[n-1].x = op.x
			w.ops[n-1].y = op.y
			return
		}
	case opPointerMove:
		if n > 0 && w.ops[n-1].kind == opPointerMove {
			prev := &w.ops[n-1]
			prev.panDX += op.panDX
			prev.panDY += op.panDY
			prev.orbitDX += op.orbitDX
			prev.orbitDY += op.orbitDY
			if op.hasFigPos {
				prev.x = op.x
				prev.y = op.y
				prev.hasFigPos = true
			}
			return
		}
	}
	w.ops = append(w.ops, op)
	w.cond.Signal()
}

func (w *SessionWorker) SetTheme(dark bool, palette map[string]string) {
	w.enqueue(sessionOp{kind: opSetTheme, dark: dark, palette: maps.Clone(palette)})
}

func (w *SessionWorker) SetParam(id string, value float64) {
	w.enqueue(sessionOp{kind: opSetParam, id: id, value: value})
}

func (w *SessionWorker) SetStep(step *uint32) {
	var cp *uint32
	if step != nil {
		v := *step
		cp = &v
	}
	w.enqueue(sessionOp{kind: opSetStep, step: cp})
}

func (w *SessionWorker) Reset() {
	w.enqueue(sessionOp{kind: opReset})
}

func (w *SessionWorker) Zoom(factor, anchorX, anchorY float64) {
	if factor <= 0 {
		return
	}
	w.enqueue(sessionOp{kind: opZoom, factor: factor, anchorX: anchorX, anchorY: anchorY})
}

func (w *SessionWorker) Pan(dx, dy float64) {
	w.enqueue(sessionOp{kind: opPan, dx: dx, dy: dy})
}

func (w *SessionWorker) Orbit(dx, dy float64) {
	w.enqueue(sessionOp{kind: opOrbit, dx: dx, dy: dy})
}

func (w *SessionWorker) DragPoint(id string, x, y float64) {
	w.enqueue(sessionOp{kind: opDragPoint, id: id, x: x, y: y})
}

func (w *SessionWorker) PointerDown(has3D, hasInteractivePoints bool, figX, figY, radiusPx float64) {
	w.enqueue(sessionOp{
		kind:                 opPointerDown,
		has3D:                has3D,
		hasInteractivePoints: hasInteractivePoints,
		x:                    figX,
		y:                    figY,
		radiusPx:             radiusPx,
	})
}

func (w *SessionWorker) PointerMove(panDX, panDY, orbitDX, orbitDY, figX, figY float64, hasFigPos bool) {
	w.enqueue(sessionOp{
		kind:      opPointerMove,
		panDX:     panDX,
		panDY:     panDY,
		orbitDX:   orbitDX,
		orbitDY:   orbitDY,
		x:         figX,
		y:         figY,
		hasFigPos: hasFigPos,
	})
}

func (w *SessionWorker) PointerUp() {
	w.enqueue(sessionOp{kind: opPointerUp})
}

// WaitIdle blocks until all queued ops finish processing, the worker closes, or ctx expires.
func (w *SessionWorker) WaitIdle(ctx context.Context) error {
	if w == nil {
		return nil
	}
	stop := context.AfterFunc(ctx, func() {
		w.mu.Lock()
		w.cond.Broadcast()
		w.mu.Unlock()
	})
	defer stop()

	w.mu.Lock()
	defer w.mu.Unlock()
	for !w.closed && (w.active || len(w.ops) > 0) {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.cond.Wait()
	}
	return nil
}

// Done returns a channel closed once the worker goroutine exits and closes its WASM session.
func (w *SessionWorker) Done() <-chan struct{} {
	return w.done
}

// Close cancels queued operations and shuts down the background session without blocking.
func (w *SessionWorker) Close() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	w.ops = nil
	w.cond.Broadcast()
	w.mu.Unlock()
}
