package output

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Printable returns s as it is, or quoted with escapes when it holds something
// that does not print, such as a control character. A path and a value from a
// file go through it, so that they cannot hide or forge a line on the screen.
func Printable(s string) string {
	return quoteIf(s, func(r rune) bool { return !strconv.IsPrint(r) })
}

// Value is Printable for a value that a script may read. It quotes only for a
// control character, so a wide space or a joined emoji stays as it is.
func Value(s string) string { return quoteIf(s, unicode.IsControl) }

// quoteIf returns s quoted when special holds for one of its characters, or when
// it is not valid text.
func quoteIf(s string, special func(rune) bool) string {
	if !utf8.ValidString(s) || strings.ContainsFunc(s, special) {
		return strconv.Quote(s)
	}
	return s
}

// control matches a control character other than a line break and a tab.
var control = regexp.MustCompile(`[^\P{Cc}\n\t]`)

// EscapeControl returns s with each control character as an escape, such as \x1b.
// Line breaks and tabs stay. A line break of Windows, \r\n, becomes \n.
func EscapeControl(s string) string {
	return control.ReplaceAllStringFunc(strings.ReplaceAll(s, "\r\n", "\n"), func(c string) string {
		return strings.Trim(strconv.Quote(c), `"`)
	})
}

// Line is EscapeControl for a text that has to stay on one line and in one column,
// such as a table cell. A line break and a tab become escapes too.
func Line(s string) string {
	return strings.NewReplacer("\n", `\n`, "\t", `\t`).Replace(EscapeControl(s))
}

// Screen returns a writer to w for text that a person reads. It goes through
// EscapeControl, so a control character cannot act on the terminal, wherever it
// comes from.
func Screen(w io.Writer) io.Writer { return &filter{w, EscapeControl} }

// EscapeJSON returns JSON with each control character in its texts as an escape,
// such as \u009b. Go's encoder writes escapes only up to \u001f, and JSON from
// elsewhere can hold the others as they are.
func EscapeJSON(s string) string {
	return control.ReplaceAllStringFunc(s, func(c string) string { return fmt.Sprintf(`\u%04x`, []rune(c)[0]) })
}

// jsonScreen is Screen for JSON.
func jsonScreen(w io.Writer) io.Writer { return &filter{w, EscapeJSON} }

// filter writes to w what change makes of each text.
type filter struct {
	w      io.Writer
	change func(string) string
}

func (f *filter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(f.w, f.change(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
