package main

import (
	"testing"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

func findPaletteItem(items []command.Item, id string) (command.Item, bool) {
	for _, it := range items {
		if it.ID == id {
			return it, true
		}
	}
	return command.Item{}, false
}

func TestCommandPaletteRenameBookAvailability(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}

	// Empty workspace: cmd:rename-book is present but disabled.
	it, ok := findPaletteItem(app.commandPaletteItems(false, &commandPaletteCache{}), "cmd:rename-book")
	if !ok {
		t.Fatal("expected cmd:rename-book in commandPaletteItems")
	}
	if it.Title != "重命名当前笔记本" || it.Detail != "修改当前笔记本名称" {
		t.Fatalf("unexpected cmd:rename-book copy: title=%q detail=%q", it.Title, it.Detail)
	}
	if !it.Disabled {
		t.Fatal("expected cmd:rename-book disabled when no book is loaded")
	}

	// Loaded workspace: cmd:rename-book is enabled.
	book := notebook.Book{
		ID:    "pal-book",
		Title: "高等数学笔记",
		Roots: []string{"n1"},
		Notes: []notebook.Note{{ID: "n1", Title: "第一章"}},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	it, ok = findPaletteItem(app.commandPaletteItems(false, &commandPaletteCache{}), "cmd:rename-book")
	if !ok || it.Disabled {
		t.Fatalf("expected enabled cmd:rename-book when book is loaded: ok=%v disabled=%v", ok, it.Disabled)
	}

	// Busy state disables cmd:rename-book.
	app.busy = true
	it, _ = findPaletteItem(app.commandPaletteItems(false, &commandPaletteCache{}), "cmd:rename-book")
	if !it.Disabled {
		t.Fatal("expected cmd:rename-book disabled while workspace is busy")
	}
	app.busy = false

	// Editing state disables cmd:rename-book.
	app.editMode = editNote
	it, _ = findPaletteItem(app.commandPaletteItems(false, &commandPaletteCache{}), "cmd:rename-book")
	if !it.Disabled {
		t.Fatal("expected cmd:rename-book disabled while editing a note")
	}
}

func TestCommandPaletteRenameBookOpensSettingsInScopedCanvas(t *testing.T) {
	app := &workspace{store: notebook.NewStore(t.TempDir())}
	book := notebook.Book{
		ID:    "scoped-pal-book",
		Title: "高等数学笔记",
		Roots: []string{"ch1"},
		Notes: []notebook.Note{
			{ID: "ch1", Title: "第一章", Children: []string{"s1"}},
			{ID: "s1", Title: "极限定义"},
		},
	}
	app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
	app.mode = canvasMode
	app.selectScope("ch1")

	tester := ui.NewTester(app.view, 1280, 800)
	defer tester.Close()
	tester.Frame()

	app.commandPaletteOpen = true
	app.runCommandPaletteItem("cmd:rename-book")
	tester.Frame()

	if app.commandPaletteOpen {
		t.Fatal("expected command palette to close after running cmd:rename-book")
	}
	if !app.preferencesOpen || app.settingsBookReq == 0 {
		t.Fatalf("expected cmd:rename-book to open Settings at 笔记本管理: open=%v req=%d", app.preferencesOpen, app.settingsBookReq)
	}
	if app.settingsBookHandled != app.settingsBookReq {
		t.Fatalf("expected 笔记本管理 scroll request to be handled: req=%d handled=%d", app.settingsBookReq, app.settingsBookHandled)
	}
	if !tester.HasText("笔记本管理") || !tester.HasText("笔记本名称") || !tester.HasText("保存") {
		t.Fatalf("expected 笔记本管理 rename controls in Settings during scoped canvas view; texts=%v", tester.Texts())
	}
}

func TestCommandPaletteRenameBookBlockedInEditingAndPreviewStates(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*workspace)
	}{
		{
			name:  "editing",
			setup: func(a *workspace) { a.editMode = editNote },
		},
		{
			name:  "image-preview",
			setup: func(a *workspace) { a.preview = "img-1" },
		},
		{
			name:  "figra-preview",
			setup: func(a *workspace) { a.figraPreview = "figra-1" },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := &workspace{store: notebook.NewStore(t.TempDir())}
			book := notebook.Book{
				ID:    "guard-pal-book",
				Title: "高等数学笔记",
				Roots: []string{"n1"},
				Notes: []notebook.Note{{ID: "n1", Title: "第一章"}},
			}
			app.setLibrary(notebook.Library{Books: []notebook.Book{book}}, book.ID)
			tc.setup(app)

			app.commandPaletteOpen = true
			app.runCommandPaletteItem("cmd:rename-book")

			if app.preferencesOpen {
				t.Fatalf("%s: cmd:rename-book must not open Settings", tc.name)
			}
			if app.settingsBookReq != 0 {
				t.Fatalf("%s: cmd:rename-book must not increment settingsBookReq, got %d", tc.name, app.settingsBookReq)
			}
		})
	}
}
