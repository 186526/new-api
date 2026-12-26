//go:build !linux || (!amd64 && !arm64)

package main

import "errors"

func isolate() error { return errors.New("replay isolation unavailable") }
