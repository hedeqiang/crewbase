package main

import (
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Crisp Lucide-style vector SVG icons for the native Built-in Browser chrome,
// matching Crewbase's web UI iconography instead of raw Unicode glyphs.
var (
	icoBack = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m15 18-6-6 6-6"/></svg>`))

	icoForward = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m9 18 6-6-6-6"/></svg>`))

	icoReload = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-9-9c2.52 0 4.93 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/></svg>`))

	icoPlus = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M5 12h14"/><path d="M12 5v14"/></svg>`))

	icoClose = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M18 6 6 18"/><path d="m6 6 12 12"/></svg>`))

	icoPanelClose = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect width="18" height="18" x="3" y="3" rx="2"/><path d="M15 3v18"/><path d="m8 9 3 3-3 3"/></svg>`))

	icoLock = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect width="18" height="11" x="3" y="11" rx="2" ry="2"/><path d="M7 11V7a5 5 0 0 1 10 0v4"/></svg>`))

	icoGlobe = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20"/><path d="M2 12h20"/></svg>`))

	icoSendChat = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15a2 2 0 0 1-2 2H7l-4 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z"/><path d="M12 7v6"/><path d="M9 10h6"/></svg>`))

	icoExternal = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/></svg>`))

	icoDevTools = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="m18 16 4-4-4-4"/><path d="m6 8-4 4 4 4"/><path d="m14.5 4-5 16"/></svg>`))

	icoHand = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M18 11V6a2 2 0 0 0-2-2a2 2 0 0 0-2 2"/><path d="M14 10V4a2 2 0 0 0-2-2a2 2 0 0 0-2 2v2"/><path d="M10 10.5V6a2 2 0 0 0-2-2a2 2 0 0 0-2 2v8"/><path d="M18 8a2 2 0 1 1 4 0v6a8 8 0 0 1-8 8h-2c-2.8 0-4.5-.86-5.99-2.34l-3.6-3.6a2 2 0 0 1 2.83-2.82L7 15"/></svg>`))

	icoPlay = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="6 3 20 12 6 21 6 3"/></svg>`))
)

// Exact Crewbase design-system colors (matching apps/web/src/styles/00-tokens.css)
// so the native Built-in Browser chrome looks like a seamless extension of the app
// in both Light and Dark mode.
var (
	cbPageBg       = style.LightDark(style.Hex("#F5F5F6"), style.Hex("#18181A"))
	cbSurface      = style.LightDark(style.Hex("#FFFFFF"), style.Hex("#1E1E21"))
	cbTabActiveBg  = style.LightDark(style.Hex("#FFFFFF"), style.Hex("#28282C"))
	cbFieldBg      = style.LightDark(style.Hex("#EEEEF1"), style.Hex("#26262A"))
	cbBorder       = style.LightDark(style.RGBA(20, 20, 20, 0.08), style.RGBA(255, 255, 255, 0.08))
	cbBorderStrong = style.LightDark(style.RGBA(20, 20, 20, 0.14), style.RGBA(255, 255, 255, 0.14))
	cbHover        = style.LightDark(style.RGBA(20, 20, 20, 0.055), style.RGBA(255, 255, 255, 0.075))
	cbPressed      = style.LightDark(style.RGBA(20, 20, 20, 0.095), style.RGBA(255, 255, 255, 0.12))
	cbText         = style.LightDark(style.Hex("#141414"), style.Hex("#ECECEE"))
	cbText2        = style.LightDark(style.Hex("#55555B"), style.Hex("#A9A9AE"))
	cbMuted        = style.LightDark(style.Hex("#6E6E75"), style.Hex("#8E8E95"))

	cbAccent          = style.LightDark(style.Hex("#007CF7"), style.Hex("#1F8FFF"))
	cbAccentHover     = style.LightDark(style.Hex("#006BE0"), style.Hex("#369CFF"))
	cbAccentSoft      = style.LightDark(style.RGBA(0, 124, 247, 0.10), style.RGBA(31, 143, 255, 0.18))
	cbAccentSoftHover = style.LightDark(style.RGBA(0, 124, 247, 0.16), style.RGBA(31, 143, 255, 0.25))
	cbAccentText      = style.LightDark(style.Hex("#0064C8"), style.Hex("#5AACFF"))

	cbAmber       = style.LightDark(style.Hex("#F08A00"), style.Hex("#FF9412"))
	cbAmberBg     = style.LightDark(style.Hex("#FFF9EE"), style.Hex("#272013"))
	cbAmberBorder = style.LightDark(style.RGBA(240, 138, 0, 0.25), style.RGBA(255, 148, 18, 0.25))
	cbAmberText   = style.LightDark(style.Hex("#9A5500"), style.Hex("#FFC06E"))

	cbOk       = style.LightDark(style.Hex("#148A61"), style.Hex("#199E70"))
	cbOkHover  = style.LightDark(style.Hex("#107652"), style.Hex("#22B280"))
	cbOkBg     = style.LightDark(style.Hex("#F0FAF6"), style.Hex("#12241D"))
	cbOkBorder = style.LightDark(style.RGBA(20, 138, 97, 0.22), style.RGBA(25, 158, 112, 0.25))
	cbOkText   = style.LightDark(style.Hex("#0F7552"), style.Hex("#45CF9C"))

	cbDangerSoft      = style.LightDark(style.RGBA(232, 34, 45, 0.10), style.RGBA(253, 47, 59, 0.18))
	cbDangerSoftHover = style.LightDark(style.RGBA(232, 34, 45, 0.16), style.RGBA(253, 47, 59, 0.26))
	cbDangerText      = style.LightDark(style.Hex("#C0141D"), style.Hex("#FF757D"))

	cbTabShadow = style.BoxShadow{X: 0, Y: 1, Blur: 2, Color: style.LightDark(style.RGBA(20, 20, 20, 0.06), style.RGBA(0, 0, 0, 0.28))}
)

func ghostIconButton(svg *ui.SVG, iconSize float32, tooltip string, onClick func()) ui.Element {
	return ui.ButtonBase().
		Label(tooltip).
		Tooltip(tooltip).
		Style(
			style.Width(28),
			style.Height(28),
			style.Radius(7),
			style.Align(style.Center),
			style.Justify(style.Center),
			style.Background(style.Transparent),
			style.TextColor(cbText2),
			style.Cursor(style.CursorPointer),
			style.Hover(style.Background(cbHover), style.TextColor(cbText)),
			style.Pressed(style.Background(cbPressed)),
		).
		OnClick(onClick).
		Children(func() {
			ui.Icon(svg).Style(style.Width(iconSize), style.Height(iconSize))
		})
}
