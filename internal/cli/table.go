package cli

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/mattn/go-runewidth"
)

// textTable aligns tab-separated lines by display width: table names are
// often CJK (two columns per character) and cells may carry color codes
// (none), both of which text/tabwriter counts wrong.
type textTable struct {
	w      io.Writer
	indent string
	buf    bytes.Buffer
}

func newTable() *textTable { return &textTable{w: os.Stdout} }

func (t *textTable) Write(p []byte) (int, error) { return t.buf.Write(p) }

// Flush prints the buffered lines. Lines without a tab are printed as they
// are and do not take part in the alignment.
func (t *textTable) Flush() error {
	var rows [][]string
	var widths []int
	for _, line := range strings.Split(strings.TrimSuffix(t.buf.String(), "\n"), "\n") {
		cells := strings.Split(line, "\t")
		rows = append(rows, cells)
		if len(cells) == 1 {
			continue
		}
		for i, c := range cells {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], displayWidth(c))
		}
	}
	t.buf.Reset()
	var b strings.Builder
	for _, cells := range rows {
		line := t.indent
		for i, c := range cells {
			if len(cells) == 1 || i == len(cells)-1 {
				line += c
				break
			}
			line += c + strings.Repeat(" ", widths[i]-displayWidth(c)+2)
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	_, err := io.WriteString(t.w, b.String())
	return err
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// width fixes ambiguous-width characters (─ ● ×) at one column whatever
// the locale: they come from runq's own drawings.
var width = &runewidth.Condition{EastAsianWidth: false, StrictEmojiNeutral: true}

func displayWidth(s string) int { return width.StringWidth(ansiRe.ReplaceAllString(s, "")) }

func padRight(s string, w int) string {
	return s + strings.Repeat(" ", max(w-displayWidth(s), 0))
}

// dropEmpty removes the columns (after the header row) that hold nothing in
// any row: a table shows what it has.
func dropEmpty(rows [][]string) [][]string {
	if len(rows) < 2 {
		return rows
	}
	keep := make([]bool, len(rows[0]))
	for _, r := range rows[1:] {
		for i, c := range r {
			keep[i] = keep[i] || (c != "" && c != "-")
		}
	}
	out := make([][]string, len(rows))
	for n, r := range rows {
		for i, c := range r {
			if keep[i] {
				if c == "" {
					c = "-"
				}
				out[n] = append(out[n], c)
			}
		}
	}
	return out
}

// printRows prints a header and rows as an aligned table, indented, without
// the columns that are empty throughout.
func printRows(w io.Writer, indent string, rows [][]string) error {
	t := &textTable{w: w, indent: indent}
	for _, r := range dropEmpty(rows) {
		io.WriteString(t, strings.Join(r, "\t")+"\n")
	}
	return t.Flush()
}

// columnWidths is how wide each column is as printRows lays it out (0: it is
// empty throughout, so it is dropped).
func columnWidths(rows [][]string) []int {
	out := make([]int, len(rows[0]))
	for i, head := range rows[0] {
		for _, r := range rows[1:] {
			if r[i] != "" {
				out[i] = max(out[i], displayWidth(head), displayWidth(r[i]))
			}
		}
	}
	return out
}

// fitRows makes the rows (header first) fit maxWidth as printRows lays them
// out: the columns in drop go, in turn, while shortening the ones in shrink
// to their least width (by column) would not do; then those get what is left,
// in turn.
func fitRows(rows [][]string, maxWidth int, drop []int, shrink []int, least map[int]int) {
	clear := func(col int) {
		for _, r := range rows[1:] {
			r[col] = ""
		}
	}
	spare := func() int {
		left := maxWidth + 2
		for i, w := range columnWidths(rows) {
			if m, ok := least[i]; ok {
				w = min(w, m)
			}
			if w > 0 {
				left -= w + 2
			}
		}
		return left
	}
	for _, col := range drop {
		if spare() >= 0 {
			break
		}
		clear(col)
	}
	left := max(spare(), 0)
	widths := columnWidths(rows)
	for _, col := range shrink {
		limit := min(widths[col], least[col]+left)
		left -= max(limit-least[col], 0)
		for _, r := range rows[1:] {
			if displayWidth(r[col]) > limit {
				r[col] = shorten(r[col], limit)
			}
		}
	}
}

var seqRe = regexp.MustCompile(` #\d+$`)

// shorten cuts s to limit columns; a flow run's number ("lang #3") stays.
func shorten(s string, limit int) string {
	seq := seqRe.FindString(s)
	return width.Truncate(strings.TrimSuffix(s, seq), limit-displayWidth(seq), "…") + seq
}
