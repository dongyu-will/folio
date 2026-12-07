package main

import "github.com/egoist/mygo/ui"

const (
	scSearchNotes   = "searchNotes"
	scToggleSidebar = "toggleSidebar"
	scToggleRecite  = "toggleRecite"
	scOpenSettings  = "openSettings"
)

func (a *workspace) shortcutFor(id string) ui.KeyShortcut {
	switch id {
	case scSearchNotes:
		return ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyF}
	case scToggleSidebar:
		return ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyBackslash}
	case scToggleRecite:
		return ui.KeyShortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyR}
	case scOpenSettings:
		return ui.KeyShortcut{Mods: ui.Cmd, Key: ui.KeyComma}
	default:
		return ui.KeyShortcut{}
	}
}
