package aws

// ConverseCachePointPosition names a converted message block or tool after
// which a cache point belongs. ToolIndex is used when it is not negative;
// otherwise MessageIndex and ContentIndex name a message block.
type ConverseCachePointPosition struct {
	MessageIndex int
	ContentIndex int
	ToolIndex    int
}
