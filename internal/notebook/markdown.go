package notebook

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

func (book Book) Markdown() []byte {
	return book.markdown(nil)
}

func (book Book) markdown(imageLink func(string) string) []byte {
	var text strings.Builder
	addImage := func(ref string) {
		if imageLink != nil && ref != "" {
			if path := imageLink(ref); path != "" {
				fmt.Fprintf(&text, "![](%s)\n\n", path)
			}
		}
	}
	fmt.Fprintf(&text, "# %s\n\n", book.Title)
	indices := make(map[string]int, len(book.Notes))
	for i, note := range book.Notes {
		indices[note.ID] = i
	}
	seen := make(map[string]bool, len(book.Notes))
	stack := slices.Clone(book.Roots)
	slices.Reverse(stack)
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		i, exists := indices[id]
		if !exists || seen[id] {
			continue
		}
		seen[id] = true
		note := book.Notes[i]
		title := note.Title
		if title == "" {
			title = "未命名笔记"
		}
		fmt.Fprintf(&text, "<a id=\"note-%d\"></a>\n\n## %s\n\n", i+1, title)
		if note.Excerpt != "" && note.Body != note.Excerpt {
			fmt.Fprintln(&text, note.Excerpt)
			fmt.Fprintln(&text)
		}
		addImage(note.Clip)
		useBlocks := note.Body == ""
		if imageLink != nil {
			useBlocks = note.BlocksCoverBody(note.Body)
		}
		if !useBlocks && note.Body != "" {
			fmt.Fprintln(&text, note.Body)
			fmt.Fprintln(&text)
		}
		for _, b := range note.Blocks {
			if useBlocks && strings.TrimSpace(b.Text) != "" {
				fmt.Fprintln(&text, b.Text)
				fmt.Fprintln(&text)
			}
			addImage(b.Image)
		}
		if len(note.Children) > 0 {
			for _, child := range note.Children {
				if j, ok := indices[child]; ok {
					label := book.Notes[j].Title
					if label == "" {
						label = "未命名笔记"
					}
					label = strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ").Replace(label)
					fmt.Fprintf(&text, "- [%s](#note-%d)\n", label, j+1)
				}
			}
			fmt.Fprintln(&text)
		}
		for _, v := range slices.Backward(note.Children) {
			stack = append(stack, v)
		}
	}
	return []byte(text.String())
}

func SanitizeName(title string) string {
	replacer := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_")
	name := strings.TrimSpace(replacer.Replace(title))
	if strings.Trim(name, "._ ") == "" {
		return "Folio"
	}
	return name
}

func (s *Store) ExportMarkdownZIP(bookID string, out io.Writer) error {
	_, err := s.ExportMarkdownZIPWithStats(bookID, out)
	return err
}

func (s *Store) ExportMarkdownZIPWithStats(bookID string, out io.Writer) (int, error) {
	_, missing, err := s.ExportMarkdownZIPWithImageStats(bookID, out)
	return missing, err
}

func (s *Store) ExportMarkdownZIPWithImageStats(bookID string, out io.Writer) (exportedImages, missingImages int, err error) {
	s.layoutMu.RLock()
	defer s.layoutMu.RUnlock()

	var pinnedMedia []string
	defer func() {
		for _, name := range pinnedMedia {
			s.releaseInFlightMedia(name)
		}
	}()

	s.mu.Lock()
	book, found, err := s.readBookShard(bookID)
	if err != nil {
		s.mu.Unlock()
		return 0, 0, err
	}
	if !found {
		s.mu.Unlock()
		return 0, 0, errors.New("找不到此笔记本")
	}
	for name := range referencedMedia([]Book{book}) {
		s.addInFlightMedia(name)
		pinnedMedia = append(pinnedMedia, name)
	}
	s.mu.Unlock()

	archive := zip.NewWriter(out)
	exported, missing, err := s.writeMarkdownZIP(archive, book)
	return exported, missing, errors.Join(err, archive.Close())
}

func (s *Store) writeMarkdownZIP(archive *zip.Writer, book Book) (int, int, error) {
	images := make(map[string]bool)
	markdown := book.markdown(func(ref string) string {
		images[ref] = true
		return "images/" + ref
	})
	base := SanitizeName(book.Title)
	page, err := archive.Create(base + "/" + base + ".md")
	if err != nil {
		return 0, 0, err
	}
	if _, err := page.Write(markdown); err != nil {
		return 0, 0, err
	}
	var names []string
	for name := range images {
		names = append(names, name)
	}
	slices.Sort(names)
	exported := 0
	missing := 0
	for _, name := range names {
		path := s.MediaPath(name)
		if path == "" {
			missing++
			continue
		}
		file, err := os.Open(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				missing++
				continue
			}
			return exported, missing, fmt.Errorf("无法读取导出图片 %s：%w", name, err)
		}
		entry, err := archive.CreateHeader(&zip.FileHeader{Name: base + "/images/" + name, Method: zip.Store})
		if err == nil {
			_, err = io.Copy(entry, file)
		}
		if err := errors.Join(err, file.Close()); err != nil {
			return exported, missing, err
		}
		exported++
	}
	return exported, missing, nil
}
