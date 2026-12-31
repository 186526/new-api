package decision

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"time"

	"github.com/186526/new-api/constant"
	kit "github.com/186526/new-api/relaykit/decision"
	"github.com/186526/new-api/relaykit/ir"
	"github.com/186526/new-api/relaykit/systemone"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/image_compress"
	"github.com/tidwall/gjson"
	_ "golang.org/x/image/webp"
	"golang.org/x/sync/errgroup"
)

const (
	maxImageBytes        = 15 << 20
	maxDownloadBytes     = 30 << 20
	maxImagePixels       = 16_000_000
	maxParallelDownloads = 4
	imageTimeout         = 3 * time.Second
)

var ErrTooLarge = errors.New("decision payload exceeds media or request size limit")
var invalidImage = errors.New("invalid decision image or unsupported format")

type Payload struct {
	Body        []byte
	JSON        []byte
	Resolved    []byte
	ContentType string
}

// MediaBudget is owned by one request and reused across sequential attempts.
type MediaBudget struct {
	downloaded int64
	cache      map[string]mediaImage
}
type mediaImage struct {
	body []byte
	mime string
}

func (budget *MediaBudget) Prepare(ctx context.Context, conversion *kit.Conversion, multipartAllowed bool) (*Payload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw := conversion.Body
	multipartAllowed = multipartAllowed && conversion.Target.AllowsMedia("multipart")
	if !gjson.ValidBytes(raw) {
		return nil, errors.New("invalid decision document")
	}
	if len(raw) > requestLimit() && (!multipartAllowed || !gjson.GetBytes(raw, "assets").IsObject()) {
		return nil, ErrTooLarge
	}
	doc := map[string]any{}
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.UseNumber()
	if err := reader.Decode(&doc); err != nil {
		return nil, err
	}
	batch := mediaBatch{target: conversion.Target, doc: doc}
	if err := batch.collect(); err != nil {
		return nil, err
	}
	if len(batch.remote) > 0 && !conversion.Target.AllowsMedia("remote") {
		return nil, image_compress.ErrRemoteImage
	}
	if err := budget.resolve(ctx, batch.remote); err != nil {
		return nil, err
	}
	if !multipartAllowed {
		encoded := 0
		for _, uri := range batch.remote {
			encoded += base64.StdEncoding.EncodedLen(len(budget.cache[uri].body))
			if encoded > batch.bodyLimit() {
				return nil, ErrTooLarge
			}
		}
	}
	if err := batch.apply(ctx, budget.cache); err != nil {
		return nil, err
	}
	resolved := raw
	if len(batch.remote) > 0 || batch.changed {
		var err error
		resolved, err = json.Marshal(doc)
		if err != nil {
			return nil, err
		}
	}
	summary, _, err := ir.DecisionHookBody(resolved)
	if err != nil {
		return nil, err
	}
	payload := &Payload{Body: resolved, JSON: summary, Resolved: resolved, ContentType: "application/json"}
	if multipartAllowed && len(batch.assets) > 0 && (len(resolved) > requestLimit() || batch.total > 1<<20) {
		payload.Body, payload.ContentType, err = batch.multipart()
		if err != nil {
			return nil, err
		}
	}
	if len(payload.Body) > batch.bodyLimit() {
		return nil, ErrTooLarge
	}
	return payload, nil
}

func requestLimit() int {
	if constant.MaxRequestBodyMB > 0 && constant.MaxRequestBodyMB < 32 {
		return constant.MaxRequestBodyMB << 20
	}
	return systemone.MaxRequestBodyBytes
}

func (budget *MediaBudget) resolve(ctx context.Context, urls []string) error {
	if len(urls) == 0 {
		return nil
	}
	if budget.cache == nil {
		budget.cache = make(map[string]mediaImage)
	}
	pending := []string{}
	seen := map[string]bool{}
	for _, uri := range urls {
		if _, cached := budget.cache[uri]; cached || seen[uri] {
			continue
		}
		seen[uri] = true
		pending = append(pending, uri)
	}
	for len(pending) > 0 {
		// Reserve capacity before starting the reads. Running four unrestricted
		// readers and checking only at completion would allow 60 MiB in flight.
		available := maxDownloadBytes - budget.downloaded
		if available <= 0 {
			return ErrTooLarge
		}
		batchSize := min(len(pending), maxParallelDownloads, max(1, int(available/maxImageBytes)))
		if err := budget.download(ctx, pending[:batchSize], min(available, int64(maxImageBytes))); err != nil {
			return err
		}
		pending = pending[batchSize:]
	}
	return nil
}

func (budget *MediaBudget) download(ctx context.Context, urls []string, limit int64) error {
	group, groupCtx := errgroup.WithContext(ctx)
	results := make([]mediaImage, len(urls))
	for index, uri := range urls {
		group.Go(func() error {
			requestCtx, cancel := context.WithTimeout(groupCtx, imageTimeout)
			defer cancel()
			body, mime, err := service.DownloadCompressionImage(requestCtx, uri, limit)
			if requestCtx.Err() != nil {
				return requestCtx.Err()
			}
			if errors.Is(err, image_compress.ErrImageLimit) {
				return ErrTooLarge
			}
			if err != nil {
				return err
			}
			result, err := checkedImage(body, mime)
			if err != nil {
				return err
			}
			results[index] = result
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		// The protected downloader intentionally does not expose a partial body.
		// Account conservatively if the read failed after consuming some bytes.
		budget.downloaded += int64(len(urls)) * limit
		return err
	}
	for index, uri := range urls {
		budget.downloaded += int64(len(results[index].body))
		budget.cache[uri] = results[index]
	}
	return nil
}

func checkedImage(body []byte, mime string) (mediaImage, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(body))
	if mime == "image/jpg" {
		mime = "image/jpeg"
	}
	if err != nil || mime != "image/"+format {
		return mediaImage{}, invalidImage
	}
	if config.Width <= 0 || config.Height <= 0 || config.Width > maxImagePixels/config.Height {
		return mediaImage{}, ErrTooLarge
	}
	return mediaImage{body: body, mime: mime}, nil
}

func inlineImage(data, mime string) (mediaImage, error) {
	if len(data) > base64.StdEncoding.EncodedLen(systemone.MaxRequestBodyBytes) {
		return mediaImage{}, ErrTooLarge
	}
	body, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return mediaImage{}, invalidImage
	}
	return checkedImage(body, mime)
}

func dataImage(value string) (mediaImage, error) {
	header, data, ok := strings.Cut(value, ",")
	if !ok || !strings.HasPrefix(header, "data:image/") || !strings.HasSuffix(header, ";base64") {
		return mediaImage{}, invalidImage
	}
	return inlineImage(data, strings.TrimSuffix(header[5:], ";base64"))
}
