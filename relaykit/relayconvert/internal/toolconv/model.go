package toolconv

import "github.com/QuantumNous/new-api/relaykit/ir"

// The codecs operate directly on the shared representation. Keep the local
// names so protocol-specific encoders can use the same vocabulary.
type (
	Kind                = ir.Kind
	Execution           = ir.Execution
	Function            = ir.Function
	Definition          = ir.Definition
	ChoiceMode          = ir.ChoiceMode
	Choice              = ir.Choice
	Set                 = ir.ToolSet
	HostedHistoryItem   = ir.HostedHistoryItem
	ApproximateLocation = ir.ApproximateLocation
	WebSearch           = ir.WebSearch
	HostedResponseItem  = ir.HostedResponseItem
	HostedResponseSet   = ir.HostedResponseSet
)

const (
	KindFunction      = ir.KindFunction
	KindWebSearch     = ir.KindWebSearch
	KindFileSearch    = ir.KindFileSearch
	KindWebFetch      = ir.KindWebFetch
	KindCodeExecution = ir.KindCodeExecution
	KindComputerUse   = ir.KindComputerUse
	KindURLContext    = ir.KindURLContext
	KindMCP           = ir.KindMCP
	KindImage         = ir.KindImage
	KindNative        = ir.KindNative
	ExecutionClient   = ir.ExecutionClient
	ExecutionServer   = ir.ExecutionServer
	ChoiceAuto        = ir.ChoiceAuto
	ChoiceNone        = ir.ChoiceNone
	ChoiceRequired    = ir.ChoiceRequired
	ChoiceNamed       = ir.ChoiceNamed
	ChoiceOpaque      = ir.ChoiceOpaque
)
