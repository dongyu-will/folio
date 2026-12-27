package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/dongyu-will/folio/internal/notebook"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// A stale summary must not leave a committed draft open for resubmission.
func (a *workspace) acceptBookWrite(book notebook.Book, err error) bool {
	if err != nil {
		a.showError(err)
		if !errors.Is(err, notebook.ErrIndexAfterCommit) {
			return false
		}
	}
	a.replaceBook(book)
	return true
}

func (a *workspace) editorHeading() (heading string, icon *ui.SVG, parentTitle string) {
	if a.editMode == editNewChild {
		if a.draftParent != "" && a.draftParent != a.tree.root {
			if parent, ok := a.tree.notes[a.draftParent]; ok {
				parentTitle = noteTitle(parent)
			}
		}
		if parentTitle != "" {
			return "新建子笔记", icNotePlus, parentTitle
		}
		return "新建笔记", icNotePlus, ""
	}
	return "编辑笔记", icEdit, ""
}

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
	return notebook.IsDescendant(rootID, candidateID, func(id string) []string {
		return a.tree.kids[id]
	})
}

func (a *workspace) validParentCandidates(noteID string) []string {
	if a.onParentCandidates != nil {
		a.onParentCandidates(noteID)
	}
	var excluded map[string]bool
	if noteID != "" {
		excluded = notebook.Descendants(noteID, func(id string) []string {
			return a.tree.kids[id]
		})
	}
	capHint := max(0, len(a.tree.order)-len(excluded))
	out := make([]string, 0, capHint)
	for _, id := range a.tree.order {
		if id == "" || id == a.tree.root || excluded[id] {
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

func (a *workspace) noteDepths() map[string]int {
	depths := make(map[string]int, len(a.tree.order))
	for _, id := range a.tree.order {
		if id == "" || id == a.tree.root {
			continue
		}
		if _, ok := depths[id]; ok {
			continue
		}
		p := a.tree.parent[id]
		if p == "" || p == a.tree.root {
			depths[id] = 0
			continue
		}
		if pd, ok := depths[p]; ok {
			depths[id] = pd + 1
			continue
		}
		// Fallback for out-of-order, disconnected, or cyclic parent chains.
		path := []string{id}
		onPath := map[string]int{id: 0}
		cur := p
		baseDepth := 0
		cycleIdx := -1
		for cur != "" && cur != a.tree.root {
			if d, ok := depths[cur]; ok {
				baseDepth = d + 1
				break
			}
			if idx, ok := onPath[cur]; ok {
				cycleIdx = idx
				break
			}
			onPath[cur] = len(path)
			path = append(path, cur)
			cur = a.tree.parent[cur]
		}
		if cycleIdx >= 0 {
			cycleDepth := len(path) - cycleIdx - 1
			for i := cycleIdx; i < len(path); i++ {
				depths[path[i]] = cycleDepth
			}
			for i := cycleIdx - 1; i >= 0; i-- {
				depths[path[i]] = depths[path[i+1]] + 1
			}
		} else {
			for i := len(path) - 1; i >= 0; i-- {
				depths[path[i]] = baseDepth + (len(path) - 1 - i)
			}
		}
	}
	return depths
}

func (a *workspace) startEditNote() {
	n := a.tree.notes[a.selected]
	a.cardMenuOpen = false
	a.editReturnPage = detail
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
	a.draftLinks = slices.Clone(a.tree.outgoingLinks(n.ID))
	a.origLinks = slices.Clone(a.draftLinks)
	a.discardPrompt = false
	a.pendingExit = exitNone
	a.pendingCloseDetail = false
	a.notify()
}

func (a *workspace) startNewNote(parentID string) {
	if a.bookID == "" || a.busy || a.editing() || a.preview != "" || a.figraPreview != "" || a.preferencesOpen {
		return
	}
	a.cardMenuOpen = false
	a.editReturnPage = a.page
	a.editMode, a.page = editNewChild, detail
	a.draftTitle, a.draftBody = "", ""
	a.origTitle, a.origBody = "", ""
	a.draftColorSet, a.draftColor = false, 0
	a.origColorSet, a.origColor = false, 0
	a.draftTags, a.origTags = "", ""
	a.draftTagQuery = ""
	parent := parentID
	if parent == a.tree.root {
		parent = ""
	}
	if parent != "" {
		if _, ok := a.tree.notes[parent]; !ok {
			parent = ""
		}
	}
	a.draftParent, a.origParent = parent, parent
	a.draftLinks, a.origLinks = nil, nil
	a.discardPrompt = false
	a.pendingExit = exitNone
	a.pendingCloseDetail = false
	a.notify()
}

func (a *workspace) startAddNote() {
	a.startNewNote(a.scope)
}

func (a *workspace) startAddChild() {
	a.startNewNote(a.selected)
}

func (a *workspace) editorDirty() bool {
	return a.draftTitle != a.origTitle || a.draftBody != a.origBody ||
		a.draftColorSet != a.origColorSet || (a.draftColorSet && a.draftColor != a.origColor) ||
		a.draftTags != a.origTags || strings.TrimSpace(a.draftTagQuery) != "" ||
		a.draftParent != a.origParent || !slices.Equal(a.draftLinks, a.origLinks)
}

func (a *workspace) canSaveEditor() bool {
	if strings.TrimSpace(a.draftTitle) != "" || strings.TrimSpace(a.draftBody) != "" {
		return true
	}
	return a.editMode == editNote && noteHasImage(a.tree.notes[a.selected])
}

func (a *workspace) requestCancelEdit() {
	if !a.editing() {
		return
	}
	if !a.editorDirty() {
		wasNew := a.editMode == editNewChild
		returnPage := a.editReturnPage
		a.editMode = editNone
		a.editReturnPage = browse
		a.draftTagQuery = ""
		a.discardPrompt = false
		a.pendingExit = exitNone
		a.pendingCloseDetail = false
		if a.selected == "" {
			a.page = browse
		} else if wasNew && returnPage != detail {
			a.page = returnPage
		}
		a.flushImports()
		return
	}
	a.discardPrompt = true
	a.discardShakeRun++
}

func (a *workspace) requestCloseNoteCard() {
	if !a.editing() {
		a.page = browse
		return
	}
	if !a.editorDirty() {
		a.editMode = editNone
		a.editReturnPage = browse
		a.draftTagQuery = ""
		a.discardPrompt = false
		a.pendingExit = exitNone
		a.pendingCloseDetail = false
		a.page = browse
		a.flushImports()
		return
	}
	a.pendingCloseDetail = true
	a.discardPrompt = true
	a.discardShakeRun++
}

func (a *workspace) handleEditEscape() {
	if !a.editing() {
		return
	}
	if a.discardPrompt {
		a.continueEditing()
		return
	}
	a.requestCancelEdit()
	a.notify()
}

func (a *workspace) saveEditor() {
	if !a.canSaveEditor() {
		a.showMessage("请先填写标题或正文", true)
		return
	}
	mode := a.editMode
	id, bookID, title, body := a.selected, a.bookID, a.draftTitle, a.draftBody
	bodyChanged := a.draftBody != a.origBody
	targetParent := a.draftParent
	if targetParent == a.tree.root {
		targetParent = ""
	}
	isChild := targetParent != ""
	storeParent := targetParent
	if storeParent == "" && a.tree.root != "" {
		storeParent = a.tree.root
	}
	var colorPtr *int
	if a.draftColorSet {
		v := a.draftColor
		colorPtr = &v
	}
	tags := parseTagsInput(a.draftTags)
	if pending := parseTagsInput(a.draftTagQuery); len(pending) > 0 {
		tags = notebook.NormalizeTags(append(tags, pending...))
	}
	var moveParent *string
	if mode == editNote && a.draftParent != a.origParent {
		p := a.draftParent
		if p == "" && a.tree.root != "" {
			p = a.tree.root
		}
		moveParent = &p
	}
	links := slices.Clone(a.draftLinks)
	var editLinks *[]string
	if mode == editNote && !slices.Equal(a.draftLinks, a.origLinks) {
		editLinks = &links
	}
	prevTrail := slices.Clone(a.currentTrail())
	a.work(func() func() {
		if mode == editNewChild {
			book, newID, err := a.store.AddNoteWithMeta(bookID, storeParent, title, body, colorPtr, tags, links...)
			return func() {
				if !a.acceptBookWrite(book, err) {
					return
				}
				a.editMode = editNone
				a.editReturnPage = browse
				a.draftTagQuery = ""
				a.discardPrompt = false
				a.pendingExit = exitNone
				a.pendingCloseDetail = false
				if targetParent != "" && targetParent == id && len(prevTrail) > 0 && prevTrail[len(prevTrail)-1] == targetParent {
					nextTrail := append(prevTrail, newID)
					a.setNoteWithTrail(newID, nextTrail)
				} else {
					a.setNote(newID)
				}
				if a.scope != "" && !slices.Contains(a.currentTrail(), a.scope) {
					a.scope = ""
				}
				a.page = detail
				if err != nil {
					return
				}
				if isChild {
					a.showMessage("已新建子笔记", false)
				} else {
					a.showMessage("已新建笔记", false)
				}
			}
		}
		book, err := a.store.SaveNoteEdit(bookID, id, notebook.NoteEdit{
			Title:       title,
			Body:        body,
			BodyChanged: bodyChanged,
			Color:       colorPtr,
			Tags:        tags,
			Links:       editLinks,
			NewParentID: moveParent,
		})
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.replaceBook(book)
			a.editMode = editNone
			a.editReturnPage = browse
			a.draftTagQuery = ""
			a.discardPrompt = false
			a.pendingExit = exitNone
			a.pendingCloseDetail = false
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

func (a *workspace) linkCandidates(excludeID string) []string {
	if a.onLinkCandidates != nil {
		a.onLinkCandidates(excludeID)
	}
	out := make([]string, 0, len(a.tree.order))
	seen := make(map[string]bool, len(a.tree.order))
	seen[""] = true
	if a.tree.root != "" {
		seen[a.tree.root] = true
	}
	if excludeID != "" {
		seen[excludeID] = true
	}
	for _, id := range a.tree.order {
		if seen[id] {
			continue
		}
		if _, ok := a.tree.notes[id]; ok {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func (a *workspace) addNoteLink(sourceID, targetID string) {
	if a.busy || a.editing() || a.store == nil || a.bookID == "" || sourceID == "" || targetID == "" || sourceID == targetID {
		return
	}
	bookID := a.bookID
	a.work(func() func() {
		book, err := a.store.AddNoteLink(bookID, sourceID, targetID)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.replaceBook(book)
			a.notify()
			a.notifyCanvas()
		}
	})
}

func (a *workspace) removeNoteLink(sourceID, targetID string) {
	if a.busy || a.editing() || a.store == nil || a.bookID == "" || sourceID == "" || targetID == "" {
		return
	}
	bookID := a.bookID
	a.work(func() func() {
		book, err := a.store.RemoveNoteLink(bookID, sourceID, targetID)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.replaceBook(book)
			a.notify()
			a.notifyCanvas()
		}
	})
}

func (a *workspace) toggleNoteLink(sourceID, targetID string) {
	if a.busy || a.editing() {
		return
	}
	if slices.Contains(a.tree.outgoingLinks(sourceID), targetID) {
		a.removeNoteLink(sourceID, targetID)
		return
	}
	a.addNoteLink(sourceID, targetID)
}

func (a *workspace) exportMarkdown() {
	if a.busy || a.store == nil || a.bookID == "" {
		return
	}
	book := a.tree.book
	fileName := notebook.SanitizeName(book.Title) + ".zip"
	a.setWorkProgress(mygo.ProgressBar{State: mygo.ProgressIndeterminate})
	a.showProgress("正在导出 Markdown…")
	a.work(func() func() {
		if err := notebook.CheckAvailableSpace(os.TempDir(), a.store.StorageBytes()); err != nil {
			return func() { a.showError(err) }
		}
		tmp, err := os.CreateTemp("", "mgnote-export-*.zip")
		if err != nil {
			return func() { a.showError(err) }
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		exportedImages, missingImages, writeErr := a.store.ExportMarkdownZIPWithImageStats(book.ID, tmp)
		if err := errors.Join(writeErr, tmp.Close()); err != nil {
			return func() { a.showError(err) }
		}
		a.updateUI(func() {
			a.clearWorkProgress()
			a.clearPendingMessage()
		})
		saved, err := mygo.Dialog.SaveCopy(tmpPath, fileName)
		return func() {
			if err != nil {
				a.showError(err)
			} else if saved != "" {
				switch {
				case missingImages > 0:
					a.showMessage(fmt.Sprintf("已导出 Markdown（跳过 %d 张缺失图片）", missingImages), false)
				case exportedImages > 0:
					a.showMessage(fmt.Sprintf("已导出 Markdown 和 %d 张图片", exportedImages), false)
				default:
					a.showMessage("已导出 Markdown", false)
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
	kidCount := len(a.tree.kids[id])
	detailText := "删除后无法撤销。"
	if kidCount > 0 {
		detailText = fmt.Sprintf("其 %d 条子笔记将保留并移到上一级，删除后无法撤销。", kidCount)
	}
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
			Message: "确定要删除「" + title + "」吗？", Detail: detailText,
			Buttons: []string{"取消", "删除"}, CancelButton: 0, DestructiveButtons: []int{1},
		})
		if err != nil {
			return func() { a.showError(err) }
		}
		if res.Button != 1 {
			return func() {}
		}
		book, err := a.store.DeleteNote(bookID, id)
		return func() {
			if !a.acceptBookWrite(book, err) {
				return
			}
			if a.scope == id {
				a.scope = ""
			}
			if _, ok := a.tree.notes[fallbackID]; ok && fallbackID != "" {
				a.setNote(fallbackID)
			} else {
				a.setNote(a.firstNote())
			}
			a.page = browse
			if err == nil {
				a.showMessage("已删除笔记", false)
			}
		}
	})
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
		library, err := a.deleteBook(bookID)
		return func() {
			if err != nil {
				a.showError(err)
				return
			}
			a.preferencesOpen = false
			a.setLibrary(library, "")
			a.showMessage("已删除笔记本「"+title+"」", false)
		}
	})
}

func (a *workspace) deleteBook(bookID string) (notebook.Library, error) {
	a.drawingWrites.suspendFlush()
	deletedOK := false
	defer func() {
		if deletedOK {
			a.drawingWrites.forget(bookID)
		}
		a.drawingWrites.resumeFlush(false)
	}()
	closePDFRendererCache()
	library, err := a.store.DeleteBook(bookID)
	if err == nil {
		deletedOK = true
	}
	return library, err
}
