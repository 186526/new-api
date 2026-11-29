package xunfei

var ModelList = []string{
	"SparkDesk",
	"SparkDesk-v1.1",
	"SparkDesk-v2.1",
	"SparkDesk-v3.1",
	"SparkDesk-v3.5",
	"SparkDesk-v4.0",
}

var ChannelName = "xunfei"

// parameter.chat.top_k is documented as [1,6] on the Spark Web API. A value
// from the OpenAI or Anthropic side can fall outside that range, so it is
// clamped before it is written into the request.
// https://www.xfyun.cn/doc/spark/Web.html
const (
	xunfeiTopKMin = 1
	xunfeiTopKMax = 6
)
