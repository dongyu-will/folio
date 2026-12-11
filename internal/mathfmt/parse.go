package mathfmt

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type BlockKind uint8

const (
	BlockParagraph BlockKind = iota
	BlockDisplayMath
	BlockFigra
)

type InlineKind uint8

const (
	InlineText InlineKind = iota
	InlineCode
	InlineMath
)

type InlineRun struct {
	Kind  InlineKind
	Text  string
	Latex string
	Start int
	End   int
}

type Block struct {
	Kind    BlockKind
	Inlines []InlineRun
	Latex   string
	Source  string
	Start   int
	End     int
}

// HasMathOrFigra performs a fast pre-check before running the block/inline parser.
func HasMathOrFigra(text string) bool {
	return strings.ContainsAny(text, "$`~")
}

// ContainsActiveMathOrFigra reports whether text parses into at least one
// display math block, Figra diagram block, or inline math run.
func ContainsActiveMathOrFigra(text string) bool {
	if !HasMathOrFigra(text) {
		return false
	}
	for _, blk := range ParseBlocks(text) {
		switch blk.Kind {
		case BlockDisplayMath, BlockFigra:
			return true
		case BlockParagraph:
			for _, run := range blk.Inlines {
				if run.Kind == InlineMath {
					return true
				}
			}
		}
	}
	return false
}

// EstimateFigraSize parses explicit `size W H` / `size WxH` directives from
// Figra DSL without invoking WASM, honoring last-directive-wins semantics and
// falling back to Figra's default 560x360 viewport.
func EstimateFigraSize(dsl string) (float64, float64) {
	const defaultW, defaultH = 560.0, 360.0
	w, h := defaultW, defaultH
	validSize := func(pw, ph float64) bool {
		return pw >= 40 && pw <= 4096 && ph >= 40 && ph <= 4096
	}
	for line := range strings.SplitSeq(strings.ReplaceAll(dsl, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 || fields[0] != "size" {
			continue
		}
		if len(fields) >= 3 {
			pw, errW := strconv.ParseFloat(fields[1], 64)
			ph, errH := strconv.ParseFloat(fields[2], 64)
			if errW == nil && errH == nil && validSize(pw, ph) {
				w, h = pw, ph
				continue
			}
		}
		dims := strings.ReplaceAll(fields[1], "X", "x")
		if left, right, ok := strings.Cut(dims, "x"); ok {
			pw, errW := strconv.ParseFloat(left, 64)
			ph, errH := strconv.ParseFloat(right, 64)
			if errW == nil && errH == nil && validSize(pw, ph) {
				w, h = pw, ph
			}
		}
	}
	return w, h
}

// EstimateMathSize returns a fast O(len(latex)) approximation of a LaTeX
// formula's width and height in DIPs so off-screen layout avoids WASM calls.
func EstimateMathSize(latex string, displayMode bool, fontSize float32) (width, height float32) {
	if fontSize <= 0 {
		fontSize = 14
	}
	eff := fontSize
	if displayMode {
		eff = fontSize * 1.12
	}

	fracDepth := 0
	maxFracDepth := 0
	braceStack := make([]bool, 0, 16) // tracks opening braces belonging to \frac arguments
	pendingFracArgs := 0
	lineBreaks := 1
	hasTallOp := false
	hasSqrt := false
	visibleUnits := 0

	for i := 0; i < len(latex); {
		ch := latex[i]
		if ch == '\\' && i+1 < len(latex) {
			if latex[i+1] == '\\' {
				lineBreaks++
				i += 2
				continue
			}
			j := i + 1
			for j < len(latex) && ((latex[j] >= 'a' && latex[j] <= 'z') || (latex[j] >= 'A' && latex[j] <= 'Z')) {
				j++
			}
			cmd := latex[i+1 : j]
			switch cmd {
			case "frac", "dfrac", "cfrac", "tfrac":
				fracDepth++
				if fracDepth > maxFracDepth {
					maxFracDepth = fracDepth
				}
				pendingFracArgs += 2
			case "sum", "prod", "int", "iint", "iiint", "oint", "lim", "limsup", "liminf", "bigcup", "bigcap":
				hasTallOp = true
				visibleUnits += 2
			case "sqrt":
				hasSqrt = true
				visibleUnits++
			case "left", "right":
				// delimiters add minimal advance
			default:
				visibleUnits += max(1, len(cmd)/4)
			}
			if j == i+1 {
				i += 2
				visibleUnits++
			} else {
				i = j
			}
			continue
		}
		switch ch {
		case '{':
			isFrac := pendingFracArgs > 0
			if isFrac {
				pendingFracArgs--
			}
			braceStack = append(braceStack, isFrac)
			i++
		case '}':
			if n := len(braceStack); n > 0 {
				if braceStack[n-1] && pendingFracArgs == 0 && fracDepth > 0 {
					fracDepth--
				}
				braceStack = braceStack[:n-1]
			}
			i++
		case '^', '_', ' ', '\t', '\n', '\r':
			i++
		default:
			_, size := utf8.DecodeRuneInString(latex[i:])
			if size <= 0 {
				size = 1
			}
			visibleUnits++
			i += size
		}
	}

	if visibleUnits < 1 {
		visibleUnits = 1
	}
	wScale := float32(0.54)
	if maxFracDepth > 0 {
		wScale = 0.42
	}
	width = max(eff*0.65, float32(visibleUnits)*eff*wScale)
	if displayMode {
		width += eff * 0.6
	}

	height = eff * 1.38
	if displayMode {
		height = eff * 1.55
	}
	if maxFracDepth > 0 {
		height += float32(maxFracDepth) * eff * 1.15
	}
	if hasTallOp && displayMode {
		height = max(height, eff*2.3)
	} else if hasSqrt {
		height = max(height, eff*1.6)
	}
	if lineBreaks > 1 {
		height += float32(lineBreaks-1) * eff * 1.35
	}
	return width, height
}

func parseFenceOpen(trimmed string) (marker byte, count int, info string, ok bool) {
	if len(trimmed) < 3 {
		return 0, 0, "", false
	}
	m := trimmed[0]
	if m != '`' && m != '~' {
		return 0, 0, "", false
	}
	c := 0
	for c < len(trimmed) && trimmed[c] == m {
		c++
	}
	if c < 3 {
		return 0, 0, "", false
	}
	rest := strings.TrimSpace(trimmed[c:])
	if m == '`' && strings.ContainsRune(rest, '`') {
		return 0, 0, "", false
	}
	return m, c, rest, true
}

func isFenceCloseFor(trimmed string, marker byte, minCount int) bool {
	if len(trimmed) < minCount || trimmed[0] != marker {
		return false
	}
	c := 0
	for c < len(trimmed) && trimmed[c] == marker {
		c++
	}
	if c < minCount {
		return false
	}
	return strings.TrimSpace(trimmed[c:]) == ""
}

func isEscapedAt(s string, idx int) bool {
	backslashes := 0
	for i := idx - 1; i >= 0 && s[i] == '\\'; i-- {
		backslashes++
	}
	return backslashes%2 == 1
}

func isDisplayCloseLine(trimmed string) (before string, ok bool) {
	if endPos := findUnescapedDoubleDollar(trimmed); endPos >= 0 && strings.TrimSpace(trimmed[endPos+2:]) == "" {
		return strings.TrimSpace(trimmed[:endPos]), true
	}
	return "", false
}

// ParseBlocks splits note text into paragraphs (with inline math/code runs),
// display math blocks ($$...$$), verbatim fenced code blocks, and fenced ```figra blocks.
func ParseBlocks(text string) []Block {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	lineStarts := make([]int, len(lines))
	lineEnds := make([]int, len(lines))
	pos := 0
	for idx, l := range lines {
		lineStarts[idx] = pos
		pos += len(l)
		lineEnds[idx] = pos
		pos++ // '\n'
	}

	// Single backward pass eliminates quadratic re-scanning across multiple
	// unclosed `$$` blocks in long notes.
	nextDisplayClose := make([]int, len(lines))
	lastClose := -1
	for idx := len(lines) - 1; idx >= 0; idx-- {
		nextDisplayClose[idx] = lastClose
		if _, ok := isDisplayCloseLine(strings.TrimSpace(lines[idx])); ok {
			lastClose = idx
		}
	}

	type fenceKey struct {
		marker byte
		count  int
	}
	unclosedFences := make(map[fenceKey]bool)

	var blocks []Block
	paraStart := -1
	paraEnd := -1

	flushPara := func() {
		if paraStart < 0 {
			return
		}
		startByte := lineStarts[paraStart]
		endByte := lineEnds[paraEnd]
		paraStart = -1
		paraEnd = -1
		joined := normalized[startByte:endByte]
		if strings.TrimSpace(joined) == "" {
			return
		}
		inlines := ParseInlines(joined)
		if len(inlines) > 0 {
			blocks = append(blocks, Block{
				Kind:    BlockParagraph,
				Inlines: inlines,
				Start:   startByte,
				End:     endByte,
			})
		}
	}

	i := 0
	for i < len(lines) {
		trimmed := strings.TrimSpace(lines[i])

		// 1. Fenced code block (``` or ~~~); ```figra compiles as diagram, other fences stay verbatim text.
		if marker, count, info, ok := parseFenceOpen(trimmed); ok {
			fk := fenceKey{marker: marker, count: count}
			closeIdx := -1
			if !unclosedFences[fk] {
				for j := i + 1; j < len(lines); j++ {
					if isFenceCloseFor(strings.TrimSpace(lines[j]), marker, count) {
						closeIdx = j
						break
					}
				}
				if closeIdx == -1 {
					unclosedFences[fk] = true
				}
			}
			if closeIdx != -1 {
				flushPara()
				startByte := lineStarts[i]
				endByte := lineEnds[closeIdx]
				if strings.EqualFold(info, "figra") {
					src := strings.Join(lines[i+1:closeIdx], "\n")
					blocks = append(blocks, Block{
						Kind:   BlockFigra,
						Source: src,
						Start:  startByte,
						End:    endByte,
					})
				} else {
					verbatim := normalized[startByte:endByte]
					blocks = append(blocks, Block{
						Kind:    BlockParagraph,
						Inlines: []InlineRun{{Kind: InlineText, Text: verbatim, Start: 0, End: len(verbatim)}},
						Start:   startByte,
						End:     endByte,
					})
				}
				i = closeIdx + 1
				continue
			}
			// Unclosed fence degrades cleanly to paragraph text.
		}

		// 2. Display math $$...$$ on a standalone line or multi-line block
		if strings.HasPrefix(trimmed, "$$") {
			rest := trimmed[2:]
			if end := findUnescapedDoubleDollar(rest); end >= 0 && strings.TrimSpace(rest[end+2:]) == "" {
				latex := strings.TrimSpace(rest[:end])
				if latex != "" {
					flushPara()
					blocks = append(blocks, Block{
						Kind:  BlockDisplayMath,
						Latex: latex,
						Start: lineStarts[i],
						End:   lineEnds[i],
					})
					i++
					continue
				}
			} else if strings.TrimSpace(rest) == "" || end < 0 {
				if closeIdx := nextDisplayClose[i]; closeIdx != -1 {
					var body []string
					if strings.TrimSpace(rest) != "" {
						body = append(body, rest)
					}
					for j := i + 1; j < closeIdx; j++ {
						body = append(body, lines[j])
					}
					if before, ok := isDisplayCloseLine(strings.TrimSpace(lines[closeIdx])); ok && before != "" {
						body = append(body, before)
					}
					latex := strings.TrimSpace(strings.Join(body, "\n"))
					if latex != "" {
						flushPara()
						blocks = append(blocks, Block{
							Kind:  BlockDisplayMath,
							Latex: latex,
							Start: lineStarts[i],
							End:   lineEnds[closeIdx],
						})
						i = closeIdx + 1
						continue
					}
				}
			}
		}

		if trimmed == "" {
			flushPara()
		} else {
			if paraStart < 0 {
				paraStart = i
			}
			paraEnd = i
		}
		i++
	}
	flushPara()
	return blocks
}

func findUnescapedDoubleDollar(s string) int {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '$' && s[i+1] == '$' && !isEscapedAt(s, i) {
			return i
		}
	}
	return -1
}

// ParseInlines splits paragraph text into plain text, inline code, and $...$ math runs
// in strictly linear O(n) time while avoiding false positives on currency.
func ParseInlines(text string) []InlineRun {
	if text == "" {
		return nil
	}
	lastDollar := strings.LastIndexByte(text, '$')

	var runs []InlineRun
	var plain strings.Builder
	plainStart := -1
	flushPlain := func(endByte int) {
		if plain.Len() == 0 {
			plainStart = -1
			return
		}
		start := plainStart
		if start < 0 {
			start = endByte
		}
		runs = append(runs, InlineRun{Kind: InlineText, Text: plain.String(), Start: start, End: endByte})
		plain.Reset()
		plainStart = -1
	}
	markPlain := func(pos int) {
		if plainStart < 0 {
			plainStart = pos
		}
	}

	i := 0
	n := len(text)
	for i < n {
		switch text[i] {
		case '\\':
			markPlain(i)
			if i+1 < n && text[i+1] == '$' {
				plain.WriteByte('$')
				i += 2
				continue
			}
			plain.WriteByte('\\')
			i++
		case '`':
			ticks := 1
			for i+ticks < n && text[i+ticks] == '`' {
				ticks++
			}
			delim := text[i : i+ticks]
			if endOffset := strings.Index(text[i+ticks:], delim); endOffset >= 0 {
				content := text[i+ticks : i+ticks+endOffset]
				if !strings.ContainsRune(content, '\n') {
					flushPlain(i)
					nextI := i + ticks + endOffset + ticks
					runs = append(runs, InlineRun{
						Kind:  InlineCode,
						Text:  content,
						Start: i,
						End:   nextI,
					})
					i = nextI
					continue
				}
			}
			markPlain(i)
			plain.WriteString(delim)
			i += ticks
		case '$':
			if i+1 < n && text[i+1] == '$' {
				if i+2 <= lastDollar {
					if endRel := findInlineDoubleDollarClose(text[i+2:]); endRel >= 0 {
						latex := strings.TrimSpace(text[i+2 : i+2+endRel])
						if latex != "" {
							flushPlain(i)
							nextI := i + 2 + endRel + 2
							runs = append(runs, InlineRun{
								Kind:  InlineMath,
								Latex: latex,
								Start: i,
								End:   nextI,
							})
							i = nextI
							continue
						}
					}
				}
				markPlain(i)
				plain.WriteString("$$")
				i += 2
				continue
			}
			if i < lastDollar {
				if endIdx, ok := findInlineMathClose(text, i); ok {
					flushPlain(i)
					runs = append(runs, InlineRun{
						Kind:  InlineMath,
						Latex: text[i+1 : endIdx],
						Start: i,
						End:   endIdx + 1,
					})
					i = endIdx + 1
					continue
				}
			}
			markPlain(i)
			plain.WriteByte('$')
			i++
		default:
			markPlain(i)
			next := i + 1
			for next < n && text[next] != '$' && text[next] != '`' && text[next] != '\\' {
				next++
			}
			plain.WriteString(text[i:next])
			i = next
		}
	}
	flushPlain(n)
	return runs
}

func isCJKOrFullwidthRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF) ||
		r == '‘' || r == '’' || r == '“' || r == '”' || r == '…' || r == '—'
}

func isASCIIInlineMathStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') || b == '\\' || b == '(' || b == '{'
}

func findInlineDoubleDollarClose(s string) int {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '\n' && i+1 < len(s) && s[i+1] == '\n' {
			return -1
		}
		if s[i] == '$' && s[i+1] == '$' && !isEscapedAt(s, i) {
			return i
		}
	}
	return -1
}

func isHorizontalSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func findInlineMathClose(s string, openIdx int) (int, bool) {
	n := len(s)
	if openIdx+1 >= n {
		return 0, false
	}
	next := s[openIdx+1]
	if isHorizontalSpace(next) || next == '$' {
		return 0, false
	}
	if next >= '0' && next <= '9' {
		k := openIdx + 1
		for k < n && ((s[k] >= '0' && s[k] <= '9') || s[k] == ',' || s[k] == '.') {
			k++
		}
		if k < n {
			if r, _ := utf8.DecodeRuneInString(s[k:]); isCJKOrFullwidthRune(r) {
				return 0, false
			}
		}
	}
	for j := openIdx + 1; j < n; j++ {
		if s[j] == '\n' && j+1 < n && s[j+1] == '\n' {
			return 0, false
		}
		if s[j] == '`' {
			// Inline code spans take precedence over single-$ math delimiters so
			// currency like "$100 and `$x$`" cannot pair with a '$' inside code.
			ticks := 1
			for j+ticks < n && s[j+ticks] == '`' {
				ticks++
			}
			delim := s[j : j+ticks]
			if endOff := strings.Index(s[j+ticks:], delim); endOff >= 0 && !strings.ContainsRune(s[j+ticks:j+ticks+endOff], '\n') {
				return 0, false
			}
			j += ticks - 1
			continue
		}
		if s[j] != '$' || isEscapedAt(s, j) {
			continue
		}
		// Unescaped '$' is never valid inside math mode; stop here rather than
		// scanning past subsequent currency or math openers.
		if j+1 < n && s[j+1] == '$' {
			return 0, false
		}
		if isHorizontalSpace(s[j-1]) {
			return 0, false
		}
		if prevR, _ := utf8.DecodeLastRuneInString(s[:j]); isCJKOrFullwidthRune(prevR) && j+1 < n && isASCIIInlineMathStart(s[j+1]) {
			return 0, false
		}
		if j+1 < n && s[j+1] >= '0' && s[j+1] <= '9' {
			return 0, false
		}
		return j, true
	}
	return 0, false
}
