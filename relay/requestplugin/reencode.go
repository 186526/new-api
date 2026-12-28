package requestplugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/186526/new-api/common"
	requestpatch "github.com/186526/new-api/relay/requestplugin/patch"
	"github.com/MoeForge/moego/webp"
	"golang.org/x/image/draw"
	"golang.org/x/image/riff"
	"golang.org/x/image/vp8"
	"golang.org/x/image/vp8l"
	_ "golang.org/x/image/webp"
)

const (
	maxReencodeBytes  = 20 << 20
	maxReencodePixels = 40_000_000
)

var encoders = make(chan struct{}, 2)

func (current *plan) replaceMedia(ctx context.Context, raw, patched []byte, effects []requestpatch.Effect) ([]byte, error) {
	_, original := scanMedia(raw)
	_, items := scanMedia(patched)
	var operations []requestpatch.Operation
	for _, effect := range effects {
		index := effect.Media
		if index >= len(items) || index >= len(original) || items[index] != original[index] || !items[index].inContent() {
			return nil, errUnsafeEffect
		}
		// Once priced, preserve attachment type, count and text. Re-encoding
		// only shrinks existing images at their validated JSON pointers.
		if current.root != nil && effect.Type == requestpatch.EffectMediaText {
			return nil, errUnsafeEffect
		}
		changes, err := items[index].replace(ctx, effect)
		if err != nil {
			return nil, err
		}
		operations = append(operations, changes...)
	}
	result, _, err := requestpatch.Apply(patched, nil, []requestpatch.Effect{{Type: requestpatch.EffectJSONPatch, Ops: operations}}, nil)
	if err != nil {
		return nil, err
	}
	if int64(len(result)) > requestpatch.MaxBodyBytes() {
		return nil, errUnsafeEffect
	}
	return result, nil
}

func (item inlineMedia) inContent() bool {
	return strings.HasPrefix(item.path, "/messages/") || strings.HasPrefix(item.path, "/input/") || strings.HasPrefix(item.path, "/contents/")
}

func (item inlineMedia) replace(ctx context.Context, effect requestpatch.Effect) ([]requestpatch.Operation, error) {
	if effect.Type == requestpatch.EffectMediaReencode {
		if !strings.HasPrefix(item.mime, "image/") {
			return nil, errUnsafeEffect
		}
		if item.size() > maxReencodeBytes {
			return nil, nil
		}
		select {
		case encoders <- struct{}{}:
			defer func() { <-encoders }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return reencodeMedia(ctx, item, effect)
	}
	if !textMime(item.mime) {
		return nil, errUnsafeEffect
	}
	data := base64.StdEncoding.EncodeToString([]byte(effect.Text))
	if item.mimePath == "" {
		data = "data:" + item.mime + ";base64," + data
	}
	value, err := common.Marshal(data)
	if err != nil {
		return nil, err
	}
	return []requestpatch.Operation{{Op: "replace", Path: item.path, Value: value}}, nil
}

// reencodeMedia decodes an inline image and encodes it again as a
// media.reencode effect asks. It returns the json.patch operations that
// replace the media string and its mime type, and no operations when the new bytes are not smaller or the image is an
// animated GIF or over the limits.
func reencodeMedia(ctx context.Context, item inlineMedia, effect requestpatch.Effect) ([]requestpatch.Operation, error) {
	raw, err := base64.StdEncoding.DecodeString(item.data)
	if err != nil {
		return nil, fmt.Errorf("media %s is not valid base64", item.path)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("media %s is not a jpeg, png, gif or webp image", item.path)
	}
	if int64(config.Width)*int64(config.Height) > maxReencodePixels || format == "gif" && gifAnimated(raw) {
		return nil, nil
	}
	// With a VP8X chunk the size read above is the canvas the chunk declares,
	// while the decoder decodes the frame at its own size: the two must agree
	// for the pixel bound to hold.
	if format == "webp" {
		if width, height, err := webpFrameSize(raw); err != nil || width != config.Width || height != config.Height {
			return nil, fmt.Errorf("media %s cannot be decoded", item.path)
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("media %s cannot be decoded", item.path)
	}
	bounds := img.Bounds()
	if longest := max(bounds.Dx(), bounds.Dy()); effect.MaxSide > 0 && longest > effect.MaxSide {
		width := max(1, bounds.Dx()*effect.MaxSide/longest)
		height := max(1, bounds.Dy()*effect.MaxSide/longest)
		scaled := image.NewNRGBA(image.Rect(0, 0, width, height))
		draw.CatmullRom.Scale(scaled, scaled.Bounds(), img, bounds, draw.Src, nil)
		img = scaled
	}
	opaque, known := img.(interface{ Opaque() bool })
	transparent := !known || !opaque.Opaque()
	target := effect.Format
	if target == "auto" {
		target = "jpeg"
		if transparent {
			target = "png"
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	switch target {
	case "jpeg":
		if transparent {
			canvas := image.NewRGBA(img.Bounds())
			draw.Draw(canvas, canvas.Bounds(), image.White, image.Point{}, draw.Src)
			draw.Draw(canvas, canvas.Bounds(), img, img.Bounds().Min, draw.Over)
			img = canvas
		}
		quality := effect.Quality
		if quality == 0 {
			quality = jpeg.DefaultQuality
		}
		err = jpeg.Encode(&encoded, img, &jpeg.Options{Quality: quality})
	case "png":
		err = png.Encode(&encoded, img)
	case "webp":
		err = webp.Encode(&encoded, img)
	default:
		return nil, fmt.Errorf("format %q is not supported", effect.Format)
	}
	if err != nil {
		return nil, fmt.Errorf("media %s cannot be encoded as %s", item.path, target)
	}
	if encoded.Len() >= len(raw) {
		return nil, nil
	}

	mime := "image/" + target
	payload := base64.StdEncoding.EncodeToString(encoded.Bytes())
	if item.mimePath == "" {
		payload = "data:" + mime + ";base64," + payload
	}
	value, err := common.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ops := []requestpatch.Operation{{Op: "replace", Path: item.path, Value: value}}
	if item.mimePath != "" {
		mimeValue, err := common.Marshal(mime)
		if err != nil {
			return nil, err
		}
		ops = append(ops, requestpatch.Operation{Op: "replace", Path: item.mimePath, Value: mimeValue})
	}
	return ops, nil
}

// webpFrameSize reads the size of a WebP image's frame from the header of
// its first VP8 or VP8L chunk.
func webpFrameSize(data []byte) (int, int, error) {
	_, chunks, err := riff.NewReader(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	for {
		id, length, chunk, err := chunks.Next()
		if err != nil {
			return 0, 0, err
		}
		switch id {
		case riff.FourCC{'V', 'P', '8', ' '}:
			decoder := vp8.NewDecoder()
			decoder.Init(chunk, int(length))
			header, err := decoder.DecodeFrameHeader()
			return header.Width, header.Height, err
		case riff.FourCC{'V', 'P', '8', 'L'}:
			config, err := vp8l.DecodeConfig(chunk)
			return config.Width, config.Height, err
		}
	}
}

// gifAnimated reports a GIF with more than one image. It walks the block
// structure without decoding any pixels.
func gifAnimated(data []byte) bool {
	if len(data) < 13 {
		return false
	}
	position := 13
	if data[10]&0x80 != 0 {
		position += 3 << (data[10]&7 + 1)
	}
	frames := 0
	for position < len(data) {
		switch data[position] {
		case 0x21: // extension: introducer and label, then data sub-blocks
			position += 2
		case 0x2C: // image descriptor
			if frames++; frames > 1 {
				return true
			}
			if position+10 > len(data) {
				return false
			}
			flags := data[position+9]
			position += 10
			if flags&0x80 != 0 {
				position += 3 << (flags&7 + 1)
			}
			position++ // LZW minimum code size
		default: // trailer
			return false
		}
		for position < len(data) && data[position] != 0 {
			position += int(data[position]) + 1
		}
		position++
	}
	return false
}
