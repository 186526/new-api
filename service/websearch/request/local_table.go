package request

import (
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// localIsLayoutTable reports whether a table lays the page out rather than
// holding data.
//
// A grid balances its columns, so no single cell of a row holds most of the
// row's text. news.ycombinator.com nests a three-column table per story whose
// cells are a rank digit, an empty vote arrow and the title: judging by column
// count alone made every story a `| --- |` row. A table nesting another table is
// a layout wrapper too, since the outer one exists to place the inner one.
func localIsLayoutTable(node *html.Node) bool {
	// A grid past localMaxTableGridCells is walked as blocks whatever its cells
	// hold. The writer pays one cell per column of every row, so expanding such a
	// table is the page choosing the allocation rather than the table's own shape.
	if localTableExceedsGrid(node) {
		return true
	}
	// A sample's gutter is the sample's own layout: the code sits in one cell and
	// its line numbers in the cell beside, so the table places the code rather
	// than spreading data across columns. A grid would put the numbers in a
	// column of their own, which is what a Pygments sample with a heading row
	// answered before this check.
	if localHoldsCodeGutter(node) {
		return true
	}
	// A heading row marks a real grid whatever its cells hold. The nested-table
	// case cannot be read from the rows collected below, so it is asked of the
	// subtree: a data table never holds a table of its own.
	if localHoldsElement(node, "th") {
		return false
	}
	rows := localTableTextRows(node)
	if len(rows) == 0 {
		return true
	}
	width := 0
	for _, row := range rows {
		columns := 0
		for _, cell := range row {
			columns += cell.Colspan
		}
		if columns > width {
			width = columns
		}
	}
	// One column is never a grid: the table exists to stack blocks, which is how
	// news.ycombinator.com wraps its whole page.
	if width <= 1 {
		return true
	}
	for _, row := range rows {
		if localRowIsLayout(row) {
			return true
		}
	}
	return false
}

// localMaxTableGridCells bounds how many cells the table writer may expand.
//
// The grid is one line per row, each line holding one entry per column of the
// widest row, so the writer's cost is rows x width and the page states both
// factors: a 2 MiB page of 4000 one-cell rows under one 4000-cell row measured
// 19.6 GiB on this branch and 12.2 GiB on master. A merged cell made it worse,
// because expanding a colspan widens the row and every row then pays the widest
// one. Real data tables are far below this: kernel.org's release list is 30 rows
// of five columns, and even a large listing stays in the thousands.
const localMaxTableGridCells = 1 << 18

// localTableExceedsGrid reports whether expanding a table would ask for more than
// localMaxTableGridCells entries. It counts the rows and the widest row's columns
// before the writer allocates anything, so the decision costs no grid.
func localTableExceedsGrid(node *html.Node) bool {
	rows, columns := 0, 0
	var walk func(*html.Node) bool
	walk = func(current *html.Node) bool {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			switch child.Data {
			case "tr":
				rows++
				width := 0
				for cell := child.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type == html.ElementNode && (cell.Data == "td" || cell.Data == "th") {
						width += localTableSpan(cell, "colspan")
					}
				}
				if width > columns {
					columns = width
				}
				if rows*columns > localMaxTableGridCells {
					return true
				}
			case "thead", "tbody", "tfoot":
				if walk(child) {
					return true
				}
			}
		}
		return false
	}
	return walk(node)
}

// localRowIsLayout reports a row whose text sits in one cell while the rest stay
// near-empty, which is a column of the page rather than one line of a grid.
//
// Two cells that both hold text are a label and a value, which is what a
// two-column data table without a heading row looks like: a version and a date,
// a flag and its meaning. Those are data however much longer one side is, so the
// ratio test needs an empty cell beside the long one before it may read a row as
// a column of the layout.
func localRowIsLayout(row []localTableCell) bool {
	columns := 0
	for _, cell := range row {
		columns += cell.Colspan
	}
	if columns <= 1 {
		return false
	}
	total, largest, nonEmpty, empty := 0, 0, 0, 0
	for _, cell := range row {
		size := localRuneLength(cell.Text)
		total += size
		if size > largest {
			largest = size
		}
		if size > 0 {
			nonEmpty++
		} else {
			empty++
		}
	}
	if nonEmpty <= 1 {
		return true
	}
	return empty > 0 && largest*10 >= total*8
}

// localTableCell is one cell of a data table: its content already rendered as
// markdown, and how many columns and rows it covers.
type localTableCell struct {
	Text    string
	Colspan int
	Rowspan int
}

// writeLocalTable renders a table as markdown rows. www.kernel.org puts its
// whole release list inside one, and the default branch joined every cell into a
// single line, which lost both the columns and the row boundaries.
func writeLocalTable(out *strings.Builder, node *html.Node, base *url.URL) {
	writeLocalTableRows(out, localTableRows(node, base))
}

// writeLocalTableRows renders rows already collected, which the appendix path
// needs because it keeps a bounded prefix of them.
func writeLocalTableRows(out *strings.Builder, rows [][]localTableCell) {
	grid := localTableGrid(rows)
	if len(grid) == 0 {
		return
	}
	width := 0
	for _, row := range grid {
		if len(row) > width {
			width = len(row)
		}
	}
	for index, row := range grid {
		out.WriteString("|")
		for column := 0; column < width; column++ {
			cell := ""
			if column < len(row) {
				cell = row[column]
			}
			out.WriteString(" " + cell + " |")
		}
		out.WriteString("\n")
		// The separator after the first row is what makes a reader treat the
		// block as a table rather than as a paragraph of pipes.
		if index == 0 {
			out.WriteString("|")
			for column := 0; column < width; column++ {
				out.WriteString(" --- |")
			}
			out.WriteString("\n")
		}
	}
}

// localTableGrid places every cell of a table at the column it covers. Markdown
// has no merged cells, so a cell spanning columns is written once and padded
// with the empty cells it covers, and the rows a rowspan covers below its own
// leave those columns empty. Without this a spanned header row held fewer cells
// than its data rows, and every value under it sat one column to the left.
func localTableGrid(rows [][]localTableCell) [][]string {
	grid := make([][]string, 0, len(rows))
	// covered counts, per column, the rows after this one that a cell started
	// above still covers.
	var covered []int
	for _, row := range rows {
		line := make([]string, 0, len(row)+len(covered))
		column := 0
		// skipCovered writes the empty cells a rowspan from an earlier row holds.
		skipCovered := func() {
			for column < len(covered) && covered[column] > 0 {
				line = append(line, "")
				column++
			}
		}
		for _, cell := range row {
			skipCovered()
			line = append(line, cell.Text)
			// The columns this cell covers are its own text plus the empty cells
			// the merge stands for.
			for span := 1; span < cell.Colspan; span++ {
				line = append(line, "")
			}
			if cell.Rowspan > 1 {
				if end := column + cell.Colspan; end > len(covered) {
					covered = append(covered, make([]int, end-len(covered))...)
				}
				for offset := 0; offset < cell.Colspan; offset++ {
					covered[column+offset] = cell.Rowspan
				}
			}
			column += cell.Colspan
		}
		skipCovered()
		for index := range covered {
			if covered[index] > 0 {
				covered[index]--
			}
		}
		grid = append(grid, line)
	}
	return grid
}

// localTableTextRows collects a table's rows for the layout decision, reading
// each cell as text instead of rendering it.
//
// The decision only asks how the text is spread across the columns, so a cell
// that holds a table contributes that table's words and nothing more. Rendering
// the cell as markdown made the decision walk the inner table's rows, which asked
// the decision again one level down: a page nesting N tables cost 2^N. A cell
// holding a table is therefore read as text here, and localTableRows renders it
// once when the writer runs.
func localTableTextRows(node *html.Node) [][]localTableCell {
	var rows [][]localTableCell
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			switch child.Data {
			case "tr":
				var cells []localTableCell
				for cell := child.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.Type != html.ElementNode || (cell.Data != "td" && cell.Data != "th") {
						continue
					}
					// A cell holding a sample's line numbers says nothing about how
					// the text is spread, so it is not a column of the grid.
					text := ""
					if !localLineNumberCell(cell) {
						text = localNodeText(cell)
					}
					cells = append(cells, localTableCell{
						Text:    text,
						Colspan: localTableSpan(cell, "colspan"),
						Rowspan: localTableSpan(cell, "rowspan"),
					})
				}
				rows = append(rows, cells)
			case "thead", "tbody", "tfoot":
				walk(child)
			}
		}
	}
	walk(node)
	return rows
}

// localTableRows collects the cells of each row in document order, descending
// through the grouping elements a table may wrap its rows in.
func localTableRows(node *html.Node, base *url.URL) [][]localTableCell {
	var rows [][]localTableCell
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type != html.ElementNode {
				continue
			}
			switch child.Data {
			case "tr":
				rows = append(rows, localTableCells(child, base))
			case "thead", "tbody", "tfoot":
				walk(child)
			}
		}
	}
	walk(node)
	return rows
}

// localTableCells renders each cell of a row as one line of markdown. The cell
// is rendered as markdown rather than read as text, because a cell holding a
// version link or a file name in code is the case a data table exists for, and
// reading the subtree as text dropped both.
func localTableCells(row *html.Node, base *url.URL) []localTableCell {
	var cells []localTableCell
	for child := row.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode || (child.Data != "td" && child.Data != "th") {
			continue
		}
		cells = append(cells, localTableCell{
			Text:    localTableCellText(child, base),
			Colspan: localTableSpan(child, "colspan"),
			Rowspan: localTableSpan(child, "rowspan"),
		})
	}
	return cells
}

// localTableCellText writes one cell as the single line a grid cell is. The
// escapes keep the cell's pipes from ending it early.
func localTableCellText(cell *html.Node, base *url.URL) string {
	var rendered strings.Builder
	writeLocalChildren(&rendered, cell, base, "")
	return strings.ReplaceAll(collapseLocalSpace(rendered.String()), "|", "\\|")
}

// localMaxTableCellSpan bounds a merged cell. The page states its own colspan and
// rowspan and the grid allocates one entry per covered column, so an unbounded
// value is an allocation the page chooses: colspan="2000000" asked for 377 MiB
// and colspan=MaxInt64 failed the make outright. Markdown has no merged cells, so
// the padding a merge wider than this writes is a row of pipes nobody reads.
const localMaxTableCellSpan = 32

// localTableSpan reads a cell's colspan or rowspan. A value the page wrote as
// something other than a positive count spans one cell, which is what a browser
// does with it. A span past localMaxTableCellSpan is clamped: the grid allocates
// one entry per covered column, so the page would otherwise choose its size.
func localTableSpan(cell *html.Node, key string) int {
	span, err := strconv.Atoi(strings.TrimSpace(localAttrValue(cell, key)))
	if err != nil || span < 1 {
		return 1
	}
	if span > localMaxTableCellSpan {
		return localMaxTableCellSpan
	}
	return span
}
