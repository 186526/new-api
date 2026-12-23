// Package cachebreak reads and writes the prompt-cache breakpoints of a Claude
// request.
//
// Anthropic caches the prompt prefix up to every block that carries a
// cache_control marker, and it rejects a request that carries more than four
// markers with a 400. The package has three jobs: report which blocks already
// carry a marker (BreaksOf, Count), write a marker into a block a converter
// built (Stamp, StampText), and keep the marker list inside the budget while
// the client's own choices survive (Trim, Inject).
package cachebreak

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

const (
	// DefaultLimit is Anthropic's maximum number of cache_control
	// breakpoints; a fifth marker makes the upstream answer 400.
	DefaultLimit = 4

	// MaxInjected is the number of breakpoints Inject may add in one call.
	MaxInjected = 3

	// DefaultMinimumTokens is the smallest estimated prefix, in tokens, that
	// Inject still marks. Every current model caches at least 1024 tokens, so a
	// shorter prefix would pay a cache write that no later turn reads.
	DefaultMinimumTokens = 1024
)

// ephemeral is the cache_control body every breakpoint carries.
var ephemeral = []byte(`{"type":"ephemeral"}`)

// Break names one marked block: Path is "system[i]", "messages[i].content[j]"
// or "tools[i]".
type Break struct {
	Path string
}

// BreaksOf returns the path label of every block carrying a non-null
// cache_control, in request order: system blocks first, then message content
// blocks, then tool definitions. A label stays unique and stable for a request
// shape, so a caller can log or compare the two ends of a conversion.
func BreaksOf(request *dto.ClaudeRequest) []string {
	document := loadDocument(request)
	paths := make([]string, len(document.breaks))
	for index, found := range document.breaks {
		paths[index] = found.Path
	}
	return paths
}

// Count returns the number of cache_control breakpoints the request carries.
func Count(request *dto.ClaudeRequest) int {
	return len(loadDocument(request).breaks)
}

// Stamp writes {"type":"ephemeral"} into the block when it carries no marker
// and leaves an existing marker untouched, so a converter can mark a block it
// built without overwriting a breakpoint the client wrote.
func Stamp(block *dto.ClaudeMediaMessage) error {
	if block == nil {
		return errors.New("cachebreak: no block to stamp")
	}
	block.CacheControl = stamped(block.CacheControl)
	return nil
}

// StampText is Stamp for a text block, the usual cache prefix.
func StampText(block *dto.ClaudeMediaMessage) error {
	return Stamp(block)
}

// Trim removes cache_control from the last breakpoints until at most limit
// remain, keeping the earliest ones: those are the positions the client chose,
// while the later ones are often injected. limit <= 0 means DefaultLimit. It
// returns the removed path labels in request order.
func Trim(request *dto.ClaudeRequest, limit int) []string {
	if limit <= 0 {
		limit = DefaultLimit
	}
	document := loadDocument(request)
	if len(document.breaks) <= limit {
		return nil
	}
	removed := make([]string, len(document.breaks)-limit)
	for index, found := range document.breaks[limit:] {
		document.clear(found)
		removed[index] = found.Path
	}
	document.breaks = document.listBreaks()
	document.save()
	return removed
}

// Positions names the injection candidates a caller allows. A zero Positions
// allows every one of them.
type Positions struct {
	System bool
	Tools  bool
	Turn   bool
}

// AllowAllPositions is the policy of a gateway that lets every candidate be
// marked.
var AllowAllPositions = Positions{System: true, Tools: true, Turn: true}

// InjectWithPositions is Inject restricted to the named candidates. The
// trimming and size rules are the same: a request already at limit, or below
// minimumTokens, is left as it is.
func InjectWithPositions(request *dto.ClaudeRequest, positions Positions, estimatedTokens int, minimumTokens int, limit int) []string {
	if request == nil {
		return nil
	}
	if minimumTokens <= 0 {
		minimumTokens = DefaultMinimumTokens
	}
	if estimatedTokens < minimumTokens {
		return nil
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	Trim(request, limit)
	document := loadDocument(request)
	injected := make([]string, 0, MaxInjected)
	for _, candidate := range document.stampCandidates() {
		if len(document.breaks) >= limit {
			break
		}
		if candidate.marked || !positions.allows(candidate.Path) {
			continue
		}
		document.stamp(candidate.Path)
		document.breaks = document.listBreaks()
		injected = append(injected, candidate.Path)
	}
	document.save()
	return injected
}

// allows answers whether the section a path names is one the caller permits.
func (positions Positions) allows(path string) bool {
	switch {
	case strings.HasPrefix(path, "system["):
		return positions.System
	case strings.HasPrefix(path, "tools["):
		return positions.Tools
	case strings.HasPrefix(path, "messages["):
		return positions.Turn
	default:
		return false
	}
}

// Inject adds up to MaxInjected breakpoints to a request whose prefix is long
// enough to cache.
//
// It returns nil below minimumTokens (DefaultMinimumTokens when <= 0), because
// marking a shorter prefix buys a write that no later turn reads. Otherwise it
// trims the request to limit (DefaultLimit when <= 0) so the new markers fit,
// then marks, in this order of preference, the last system block, the last tool
// definition and the second-to-last assistant turn. The newest assistant turn
// is never marked: the client rewrites the tail every turn, so a breakpoint
// there pays a cache write on every request. A preferred position that is
// absent or already marked is skipped, and no existing marker is moved. The
// returned labels name the newly marked blocks, in the order they were marked.
func Inject(request *dto.ClaudeRequest, estimatedTokens int, minimumTokens int, limit int) []string {
	if minimumTokens <= 0 {
		minimumTokens = DefaultMinimumTokens
	}
	if estimatedTokens < minimumTokens {
		return nil
	}
	if limit <= 0 {
		limit = DefaultLimit
	}
	Trim(request, limit)
	document := loadDocument(request)
	injected := make([]string, 0, MaxInjected)
	for _, candidate := range document.stampCandidates() {
		if len(document.breaks) >= limit {
			break
		}
		if candidate.marked {
			continue
		}
		document.stamp(candidate.Path)
		document.breaks = document.listBreaks()
		injected = append(injected, candidate.Path)
	}
	document.save()
	return injected
}

// document is a Claude request decoded into editable raw JSON objects: one per
// system block, message content block and tool definition. Editing the objects
// keeps every member the package does not model, and writing the member list
// back through dto.ClaudeRequest's decoder keeps tools raw for the upstream.
type document struct {
	request    *dto.ClaudeRequest
	members    map[string]json.RawMessage
	system     []json.RawMessage
	messages   []json.RawMessage
	turnBlocks [][]json.RawMessage
	tools      []json.RawMessage
	breaks     []Break
	// edited holds the sections a stamp or a clear changed, so save writes
	// only those back. A section the package never touched keeps its original
	// bytes, and a string system or string message content stays a string
	// instead of being replaced by the empty decoded list, which is null.
	edited editedSections
}

// editedSections names the sections save may rewrite.
type editedSections struct {
	system   bool
	messages bool
	tools    bool
}

// changed records the section a stamp or clear edited.
func (document *document) changed(path string) {
	switch section, _, _ := parsePath(path); section {
	case "system":
		document.edited.system = true
	case "messages":
		document.edited.messages = true
	case "tools":
		document.edited.tools = true
	}
}

// loadDocument decodes the request through its JSON form. The members edited
// here are decoded into raw objects; every other member keeps its bytes.
func loadDocument(request *dto.ClaudeRequest) *document {
	document := &document{request: request, members: map[string]json.RawMessage{}}
	encoded, err := kitutil.Marshal(request)
	if err != nil {
		return document
	}
	if err := kitutil.Unmarshal(encoded, &document.members); err != nil {
		document.members = map[string]json.RawMessage{}
		return document
	}
	_ = kitutil.Unmarshal(document.members["system"], &document.system)
	_ = kitutil.Unmarshal(document.members["messages"], &document.messages)
	_ = kitutil.Unmarshal(document.members["tools"], &document.tools)
	for messageIndex := range document.messages {
		var message map[string]json.RawMessage
		_ = kitutil.Unmarshal(document.messages[messageIndex], &message)
		var blocks []json.RawMessage
		if err := kitutil.Unmarshal(message["content"], &blocks); err == nil {
			document.turnBlocks = append(document.turnBlocks, blocks)
			continue
		}
		document.turnBlocks = append(document.turnBlocks, nil)
	}
	document.breaks = document.listBreaks()
	return document
}

// listBreaks collects the marked blocks in request order.
func (document *document) listBreaks() []Break {
	breaks := make([]Break, 0, DefaultLimit)
	for index := range document.system {
		if hasMarker(rawField(document.system[index])) {
			breaks = append(breaks, Break{Path: pathLabel("system", index)})
		}
	}
	for messageIndex := range document.turnBlocks {
		for blockIndex := range document.turnBlocks[messageIndex] {
			if hasMarker(rawField(document.turnBlocks[messageIndex][blockIndex])) {
				breaks = append(breaks, Break{Path: messageLabel(messageIndex, blockIndex)})
			}
		}
	}
	for index := range document.tools {
		if hasMarker(rawField(document.tools[index])) {
			breaks = append(breaks, Break{Path: pathLabel("tools", index)})
		}
	}
	return breaks
}

// clear removes the marker of one labelled block.
func (document *document) clear(found Break) {
	document.edit(found.Path, func(members map[string]json.RawMessage) {
		setRawField(members, nil)
	})
	document.changed(found.Path)
}

// Mark is one injection candidate: the block a path labels, with whether it
// already carries a marker.
type Mark struct {
	Path   string
	marked bool
}

// stampCandidates lists the positions Inject may mark, in preference order,
// with whether each already carries a marker.
func (document *document) stampCandidates() []Mark {
	candidates := make([]Mark, 0, MaxInjected)
	if len(document.system) > 0 {
		path := pathLabel("system", len(document.system)-1)
		candidates = append(candidates, Mark{Path: path, marked: document.marked(path)})
	}
	if len(document.tools) > 0 {
		path := pathLabel("tools", len(document.tools)-1)
		candidates = append(candidates, Mark{Path: path, marked: document.marked(path)})
	}
	if turn := secondToLastAssistantTurn(document.request.Messages); turn >= 0 && len(document.turnBlocks[turn]) > 0 {
		path := messageLabel(turn, len(document.turnBlocks[turn])-1)
		candidates = append(candidates, Mark{Path: path, marked: document.marked(path)})
	}
	return candidates
}

// marked reports whether the labelled block already carries a marker.
func (document *document) marked(path string) bool {
	blocks := document.blocks(path)
	return len(blocks) == 1 && hasMarker(rawField(blocks[0]))
}

// stamp writes the ephemeral marker into the labelled block.
func (document *document) stamp(path string) {
	document.edit(path, func(members map[string]json.RawMessage) {
		members["cache_control"] = stamped(members["cache_control"])
	})
	document.changed(path)
}

// edit rewrites the members of the one block a path labels. A path that does
// not name exactly one block is left alone.
func (document *document) edit(path string, change func(members map[string]json.RawMessage)) {
	blocks := document.blocks(path)
	if len(blocks) != 1 {
		return
	}
	var members map[string]json.RawMessage
	if kitutil.Unmarshal(blocks[0], &members) != nil {
		return
	}
	change(members)
	encoded, err := kitutil.Marshal(members)
	if err != nil {
		return
	}
	document.setBlock(path, encoded)
}

// blocks returns a copy of the one block a path labels, or nothing when the
// path names no block or names several.
func (document *document) blocks(path string) []json.RawMessage {
	section, outerIndex, blockIndex := parsePath(path)
	switch section {
	case "system":
		if outerIndex < len(document.system) {
			return []json.RawMessage{document.system[outerIndex]}
		}
	case "messages":
		if outerIndex < len(document.turnBlocks) && blockIndex < len(document.turnBlocks[outerIndex]) {
			return []json.RawMessage{document.turnBlocks[outerIndex][blockIndex]}
		}
	case "tools":
		if outerIndex < len(document.tools) {
			return []json.RawMessage{document.tools[outerIndex]}
		}
	}
	return nil
}

// setBlock stores a rewritten block behind its path.
func (document *document) setBlock(path string, block json.RawMessage) {
	section, outerIndex, blockIndex := parsePath(path)
	switch section {
	case "system":
		document.system[outerIndex] = block
	case "messages":
		document.turnBlocks[outerIndex][blockIndex] = block
	case "tools":
		document.tools[outerIndex] = block
	}
}

// save writes the sections a stamp or clear edited back into the request
// through its decoder, so tools stay raw for the upstream, every other member is
// unchanged, and the field view of the request (System, Message.Content)
// matches its JSON form. A section that was not edited is never written: a
// string system or string message content has no decoded block list, and
// writing the empty list back would turn the member into null. Saving when
// nothing changed leaves the request exactly as it came in.
func (document *document) save() {
	if !document.edited.system && !document.edited.messages && !document.edited.tools {
		return
	}
	if document.edited.messages {
		for messageIndex := range document.turnBlocks {
			if document.turnBlocks[messageIndex] == nil {
				continue
			}
			var members map[string]json.RawMessage
			if kitutil.Unmarshal(document.messages[messageIndex], &members) == nil {
				members["content"] = encodeRaw(document.turnBlocks[messageIndex])
				document.messages[messageIndex] = encodeRawObject(members)
			}
		}
		document.members["messages"] = encodeRaw(document.messages)
	}
	if document.edited.system {
		document.members["system"] = encodeRaw(document.system)
	}
	if document.edited.tools {
		document.members["tools"] = encodeRaw(document.tools)
	}
	encoded, err := kitutil.Marshal(document.members)
	if err != nil {
		return
	}
	var request dto.ClaudeRequest
	if kitutil.Unmarshal(encoded, &request) != nil {
		return
	}
	if document.edited.system {
		request.System = describeValues(document.members["system"])
	}
	if document.edited.messages {
		for messageIndex := range request.Messages {
			var members map[string]json.RawMessage
			if kitutil.Unmarshal(document.messages[messageIndex], &members) != nil {
				continue
			}
			request.Messages[messageIndex].Content = describeValues(members["content"])
		}
	}
	*document.request = request
}

// describeValues decodes raw member objects into the plain values a field view
// exposes, so a caller that reads System or Message.Content sees the edit.
func describeValues(raw json.RawMessage) []any {
	var values []any
	if err := kitutil.Unmarshal(raw, &values); err != nil {
		return nil
	}
	return values
}

// rawField returns the cache_control member of a raw JSON object.
func rawField(block json.RawMessage) json.RawMessage {
	var members map[string]json.RawMessage
	if err := kitutil.Unmarshal(block, &members); err != nil {
		return nil
	}
	return members["cache_control"]
}

// setRawField writes or removes the cache_control member of a decoded object.
func setRawField(members map[string]json.RawMessage, value json.RawMessage) {
	if len(value) == 0 || kitutil.GetJsonType(value) == "null" {
		delete(members, "cache_control")
		return
	}
	members["cache_control"] = value
}

// encodeRaw marshals raw member objects.
func encodeRaw(objects []json.RawMessage) json.RawMessage {
	encoded, err := kitutil.Marshal(objects)
	if err != nil {
		return nil
	}
	return encoded
}

// encodeRawObject marshals one raw member object.
func encodeRawObject(fields map[string]json.RawMessage) json.RawMessage {
	encoded, err := kitutil.Marshal(fields)
	if err != nil {
		return nil
	}
	return encoded
}

// parsePath splits a path label into its section, outer index and block index:
// "system[2]" is ("system", 2, 0) and "messages[1].content[3]" is
// ("messages", 1, 3).
func parsePath(path string) (string, int, int) {
	section, outerIndex, rest := takeIndexAt(path, 0)
	if section != "messages" {
		return section, outerIndex, 0
	}
	_, blockIndex, _ := takeIndexAt(rest, len(".content"))
	return section, outerIndex, blockIndex
}

// takeIndexAt reads "<name>[<n>]" starting at offset and returns the name, the
// number and the text after the closing "]".
func takeIndexAt(path string, offset int) (string, int, string) {
	rest := path[offset:]
	open := strings.IndexByte(rest, '[')
	closeIndex := strings.IndexByte(rest, ']')
	index, _ := strconv.Atoi(rest[open+1 : closeIndex])
	return rest[:open], index, rest[closeIndex+1:]
}

// secondToLastAssistantTurn returns the index of the assistant message before
// the newest assistant message, or -1 when the conversation has fewer than two
// assistant turns.
func secondToLastAssistantTurn(messages []dto.ClaudeMessage) int {
	seenNewest := false
	for index := len(messages) - 1; index >= 0; index-- {
		if messages[index].Role != "assistant" {
			continue
		}
		if seenNewest {
			return index
		}
		seenNewest = true
	}
	return -1
}

// hasMarker reports whether the cache_control column holds a value other than
// absent or JSON null.
func hasMarker(field json.RawMessage) bool {
	return len(field) > 0 && kitutil.GetJsonType(field) != "null"
}

// stamped returns the ephemeral marker unless the column already carries one.
func stamped(field json.RawMessage) json.RawMessage {
	if hasMarker(field) {
		return field
	}
	return append(json.RawMessage(nil), ephemeral...)
}

// indexLabel renders "[<n>]".
func indexLabel(index int) string {
	return "[" + strconv.Itoa(index) + "]"
}

// pathLabel renders a top-level index label such as "system[0]".
func pathLabel(section string, index int) string {
	return section + indexLabel(index)
}

// messageLabel renders the label of one message content block.
func messageLabel(messageIndex int, blockIndex int) string {
	return "messages" + indexLabel(messageIndex) + ".content" + indexLabel(blockIndex)
}
