# Design System (Apple / Linear Native · MyGo)

> Every view, modal, control, and surface follows Folio's unified native craft system. Referenced on demand from `AGENTS.md`.

## 1. Palette Tokens & Neutral Hierarchy (`theme.go`)

- **Single Source of Truth**: Source every UI color from `light` and `dark` (`theme.go`); keep `style.Hex(...)` color definitions centralized in `theme.go` (outside dynamic persisted-stroke decoding in `ink_geometry.go` and calibrated imported-content helpers).
- **Surfaces**: Clear shell/surface/canvas hierarchy — `shell` (`#f5f5f7` / `#0e0f12`) → `surface` (`#ffffff` / `#16171c`) → `canvas` (`#fbfbfc` / `#111216`, `dot` grid) → `elevated` (`#ffffff` / `#1c1d24`) → `inputBg`, `hover`, `pressed`, `selectedBg`, `badgeBg`.
- **Text & Hairlines**: `ink` (primary), `secondary` (body/muted), `quiet` (meta/placeholders); crisp dividers `rule`, `border`, `edge`.
- **Accent & Semantic Roles**: Signature blue `accent` (`#0a66ff` / `#3b8bff`) with top-to-bottom gradient (`accentTop` → `accentBot`), `onAccent`, `tint` / `tintBorder`; destructive `danger` + `dangerWash`.
- **MarginNote Content Calibration**: Map note colors `0..15` via `cardThemeFor` (`mnCardLight` / `mnCardDark`) and normalize imported HTML highlight inks via `richTextColor` / `richBgColor` for WCAG-clean contrast in both Light and Dark modes.
- **Figra Diagram Tokens**: Source all Figra semantic colors (`canvas_bg`, `axis`, `grid`, curves, fills, point markers, labels) from `figraPalette(p)` in `theme.go` so inline diagrams and interactive overlays track Light/Dark modes seamlessly.

## 2. Native Materials, Surfaces & Controls (`theme.go`, `settings_view.go`)

- **Root & Main Surface**: Root window background matches `p.shell` (or `s.Transparent` when `c.Vibrancy()` is active); desktop main surface uses `8px` outer inset (`0` left when sidebar is open), `Radius(12)`, `1px` `p.rule`, and `p.shadow`.
- **Controls**: `primaryButton` / `accentButton` render `accentTop → accentBot` vertical gradient with `1px` inset top specular bevel and `pressPoseAttr`; `pillButton`, `iconButton`, and `settingButton` use `p.elevated` + `p.border` + `p.specular` inset bevel when elevated (ghost on hover/press otherwise, `dangerWash`/`danger` for destructive); `segmentsSized` builds on `ui.SegmentedBase` with `p.inputBg` tracks and shared-geometry sliding `trSegmentPill`; `settingSwitch` wraps `mobile.Switch`.
- **Modals & Settings Groups**: Compute modal sizing via `modalDimensions(...)` (`Radius(16)`, `p.modalShadow`, `p.scrim`, `trScrim` + `trModalCard`); group Settings rows inside `settingGroup` (`Radius(12)`, `p.canvas`, `p.rule`) separated by `horizontalRule(p)`.

## 3. Layout Rhythm, Breakpoints & Z-Index Layering (`native_view.go`, `sidebar_view.go`, `reader_view.go`, `math_view.go`, `mindmap_canvas_view.go`, `mindmap_card_view.go`, `ink_view.go`, `pdf_view.go`)

- **Breakpoints & Touch Targets**: `wide := width >= 700` toggles `240px` desktop sidebar vs `55px` mobile header; respect `c.SafeArea()` insets; `pillButton`/`iconButton` use `34px` desktop / `38px` mobile (`isMobilePlatform()`), while `settingButtonHeight(a.touchUI())` uses `30px` desktop / `36px` touch.
- **Predictable Z-Index Ladder**: `0–1` base canvas/preview media, `2` desktop sidebar / graph nodes / preview header, `3` PDF loading pill / node badges, `4` ink dock, `5` minimap & bottom-left controls, `6–7` floating card bars; persistent desktop overlay hosts (`IgnoreInput` when closed): `10–11` note modal; top-layer `ui.Overlay` hosts: narrow `mobile.Drawer` / `mobile.Sheet`, desktop Settings (`settings-modal-host` with `.Modal()`, scrim `20` / card `21`), image lightbox (`25`), interactive `figra-modal-host`, command palette, and `statusToast` (`ui.ToastViewportBase` on MyGo's `layerTop` with `.KeepFocus()`, always above settings/modals/sheets/palette).

## 4. Typography & Radius Ladder (`theme.go`, `settings_view.go`, `native_view.go`)

- **Type Scale**: `11px` badges & group titles (`FontWeight(550–600)`, `FontFeatures("tnum")` on counters), `11.5px` hints/footers/tooltips, `12–12.5px` compact controls & pills, `13px` setting rows & primary CTAs (`LetterSpacing(-0.1)`), `14–15px` modal headers (`FontWeight(700)`) and reading prose (`dominantSpanFontSize` clamps imported span scale to `[0.78, 1.32]`).
- **Radius Ladder**: `7–8px` buttons/inputs/tooltips, `10px` inline images & minimap, `12px` main surface & `settingGroup`, `16px` modal cards, `99px` pills/badges/swatches/floating docks.

## 5. Motion Language (`motion.go`)

- **Unified Presets**: Define and reuse all animation springs, transitions, and durations (`animMicro`, `animPress`, `animControl`, `animSurface`, `animLayout`, `animCamera`, `animContent`, `animFade`, `shapeSnapDur`) and helpers (`trColorMicro`, `trScrim`, `trModalCard`, `trPopover`, `trToast`, `trFloatingBar`/`trFloatingBarStatic`, `trPanelSlideV`/`trPanelSlideH`, `trCrossfade`, `trPageSlide`, `trSegmentPill`, `pressPoseAttr`, `chevronPoseAttr`, `selectScalePoseAttr`, `errorShakeAttr`, `ctNumeric`/`ctText`/`ctIcon`) centrally in `motion.go` rather than inlining animation durations in views.
- **Motion Safety**: Keep `trPanelSlideV`/`trPanelSlideH` non-collapsing on `Enter` so controls receive clicks at `t=0` and collapse only on `Exit`; honor `reduceMotion` in `cameraSpring.step`; keep `errorShakeAttr` zero-allocation when idle; disable per-row list transitions above `animateThreshold`.

## 6. Icons, Feedback & Accessibility (`theme.go`, `figma_assets.go`, `ink_view.go`, `errors_ui.go`)

- **Icons**: Author inline 24×24 stroke-`1.75` icons via `svgIcon(...)` (`theme.go`), custom multi-path/brand icons via `designIcon(...)` (`figma_assets.go`), and light/dark ink-tool pairs (`dockIcons`) in `ink_view.go`.
- **Feedback & Accessibility**: Route status/errors through `statusToast` (`friendlyError`, persistent errors until dismissed/replaced, `errorShakeAttr`); attach `.Label(...)`, `.Tooltip(...)`, and `.FocusRingColor(p.accent)` on interactive `ButtonBase` elements for keyboard focus and deterministic `ui.Tester` targeting.

## 7. Automated Enforcement

- **`make check` (`gofmt -l .`, `go vet ./...`, `go tool mygo vet`, `go test -count=1 ./...`)**: Enforce reactive hygiene (`Untracked()`, `OwnedWrites()`, `StaticEffects()`), AST token/motion/JSON invariants (`invariants_test.go`), O(1) `Stats().Made` virtualization, theme/root parity (`TestAppearanceThemeAndRootBackgroundMatchesShell`), motion/reduce-motion settling (`motion_test.go`), modal/toast z-order (`TestWave1ToastAboveSettingsAndPersistentError`), touch targets, and `friendlyError` sanitization.
- **`go test -bench=. -benchmem -run=^$ .` (`motion_bench_test.go`)**: Guard 200-note mindmap pan, 200-note outline selection, modal open/close, and idle frame allocations.
