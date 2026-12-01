package relay

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	appmetrics "github.com/QuantumNous/new-api/pkg/metrics"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	hostreasoning "github.com/QuantumNous/new-api/setting/reasoning"
)

// imageLimitErrorCode is the error code of every image refusal: the request
// carries more image occurrences than the model allows. It is deliberately not
// `context_length_exceeded`. A client that reads that code, or a message
// naming a context length limit, compacts the conversation and resends it, but
// the upstream counts every image occurrence of the whole conversation, so the
// compacted request still holds them and is refused again: the client then
// compacts and retries without end. The only action that lowers the count is
// deleting images from the conversation, which the message says.
const imageLimitErrorCode types.ErrorCode = "image_count_exceeded"

// imageLimitRetryHint names the action an image refusal asks for, with the
// number of images the request has to drop: the difference between the count
// the upstream read and the ceiling it named.
func imageLimitRetryHint(imagesToDelete int) string {
	noun := "images"
	if imagesToDelete == 1 {
		noun = "image"
	}
	return fmt.Sprintf("Delete at least %d %s from the conversation and retry.", imagesToDelete, noun)
}

// imageLimitUnknownCountRetryHint is the action of a refusal that does not say
// how many images were counted, as the measured api.mistral.ai reply does not:
// the ceiling is named, so the client still knows images have to go, but the
// message cannot tell it how many.
const imageLimitUnknownCountRetryHint = "Delete images from the conversation and retry."

// imageLimitMessage is the message of every image refusal: the ceiling
// sentence, which keeps the numbers the upstream wrote or the ones new-api
// counted, and the action. A zero imagesToDelete means the count is unknown.
func imageLimitMessage(ceiling string, imagesToDelete int) string {
	if imagesToDelete <= 0 {
		return ceiling + " " + imageLimitUnknownCountRetryHint
	}
	return ceiling + " " + imageLimitRetryHint(imagesToDelete)
}

// upstreamImageLimitWordings lists the wordings measured on the upstreams that
// refuse a request for its image count, in the order they are tried. A wording
// must name the ceiling with a number: that number is what tells an image
// ceiling from any other reply that mentions images, and the message the client
// reads keeps it.
//
//   - api.mistral.ai, a whole request: `Total number of images (9) exceeds the
//     maximum allowed of 8.` The count the upstream read is not part of the
//     match, so a session or plan named in the sentence, or a second sentence
//     after it, still matches.
//   - Command Code, the model `deepseek-v4.1-flash-dedicated` behind channels 3
//     and 4: `This turn adds 20 images (the images after the last assistant
//     message); deepseek-v4.1-flash-dedicated takes at most 8 new images per
//     turn. Images earlier in the conversation do not count.` The ceiling is
//     per turn, not per request, so a sentence without `per turn` names
//     another condition and stays unchanged.
var upstreamImageLimitWordings = []string{
	`(?i)\bimages?\b[^.]*?\bexceeds?\b[^.]*?\bmaximum allowed\b[^.]*?\d`,
	`(?i)\btakes at most \d+ new images? per turn\b`,
}

// upstreamImageLimitPattern matches the reply of an upstream refusing a request
// for its image count in any of the wordings above.
var upstreamImageLimitPattern = regexp.MustCompile(strings.Join(upstreamImageLimitWordings, "|"))

// upstreamImageCountPatterns read the count the upstream counted and the
// ceiling it named out of one refusal. Each entry captures the count first and
// the ceiling second, so the images the request has to drop are the difference
// of the two. A wording that names only the ceiling is not listed: its refusal
// tells the client to delete images without saying how many.
var upstreamImageCountPatterns = []*regexp.Regexp{
	// api.mistral.ai with the count in the sentence:
	// `Total number of images (9) exceeds the maximum allowed of 8.`
	regexp.MustCompile(`(?i)\bnumber of images \((\d+)\)[^.]*?\bmaximum allowed of (\d+)`),
	// Command Code: `This turn adds 20 images (…); <model> takes at most 8 new
	// images per turn.` The count may sit in a sentence of its own before the
	// ceiling, so the two are matched across the whole refusal.
	regexp.MustCompile(`(?i)\badds (\d+) images?\b[\s\S]*?\btakes at most (\d+) new images? per turn\b`),
}

// upstreamImageCeilingPatterns read the ceiling a refusal named, in the order
// they are tried. They match one number each, unlike upstreamImageCountPatterns
// which also needs the count the upstream read, because a refusal that names
// only the ceiling still tells the relay how many images may go out.
var upstreamImageCeilingPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bmaximum allowed of (\d+)`),
	regexp.MustCompile(`(?i)\btakes at most (\d+) new images? per turn\b`),
}

// upstreamImageCeiling reads the ceiling an image refusal named, or zero when
// the text names none. The text has to name an image ceiling in one of the
// wordings upstreamImageLimitWordings lists first, so a sentence that merely
// contains the phrase a wording uses is not read as a ceiling.
func upstreamImageCeiling(text string) int {
	if !upstreamImageLimitPattern.MatchString(text) {
		return 0
	}
	for _, pattern := range upstreamImageCeilingPatterns {
		match := pattern.FindStringSubmatch(text)
		if match == nil {
			continue
		}
		limit, err := strconv.Atoi(match[1])
		if err != nil || limit <= 0 {
			return 0
		}
		return limit
	}
	return 0
}

// upstreamImagesToDelete reads how many images a refusal asks the client to
// remove, or zero when the refusal does not say how many images it counted.
func upstreamImagesToDelete(message string) int {
	for _, pattern := range upstreamImageCountPatterns {
		match := pattern.FindStringSubmatch(message)
		if match == nil {
			continue
		}
		count, countErr := strconv.Atoi(match[1])
		limit, limitErr := strconv.Atoi(match[2])
		if countErr != nil || limitErr != nil || count <= limit {
			return 0
		}
		return count - limit
	}
	return 0
}

// imageLimitHintPattern matches the action an image refusal ends with, with or
// without a count. The translation reads it to tell a refusal it already
// rewrote from the upstream's own wording.
var imageLimitHintPattern = regexp.MustCompile(`Delete (?:at least \d+ )?images? from the conversation and retry\.$`)

// CheckRequestImageLimit refuses a request that carries more image
// occurrences than the limit of the model it is sent to. The limit is the
// upstream's own, so a request holding exactly that many images still reaches
// the upstream, and the first one past it is refused. A zero limit leaves the
// channel unlimited, and a relay format without images is never refused.
func CheckRequestImageLimit(
	request dto.Request,
	relayFormat types.RelayFormat,
	limit int,
	channelId int,
	channelName string,
	model string,
) *types.NewAPIError {
	if limit <= 0 {
		return nil
	}
	images := relaycommon.RequestImageCount(relayFormat, request)
	return refuseImagesPastLimit(images, limit, channelId, channelName, model)
}

func refuseImagesPastLimit(images int, limit int, channelId int, channelName string, model string) *types.NewAPIError {
	if images <= limit {
		return nil
	}
	appmetrics.ObserveImageLimitRejection(channelName, channelId, model)
	ceiling := fmt.Sprintf("Total number of images (%d) exceeds the maximum allowed of %d.", images, limit)
	return types.WithOpenAIError(types.OpenAIError{
		Message: imageLimitMessage(ceiling, images-limit),
		Type:    "invalid_request_error",
		Code:    imageLimitErrorCode,
	}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// NamesUpstreamImageLimit reports whether a text names an image ceiling in one
// of the wordings upstreamImageLimitWordings lists.
func NamesUpstreamImageLimit(text string) bool {
	return upstreamImageLimitPattern.MatchString(text)
}

// init hands the image refusal to the stream handlers of every adaptor that
// reads one. Those packages cannot import this one: this package imports every
// adaptor, so each adaptor registers its hook here instead. A handler whose
// hook is unregistered streams an event as it always did.
func init() {
	gemini.SetStreamRefusalNamesCeiling(NamesUpstreamImageLimit)
	gemini.SetStreamRefusalError(upstreamImageLimitRefusal)
	claude.SetImageCeilingRefusal(translateClaudeImageCeiling)
	openai.SetImageCeilingRefusal(translateOpenAIImageCeiling)
}

// translateClaudeImageCeiling is the refusal a Claude event stream carried,
// read as the 400 the upstream would have answered with. The handler returns it
// to the controller, whose writeRelayStreamError writes it as an error event of
// the format the client asked for, like the error of any failed attempt. An
// event that names no image ceiling is left to the error the handler reads from
// it, so only the refusal is rewritten.
func translateClaudeImageCeiling(relayFormat types.RelayFormat, event string) *types.NewAPIError {
	refusal := upstreamImageLimitRefusal(event)
	if !NamesUpstreamImageLimit(refusal.Error()) {
		return nil
	}
	return relayFormatImageLimitRefusal(relayFormat, TranslateUpstreamImageLimitError(refusal))
}

// relayFormatImageLimitRefusal reads a refused event stream in the envelope of
// the relay format the client asked for. writeRelayStreamError writes the error
// it is given as that format's own error, so the code is kept where the format
// reads it: a Claude error has no code field of its own, and its type is the
// field a client reads as the code. Every other format, the OpenAI one included,
// reads the error object of the relay and is left as it is.
func relayFormatImageLimitRefusal(relayFormat types.RelayFormat, refusal *types.NewAPIError) *types.NewAPIError {
	if refusal == nil || (relayFormat != types.RelayFormatClaude && relayFormat != types.RelayFormatGemini) {
		return refusal
	}
	openAIError := refusal.ToOpenAIError()
	return types.WithOpenAIError(types.OpenAIError{
		Message: openAIError.Message,
		Type:    openAIError.Type,
		Code:    imageLimitErrorCode,
	}, refusal.StatusCode, types.ErrOptionWithSkipRetry())
}

// translateOpenAIImageCeiling reads an OpenAI event stream's refusal. A chunk
// that names an image ceiling is a refusal whatever its code says, because the
// chunks before it made the upstream's answer; every other error is left to the
// handler, which streams it and keeps the path it always took. The ceiling is
// read from the event, not from the message the handler raises from it: that
// message is the text of the chunk, and the retry loop rebuilds it around the
// refusal once it arrives.
func translateOpenAIImageCeiling(event string) *types.NewAPIError {
	refusal := upstreamImageLimitRefusal(event)
	if !NamesUpstreamImageLimit(refusal.Error()) {
		return nil
	}
	return TranslateUpstreamImageLimitError(types.WithOpenAIError(types.OpenAIError{
		Message: errorObjectSentence(event),
		Type:    "upstream_error",
	}, http.StatusBadRequest))
}

// upstreamImageLimitRefusal builds the error of the image refusal an event of a
// stream carries. A streaming request starts its keepalive with the upstream's
// 2xx, so the event cannot carry a status code of its own; it is read as the
// 400 an upstream refuses a request with, and the retry loop translates it like
// any other refusal.
//
// The event text is read the way service.RelayErrorHandler reads a refusal
// body: a refusal carries its sentence inside an envelope, so the sentence is
// kept on its own and the envelope never reaches the message the client reads.
// Any other error keeps the event text, which carries every sentence the client
// may read it by.
func upstreamImageLimitRefusal(event string) *types.NewAPIError {
	message := strings.TrimSpace(event)
	// The sentence is kept on its own only when it names the ceiling. Every
	// other event is not a refusal, and the handler reads it by its error
	// object anyway, so collapsing one to its message would let a chunk
	// naming the event of an image ceiling read as a refusal twice.
	if sentence := errorObjectSentence(event); sentence != "" && upstreamImageLimitPattern.MatchString(sentence) {
		message = sentence
	}
	return types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, http.StatusBadRequest)
}

// streamErrorObject is the error object an event carries in the shape the
// OpenAI error envelope reads, or nil when the event carries none. The code it
// carries is read as that envelope reads it, a string, so a client of the relay
// reads back the code the upstream refused with.
//
// An event names its error object in one of two ways: under `error`, the shape
// of the envelope, or as the event itself with an `object` field saying so. The
// second shape is the one an upstream writes without the wrapper, and the
// envelope of the relay does not unwrap it.
func streamErrorObject(event string) *types.OpenAIError {
	var eventFields map[string]json.RawMessage
	if err := common.Unmarshal([]byte(event), &eventFields); err != nil {
		return nil
	}
	errorObject := json.RawMessage{}
	if wrapped, ok := eventFields["error"]; ok {
		errorObject = wrapped
	}
	if kitutil.GetJsonType(errorObject) != "object" {
		if object, _ := jsonString(eventFields["object"]); object != "error" {
			return nil
		}
		errorObject, _ = common.Marshal(eventFields)
	}
	var openAIError types.OpenAIError
	if err := common.Unmarshal(errorObject, &openAIError); err != nil || openAIError.Message == "" {
		return nil
	}
	if openAIError.Type == "" {
		openAIError.Type = "upstream_error"
	}
	if code, ok := openAIError.Code.(string); !ok || strings.TrimSpace(code) == "" {
		openAIError.Code = string(types.ErrorCodeBadResponseStatusCode)
	} else {
		openAIError.Code = strings.TrimSpace(code)
	}
	return &openAIError
}

// errorObjectSentence is the sentence of an event's error object, or an empty
// string when the event carries no error object.
func errorObjectSentence(event string) string {
	openAIError := streamErrorObject(event)
	if openAIError == nil {
		return ""
	}
	return strings.TrimSpace(openAIError.Message)
}

// jsonString is the string a JSON value holds, or an empty string for a value
// of another kind.
func jsonString(value json.RawMessage) (string, bool) {
	var text string
	if err := common.Unmarshal(value, &text); err != nil {
		return "", false
	}
	return text, true
}

// TranslateUpstreamImageLimitError turns an upstream refusal for the image
// count into the local image refusal, so the client reads the count it has to
// lower instead of a 400 it cannot act on. It clears the skip-retry flag of a
// reply it rewrites and leaves a channel fault untouched, so a channel the
// upstream named stays disabled.
//
// The message keeps the upstream wording and its own limit, so the client and
// the operator both see what the upstream allowed, and it closes with the
// number of images the request has to drop, read from the two numbers the
// wording carries. A wording that names only the ceiling gets the action
// without a count. The wording is read through MaskSensitiveError, so a key the
// upstream echoes is masked the same way the envelope masks it. An error of
// another kind, including one that names a channel fault, is returned
// unchanged.
//
// The channel fault needs no guard of its own: RelayErrorSource answers
// "channel" for it before it looks at anything else, so the source check below
// has already turned it away.
func TranslateUpstreamImageLimitError(err *types.NewAPIError) *types.NewAPIError {
	if err == nil || err.StatusCode != http.StatusBadRequest {
		return err
	}
	// The translation is reached more than once for a refusal an adaptor
	// already rewrote, the retry loop translating every error that leaves a
	// handler. A translated refusal still names the ceiling, so it is told
	// apart by the closing action it ends with and returned as it is;
	// translating it again would append the action a second time.
	if IsTranslatedImageLimitError(err) {
		return err
	}
	// An error new-api raised itself, before or after an upstream answer, is
	// not the upstream's wording, even when it quotes the request.
	if service.RelayErrorSource(err) != "upstream" || !upstreamImageLimitPattern.MatchString(err.Error()) {
		return err
	}
	return types.WithOpenAIError(types.OpenAIError{
		Message: imageLimitMessage(strings.TrimSpace(err.MaskSensitiveError()), upstreamImagesToDelete(err.Error())),
		Type:    "invalid_request_error",
		Code:    imageLimitErrorCode,
	}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

// IsTranslatedImageLimitError reports whether an error is already the local
// image refusal. The translation runs twice for a refusal an adaptor passes on,
// and the closing hint tells the second run that the first one has happened;
// the code does not, because a refusal translated once already carries it, but
// so may a refusal the upstream wrote itself.
func IsTranslatedImageLimitError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	return imageLimitHintPattern.MatchString(strings.TrimSpace(err.Error()))
}

// refuseModelMappingCycle answers a request whose channel model_mapping forms
// a cycle. The relay turns such a mapping into a failed request before the
// upstream sees it, so the image check refuses it the same way instead of
// comparing the images against a limit the request will never be sent with.
func refuseModelMappingCycle(err error) *types.NewAPIError {
	return types.NewErrorWithStatusCode(
		err,
		types.ErrorCodeInvalidRequest,
		http.StatusBadRequest,
		types.ErrOptionWithSkipRetry(),
	)
}

// CheckRequestImageLimitForModels refuses a request the same way as
// CheckRequestImageLimit, but takes the limit of the models the channel
// settings configure: the requested model, the names its reasoning suffix
// strips to, and the name the channel's model_mapping sends it under. A model
// without a configured limit falls back to the channel-wide limit, and a zero
// limit leaves the channel unlimited.
func CheckRequestImageLimitForModels(
	request dto.Request,
	relayFormat types.RelayFormat,
	settings dto.ChannelSettings,
	modelMapping string,
	channelId int,
	channelName string,
	model string,
) *types.NewAPIError {
	names, err := UpstreamModelNames(settings, modelMapping, model)
	if err != nil {
		return refuseModelMappingCycle(err)
	}
	images := relaycommon.RequestImageCount(relayFormat, request)
	limit := settings.ImageLimitForModel(names...)
	if limit <= 0 {
		return nil
	}
	if images > limit {
		return refuseImagesPastLimit(images, limit, channelId, channelName, model)
	}
	return nil
}

// UpstreamModelNames returns the names a request for the model may reach the
// upstream under, in the order the per-model image limits are looked up: the
// requested name, the name its reasoning suffix strips to, and the name the
// channel's model_mapping sends it under. A mapping cycle is an error, because
// the relay refuses such a request before it reaches the upstream.
func UpstreamModelNames(settings dto.ChannelSettings, modelMapping string, model string) ([]string, error) {
	names := make([]string, 0, 4)
	addName := func(name string) {
		if name == "" || slices.Contains(names, name) {
			return
		}
		names = append(names, name)
	}
	addName(strings.TrimSpace(model))
	if baseName := hostreasoning.BaseModelName(model); baseName != model {
		mappedBase, err := resolveModelMapping(modelMapping, baseName)
		if err != nil {
			return nil, err
		}
		addName(baseName)
		addName(mappedBase)
	}
	mapped, err := resolveModelMapping(modelMapping, model)
	if err != nil {
		return nil, err
	}
	addName(mapped)
	return names, nil
}

// modelMappingCycleError reports a model_mapping whose chain returns to a
// model it already passed, which no request can be sent under.
type modelMappingCycleError struct {
	model string
}

func (e *modelMappingCycleError) Error() string {
	return "model_mapping_contains_cycle: " + e.model
}

// resolveModelMapping walks the channel's model_mapping the way the relay's
// ModelMappedHelper does, so the limit is read for the model the request is
// sent under: a chain is followed to its end and a model that maps to itself
// stays where it is. A chain that returns to a model it already passed is
// reported as a *modelMappingCycleError, the same condition ModelMappedHelper
// refuses. The mapping string is what the distributor stored for the selected
// channel; an unreadable one leaves the model unmapped.
func resolveModelMapping(modelMapping string, model string) (string, error) {
	if modelMapping == "" || modelMapping == "{}" {
		return model, nil
	}
	modelMap := make(map[string]string)
	if err := common.UnmarshalJsonStr(modelMapping, &modelMap); err != nil {
		return model, nil
	}
	current := model
	visited := map[string]bool{current: true}
	for {
		mapped, exists := modelMap[current]
		if !exists || mapped == "" {
			return current, nil
		}
		if visited[mapped] {
			if mapped == current {
				return current, nil
			}
			return "", &modelMappingCycleError{model: model}
		}
		visited[mapped] = true
		current = mapped
	}
}
