package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
)

func parseTagsInput(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == ' ' || r == '\t' || r == '\n'
	})
	return notebook.NormalizeTags(fields)
}

func formatTagsInput(tags []string) string {
	norm := notebook.NormalizeTags(tags)
	return strings.Join(norm, " ")
}

func (a *workspace) isDescendantOf(rootID, candidateID string) bool {
	if rootID == candidateID {
		return true
	}
	seen := map[string]bool{rootID: true}
	stack := []string{rootID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, cid := range a.tree.kids[cur] {
			if cid == candidateID {
				return true
			}
			if !seen[cid] {
				seen[cid] = true
				stack = append(stack, cid)
			}
		}
	}
	return false
}

func (a *workspace) validParentCandidates(noteID string) []string {
	var out []string
	for _, id := range a.tree.order {
		if id == "" || id == a.tree.root || a.isDescendantOf(noteID, id) {
			continue
		}
		out = append(out, id)
	}
	return out
}

func (a *workspace) noteDepth(id string) int {
	depth := 0
	seen := map[string]bool{id: true}
	cur := a.tree.parent[id]
	for cur != "" && cur != a.tree.root && !seen[cur] {
		seen[cur] = true
		depth++
		cur = a.tree.parent[cur]
	}
	return depth
}

func (a *workspace) startEditNote() {
	n := a.tree.notes[a.selected]
	a.cardMenuOpen = false
	if a.page != detail {
		a.prevPage = a.page
	}
	a.editMode, a.page = editNote, detail
	body := n.Body
	if body == "" && n.Clip == "" {
		body = n.Excerpt
	}
	a.draftTitle, a.draftBody = n.Title, body
	a.origTitle, a.origBody = a.draftTitle, a.draftBody
	a.draftColorSet, a.draftColor = false, 0
	if n.Color != nil {
		a.draftColorSet, a.draftColor = true, *n.Color
	}
	a.origColorSet, a.origColor = a.draftColorSet, a.draftColor
	a.draftTags = formatTagsInput(n.Tags)
	a.origTags = a.draftTags
	a.draftTagQuery = ""
	parent := a.tree.parent[n.ID]
	if parent == a.tree.root {
		parent = ""
	}
	a.draftParent, a.origParent = parent, parent
	a.discardPrompt = false
	a.pendingExit = exitNone
	a.notify()
}

func (a *workspace) startAddChild() {
	a.cardMenuOpen = false
	if a.page != detail {
		a.prevPage = a.page
	}
	a.editMode, a.page = editNewChild, detail
	a.draftTitle, a.draftBody = "", ""
	a.origTitle, a.origBody = "", ""
	a.draftColorSet, a.draftColor = false, 0
	a.origColorSet, a.origColor = false, 0
	a.draftTags, a.origTags = "", ""
	a.draftTagQuery = ""
	parent := a.selected
	if parent == a.tree.root {
		parent = ""
	}
	a.draftParent, a.origParent = parent, parent
	a.discardPrompt = false
	a.pendingExit = exitNone
	a.notify()
}

func (a *workspace) editorDirty() bool {
	return a.draftTitle != a.origTitle || a.draftBody != a.origBody ||
		a.draftColorSet != a.origColorSet || (a.draftColorSet && a.draftColor != a.origColor) ||
		a.draftTags != a.origTags || a.draftParent != a.origParent
}

func (a *workspace) canSaveEditor() bool {
	return strings.TrimSpace(a.draftTitle) != "" || strings.TrimSpace(a.draftBody) != ""
}

func (a *workspace) requestCancelEdit() {
	if !a.editing() {
		return
	}
	if !a.editorDirty() || a.discardPrompt {
		a.editMode = editNone
		a.draftTagQuery = ""
		a.discardPrompt = false
		a.pendingExit = exitNone
		a.flushImports()
		return
	}
	a.discardPrompt = true
	a.discardShakeRun++
}

func (a *workspace) saveEditor() {
	if !a.canSaveEditor() {
		a.showMessage("请先填写标题或正文", true)
		return
	}
	mode := a.editMode
	id, bookID, title, body := a.selected, a.bookID, a.draftTitle, a.draftBody
	var colorPtr *int
	if a.draftColorSet {
		v := a.draftColor
		colorPtr = &v
	}
	tags := parseTagsInput(a.draftTags)
	var moveParent *string
	if mode == editNote && a.draftParent != a.origParent {
		p := a.draftParent
		if p == "" && a.tree.root != "" {
			p = a.tree.root
		}
		moveParent = &p
	}
	prevTrail := slices.Clone(a.currentTrail())
	a.work(func() func() {
		if mode == editNewChild {
			library, newID, err := a.store.AddNoteWithMeta(bookID, id, title, body, colorPtr, tags)
			return func() {
				if err != nil {
					a.showError(err)
					return
				}
				a.setLibrary(library, bookID)
				a.editMode = editNone
				a.draftTagQuery = ""
				a.discardPrompt = false
				a.pendingExit = exitNone
				nextTrail := append(prevTrail, newID)
				a.setNoteWithTrail(newID, nextTrail)
				a.page = detail
				a.showMessage("已新建子笔记", false)
			}
		}
		library, err := a.store.SaveNoteWithMeta(bookID, id, title, body, colorPtr, tags, moveParent)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.setLibrary(library, bookID)
			a.editMode = editNone
			a.draftTagQuery = ""
			a.discardPrompt = false
			a.pendingExit = exitNone
			if moveParent != nil {
				a.setNote(id)
			} else {
				a.setNoteWithTrail(id, prevTrail)
			}
			a.page = detail
			a.showMessage("已保存", false)
		}
	})
}

func (a *workspace) exportMarkdown() {
	if a.bookID == "" {
		return
	}
	book := a.tree.book
	fileName := sanitizeExportName(book.Title) + ".zip"
	a.showProgress("正在导出 Markdown…")
	a.work(func() func() {
		tmp, err := os.CreateTemp("", "mgnote-export-*.zip")
		if err != nil {
			return func() { a.showError(err) }
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		missingImages, writeErr := a.store.ExportMarkdownZIPWithStats(book.ID, tmp)
		if err := errors.Join(writeErr, tmp.Close()); err != nil {
			return func() { a.showError(err) }
		}
		saved, err := mygo.Dialog.SaveCopy(tmpPath, fileName)
		return func() {
			if err != nil {
				a.showError(err)
			} else if saved != "" {
				if missingImages > 0 {
					a.showMessage(fmt.Sprintf("已导出 Markdown（跳过 %d 张缺失图片）", missingImages), false)
				} else {
					a.showMessage("已导出 Markdown 和图片", false)
				}
			} else {
				a.clearPendingMessage()
			}
		}
	})
}

func (a *workspace) confirmDeleteNote() {
	bookID, id := a.bookID, a.selected
	if id == "" {
		return
	}
	title := noteTitle(a.tree.notes[id])
	parentID := a.tree.parent[id]
	var fallbackID string
	if kids := a.tree.kids[parentID]; len(kids) > 1 {
		for idx, k := range kids {
			if k == id {
				if idx+1 < len(kids) {
					fallbackID = kids[idx+1]
				} else if idx > 0 {
					fallbackID = kids[idx-1]
				}
				break
			}
		}
	}
	if fallbackID == "" {
		fallbackID = parentID
	}
	hapticWarning()
	win := a.window()
	a.work(func() func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent: win, Type: mygo.MessageWarning, Title: "删除笔记",
			Message: "确定要删除「" + title + "」吗？", Detail: "下级笔记将保留并移到上一级，删除后无法撤销。",
			Buttons: []string{"取消", "删除"}, CancelButton: 0, DestructiveButtons: []int{1},
		})
		if err != nil {
			return func() { a.showError(err) }
		}
		if res.Button != 1 {
			return func() {}
		}
		library, err := a.store.DeleteNote(bookID, id)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.setLibrary(library, a.bookID)
			if a.scope == id {
				a.scope = ""
			}
			if _, ok := a.tree.notes[fallbackID]; ok && fallbackID != "" {
				a.setNote(fallbackID)
			} else {
				a.setNote(a.firstNote())
			}
			a.page = browse
			a.showMessage("已删除笔记", false)
		}
	})
}

func sanitizeExportName(title string) string {
	return notebook.SanitizeName(title)
}

func (a *workspace) confirmDeleteBook() {
	if a.bookID == "" {
		return
	}
	bookID, title := a.bookID, a.tree.book.Title
	noteCount := len(a.tree.book.Notes)
	docCount := len(a.tree.book.Documents)
	detailText := fmt.Sprintf("将永久删除「%s」中的 %d 条笔记、全部手写批注及未再使用的附图，此操作无法撤销。", title, noteCount)
	if docCount > 0 {
		detailText = fmt.Sprintf("将永久删除「%s」中的 %d 条笔记、全部手写批注，以及未再使用的 %d 份 PDF 与附图，此操作无法撤销。", title, noteCount, docCount)
	}
	hapticWarning()
	win := a.window()
	a.work(func() func() {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             win,
			Type:               mygo.MessageWarning,
			Title:              "删除笔记本",
			Message:            "确定要永久删除「" + title + "」吗？",
			Detail:             detailText,
			Buttons:            []string{"取消", "永久删除"},
			CancelButton:       0,
			DestructiveButtons: []int{1},
		})
		if err != nil {
			return func() { a.showError(err) }
		}
		if res.Button != 1 {
			return func() {}
		}
		a.drawingWrites.wait()
		closePDFRendererCache()
		library, err := a.store.DeleteBook(bookID)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.drawingWrites.forget(bookID)
			a.preferencesOpen = false
			a.setLibrary(library, "")
			a.showMessage("已删除笔记本「"+title+"」", false)
		}
	})
}
