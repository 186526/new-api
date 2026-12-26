package middleware

import (
	"errors"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/modelpath"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func resolveInitialHookModel(c *gin.Context) {
	if name, _, _, ok := modelpath.ModelPath(c.Request.URL.Path); ok {
		c.Set("original_model", name)
		return
	}
	if c.Request.Method != "POST" || (c.ContentType() != "" && !strings.Contains(c.ContentType(), "json")) {
		return
	}
	body, err := common.GetBodyStorage(c)
	if err != nil {
		return
	}
	c.Request.Body = io.NopCloser(body)
	raw, err := body.Bytes()
	if err != nil {
		return
	}
	if model := gjson.GetBytes(raw, "model"); model.Type == gjson.String {
		c.Set("original_model", model.String())
	}
}

func rewriteModelPayload(c *gin.Context, body []byte, model string) ([]byte, error) {
	if _, _, _, ok := modelpath.ModelPath(c.Request.URL.Path); ok {
		if model == "." || model == ".." || strings.ContainsAny(model, "/\\?#:%\r\n") {
			return nil, errors.New("invalid path model")
		}
		return body, nil
	}
	return setModelMember(body, model)
}
