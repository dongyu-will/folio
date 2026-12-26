package mathfmt

import (
	"cmp"
	"embed"
	"io/fs"
	"path"
	"slices"
	"strings"
)

//go:embed figra_abi.wasm
var wasmBytes []byte

//go:embed fonts/*.ttf
var fontsFS embed.FS

// FontAsset holds an embedded KaTeX TrueType font and its unique family key.
type FontAsset struct {
	Family string
	Data   []byte
}

var (
	embeddedFonts []FontAsset
	knownFamilies map[string]bool
)

func init() {
	entries, err := fs.ReadDir(fontsFS, "fonts")
	if err != nil {
		return
	}
	knownFamilies = make(map[string]bool, len(entries))
	embeddedFonts = make([]FontAsset, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".ttf") {
			continue
		}
		data, readErr := fs.ReadFile(fontsFS, path.Join("fonts", entry.Name()))
		if readErr != nil {
			continue
		}
		family := strings.TrimSuffix(entry.Name(), ".ttf")
		knownFamilies[family] = true
		embeddedFonts = append(embeddedFonts, FontAsset{
			Family: family,
			Data:   data,
		})
	}
	slices.SortFunc(embeddedFonts, func(a, b FontAsset) int {
		return cmp.Compare(a.Family, b.Family)
	})
}

// Fonts returns the embedded KaTeX TTF font assets keyed by unique family name.
func Fonts() []FontAsset {
	return embeddedFonts
}

// MapRatexFont resolves a RaTeX font identifier (e.g. "Math-Italic", "Size2-Regular")
// to the registered KaTeX font family name (e.g. "KaTeX_Math-Italic").
// Returns "" for CJK/Emoji fallback identifiers so the host can use system fonts.
func MapRatexFont(name string) string {
	switch name {
	case "", "CJK-Regular", "CJK-Fallback", "Emoji-Fallback":
		return ""
	}
	if knownFamilies[name] {
		return name
	}
	prefixed := "KaTeX_" + name
	if knownFamilies[prefixed] {
		return prefixed
	}
	return "KaTeX_Main-Regular"
}
