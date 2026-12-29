package dubias

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	promptFontHash   = "e3fe7c6c8d12341baf59c763686701de003c47e5fee97f18b1cb5531e3b5603b"
	RenderVersion    = "png-v1-" + promptFontHash
	promptWidth      = 1024
	promptPadding    = 32
	promptHeight     = 2048
	promptFontSize   = 32
	promptLineHeight = 50
)

//go:embed data/prompt-font.otf
var promptFontBytes []byte

var promptFont = sync.OnceValues(func() (*opentype.Font, error) {
	if fmt.Sprintf("%x", sha256.Sum256(promptFontBytes)) != promptFontHash {
		return nil, errors.New("Dubias font checksum mismatch")
	}
	return opentype.Parse(promptFontBytes)
})

// RenderPrompt keeps a fixed layout so the preview and the relay can independently reproduce the PNG.
func RenderPrompt(text string) ([]byte, error) {
	if len(text) > 8192 || strings.TrimSpace(text) == "" {
		return nil, errors.New("invalid Dubias prompt length")
	}
	typeface, err := promptFont()
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(typeface, &opentype.FaceOptions{Size: promptFontSize, DPI: 72})
	if err != nil {
		return nil, err
	}
	defer face.Close()
	lines, err := wrapPrompt(face, text)
	if err != nil {
		return nil, err
	}
	height := 2*promptPadding + len(lines)*promptLineHeight
	if height > promptHeight {
		return nil, errors.New("Dubias prompt image exceeds height limit")
	}
	page := image.NewGray(image.Rect(0, 0, promptWidth, height))
	draw.Draw(page, page.Bounds(), image.White, image.Point{}, draw.Src)
	for index, line := range lines {
		if err := drawPromptLine(page, face, line, promptPadding+promptFontSize+index*promptLineHeight); err != nil {
			return nil, err
		}
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, page); err != nil {
		return nil, err
	}
	if encoded.Len() > 512<<10 {
		return nil, errors.New("Dubias PNG exceeds size limit")
	}
	return encoded.Bytes(), nil
}

func drawPromptLine(page *image.Gray, face font.Face, line string, baseline int) error {
	dot := fixed.P(promptPadding, baseline)
	for _, char := range line {
		rect, mask, origin, advance, ok := face.Glyph(dot, char)
		if !ok || !rect.In(page.Bounds()) {
			return fmt.Errorf("cannot render Dubias glyph %U", char)
		}
		draw.DrawMask(page, rect, image.Black, image.Point{}, mask, origin, draw.Over)
		dot.X += advance
	}
	return nil
}

func wrapPrompt(face font.Face, text string) ([]string, error) {
	const width = promptWidth - 2*promptPadding
	var lines []string
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		var advance fixed.Int26_6
		start, breakAt := 0, 0
		for offset, char := range paragraph {
			size, ok := face.GlyphAdvance(char)
			if !ok {
				return nil, fmt.Errorf("missing Dubias glyph %U", char)
			}
			if (advance + size).Ceil() > width {
				if breakAt == start {
					breakAt = offset
				}
				lines = append(lines, paragraph[start:breakAt])
				start = breakAt
				advance = font.MeasureString(face, paragraph[start:offset])
			}
			advance += size
			if unicode.IsSpace(char) || unicode.In(char, unicode.Han, unicode.Katakana, unicode.Hiragana) {
				breakAt = offset + len(string(char))
			}
		}
		lines = append(lines, paragraph[start:])
	}
	return lines, nil
}
