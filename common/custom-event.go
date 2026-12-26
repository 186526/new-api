// Copyright 2014 Manu Martinez-Almeida.  All rights reserved.
// Use of this source code is governed by a MIT style
// license that can be found in the LICENSE file.

package common

import (
	"io"
	"net/http"
	"strings"
)

// Server-Sent Events
// W3C Working Draft 29 October 2009
// http://www.w3.org/TR/2009/WD-eventsource-20091029/

var writeContentType = []string{"text/event-stream"}
var noCache = []string{"no-cache"}

// CustomEvent does not synchronize writes to the response writer. Streaming
// callers must serialize event writes at the stream level.
type CustomEvent struct {
	Event string
	Id    string
	Retry uint
	Data  string
}

func (r CustomEvent) Render(w http.ResponseWriter) error {
	r.WriteContentType(w)
	return writeEvent(w, "", r.Data, strings.HasPrefix(r.Data, "data"))
}

// WriteEventData builds a data line directly in the buffer passed to Write.
// WriteString would bypass middleware that intercepts only Write.
func WriteEventData(w http.ResponseWriter, payload string) error {
	CustomEvent{}.WriteContentType(w)
	return writeEvent(w, "data: ", payload, true)
}

func writeEvent(writer io.Writer, prefix, data string, terminate bool) error {
	if strings.Contains(data, "\r") {
		data = strings.ReplaceAll(data, "\r", "\\r")
	}
	frame := make([]byte, 0, len(prefix)+len(data))
	frame = append(frame, prefix...)
	frame = append(frame, data...)
	if err := writeEventBytes(writer, frame); err != nil {
		return err
	}
	if terminate {
		return writeEventBytes(writer, []byte("\n\n"))
	}
	return nil
}

func writeEventBytes(writer io.Writer, data []byte) error {
	written, err := writer.Write(data)
	if err == nil && written != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (r CustomEvent) WriteContentType(w http.ResponseWriter) {
	header := w.Header()
	header["Content-Type"] = writeContentType

	if _, exist := header["Cache-Control"]; !exist {
		header["Cache-Control"] = noCache
	}
}
