// Package pluginworker runs the synchronous plugin ABI in dedicated processes.
package pluginworker

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"
)

const (
	workerArgument = "--new-api-plugin-worker"
	maxPayload     = 32 << 20
	maxFrame       = maxPayload + 64<<10
	maxSource      = 8 << 20
	// Network callbacks have a separate 30s budget. Allow bounded overhead
	// for process startup, serialization and interruption.
	hostAllowance = 40 * time.Second
)

type frame struct {
	Kind      string
	Key       string          `json:",omitempty"`
	Name      string          `json:",omitempty"`
	Path      []string        `json:",omitempty"`
	Timeout   time.Duration   `json:",omitempty"`
	MemoryMiB int             `json:",omitempty"`
	Value     json.RawMessage `json:",omitempty"`
	Error     string          `json:",omitempty"`
}

type pipe struct {
	in  io.Reader
	out io.Writer
}

func (p pipe) send(message frame) error {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(message)
	data := buffer.Bytes()
	if err != nil {
		return err
	}
	if len(data) > maxFrame {
		return errors.New("plugin worker message exceeds limit")
	}
	if err = binary.Write(p.out, binary.BigEndian, uint32(len(data))); err != nil {
		return err
	}
	_, err = p.out.Write(data)
	return err
}

func (p pipe) receive() (frame, error) {
	var size uint32
	if err := binary.Read(p.in, binary.BigEndian, &size); err != nil {
		return frame{}, err
	}
	if size == 0 || size > maxFrame {
		return frame{}, errors.New("invalid plugin worker frame length")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(p.in, data); err != nil {
		return frame{}, err
	}
	var message frame
	err := json.Unmarshal(data, &message)
	return message, err
}
