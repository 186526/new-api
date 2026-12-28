package request

import (
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

type fileLineNumbers struct {
	count int
	gap   bool
}

func (numbers *fileLineNumbers) add(number int) {
	numbers.count++
	if number != numbers.count {
		numbers.gap = true
	}
}

func localFileLine(node *html.Node) int {
	for _, key := range []string{"data-line-number", "data-line", "id", "href"} {
		marker := strings.TrimPrefix(localAttrValue(node, key), "#")
		if marker == "" {
			continue
		}
		if key == "id" || key == "href" {
			switch {
			case strings.HasPrefix(marker, "LC"):
				marker = marker[2:]
			case strings.HasPrefix(marker, "L") || strings.HasPrefix(marker, "n"):
				marker = marker[1:]
			case strings.HasPrefix(marker, "line-"):
				marker = marker[5:]
			default:
				continue
			}
		}
		if number, err := strconv.Atoi(marker); err == nil && number > 0 {
			return number
		}
	}
	return 0
}

func localFilePrefix(node *html.Node) int {
	if (node.Data == "div" && !localLineNumberNamed(node)) || localCodeLineWrapper(node) || localCodeLineElement(node) {
		return 0
	}
	number := localFileLine(node)
	if number == 0 && !localLineNumberNamed(node) {
		return 0
	}
	value, err := strconv.Atoi(strings.TrimSpace(localTextContent(node)))
	if err == nil && value > 0 && (number == 0 || number == value) {
		return value
	}
	return 0
}

func (scan *fileViewScan) readArea(node *html.Node) bool {
	var text strings.Builder
	switch node.Data {
	case "table":
		if !scan.writeTable(&text, node) {
			return false
		}
	case "pre", "code":
		if node.Data == "pre" && scan.readGutter(node) {
			return true
		}
		scan.appendCode(&text, node)
	case "div", "ol":
		if !scan.writeRows(&text, node) {
			if !localFilePreformatted(node) {
				return false
			}
			scan.appendCode(&text, node)
		}
	default:
		return false
	}
	if scan.block != nil {
		scan.rejected = true
	}
	scan.block = node
	scan.text = text.String()
	return true
}

func localFilePreformatted(node *html.Node) bool {
	style := strings.ReplaceAll(strings.ToLower(localAttrValue(node, "style")), " ", "")
	if strings.Contains(style, "white-space:pre") {
		return true
	}
	for _, class := range strings.Fields(localAttrValue(node, "class")) {
		if class == "whitespace-pre" || class == "whitespace-pre-wrap" {
			return true
		}
	}
	tokens := 0
	multiline := false
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			if child.Data != "span" {
				return false
			}
			tokens++
		}
		if child.Type == html.TextNode && strings.Contains(child.Data, "\n") {
			multiline = true
		}
	}
	return tokens >= 2 && multiline
}

// A viewer may write both columns as separate pre elements inside one row.
func (scan *fileViewScan) readGutter(node *html.Node) bool {
	numbers := fileLineNumbers{}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode {
			for token := range strings.FieldsSeq(child.Data) {
				number, err := strconv.Atoi(token)
				if err != nil || number < 1 {
					return false
				}
				numbers.add(number)
			}
			continue
		}
		if child.Type != html.ElementNode {
			return false
		}
		number := localFilePrefix(child)
		if number == 0 {
			return false
		}
		numbers.add(number)
	}
	if numbers.count == 0 || !localSiblingIsCodeSample(node) && !localNearCodeSample(node.Parent) {
		return false
	}
	if (numbers.count < 2 || numbers.gap) && !localLineNumberNamed(node.Parent) && !localLineNumberNamed(node) {
		return false
	}
	scan.numbers = numbers
	return true
}

func (scan *fileViewScan) writeTable(text *strings.Builder, node *html.Node) bool {
	var numbers fileLineNumbers
	var hasCode, marked bool
	for row := range node.Descendants() {
		if row.Type != html.ElementNode || row.Data != "tr" {
			continue
		}
		var cells []*html.Node
		for child := row.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode {
				cells = append(cells, child)
			}
		}
		if len(cells) != 2 || localHoldsElement(cells[0], "pre") {
			return false
		}
		if link := findFirstLocalNode(cells[1], "a"); link != nil && localFileListingLink(link) && localNodeText(cells[1]) == localNodeText(link) {
			return false
		}
		number, err := strconv.Atoi(localNodeText(cells[0]))
		if err != nil {
			number = localFileLine(cells[0])
		}
		if number <= 0 {
			return false
		}
		if numbers.count > 0 {
			text.WriteByte('\n')
		}
		numbers.add(number)
		marked = marked || localFileLine(cells[0]) > 0 || localLineNumberNamed(cells[0]) ||
			localAttrValue(cells[0], "id") == strconv.Itoa(number) || localHoldsCodeSample(cells[1])
		hasCode = hasCode || marked || localHoldsLetter(cells[1])
		scan.appendCode(text, cells[1])
	}
	// A numbered list of names is also a two-column table. Only marked
	// lines can identify a file without independent file metadata.
	if !hasCode || !marked && scan.name == "" && !scan.raw && localCodeLanguage(node) == "" {
		return false
	}
	scan.numbers = numbers
	return true
}

func (scan *fileViewScan) writeRows(text *strings.Builder, node *html.Node) bool {
	var rows []*html.Node
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.TextNode && strings.TrimSpace(child.Data) == "" {
			continue
		}
		if child.Type != html.ElementNode || child.Data == "a" {
			return false
		}
		if !localCodeLineElement(child) && !localCodeLineWrapper(child) && localFileLine(child) == 0 {
			return false
		}
		rows = append(rows, child)
	}
	if len(rows) == 0 {
		return false
	}
	for index, row := range rows {
		if index > 0 {
			text.WriteByte('\n')
		}
		// The row and its visible gutter can both carry the same line number.
		before := scan.numbers.count
		scan.appendCode(text, row)
		if number := localFileLine(row); number > 0 && before == scan.numbers.count {
			scan.numbers.add(number)
		}
	}
	if node.LastChild.Type == html.TextNode && strings.HasSuffix(node.LastChild.Data, "\n") {
		text.WriteByte('\n')
	}
	return true
}

// Tokens are inline, even when each identifier links to a different document.
// Gutter coordinates and editor inlay hints are not part of the file.
func (scan *fileViewScan) appendCode(text *strings.Builder, node *html.Node) {
	if node.Type == html.TextNode {
		text.WriteString(node.Data)
		return
	}
	if node.Type != html.ElementNode || localNodeHidden(node) || droppedElements[node.Data] {
		return
	}
	if localFilePartial(node) {
		scan.incomplete = true
	}
	if node.Data == "br" {
		text.WriteByte('\n')
		return
	}
	if localFileDiff(node) || node.Data == "ins" || node.Data == "del" {
		scan.rejected = true
		return
	}
	for _, class := range strings.Fields(strings.ToLower(localAttrValue(node, "class"))) {
		if class == "inlayhint" || class == "inlay-hint" || class == "line-numbers-rows" {
			return
		}
	}
	if (node.Data == "pre" || node.Data == "code") && scan.writeRows(text, node) {
		return
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		// An empty last line gets its own number followed by the container's newline.
		if child == node.LastChild && child.Type == html.TextNode && child.Data == "\n" && child.PrevSibling != nil && localFilePrefix(child.PrevSibling) > 0 {
			break
		}
		// A line wrapper can itself hold a numeric literal. Only a child
		// of the wrapper can be its gutter.
		if child.Type == html.ElementNode {
			if number := localFilePrefix(child); number > 0 && !localNodeHidden(child) {
				scan.numbers.add(number)
				continue
			}
		}
		scan.appendCode(text, child)
	}
}
