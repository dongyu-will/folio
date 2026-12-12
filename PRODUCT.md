# Product & UX Invariants (Folio)

> Canonical product and UX specification for Folio, referenced on demand from `AGENTS.md`.

## 1. Scope & Platform

- **Desktop + Tablet + Phone from One Native Core**: Target **macOS (Apple Silicon)**, **Android (tablet/phone with stylus pressure & palm rejection)**, and **Windows (x64)** from one responsive MyGo UI (`wide := width >= 700` splits desktop/tablet sidebar shell from mobile staged navigation; `isMobilePlatform()` / `touchUI()` enlarges hit targets).
- **In-App Updates for Mainstream Tablet Users**: Treat in-app auto-updates as a first-class core capability (macOS via signed `mygo.Updater`; Android tablet/phone via static `update-android.json` manifest, in-app APK download with SHA256 verification, and one-tap install) rather than a trimmable module.
- **Local-First Sharded Architecture**: Persist `settings.json`, `index.json`, hashed per-book shards `books/<sha256>.json`, deduplicated `media/`, and crash-safe drawing journals (`drawingWriter` + `internal/notebook/drawing.go`) via atomic `notebook.WriteFile`, with ZipSlip and disk-space guards on import/restore and optional ZIP backup + WebDAV sync (secrets stored solely in `mygo.Secrets`, never in `settings.json` or backups).

## 2. Scale & Domain Rules

- **Large-Notebook & Long-PDF Scale**: Virtualize sidebar lists, `大纲流` outline streams, PDF thumbnails, and uncapped PDF search hits via `ui.List` + O(1) `ui.NewSelector`; viewport-cull mindmap nodes; bound decoded images/thumbnails (`media_view.go`, `releaseMemoryCaches`) and compiled math/Figra layouts (`internal/mathfmt`, `math_render.go`) with LRU caches.
- **Non-Destructive Incremental Import**: Support `.marginpkg`, `.marginnotes`, and `.pdf` (including extensionless magic-byte detection and >512 MB PDFs); render readable note cards before heavy attachments complete; preserve local edits, `user-*` notes, and deduplicated media across re-imports; decouple SQLite cursors from slow PencilKit ink rasterization.
- **Canonical Taxonomy & Terminology**:
  - 3 Layout Styles (`GraphLayout`): `卡片树` (`cards`), `专题框架` (`board`), `大纲流` (`outline`).
  - 3 Workspace Modes (`workspaceMode`): `画布` (`canvasMode`), `分屏` (`splitMode`), `PDF` (`pdfMode`) — `PDF` and `分屏` require attached documents.
  - Study Mode: `背诵遮罩模式` (unified in-place mask reveal across mindmap cards, outline stream, note reader, and PDF `MaskRects`).
  - Ink Tools: `panTool`, `penTool`, `markerTool`, `strokeEraser` / `partialEraser`, `lassoTool` (recolor/delete ink), `excerptTool` (PDF box excerpt to a real `Note` with cropped clip & highlight backlink), hold-to-regularize shapes, stylus auto-draw & palm rejection.
- **Product Boundaries & Safety Guards**: While `a.editing()` is active, guard book switching, review/palette entry, and destructive exits with unsaved-draft confirmation (`discardPrompt`); route every user-visible error through `friendlyError` (`errors_ui.go`).

## 3. Simplicity Constitution ("把复杂留给系统")

- **Simplicity First**: Aim for Linear / Apple Notes clarity where the reading and mindmap workspace stays dominant, every action has one canonical control, and smart defaults minimize setup (auto-split orientation, auto-hiding sidebar in tight split mode, persisted `LastBookID` & PDF page, throttled 12h silent update checks).
- **Calm Surfaces & Progressive Disclosure**: Keep low-frequency preferences (appearance, stylus on touch, collapsible desktop wheel & keyboard shortcuts, full backup/restore, WebDAV, notebook delete, about/updates) in Settings (`Cmd+,`), while keeping power-user workflows immediate (`⌘K` command palette, inline title rename, scrub-to-zoom).

## 4. View Contracts

- **Shell**: Wide (`width >= 700`) renders a collapsible `240px` sidebar + inset rounded main surface; narrow (`width < 700`) renders a `55px` mobile header + persistent workspace underneath `mobile.Drawer` (library/search) and `mobile.Sheet` (note reading & settings), switching to a full-screen editor while editing.
- **Mindmap & Outline**: 3 layout styles, shared-DAG clicked branch trail preservation, scope breadcrumb focus, full-text + color/tag/image/page filter popover, auto-hiding minimap navigation, and bidirectional card ↔ PDF page jumps.
- **PDF & Split**: Draggable horizontal/vertical split with persisted `SplitRatioH`/`SplitRatioV`, adjustable ink margin (`PDFMarginOpen`/`PDFMargin`), smart night inversion (`PDFNight`), pure-Go text search with virtualized hits, TOC popover, thumbnail strip, and fast page turns retaining the previous page frame while loading.
- **Ink & Stylus**: Pressure-sensitive vector strokes, undo/redo, hold-to-snap shape regularization, lasso recolor/delete, PDF box excerpt to note, and Android stylus/pen-zone exclusion so UI chrome never triggers stray ink.
- **Reader & Editor**: Note detail/editor modal with calibrated Cocoa-HTML rich spans, inline image lightbox, `TokenField` tags, and top-layer `statusToast` above all modals.
- **Math & Interactive Figra Diagrams**: Render offline LaTeX (`$...$` inline with verbatim source selection, `$$...$$` display with copy action) and fenced `figra` vector diagrams across reader, mindmap cards, and outline via embedded `internal/mathfmt` WASM + KaTeX fonts, with fullscreen 2D/3D pan/zoom/orbit, interactive points, parameter sliders, step-by-step playback, and non-blocking syntax/runtime error cards.
