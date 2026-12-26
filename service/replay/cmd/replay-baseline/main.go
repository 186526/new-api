// Command replay-baseline converts one attempt of a Snapshot from stdin with
// the relaykit linked at build time. No channel database or gateway is needed.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/service/replay"
)

func main() {
	index := flag.Int("attempt", 0, "zero-based attempt index")
	report := flag.Bool("report", false, "use the isolated gateway comparison protocol")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	var err error
	if *report {
		err = isolate()
		if err == nil {
			err = replay.RunBaseline(ctx, os.Stdin, os.Stdout)
		}
	} else {
		err = convert(ctx, os.Stdin, os.Stdout, *index)
	}
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Unable to convert snapshot")
		os.Exit(1)
	}
}

func convert(ctx context.Context, input io.Reader, output io.Writer, index int) error {
	raw, err := io.ReadAll(io.LimitReader(input, replay.MaxSnapshotBytes+1))
	if err != nil || len(raw) > replay.MaxSnapshotBytes {
		return replay.ErrInvalid
	}
	var snapshot replay.Snapshot
	if json.Unmarshal(raw, &snapshot) != nil || index < 0 || index >= len(snapshot.Attempts) || snapshot.MetadataOnly {
		return replay.ErrInvalid
	}
	snapshot.Input, err = replay.Sanitize(snapshot.Input)
	if err != nil {
		return err
	}
	attempt := snapshot.Attempts[index]
	target := replay.Result{ChannelID: attempt.ChannelID, Protocol: attempt.Protocol, Model: attempt.Model}
	if target.Model == "" {
		target.Model = snapshot.Model
	}
	body, err := replay.Convert(ctx, snapshot, &target, &convmeta.Options{})
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(body)
}
