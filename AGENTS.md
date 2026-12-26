# MyGo v1.0.0-beta.16 Reactive UI for agents

Folio is built on Go (`1.27.3`) and MyGo (`github.com/egoist/mygo v1.0.0-beta.16`) native UI (`ui` + `style`), **not** immediate-mode UI and **not** a webview. Views run **once** when a window opens; pattern-matching from immediate-mode render loops or mutating UI state off the main thread are the dominant bug sources.

## Three rules

1. **Views run once — bind or `Peek`, never bare `Get` in view bodies.**
   - Wrong: `ui.Text(fmt.Sprintf("%d notes", count.Get()))`
   - Right: `ui.Textf("%d notes", count)`, `ui.Text(func() string { ... })`, or `sig.Peek()` when a one-shot snapshot is truly intended. (`Tester.Untracked()` fails on bare reads.)
2. **Separate tracking from side effects (`ui.Watch` vs `ui.Effect`), and never write signals inside tracking or owned scopes.**
   - Wrong: writing a `Signal` inside `ui.Effect(...)`, a `Memo`, a property binding, or a component body.
   - Right: write signals from event handlers, `ui.Watch` apply callbacks, or marshal background goroutine mutations via `a.updateUI` / `win.Update` / `c.Post` (captured `c := ui.Current()`). (`Tester.OwnedWrites()` and `Tester.StaticEffects()` catch violations.)
3. **Keep `ui.Dynamic` small and memo-keyed; virtualize long collections.**
   - Wrong: bare `ui.Dynamic(func() { a.trackUI(); ... })` rebuilding a large subtree on every state tick, or uncapped `for` loops over notes/search hits.
   - Right: gate `ui.Dynamic` with a narrow `ui.NewMemo` key struct (or `ui.DynamicOn`), virtualize long lists with `ui.List`, and use `ui.NewSelector` / `ui.NewSet` for O(1) row selection (`tester.Stats().Made`).

## Immediate-mode / legacy → MyGo v1.0.0-beta.16 corrections

| Wrong                                                    | Right                                                                                            |
| -------------------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| Bare `sig.Get()` inside view/branch body                 | Pass `sig`, `func() T`, `ui.Textf`, or `sig.Peek()`                                              |
| Plain `if` / `for` over reactive state                   | `ui.Show`, `ui.For` / `ui.ForStore`, `ui.List`, or narrow memo-keyed `ui.Dynamic`                |
| `ui.NewSignal([]T{})` (non-comparable slice/map/struct)  | `ui.NewSignalFunc(init, cmp)` / `ui.NewMemoFunc(fn, cmp)` (`slices.Equal` or `nil`)              |
| Mutating UI state or signals from a goroutine            | Marshal through `a.updateUI`, `win.Update`, or `c.Post` (`c := ui.Current()`)                    |
| Calling `mygo.Theme.SetSource` / `syncAppTheme` pre-Run  | Sync theme inside `mygo.App.WhenReady` (before `App.Run` prematurely boots mobile backend)       |
| Calling `a.notifyAll()` on every local interaction       | Notify only the affected channel: `notify` (`rev`), `notifyCanvas`, `notifyPDF`, `notifyInk`     |
| Adding a two-way widget `sig*` field without syncing     | Wire both `ensureReactive()` (`bindStr`/`bindBool`/`ui.Watch`) and `syncSignals()` in `workspace.go` |
| Uncapped `for` rendering over notebook items or hits     | Virtualize with `ui.List` and O(1) `ui.NewSelector`                                              |
| Conditionally mounting modal hosts / blocking hit-tests  | Persistent `*-modal-host` with reactive `IgnoreInput(func() bool { ... })` + `ui.Show(...)`      |
| `time.Sleep` or wall-clock assertions in UI tests        | `ui.NewTester` virtual clock (`tt.Frame()`, `tt.Advance(d)`)                                     |
| Desktop `cgo` (`import "C"`)                              | Keep desktop `CGO_ENABLED=0` (`mygo` uses `purego` indirectly + helper binaries in `scripts/`); `CGO_ENABLED=1` mobile only |

Also:

- Writes in one handler frame batch automatically until the handler returns (call `ui.Flush()` when subsequent handler lines need settled state).
- Use `ui.OnCleanup` inside `ui.Effect` or dynamic branches to cancel timers, listeners, or background work on re-run/unmount.
- Use `ui.Untrack` only for deliberate non-reactive reads inside an active tracking scope (for example, reading `pdf` viewport info without re-arming a wider effect) — never to silence real stale-read bugs.
- Panels with `s.Enter` / `s.Exit` (like `trPanelSlideV` / `trPanelSlideH` in `motion.go`) keep full layout bounds on `Enter` and collapse only on `Exit` so controls remain clickable at `t=0`.
- Keep Folio's shortcut precedence explicit: `scKey` in `native_view.go` resolves active modal/tool `Escape`/`Back` handlers before global shortcuts (`shortcuts.go`).

## Primitives to reach for

| Primitive                                            | Use                                                                                 |
| ---------------------------------------------------- | ----------------------------------------------------------------------------------- |
| `ui.NewSignal` / `ui.NewSignalFunc`                  | Comparable scalar state / slice-or-map state with custom equality                   |
| `ui.NewMemo` / `ui.NewMemoFunc`                      | Cached derived state; gates `ui.Dynamic` keys and suppresses redundant downstream   |
| `ui.NewSelector` / `ui.NewSet`                       | O(1) active-item or multi-selection notifications across virtualized rows           |
| `ui.Show` / `ui.For` / `ui.ForStore` / `ui.List`     | Conditional mount, keyed list reconciliation, store-backed rows, virtualized scroll |
| `ui.Dynamic` / `ui.DynamicOn`                        | Small structural switches gated by a narrow memo or explicit key                    |
| `ui.Watch` / `ui.Effect` / `ui.OnCleanup` / `ui.Untrack` | Track-then-apply side effects, inline cleanup, deliberate non-tracked reads     |
| `ui.Animate` / `ui.NewAnimated` / `ui.LivePose`      | Unified transitions, keyframe sequences (`errorShakeAttr`), zero-alloc idle poses   |
| `ui.NewTester`                                       | Headless frame, pointer/pen/touch, clock, `Stats().Made`, and reactive guard checks |

## Pointers

- Local MyGo docs (`go list -m -f '{{.Dir}}' github.com/egoist/mygo`): `docs/ui/views.md`, `docs/ui/testing.md`, `docs/ui/motion.md`, `docs/ui/transitions.md`, `docs/ui/overlays.md`, `docs/ui/performance.md`, and `AGENTS.md`.
- Folio reactive hub (`workspace.go`): `ensureReactive`, `syncSignals`, `trackUI` / `trackCanvas` / `trackPDF` / `trackInk`, `notify` / `notifyCanvas` / `notifyPDF` / `notifyInk` / `notifyAll`, and `updateUI`.
- Math & Figra subsystem: `internal/mathfmt` (embedded wazero RaTeX/Figra WASM + KaTeX fonts, bounded LRU caches), `math_render.go` (vector math & viewport-clamped pattern fills), `math_view.go` (rich math & interactive Figra session overlay), and `figraPalette` (`theme.go`).

## Project Docs (Read On Demand)

- `PRODUCT.md` — **Read before changing product behavior, IA, copy, terminology, views, workspace modes, shortcuts, import/export, sync, or adding/modifying features.** Covers desktop/tablet/mobile scope, large-notebook & long-PDF scale rules, non-destructive incremental import, canonical layout/mode/tool taxonomy, simplicity constitution, and view contracts.
- `DESIGN.md` — **Read before creating or styling any UI surface, palette token, icon, control, layout, modal, motion preset, or touch target.** Covers `theme.go` light/dark tokens, MarginNote card/HTML calibration, materials & controls, responsive breakpoints, Z-index layering, type/radius ladders, `motion.go` presets, accessibility, and automated UI gates.

## Engineering & Component Discipline

Before building a custom widget or helper, check MyGo `ui` primitives (`ui.List`, `ui.PopoverBase`, `ui.Menu`, `ui.SelectBase`, `PopoverMenuButton`, `ui.TokenField`, `ui.ScrubOptions`) and Folio's shared builders (`theme.go`, `settings_view.go`, `motion.go`) — **always prefer existing primitives over duplicating UI logic**.

- **Codify Mechanical Invariants in Tests**: Encode reactive hygiene (`Untracked()`, `OwnedWrites()`, `StaticEffects()`), virtualization (`Stats().Made`), theme/root parity, motion/reduce-motion settling, shortcuts, AST token/motion/JSON checks (`invariants_test.go`), math/Figra rendering (`math_view_test.go`, `math_render_test.go`, `internal/mathfmt/*_test.go`), and persistence invariants in `workspace_interaction_test.go`, `motion_test.go`, `motion_bench_test.go`, and `internal/notebook/*_test.go` using `ui.NewTester`'s deterministic virtual clock (`tt.Frame()`, `tt.Advance(d)`) for UI timing.
- **Scoped Reactive Channels & Main-Thread Discipline**: Marshal background work through `a.updateUI` / `c.Post` / `win.Update`, wire every new `sig*` in both `ensureReactive` and `syncSignals`, and notify only the narrowest channel (`notify`, `notifyCanvas`, `notifyPDF`, `notifyInk`).
- **Friendly Errors & Local Data Integrity**: Sanitize all user-facing errors through `friendlyError` (`errors_ui.go`); persist files atomically via `notebook.WriteFile`, ink strokes via `drawingWriter` journal, and WebDAV passwords exclusively in `mygo.Secrets`.
- **Repo & Comment Hygiene**: Delete dead code, unused `resources/figma/*.svg` assets, and stale comments whenever a feature or layout changes; keep code comments focused on concise "why" invariants.
- **Collaboration**: Communicate in plain, concrete Chinese. For open-ended product/UX choices or multi-item discussions, evaluate trade-offs upfront, lead with concrete recommendations focused on items worth building, and align and close one topic at a time before coding or advancing.

## Verification & Local Dev Workflow

- **macOS Native Helpers**: Before first `dev` or after editing `scripts/render-*.swift`, run `sh scripts/build-ink.sh` (`go tool mygo build` runs `mygo.json`'s `buildCommand` automatically).
- **Figra WASM Rebuild (Optional)**: When updating `internal/mathfmt/figra_abi.wasm` from a sibling `figra` checkout (or `FIGRA_DIR=/path/to/figra`), run `sh scripts/build-figra.sh`.
- **Local Dev & Builds**: `go tool mygo dev` (macOS hot reload), `go tool mygo dev -platform android`, `go tool mygo build` (macOS `.app`/`.dmg`), `go tool mygo build -platform android/arm64` (Android arm64 APK); use `MGNOTE_DATA_DIR` to isolate local data during testing.
- **Formatting & Static Gate**: Run `gofmt -w .` after Go edits, then run `make check` (`gofmt -l .`, `go vet ./...`, `go fix -diff ./...`, `go tool mygo vet`, `go test -count=1 ./...`) before handoff.
- **Hot-Path Perf Gate**: After mindmap, outline, modal, or motion changes, run `go test -bench=. -benchmem -run=^$ .` (`motion_bench_test.go`) to verify pan, selection, modal, and idle allocations.
