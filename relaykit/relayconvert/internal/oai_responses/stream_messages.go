package oairesponses

import "strings"

// Reference the text already retained for token estimation. Adjacent deltas
// share one range, even for a long response delivered a character at a time.
type messageProgress struct {
	byID    map[string]*sentMessage
	byIndex map[int]*sentMessage
}

type textRange struct{ start, end int }

type sentMessage struct {
	id     string
	ranges []textRange
}

func (p *messageProgress) find(id string, index *int) *sentMessage {
	if current := p.byID[id]; current != nil {
		return current
	}
	if index != nil {
		current := p.byIndex[*index]
		if current != nil && (id == "" || current.id == "" || current.id == id) {
			return current
		}
	}
	return nil
}

func (p *messageProgress) record(id string, index *int, start, size int) {
	current := p.find(id, index)
	if current == nil {
		current = &sentMessage{}
	}
	if id != "" && current.id == "" {
		if p.byID == nil {
			p.byID = make(map[string]*sentMessage)
		}
		current.id = id
		p.byID[id] = current
	}
	if index != nil {
		if p.byIndex == nil {
			p.byIndex = make(map[int]*sentMessage)
		}
		p.byIndex[*index] = current
	}
	if last := len(current.ranges) - 1; last >= 0 && current.ranges[last].end == start {
		current.ranges[last].end += size
		return
	}
	current.ranges = append(current.ranges, textRange{start, start + size})
}

func (m *sentMessage) suffix(delivered, snapshot string) string {
	if m == nil {
		return snapshot
	}
	for _, span := range m.ranges {
		rest, matches := strings.CutPrefix(snapshot, delivered[span.start:span.end])
		if !matches {
			return ""
		}
		snapshot = rest
	}
	return snapshot
}
