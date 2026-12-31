package middleware

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const hookTransportKey = "gateway_hook_transport"

type hookTransport struct {
	document []byte
	envelope []byte
	boundary string
	decision bool
}

func transportOf(c *gin.Context) *hookTransport {
	value, _ := c.Get(hookTransportKey)
	transport, _ := value.(*hookTransport)
	return transport
}

func hookRoute(c *gin.Context) ir.Route {
	if value, found := c.Get(jsplugin.ContextKeyPinnedRoute); found {
		if pinned, ok := value.(jsplugin.PinnedRoute); ok {
			operation := "submit"
			if pinned.Route.Type == jsplugin.RouteTypeQuery || c.Request.Method == http.MethodGet {
				operation = "retrieve"
			}
			return ir.Route{Family: ir.Task, Operation: operation, Protocol: types.RelayFormatTask}
		}
	}
	route := ir.RouteForPath(c.Request.URL.Path)
	if route.Family == ir.Task && c.Request.Method == http.MethodGet {
		route.Operation = "retrieve"
	}
	return route
}

// Keep uploads in the host's body storage. The guest may only see bounded
// text fields or the System One document, never a file part.
func prepareHookTransport(c *gin.Context) {
	var transport *hookTransport
	switch {
	case IsResponsesWSFrame(c):
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return
		}
		c.Request.Body = io.NopCloser(storage)
		raw, err := storage.Bytes()
		if err != nil {
			return
		}
		transport = &hookTransport{document: raw}
		if inner := gjson.GetBytes(raw, "response"); inner.IsObject() && gjson.GetBytes(raw, "type").String() == "response.create" {
			transport.document = []byte(inner.Raw)
			transport.envelope = raw
		}
	case c.Request.Method == http.MethodGet:
		route := hookRoute(c)
		if route.Family != ir.Realtime && route.Family != ir.Task {
			return
		}
		model := c.Request.URL.Query().Get("model")
		document, _ := json.Marshal(map[string]string{"model": model})
		transport = &hookTransport{document: document}
	case common.IsMultipartFormContentType(c.GetHeader("Content-Type")) && hookRoute(c).Family == ir.Decision:
		// DecisionEntry has validated and joined the image parts already.
		request, problems, err := common.ReadSystemOneMultipart(c)
		if err != nil || len(problems) > 0 {
			return
		}
		transport = &hookTransport{document: request.Body, decision: true}
	case common.IsMultipartFormContentType(c.GetHeader("Content-Type")):
		_, params, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
		if err != nil || params["boundary"] == "" {
			return
		}
		transport = &hookTransport{boundary: params["boundary"]}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return
		}
		c.Request.Body = io.NopCloser(storage)
		source, err := storage.NewReader()
		if err != nil {
			return
		}
		defer source.Close()
		if err = transport.read(source); err != nil {
			return
		}
	default:
		return
	}
	c.Set(hookTransportKey, transport)
	if model := gjson.GetBytes(transport.document, "model").String(); model != "" {
		c.Set("original_model", model)
	}
}

func (transport *hookTransport) read(source io.Reader) error {
	reader := multipart.NewReader(source, transport.boundary)
	fields := make(map[string]any)
	remaining := int64(hookResponseRewriteLimit)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := part.FormName()
		if part.FileName() != "" || !hookTextField(name) {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(part, remaining+1))
		if err != nil {
			return err
		}
		remaining -= int64(len(raw))
		if remaining < 0 {
			return common.ErrRequestBodyTooLarge
		}
		if (name == "n" || name == "speed") && gjson.ParseBytes(raw).Type == gjson.Number && json.Valid(raw) {
			fields[name] = json.RawMessage(raw)
		} else {
			fields[name] = string(raw)
		}
	}
	var err error
	transport.document, err = json.Marshal(fields)
	return err
}

func hookTextField(name string) bool {
	switch name {
	case "model", "language", "prompt", "input", "voice", "instructions", "speed", "size", "quality", "n", "seconds":
		return true
	}
	return false
}

func (transport *hookTransport) commit(c *gin.Context) error {
	original := transport.document
	if transport.decision {
		// The multipart cache still describes the incoming wire request. Read
		// the edited document as JSON until the target re-encodes its own parts.
		next, err := common.CreateBodyStorage(original)
		if err != nil {
			return err
		}
		c.Request.Header.Set("Content-Type", "application/json")
		return installHookBody(c, next)
	}
	if IsResponsesWSFrame(c) {
		var err error
		if transport.envelope != nil {
			original, err = sjson.SetRawBytes(transport.envelope, "response", original)
			if err != nil {
				return err
			}
		}
		next, err := common.CreateBodyStorage(original)
		if err != nil {
			return err
		}
		return installHookBody(c, next)
	}
	if transport.boundary == "" {
		if model := gjson.GetBytes(original, "model").String(); model != "" && ir.RouteForPath(c.Request.URL.Path).Family == ir.Realtime {
			query := c.Request.URL.Query()
			query.Set("model", model)
			c.Request.URL.RawQuery = query.Encode()
		}
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return err
	}
	source, err := storage.NewReader()
	if err != nil {
		return err
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		defer source.Close()
		err := transport.write(source, writer)
		_ = writer.CloseWithError(err)
	}()
	maxBytes := int64(constant.MaxRequestBodyMB) << 20
	if maxBytes == 0 {
		maxBytes = 128 << 20
	}
	next, err := common.CreateBodyStorageFromReader(reader, storage.Size(), maxBytes)
	if err != nil {
		return err
	}
	return installHookBody(c, next)
}

func (transport *hookTransport) write(source io.Reader, output io.Writer) error {
	reader := multipart.NewReader(source, transport.boundary)
	writer := multipart.NewWriter(output)
	if err := writer.SetBoundary(transport.boundary); err != nil {
		return err
	}
	fields := gjson.ParseBytes(transport.document).Map()
	for {
		part, err := reader.NextRawPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := part.FormName()
		var content io.Reader = part
		if part.FileName() == "" && hookTextField(name) {
			value, ok := fields[name]
			if !ok {
				continue
			}
			content = strings.NewReader(value.String())
			delete(fields, name)
		}
		destination, err := writer.CreatePart(part.Header)
		if err != nil {
			return err
		}
		if _, err = io.Copy(destination, content); err != nil {
			return err
		}
	}
	for name, value := range fields {
		if !hookTextField(name) {
			continue
		}
		if err := writer.WriteField(name, value.String()); err != nil {
			return err
		}
	}
	return writer.Close()
}

func installHookBody(c *gin.Context, storage common.BodyStorage) error {
	if c.Request.Body != nil {
		_ = c.Request.Body.Close()
	}
	common.CleanupBodyStorage(c)
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRawBodyStorage, storage)
	c.Set(common.KeyRequestBody, nil)
	c.Request.Body = io.NopCloser(storage)
	c.Request.ContentLength = storage.Size()
	c.Request.Header.Set("Content-Length", strconv.FormatInt(storage.Size(), 10))
	c.Request.GetBody = storage.NewReader
	return nil
}
