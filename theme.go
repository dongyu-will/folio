package main

import (
	"fmt"
	"github.com/dongyu-will/folio/internal/mathfmt"
	"github.com/dongyu-will/folio/internal/notebook"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type palette struct {
	dark          bool
	shell         style.Color
	canvas        style.Color
	dot           style.Color
	surface       style.Color
	elevated      style.Color
	inputBg       style.Color
	hover         style.Color
	pressed       style.Color
	selectedBg    style.Color
	rule          style.Color
	border        style.Color
	edge          style.Color
	ink           style.Color
	secondary     style.Color
	quiet         style.Color
	accent        style.Color
	accentTop     style.Color
	accentBot     style.Color
	onAccent      style.Color
	tint          style.Color
	tintBorder    style.Color
	badgeBg       style.Color
	danger        style.Color
	dangerWash    style.Color
	shadow        style.Color
	shadowSoft    style.Color
	modalShadow   style.Color
	scrim         style.Color
	specular      style.Color
	mediaPaper    style.Color
	previewPaper  style.Color
	pdfMargin     style.Color
	pdfNightPaper style.Color
	reciteMask    style.Color
	searchHit     style.Color
}

var light = palette{
	dark:          false,
	shell:         style.Hex("#f5f5f7"),
	canvas:        style.Hex("#fbfbfc"),
	dot:           style.Hex("#e3e6ee"),
	surface:       style.Hex("#ffffff"),
	elevated:      style.Hex("#ffffff"),
	inputBg:       style.Hex("#eceef2"),
	hover:         style.Hex("#e9ecf1"),
	pressed:       style.Hex("#dfe3ea"),
	selectedBg:    style.Hex("#ffffff"),
	rule:          style.Hex("#e6e8ee"),
	border:        style.Hex("#d8dce5"),
	edge:          style.Hex("#cdd3df"),
	ink:           style.Hex("#111216"),
	secondary:     style.Hex("#474c59"),
	quiet:         style.Hex("#787f90"),
	accent:        style.Hex("#0a66ff"),
	accentTop:     style.Hex("#2b7dff"),
	accentBot:     style.Hex("#0052e0"),
	onAccent:      style.Hex("#ffffff"),
	tint:          style.Hex("#edf4ff"),
	tintBorder:    style.Hex("#b3d1ff"),
	badgeBg:       style.Hex("#f0f1f6"),
	danger:        style.Hex("#d9383a"),
	dangerWash:    style.Hex("#fdecec"),
	shadow:        style.Hex("#0f172a").Alpha(.06),
	shadowSoft:    style.Hex("#0f172a").Alpha(.035),
	modalShadow:   style.Hex("#0f172a").Alpha(.18),
	scrim:         style.Hex("#0b0d14").Alpha(.20),
	specular:      style.Hex("#ffffff").Alpha(.9),
	mediaPaper:    style.Hex("#ffffff"),
	previewPaper:  style.Hex("#ffffff"),
	pdfMargin:     style.Hex("#f6f7fb"),
	pdfNightPaper: style.Hex("#181818"),
	reciteMask:    style.Hex("#f59e0b"),
	searchHit:     style.Hex("#fde047").Alpha(.48),
}

var dark = palette{
	dark:          true,
	shell:         style.Hex("#0e0f12"),
	canvas:        style.Hex("#111216"),
	dot:           style.Hex("#23252f"),
	surface:       style.Hex("#16171c"),
	elevated:      style.Hex("#1c1d24"),
	inputBg:       style.Hex("#17181f"),
	hover:         style.Hex("#22242d"),
	pressed:       style.Hex("#2a2d38"),
	selectedBg:    style.Hex("#22242e"),
	rule:          style.Hex("#23252f"),
	border:        style.Hex("#2e313e"),
	edge:          style.Hex("#353949"),
	ink:           style.Hex("#f2f3f5"),
	secondary:     style.Hex("#b4b8c5"),
	quiet:         style.Hex("#7b8090"),
	accent:        style.Hex("#3b8bff"),
	accentTop:     style.Hex("#559bff"),
	accentBot:     style.Hex("#2473eb"),
	onAccent:      style.Hex("#ffffff"),
	tint:          style.Hex("#13233b"),
	tintBorder:    style.Hex("#244b85"),
	badgeBg:       style.Hex("#262834"),
	danger:        style.Hex("#f06466"),
	dangerWash:    style.Hex("#2e181b"),
	shadow:        style.Hex("#000000").Alpha(.38),
	shadowSoft:    style.Hex("#000000").Alpha(.24),
	modalShadow:   style.Hex("#000000").Alpha(.62),
	scrim:         style.Hex("#000000").Alpha(.56),
	specular:      style.Hex("#ffffff").Alpha(.06),
	mediaPaper:    style.Hex("#ffffff"),
	previewPaper:  style.Hex("#e8eaef"),
	pdfMargin:     style.Hex("#f6f7fb"),
	pdfNightPaper: style.Hex("#181818"),
	reciteMask:    style.Hex("#b45309"),
	searchHit:     style.Hex("#f59e0b").Alpha(.32),
}

func svgIcon(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">` +
			body + `</svg>`,
	))
}

var (
	icImport        = svgIcon(`<path d="M12 4v11m-4-3.5 4 4 4-4"/><path d="M4.5 16.5v2a1.5 1.5 0 0 0 1.5 1.5h12a1.5 1.5 0 0 0 1.5-1.5v-2"/>`)
	icBook          = svgIcon(`<path d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H19a1 1 0 0 1 1 1v18a1 1 0 0 1-1 1H6.5a2.5 2.5 0 0 1 0-5H20"/>`)
	icChevronUp     = svgIcon(`<path d="m6.5 14.5 5.5-5.5 5.5 5.5"/>`)
	icChevronDown   = svgIcon(`<path d="m6.5 9.5 5.5 5.5 5.5-5.5"/>`)
	icChevronLeft   = svgIcon(`<path d="m14.5 6.5-5.5 5.5 5.5 5.5"/>`)
	icChevronRight  = svgIcon(`<path d="m9.5 6.5 5.5 5.5-5.5 5.5"/>`)
	icPlus          = svgIcon(`<path d="M12 5v14M5 12h14"/>`)
	icMinus         = svgIcon(`<path d="M5 12h14"/>`)
	icEdit          = svgIcon(`<path d="M12 20h8.5"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/>`)
	icLayers        = svgIcon(`<path d="m12 3 9 4.5-9 4.5-9-4.5Z"/><path d="m3 12 9 4.5 9-4.5"/><path d="m3 16.5 9 4.5 9-4.5"/>`)
	icFolder        = svgIcon(`<path d="M3 6.5A2 2 0 0 1 5 4.5h4.2a1.8 1.8 0 0 1 1.4.7l1 1.3H19a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>`)
	icCheck         = svgIcon(`<circle cx="12" cy="12" r="9"/><path d="m8.5 12.2 2.3 2.3 4.8-5"/>`)
	icAlert         = svgIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 8v4.5"/><path d="M12 16h.01"/>`)
	icSidebar       = svgIcon(`<rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M9 4v16"/>`)
	icArrowLeft     = svgIcon(`<path d="M19 12H5"/><path d="m11 6-6 6 6 6"/>`)
	icClose         = svgIcon(`<path d="M18 6 6 18M6 6l12 12"/>`)
	icPage          = svgIcon(`<path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8Z"/><path d="M14 3v5h5"/>`)
	icFit           = svgIcon(`<path d="M4 9V6a2 2 0 0 1 2-2h3"/><path d="M15 4h3a2 2 0 0 1 2 2v3"/><path d="M20 15v3a2 2 0 0 1-2 2h-3"/><path d="M9 20H6a2 2 0 0 1-2-2v-3"/>`)
	icPointer       = svgIcon(`<path d="M5 3.5 17.5 11l-5.3 1.4L9.8 18Z"/><path d="m12.8 12.8 4.4 4.4"/>`)
	icPDFSearch     = svgIcon(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`)
	icUpdateRefresh = svgIcon(`<path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/>`)
	icExternalLink  = svgIcon(`<path d="M14 5h5v5"/><path d="M10 14 19 5"/><path d="M19 13v5a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2h5"/>`)
	icMore          = svgIcon(`<circle cx="6" cy="12" r="1.25" fill="currentColor" stroke="none"/><circle cx="12" cy="12" r="1.25" fill="currentColor" stroke="none"/><circle cx="18" cy="12" r="1.25" fill="currentColor" stroke="none"/>`)
)

// Studia's workspace glyphs, simplified for Folio's small native controls.
var (
	icWorkspacePDF = svgIcon(`<path d="M7 3h7l5 5v11a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2Z"/><path d="M14 3v5h5M9 12h6m-6 4h4"/>`)
	icSplitColumns = svgIcon(`<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M13 4v16M6.5 9h3m-3 4h2"/><path fill="currentColor" fill-opacity=".16" stroke="none" d="M13 4h5a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3h-5Z"/>`)
	icSplitRows    = svgIcon(`<rect x="3" y="4" width="18" height="16" rx="3"/><path d="M3 12h18M7 8h6"/><path fill="currentColor" fill-opacity=".16" stroke="none" d="M3 12h18v5a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3Z"/>`)
	icCanvas       = svgIcon(`<path d="M13 6H6a3 3 0 0 0-3 3v8a3 3 0 0 0 3 3h12a3 3 0 0 0 3-3v-5"/><path d="M18 3.5a1.8 1.8 0 0 1 2.5 2.5L15 11.5l-3.2.7.7-3.2Z"/><path d="M6.5 15.5q1.8-3 3.6 0t3.6 0"/>`)
	icCardTree     = svgIcon(`<rect x="2" y="9" width="7" height="6" rx="1.5" fill="currentColor" fill-opacity=".16"/><rect x="15" y="3" width="7" height="6" rx="1.5"/><rect x="15" y="15" width="7" height="6" rx="1.5"/><path d="M9 12h3m3-6h-1.5A1.5 1.5 0 0 0 12 7.5v9a1.5 1.5 0 0 0 1.5 1.5H15"/>`)
	icBoard        = svgIcon(`<rect x="3" y="3" width="10" height="7" rx="2" fill="currentColor" fill-opacity=".16"/><rect x="17" y="3" width="4" height="7" rx="1.5"/><rect x="3" y="14" width="4" height="7" rx="1.5"/><rect x="11" y="14" width="10" height="7" rx="2" fill="currentColor" fill-opacity=".16"/>`)
	icOutline      = svgIcon(`<g fill="currentColor" stroke="none"><circle cx="4.5" cy="6" r="1.4"/><circle cx="4.5" cy="12" r="1.4"/><circle cx="4.5" cy="18" r="1.4"/></g><path d="M9 6h11M9 12h11M9 18h7"/>`)
)

// Keep the foreground inherited so the same glyph works in selected, disabled
// and destructive controls, as well as template menu icons.
var (
	icNote        = svgIcon(`<rect x="5" y="3" width="14" height="18" rx="3"/><path d="M8.5 8h7m-7 4h7m-7 4h4"/>`)
	icNotePlus    = svgIcon(`<path d="M12 21H7a3 3 0 0 1-3-3V6a3 3 0 0 1 3-3h8a3 3 0 0 1 3 3v5M8 8h6m-6 4h3m6.5 1.5v8m-4-4h8"/>`)
	icCopy        = svgIcon(`<path d="M9 7V6a3 3 0 0 1 3-3h5a3 3 0 0 1 3 3v7a3 3 0 0 1-3 3h-2"/><rect x="4" y="7" width="11" height="14" rx="3" fill="currentColor" fill-opacity=".1"/>`)
	icTarget      = svgIcon(`<circle cx="12" cy="12" r="7.5"/><circle cx="12" cy="12" r="2.5" fill="currentColor" fill-opacity=".2"/><path d="M12 2v3m0 14v3M2 12h3m14 0h3"/>`)
	icFilter      = svgIcon(`<path d="M3.5 5h17M6.5 12h11m-8 7h5" stroke-width="2.25"/>`)
	icImage       = svgIcon(`<rect x="3" y="4" width="18" height="16" rx="3"/><circle cx="8.5" cy="9" r="1.5" stroke="none" fill="currentColor"/><path d="m4 18 5-5 3.5 3.5 4-5L21 17"/>`)
	icTag         = svgIcon(`<path d="M3.5 5.5v6L13 21a1.5 1.5 0 0 0 2.1 0l5.9-5.9a1.5 1.5 0 0 0 0-2.1l-9.5-9.5h-6a2 2 0 0 0-2 2Z"/><circle cx="8.5" cy="8.5" r="1.45" fill="currentColor" stroke="none"/>`)
	icPalette     = svgIcon(`<path d="M12 3a9 9 0 1 0 0 18c2 0 2.7-1.5 1.7-3-1.3-2 .1-3.6 2.1-3.6h1.9c2.1 0 3.3-1.5 3.3-3.6C21 6.5 16.8 3 12 3Z"/><g fill="currentColor" stroke="none"><circle cx="7.3" cy="12" r="1.4"/><circle cx="10" cy="7.8" r="1.4"/><circle cx="15.4" cy="8.5" r="1.4"/></g>`)
	icLink        = svgIcon(`<path d="m9 15 6-6M8 10l-3 3a4.25 4.25 0 0 0 6 6l3-3m-4-8 3-3a4.25 4.25 0 0 1 6 6l-3 3"/>`)
	icBacklink    = svgIcon(`<path d="M9 14 4 9l5-5"/><path d="M20 20v-7a4 4 0 0 0-4-4H4"/>`)
	icSun         = svgIcon(`<circle cx="12" cy="12" r="4" fill="currentColor" fill-opacity=".14"/><path d="M12 3v2m0 14v2M3 12h2m14 0h2M5.6 5.6 7 7m11.4-1.4L17 7M5.6 18.4 7 17m11.4 1.4L17 17"/>`)
	icMoon        = svgIcon(`<path d="M20 14A8.2 8.2 0 1 1 10 4A7.2 7.2 0 0 0 20 14Z" fill="currentColor" fill-opacity=".14"/>`)
	icDisplay     = svgIcon(`<rect x="3" y="4" width="18" height="12" rx="2.5"/><path d="M8 20h8m-4-4v4"/>`)
	icContrast    = svgIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 3a9 9 0 0 1 0 18Z" fill="currentColor" stroke="none"/>`)
	icShortcut    = svgIcon(`<path d="M9 9H6.3A2.7 2.7 0 1 1 9 6.3v11.4A2.7 2.7 0 1 1 6.3 15h11.4a2.7 2.7 0 1 1-2.7 2.7V6.3A2.7 2.7 0 1 1 17.7 9Z"/>`)
	icStorage     = svgIcon(`<path d="M5 6v12a7 3 0 0 0 14 0V6M5 12a7 3 0 0 0 14 0"/><ellipse cx="12" cy="6" rx="7" ry="3" fill="currentColor" fill-opacity=".12"/>`)
	icInfo        = svgIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 11v5"/><circle cx="12" cy="7.8" r="1.2" fill="currentColor" stroke="none"/>`)
	icThumbnails  = svgIcon(`<rect x="3" y="3" width="18" height="18" rx="3"/><path d="M10 3v18M6 8h1m-1 4h1m-1 4h1"/><path d="M10 3h8a3 3 0 0 1 3 3v12a3 3 0 0 1-3 3h-8Z" fill="currentColor" fill-opacity=".12" stroke="none"/>`)
	icEraseStroke = svgIcon(`<path d="M3 17c3-9 5-13 7-7s4 9 11-4" stroke-width="2.2"/><path d="M4 4l16 16"/>`)
	icErasePart   = svgIcon(`<path d="M3 17c2-6 4-10 6-9m6 7c2-1 4-5 6-9" stroke-width="2.2"/><path d="m11 10 .4.6m1.3 2 .4.6" stroke-opacity=".55"/>`)
	icSnapShapes  = svgIcon(`<rect x="3" y="4" width="10" height="10" rx="2"/><circle cx="16" cy="16" r="5" fill="currentColor" fill-opacity=".12"/><path d="M18.5 2.5v5m-2.5-2.5h5"/>`)
)

// Rasterize each shared template once, never inside a row or a menu callback.
func mustMenuIcon(name string, icon *ui.SVG) *mygo.MenuIcon {
	template, err := mygo.NewMenuIconSVG(icon, true)
	if err != nil {
		panic(fmt.Errorf("create %s menu icon: %w", name, err))
	}
	return template
}

var (
	miNote     = mustMenuIcon("note", icNote)
	miEdit     = mustMenuIcon("edit", icEdit)
	miChild    = mustMenuIcon("child note", icNotePlus)
	miCopy     = mustMenuIcon("copy", icCopy)
	miDelete   = mustMenuIcon("delete", icSettingDelete)
	miTarget   = mustMenuIcon("locate", icTarget)
	miFolder   = mustMenuIcon("folder", icFolder)
	miExpand   = mustMenuIcon("expand", icChevronRight)
	miCollapse = mustMenuIcon("collapse", icChevronDown)
	miPDF      = mustMenuIcon("PDF", icWorkspacePDF)
	miImport   = mustMenuIcon("import", icSettingImport)
	miExport   = mustMenuIcon("export", icSettingExport)
	miRecite   = mustMenuIcon("recite", icBook)
)

func sectionLabel(p palette, icon *ui.SVG, title string) ui.Element {
	return ui.Row().Style(style.Gap(5), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Icon(icon).Style(style.Width(14), style.Height(14), style.TextColor(p.secondary), style.NoShrink(true))
		ui.Text(title).Style(style.FontSize(11), style.FontWeight(600), style.TextColor(p.quiet), style.SingleLine(true))
	})
}

func clamp(n, low, high float32) float32 { return max(low, min(n, high)) }

func modalDimensions(paneW, paneH, marginW, minW, maxW, marginH, minH, maxH float32) (float32, float32) {
	capW := max(260, paneW-24)
	w := min(capW, clamp(paneW-marginW, min(capW, minW), maxW))
	capH := max(160, paneH-16)
	h := min(capH, clamp(paneH-marginH, min(capH, minH), maxH))
	return w, h
}

func horizontalRule(p palette) {
	ui.Box().Style(style.Width(style.Fill), style.Height(1), style.NoShrink(true), style.Background(p.rule))
}

func brandMark(p palette, size float32) {
	iconSize := max(14, size*.62)
	ui.Box().Style(
		style.Width(size), style.Height(size),
		style.Radius(size*.28), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
		ui.GradientFill(ui.LinearGradient{From: p.accentTop, To: p.accentBot, Angle: 180}),
		style.Shadow(
			style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: style.Hex("#ffffff").Alpha(.25), Inset: true},
			style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.accent.Alpha(.3)},
		),
	).Children(func() {
		ui.Icon(icFigmaBrand).Style(style.Width(iconSize), style.Height(iconSize), style.TextColor(p.onAccent))
	})
}

func hasDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

func badgePill[V ui.StringValue](p palette, text V) {
	ui.Row().Style(style.Height(20), style.Padding(0, 7), style.Radius(99), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Background(p.badgeBg), style.BorderWidth(1), style.BorderColor(p.rule)).Children(func() {
		t := ui.Text(text).Style(style.FontSize(11), style.FontWeight(550), style.FontFeatures("tnum"), style.TextColor(p.quiet), style.SingleLine(true))
		if s, ok := any(text).(string); !ok || hasDigit(s) {
			t.ContentTransition(ctNumeric)
		}
	})
}

func linkBadgePill(p palette, key string, count int) {
	ui.Row().Key(key).Label(fmt.Sprintf("%d 条关联", count)).Style(
		style.Height(20), style.Padding(0, 7), style.Radius(99), style.Gap(3.5),
		style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
		style.Background(p.badgeBg), style.BorderWidth(1), style.BorderColor(p.rule),
	).Children(func() {
		ui.Icon(icLink).Style(style.Width(10.5), style.Height(10.5), style.TextColor(p.quiet), style.NoShrink(true))
		ui.Text(fmt.Sprint(count)).Style(style.FontSize(11), style.FontWeight(550), style.FontFeatures("tnum"), style.TextColor(p.quiet), style.SingleLine(true)).ContentTransition(ctNumeric)
	})
}

// accentButton renders a Linear-inspired gradient CTA with specular top bevel.
func accentButton(p palette, h, padX, fontSize, iconSize float32, label string, icon *ui.SVG, disabled bool, pressed func()) ui.Element {
	weight := style.Weight(550)
	var extraText style.Attr
	if fontSize >= 13 {
		weight = 600
		extraText = style.LetterSpacing(-0.1)
	}
	b := ui.ButtonBase().Label(label).Style(
		style.Height(h), style.Padding(0, padX, 0, padX), style.Radius(8),
		style.Align(style.Center), style.Justify(style.Center), style.Gap(6), style.NoShrink(true),
		style.TextColor(p.onAccent),
		ui.GradientFill(ui.LinearGradient{From: p.accentTop, To: p.accentBot, Angle: 180}),
		style.BorderWidth(1), style.BorderColor(p.accentBot),
		style.Shadow(
			style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: style.Hex("#ffffff").Alpha(.24), Inset: true},
			style.BoxShadow{X: 0, Y: 1, Blur: 3, Spread: 0, Color: p.accent.Alpha(.28)},
		),
		style.Pressed(style.Background(p.accentBot), ui.GradientFill(nil)),
		style.Disabled(style.Background(p.accent.Alpha(.45)), ui.GradientFill(nil), style.BorderWidth(0), style.Shadow(style.BoxShadow{})),
		pressPoseAttr(disabled),
	).Disabled(disabled).FocusRingColor(p.accent).OnClick(pressed)
	b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(iconSize), style.Height(iconSize))
		}
		ui.Text(label).Style(style.FontSize(fontSize), style.FontWeight(weight), style.SingleLine(true), extraText)
	})
	return b
}

// primaryButton renders a Linear-inspired gradient CTA with specular top bevel.
func primaryButton(p palette, label string, icon *ui.SVG, disabled bool, pressed func()) ui.Element {
	return accentButton(p, 36, 14, 13, 14, label, icon, disabled, pressed)
}

func colorSwatchDot(p palette, key, label string, size, dotSize float32, borderW float32, color style.Color, selected bool, onClick func()) ui.Element {
	sw := ui.ButtonBase()
	if key != "" {
		sw = sw.Key(key)
	}
	return sw.Style(
		style.Width(size), style.Height(size), style.Radius(99),
		style.Align(style.Center), style.Justify(style.Center),
		selectScalePoseAttr(func() bool { return selected }),
	).Label(label).Tooltip(label).FocusRingColor(p.accent).OnClick(onClick).Children(func() {
		var borderAttr style.Attr
		if selected {
			borderAttr = style.Of(style.BorderWidth(borderW), style.BorderColor(p.ink))
		}
		ui.Box().Style(style.Width(dotSize), style.Height(dotSize), style.Radius(99), style.Background(color), borderAttr)
	})
}

// touchHitSlop expands compact controls on touch devices to a 44x44pt minimum
// hit target without changing visual layout bounds.
func touchHitSlop(touch bool, w, h float32) style.Attr {
	if !touch {
		return style.Attr{}
	}
	sx := max(float32(0), (44-w)/2)
	sy := max(float32(0), (44-h)/2)
	if sx == 0 && sy == 0 {
		return style.Attr{}
	}
	return style.HitSlop(sy, sx)
}

// pillButton renders an Apple/Linear secondary or ghost pill button with optional icon.
func pillButton(p palette, label string, icon *ui.SVG, elevated, disabled bool, pressed func()) ui.Element {
	minH := float32(34)
	if isMobilePlatform() {
		minH = 38
	}
	var baseSurface style.Attr
	baseFg := p.secondary
	if elevated {
		baseFg = p.ink
		baseSurface = style.Of(
			style.Background(p.elevated),
			style.BorderWidth(1), style.BorderColor(p.border),
			style.Shadow(
				style.BoxShadow{X: 0, Y: 1, Blur: 0, Spread: 0, Color: p.specular, Inset: true},
				style.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: p.shadowSoft},
			),
		)
	}
	b := ui.ButtonBase().Label(label).Tooltip(label).Style(
		style.MinHeight(minH), style.Padding(0, 10), style.Radius(8),
		style.Align(style.Center), style.Justify(style.Center), style.Gap(5),
		style.TextColor(baseFg),
		baseSurface,
		style.Hover(style.Background(p.hover), style.TextColor(p.ink)),
		style.Pressed(style.Background(p.pressed), style.TextColor(p.ink)),
		style.Disabled(style.TextColor(p.quiet.Alpha(.45))),
		touchHitSlop(isMobilePlatform(), 44, minH),
		pressPoseAttr(disabled),
	).Disabled(disabled).FocusRingColor(p.accent).OnClick(pressed)
	b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(14), style.Height(14))
		}
		ui.Text(label).Style(style.FontSize(12.5), style.FontWeight(550), style.LetterSpacing(-0.1), style.SingleLine(true))
	})
	return b
}

// dangerPillButton renders a destructive pill action using theme danger tokens.
func dangerPillButton(p palette, label string, icon *ui.SVG, disabled bool, pressed func()) ui.Element {
	minH := float32(34)
	if isMobilePlatform() {
		minH = 38
	}
	b := ui.ButtonBase().Label(label).Tooltip(label).Style(
		style.MinHeight(minH), style.Padding(0, 10), style.Radius(8),
		style.Align(style.Center), style.Justify(style.Center), style.Gap(5),
		style.TextColor(p.danger),
		style.Background(p.dangerWash),
		style.BorderWidth(1), style.BorderColor(p.danger.Alpha(.35)),
		style.Hover(style.Background(p.danger.Alpha(.16)), style.TextColor(p.danger)),
		style.Pressed(style.Background(p.danger.Alpha(.24)), style.TextColor(p.danger)),
		style.Disabled(style.TextColor(p.quiet.Alpha(.45))),
		touchHitSlop(isMobilePlatform(), 44, minH),
		pressPoseAttr(disabled),
	).Disabled(disabled).FocusRingColor(p.danger).OnClick(pressed)
	b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(style.Width(14), style.Height(14))
		}
		ui.Text(label).Style(style.FontSize(12.5), style.FontWeight(550), style.LetterSpacing(-0.1), style.SingleLine(true))
	})
	return b
}

// iconButton renders a tactile icon button (or danger icon button).
func iconButton(p palette, icon *ui.SVG, label string, danger, disabled bool, pressed func()) ui.Element {
	sz := float32(34)
	if isMobilePlatform() {
		sz = 38
	}
	hoverAttr := style.Hover(style.Background(p.hover), style.TextColor(p.ink))
	pressAttr := style.Pressed(style.Background(p.pressed), style.TextColor(p.ink))
	if danger {
		hoverAttr = style.Hover(style.Background(p.dangerWash), style.TextColor(p.danger))
		pressAttr = style.Pressed(style.Background(p.dangerWash), style.TextColor(p.danger))
	}
	b := ui.ButtonBase().Label(label).Tooltip(label).Style(
		style.Width(sz), style.Height(sz), style.Radius(8),
		style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
		style.TextColor(p.quiet),
		hoverAttr,
		pressAttr,
		style.Disabled(style.TextColor(p.quiet.Alpha(.4))),
		touchHitSlop(isMobilePlatform(), sz, sz),
		pressPoseAttr(disabled),
	).Disabled(disabled).FocusRingColor(p.accent).OnClick(pressed)
	b.Children(func() {
		ui.Icon(icon).Style(style.Width(15), style.Height(15))
	})
	return b
}

type noteCardTheme struct {
	headerBg  style.Color
	bodyBg    style.Color
	border    style.Color
	headerInk style.Color
	accent    style.Color
	tinted    bool
}

var mnCardColorNames = [16]string{
	"浅黄", "浅绿", "天蓝", "玫粉",
	"琥珀黄", "鼠尾草绿", "深天蓝", "珊瑚红",
	"杏橙", "青绿", "暖桃", "钢青",
	"框架蓝", "暖沙", "绯红", "石板灰",
}

func cardColorName(ci int) string {
	if ci >= 0 && ci < len(mnCardColorNames) {
		return mnCardColorNames[ci]
	}
	return fmt.Sprintf("颜色 %d", ci)
}

var mnCardLight = [16]noteCardTheme{
	// 0: Light Yellow
	{headerBg: style.Hex("#fef3c7"), bodyBg: style.Hex("#fffdf5"), border: style.Hex("#ecc968"), headerInk: style.Hex("#4a3408"), accent: style.Hex("#d97706"), tinted: true},
	// 1: Light Green
	{headerBg: style.Hex("#dcfce7"), bodyBg: style.Hex("#f7fef9"), border: style.Hex("#86dfaa"), headerInk: style.Hex("#144225"), accent: style.Hex("#16a34a"), tinted: true},
	// 2: MarginNote Classic Sky Blue (mbooks-annotation2 / 12)
	{headerBg: style.Hex("#dcebff"), bodyBg: style.Hex("#f8fbff"), border: style.Hex("#9cc3f5"), headerInk: style.Hex("#122c52"), accent: style.Hex("#0a66ff"), tinted: true},
	// 3: Soft Rose Pink
	{headerBg: style.Hex("#ffe4e6"), bodyBg: style.Hex("#fff8f8"), border: style.Hex("#f7a8b4"), headerInk: style.Hex("#5c1424"), accent: style.Hex("#e11d48"), tinted: true},
	// 4: Warm Amber Yellow
	{headerBg: style.Hex("#fde68a"), bodyBg: style.Hex("#fffced"), border: style.Hex("#eab308"), headerInk: style.Hex("#473005"), accent: style.Hex("#ca8a04"), tinted: true},
	// 5: Vibrant Sage Green (mbooks-annotation15)
	{headerBg: style.Hex("#c6f6d5"), bodyBg: style.Hex("#f5fdf7"), border: style.Hex("#68d391"), headerInk: style.Hex("#123b23"), accent: style.Hex("#15803d"), tinted: true},
	// 6: Deep Sky Blue (mbooks-annotation16)
	{headerBg: style.Hex("#c7e0ff"), bodyBg: style.Hex("#f5f9ff"), border: style.Hex("#7ab3fb"), headerInk: style.Hex("#0d2852"), accent: style.Hex("#0369a1"), tinted: true},
	// 7: Coral Red Priority (mbooks-annotation17)
	{headerBg: style.Hex("#ffd5dc"), bodyBg: style.Hex("#fff6f7"), border: style.Hex("#f4889a"), headerInk: style.Hex("#5e1121"), accent: style.Hex("#dc2626"), tinted: true},
	// 8: Apricot Orange
	{headerBg: style.Hex("#fed7aa"), bodyBg: style.Hex("#fffaf4"), border: style.Hex("#f5a65b"), headerInk: style.Hex("#522607"), accent: style.Hex("#ea580c"), tinted: true},
	// 9: Fresh Teal / Cyan (mbooks-annotation19)
	{headerBg: style.Hex("#ccf4ee"), bodyBg: style.Hex("#f4fdfb"), border: style.Hex("#6bd4c6"), headerInk: style.Hex("#0e3c38"), accent: style.Hex("#0d9488"), tinted: true},
	// 10: Warm Peach
	{headerBg: style.Hex("#ffedd5"), bodyBg: style.Hex("#fffcf7"), border: style.Hex("#f6b97d"), headerInk: style.Hex("#4e2809"), accent: style.Hex("#d97706"), tinted: true},
	// 11: Steel Slate Blue
	{headerBg: style.Hex("#dbe4f0"), bodyBg: style.Hex("#f8fafc"), border: style.Hex("#a3b5cd"), headerInk: style.Hex("#1e293b"), accent: style.Hex("#475569"), tinted: true},
	// 12: MarginNote Framework / Chapter Heading (mbooks-annotation1c)
	{headerBg: style.Hex("#e8eff9"), bodyBg: style.Hex("#ffffff"), border: style.Hex("#b3c5df"), headerInk: style.Hex("#132338"), accent: style.Hex("#2563eb"), tinted: true},
	// 13: Warm Sand
	{headerBg: style.Hex("#efe9dc"), bodyBg: style.Hex("#fcfaf6"), border: style.Hex("#cfc3ad"), headerInk: style.Hex("#3d3324"), accent: style.Hex("#92744a"), tinted: true},
	// 14: Coral Blush
	{headerBg: style.Hex("#fce1e4"), bodyBg: style.Hex("#fff7f8"), border: style.Hex("#f0a6b0"), headerInk: style.Hex("#541826"), accent: style.Hex("#be123c"), tinted: true},
	// 15: Cool Stone Gray
	{headerBg: style.Hex("#e8ebf0"), bodyBg: style.Hex("#fafafa"), border: style.Hex("#c4cbd6"), headerInk: style.Hex("#1f2430"), accent: style.Hex("#64748b"), tinted: true},
}

var mnCardDark = [16]noteCardTheme{
	// 0: Light Yellow
	{headerBg: style.Hex("#302815"), bodyBg: style.Hex("#1d1b16"), border: style.Hex("#6e5722"), headerInk: style.Hex("#fde68a"), accent: style.Hex("#f59e0b"), tinted: true},
	// 1: Light Green
	{headerBg: style.Hex("#152c1e"), bodyBg: style.Hex("#161d19"), border: style.Hex("#286441"), headerInk: style.Hex("#bbf7d0"), accent: style.Hex("#4ade80"), tinted: true},
	// 2: MarginNote Classic Sky Blue
	{headerBg: style.Hex("#162842"), bodyBg: style.Hex("#171c25"), border: style.Hex("#2b538a"), headerInk: style.Hex("#cde3ff"), accent: style.Hex("#3b8bff"), tinted: true},
	// 3: Soft Rose Pink
	{headerBg: style.Hex("#341820"), bodyBg: style.Hex("#1e1619"), border: style.Hex("#782d3f"), headerInk: style.Hex("#fecdd3"), accent: style.Hex("#fb7185"), tinted: true},
	// 4: Warm Amber Yellow
	{headerBg: style.Hex("#342a12"), bodyBg: style.Hex("#1e1b14"), border: style.Hex("#7c621d"), headerInk: style.Hex("#fef08a"), accent: style.Hex("#facc15"), tinted: true},
	// 5: Vibrant Sage Green
	{headerBg: style.Hex("#143020"), bodyBg: style.Hex("#151e19"), border: style.Hex("#277046"), headerInk: style.Hex("#a7f3d0"), accent: style.Hex("#34d399"), tinted: true},
	// 6: Deep Sky Blue
	{headerBg: style.Hex("#152b4a"), bodyBg: style.Hex("#161c26"), border: style.Hex("#2e5d9e"), headerInk: style.Hex("#bfdbfe"), accent: style.Hex("#60a5fa"), tinted: true},
	// 7: Coral Red Priority
	{headerBg: style.Hex("#3a1820"), bodyBg: style.Hex("#201618"), border: style.Hex("#882f42"), headerInk: style.Hex("#fecaca"), accent: style.Hex("#f87171"), tinted: true},
	// 8: Apricot Orange
	{headerBg: style.Hex("#342114"), bodyBg: style.Hex("#1f1915"), border: style.Hex("#7c4923"), headerInk: style.Hex("#fed7aa"), accent: style.Hex("#fb923c"), tinted: true},
	// 9: Fresh Teal / Cyan
	{headerBg: style.Hex("#132e2c"), bodyBg: style.Hex("#151e1e"), border: style.Hex("#256b65"), headerInk: style.Hex("#99f6e4"), accent: style.Hex("#2dd4bf"), tinted: true},
	// 10: Warm Peach
	{headerBg: style.Hex("#322216"), bodyBg: style.Hex("#1e1a16"), border: style.Hex("#764c29"), headerInk: style.Hex("#ffedd5"), accent: style.Hex("#fdba74"), tinted: true},
	// 11: Steel Slate Blue
	{headerBg: style.Hex("#212734"), bodyBg: style.Hex("#181b22"), border: style.Hex("#414d63"), headerInk: style.Hex("#dbe4f0"), accent: style.Hex("#94a3b8"), tinted: true},
	// 12: MarginNote Framework / Chapter Heading
	{headerBg: style.Hex("#1b2638"), bodyBg: style.Hex("#181b23"), border: style.Hex("#354c6e"), headerInk: style.Hex("#e2ecfa"), accent: style.Hex("#559bff"), tinted: true},
	// 13: Warm Sand
	{headerBg: style.Hex("#2b2720"), bodyBg: style.Hex("#1c1a17"), border: style.Hex("#5c5242"), headerInk: style.Hex("#e8dfce"), accent: style.Hex("#c4b293"), tinted: true},
	// 14: Coral Blush
	{headerBg: style.Hex("#331a21"), bodyBg: style.Hex("#1e1719"), border: style.Hex("#743546"), headerInk: style.Hex("#fbcfe8"), accent: style.Hex("#f472b6"), tinted: true},
	// 15: Cool Stone Gray
	{headerBg: style.Hex("#242730"), bodyBg: style.Hex("#191b21"), border: style.Hex("#434857"), headerInk: style.Hex("#e2e5ec"), accent: style.Hex("#94a3b8"), tinted: true},
}

func cardThemeFor(p palette, n notebook.Note) noteCardTheme {
	if n.Color != nil {
		idx := *n.Color
		if idx >= 0 && idx < 16 {
			if p.dark {
				return mnCardDark[idx]
			}
			return mnCardLight[idx]
		}
	}
	return noteCardTheme{
		headerBg:  p.shell,
		bodyBg:    p.elevated,
		border:    p.border,
		headerInk: p.ink,
		accent:    p.accent,
		tinted:    false,
	}
}

func richTextColor(p palette, hex string) style.Color {
	h := strings.ToLower(strings.TrimSpace(hex))
	if h == "" {
		return p.ink
	}
	// Calibrated MarginNote HTML highlight ink palette for razor-sharp contrast in Light & Dark modes.
	switch h {
	case "#2000ff", "#0040ff":
		if p.dark {
			return style.Hex("#6ea8ff")
		}
		return style.Hex("#1448e6")
	case "#009fff", "#118aff", "#275bd1":
		if p.dark {
			return style.Hex("#60b4ff")
		}
		return style.Hex("#0a6ce6")
	case "#ff0000":
		if p.dark {
			return style.Hex("#ff6b72")
		}
		return style.Hex("#dc2626")
	case "#d16056":
		if p.dark {
			return style.Hex("#f2847b")
		}
		return style.Hex("#c94a40")
	case "#ff6000":
		if p.dark {
			return style.Hex("#fb923c")
		}
		return style.Hex("#ea580c")
	case "#20ff00":
		if p.dark {
			return style.Hex("#4ade80")
		}
		return style.Hex("#15803d")
	}
	if len(h) == 7 && h[0] == '#' {
		rv, err1 := strconv.ParseUint(h[1:3], 16, 8)
		gv, err2 := strconv.ParseUint(h[3:5], 16, 8)
		bv, err3 := strconv.ParseUint(h[5:7], 16, 8)
		if err1 == nil && err2 == nil && err3 == nil {
			r, g, b := float64(rv)/255, float64(gv)/255, float64(bv)/255
			lum := 0.2126*r + 0.7152*g + 0.0722*b
			if p.dark && lum < 0.44 {
				r = r + (1-r)*0.48
				g = g + (1-g)*0.48
				b = b + (1-b)*0.48
				return style.RGB(uint8(min(255, int(r*255+0.5))), uint8(min(255, int(g*255+0.5))), uint8(min(255, int(b*255+0.5))))
			}
			if !p.dark && lum > 0.72 {
				r *= 0.62
				g *= 0.62
				b *= 0.62
				return style.RGB(uint8(int(r*255+0.5)), uint8(int(g*255+0.5)), uint8(int(b*255+0.5)))
			}
		}
	}
	return style.Hex(h)
}

func richBgColor(p palette, hex string) style.Color {
	h := strings.ToLower(strings.TrimSpace(hex))
	if h == "" {
		return style.Color{}
	}
	if p.dark {
		return style.Hex(h).Alpha(.22)
	}
	return style.Hex(h)
}

func dominantSpanFontSize(spans []notebook.TextSpan) float32 {
	const defaultCSSFontSize = float32(18)
	type sizeWeight struct {
		sz float32
		w  int
	}
	var stack [8]sizeWeight
	nStack := 0
	var weights map[float32]int
	hasNonZero := false
	for _, s := range spans {
		trimmed := strings.TrimSpace(s.Text)
		if trimmed == "" {
			continue
		}
		n := utf8.RuneCountInString(trimmed)
		sz := s.FontSize
		if sz > 0 {
			hasNonZero = true
		} else {
			sz = defaultCSSFontSize
		}
		if weights != nil {
			weights[sz] += n
			continue
		}
		found := false
		for i := 0; i < nStack; i++ {
			if stack[i].sz == sz {
				stack[i].w += n
				found = true
				break
			}
		}
		if !found {
			if nStack < len(stack) {
				stack[nStack] = sizeWeight{sz: sz, w: n}
				nStack++
			} else {
				weights = make(map[float32]int, len(stack)+4)
				for i := 0; i < nStack; i++ {
					weights[stack[i].sz] = stack[i].w
				}
				weights[sz] = n
			}
		}
	}
	if !hasNonZero || (nStack == 0 && len(weights) == 0) {
		return defaultCSSFontSize
	}
	bestSize := defaultCSSFontSize
	bestWeight := -1
	consider := func(sz float32, w int) {
		if w > bestWeight || (w == bestWeight && abs(sz-defaultCSSFontSize) < abs(bestSize-defaultCSSFontSize)) {
			bestSize, bestWeight = sz, w
		}
	}
	if weights != nil {
		for sz, w := range weights {
			consider(sz, w)
		}
	} else {
		for i := 0; i < nStack; i++ {
			consider(stack[i].sz, stack[i].w)
		}
	}
	if bestSize <= 0 {
		return defaultCSSFontSize
	}
	return bestSize
}

func spanFontScale(s notebook.TextSpan, dominant float32) float32 {
	if s.FontSize <= 0 || dominant <= 0 {
		return 1
	}
	return clamp(s.FontSize/dominant, 0.78, 1.32)
}

func isKeycapBase(r rune) bool {
	return (r >= '0' && r <= '9') || r == '#' || r == '*'
}

func needsEmojiPresentationVS(r rune) bool {
	switch r {
	case 0x2600, 0x2601, 0x260E, 0x2611, 0x2615,
		0x26A0, 0x26A1, 0x26D4,
		0x2702, 0x2708, 0x270F, 0x2728, 0x2733, 0x2734, 0x2744, 0x2747, 0x2763, 0x2764,
		0x2B50, 0x2B55:
		return true
	}
	return false
}

// normalizeEmojiText promotes legacy Cocoa/Apple keycaps ([0-9#*]\u20E3) and
// emoji-intended BMP pictographs (e.g. ⚠, ✳) to explicit UTS #51 emoji presentation
// sequences by inserting U+FE0F when no variation selector is present.
func normalizeEmojiText(s string) string {
	hasNonASCII := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			hasNonASCII = true
			break
		}
	}
	if !hasNonASCII {
		return s
	}
	var b strings.Builder
	lastCopied := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		nextIdx := i + w
		insertVS := false
		if isKeycapBase(r) && nextIdx < len(s) {
			nr, _ := utf8.DecodeRuneInString(s[nextIdx:])
			if nr == 0x20E3 {
				insertVS = true
			}
		} else if needsEmojiPresentationVS(r) {
			nr := rune(0)
			if nextIdx < len(s) {
				nr, _ = utf8.DecodeRuneInString(s[nextIdx:])
			}
			if nr != 0xFE0F && nr != 0xFE0E {
				insertVS = true
			}
		}
		if insertVS {
			if b.Len() == 0 {
				b.Grow(len(s) + 8)
			}
			b.WriteString(s[lastCopied:nextIdx])
			b.WriteRune(0xFE0F)
			lastCopied = nextIdx
		}
		i = nextIdx
	}
	if lastCopied == 0 {
		return s
	}
	b.WriteString(s[lastCopied:])
	return b.String()
}

type emojiSpanPart struct {
	text      string
	emojiFont bool
}

// splitWindowsEmojiParts isolates keycap and BMP+VS16 clusters into Segoe UI Emoji runs
// on Windows so DirectWrite does not match base digits/symbols (e.g. '1' in 1️⃣) in the UI font.
func splitWindowsEmojiParts(s string) []emojiSpanPart {
	if runtime.GOOS != "windows" || !strings.Contains(s, "\ufe0f") {
		return nil
	}
	var parts []emojiSpanPart
	plainStart := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		next := i + w
		matchEnd := -1
		if isKeycapBase(r) && next < len(s) {
			vs, vsw := utf8.DecodeRuneInString(s[next:])
			if vs == 0xFE0F && next+vsw < len(s) {
				kc, kcw := utf8.DecodeRuneInString(s[next+vsw:])
				if kc == 0x20E3 {
					matchEnd = next + vsw + kcw
				}
			}
		} else if r >= 0x80 && next < len(s) {
			vs, vsw := utf8.DecodeRuneInString(s[next:])
			if vs == 0xFE0F {
				// Avoid splitting in the middle of ZWJ sequences.
				prevZWJ := i > 0 && strings.HasSuffix(s[:i], "\u200d")
				nextZWJ := next+vsw < len(s) && strings.HasPrefix(s[next+vsw:], "\u200d")
				if !prevZWJ && !nextZWJ {
					matchEnd = next + vsw
				}
			}
		}
		if matchEnd >= 0 {
			if i > plainStart {
				parts = append(parts, emojiSpanPart{text: s[plainStart:i]})
			}
			parts = append(parts, emojiSpanPart{text: s[i:matchEnd], emojiFont: true})
			plainStart = matchEnd
			i = matchEnd
			continue
		}
		i = next
	}
	if len(parts) == 0 {
		return nil
	}
	if plainStart < len(s) {
		parts = append(parts, emojiSpanPart{text: s[plainStart:]})
	}
	return parts
}

func buildUISpans(p palette, spans []notebook.TextSpan, baseFontSize float32) []ui.Span {
	dominant := dominantSpanFontSize(spans)
	out := make([]ui.Span, 0, len(spans))
	for _, s := range spans {
		if s.Text == "" {
			continue
		}
		sz := baseFontSize * spanFontScale(s, dominant)
		text := normalizeEmojiText(s.Text)
		fg := richTextColor(p, s.Color)
		var bgColor style.Color
		hasBg := s.Bg != ""
		if hasBg {
			bgColor = richBgColor(p, s.Bg)
		}
		buildStyle := func(emojiFont bool) style.Attr {
			attrs := make([]style.Attr, 0, 7)
			attrs = append(attrs,
				style.FontSize(sz),
				style.Underline(s.Underline),
				style.TextColor(fg),
			)
			if emojiFont {
				attrs = append(attrs, style.Font("Segoe UI Emoji"))
			} else {
				attrs = append(attrs, style.Italic(s.Italic))
				if s.Bold {
					attrs = append(attrs, style.FontWeight(650))
				}
			}
			if hasBg {
				attrs = append(attrs, style.Background(bgColor), style.Radius(max(2, sz*0.2)))
			}
			return style.Of(attrs...)
		}
		if parts := splitWindowsEmojiParts(text); len(parts) > 0 {
			var plainStyle, emojiStyle style.Attr
			var hasPlain, hasEmoji bool
			for _, part := range parts {
				if part.emojiFont {
					if !hasEmoji {
						emojiStyle = buildStyle(true)
						hasEmoji = true
					}
					out = append(out, ui.Span{Text: part.text, Style: emojiStyle})
				} else {
					if !hasPlain {
						plainStyle = buildStyle(false)
						hasPlain = true
					}
					out = append(out, ui.Span{Text: part.text, Style: plainStyle})
				}
			}
			continue
		}
		out = append(out, ui.Span{
			Text:  text,
			Style: buildStyle(false),
		})
	}
	return out
}

func figraPalette(p palette) map[string]string {
	if p.dark {
		return map[string]string{
			"canvas_bg":       "#16171c",
			"axis":            "#b4b8c5",
			"grid":            "#262834",
			"primary_curve":   "#3b8bff",
			"secondary_curve": "#2dd4bf",
			"tertiary_curve":  "#a78bfa",
			"accent":          "#f06466",
			"auxiliary":       "#7b8090",
			"shaded_fill":     "#3b8bff",
			"point_fill":      "#559bff",
			"point_stroke":    "#16171c",
			"label_text":      "#f2f3f5",
		}
	}
	return map[string]string{
		"canvas_bg":       "#ffffff",
		"axis":            "#474c59",
		"grid":            "#e6e8ee",
		"primary_curve":   "#0a66ff",
		"secondary_curve": "#0f766e",
		"tertiary_curve":  "#7c3aed",
		"accent":          "#d9383a",
		"auxiliary":       "#787f90",
		"shaded_fill":     "#0a66ff",
		"point_fill":      "#0a66ff",
		"point_stroke":    "#ffffff",
		"label_text":      "#111216",
	}
}

func renderPlainTextOnly(p palette, text string, fontSize, lineHeight float32, selectable bool) {
	if strings.TrimSpace(text) == "" {
		return
	}
	txt := normalizeEmojiText(text)
	if parts := splitWindowsEmojiParts(txt); len(parts) > 0 {
		uiSpans := make([]ui.Span, 0, len(parts))
		emojiStyle := style.Of(style.Font("Segoe UI Emoji"), style.FontSize(fontSize), style.TextColor(p.ink))
		for _, part := range parts {
			if part.emojiFont {
				uiSpans = append(uiSpans, ui.Span{Text: part.text, Style: emojiStyle})
			} else {
				uiSpans = append(uiSpans, ui.Span{Text: part.text})
			}
		}
		el := ui.Spans(uiSpans).
			Style(style.Width(style.Fill), style.NoShrink(true), style.FontSize(fontSize), style.LineHeight(lineHeight), style.TextColor(p.ink))
		if selectable {
			el.Selectable()
		}
		return
	}
	el := ui.Text(txt).Style(style.Width(style.Fill), style.NoShrink(true), style.FontSize(fontSize), style.LineHeight(lineHeight), style.TextColor(p.ink))
	if selectable {
		el.Selectable()
	}
}

func renderPlainRichText(p palette, text string, fontSize, lineHeight float32, selectable bool) {
	renderNoteRichText(p, text, fontSize, lineHeight, selectable, richRenderOpts{})
}

func renderNoteRichText(p palette, text string, fontSize, lineHeight float32, selectable bool, opts richRenderOpts) {
	renderRichContent(p, text, fontSize, lineHeight, selectable, opts)
}

func renderNoteRichBlock(p palette, blk notebook.ContentBlock, fallbackText string, fontSize, lineHeight float32, selectable bool, opts richRenderOpts) {
	txt := fallbackText
	if txt == "" {
		txt = blk.Text
	}
	if mathfmt.ContainsActiveMathOrFigra(txt) {
		if len(blk.Spans) > 0 && (fallbackText == "" || fallbackText == blk.Text || fallbackText == strings.TrimSpace(blk.Text) || fallbackText == blockPlainText(blk)) {
			renderStyledRichContent(p, blk, fontSize, lineHeight, selectable, opts)
			return
		}
		renderRichContent(p, txt, fontSize, lineHeight, selectable, opts)
		return
	}
	if len(blk.Spans) > 0 {
		if uiSpans := buildUISpans(p, blk.Spans, fontSize); len(uiSpans) > 0 {
			el := ui.Spans(uiSpans).
				Style(style.Width(style.Fill), style.NoShrink(true), style.FontSize(fontSize), style.LineHeight(lineHeight), style.TextColor(p.ink))
			if selectable {
				el.Selectable()
			}
			return
		}
	}
	renderPlainTextOnly(p, txt, fontSize, lineHeight, selectable)
}
