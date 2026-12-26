package replay

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"regexp"
	"slices"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
)

const baselineLimit = MaxSnapshotBytes + 16<<10

type baselineInput struct {
	Path     string
	Model    string
	Target   string
	Protocol string
	Input    json.RawMessage
	Options  baselineOptions
}

type baselineOutput struct {
	Fixture     string
	Body        json.RawMessage
	Diagnostics []string
	Stream      *StreamReport
	Failed      bool
}

type candidate struct {
	result Result
	body   []byte
}

func newBaselineInput(snap Snapshot, result Result, options *convmeta.Options) baselineInput {
	return baselineInput{Path: snap.Path, Model: snap.Model, Target: result.Model, Protocol: result.Protocol,
		Input: snap.Input, Options: resolvedOptions(options, result.Model)}
}

// RunBaseline is the private pipe protocol used by cmd/replay-baseline.
// Only a projected request is returned for pricing by the parent.
func RunBaseline(ctx context.Context, input io.Reader, output io.Writer) error {
	raw, err := io.ReadAll(io.LimitReader(input, baselineLimit+1))
	var job baselineInput
	if err != nil || len(raw) > baselineLimit || json.Unmarshal(raw, &job) != nil || !supported(job.Protocol) || sourceProtocol(job.Path) == "" {
		return ErrInvalid
	}
	safe, err := Sanitize(job.Input)
	if err != nil {
		return err
	}
	snap := Snapshot{Path: job.Path, Model: cleanModel(job.Model), Input: safe}
	result := Result{Model: cleanModel(job.Target), Protocol: job.Protocol}
	options := job.Options.values()
	body, conversionErr := Convert(ctx, snap, &result, options)
	stream, err := syntheticStream(ctx, job.Protocol, sourceProtocol(job.Path), options)
	if err != nil {
		return err
	}
	answer := baselineOutput{Fixture: fixtureID(job.Protocol), Body: body, Diagnostics: result.Diagnostics, Stream: stream, Failed: conversionErr != nil}
	encoded, err := json.Marshal(answer)
	if err != nil || len(encoded) > baselineLimit {
		return ErrInvalid
	}
	_, err = output.Write(encoded)
	return err
}

var reportLabel = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,96}$`)

func (previous *baselineOutput) validate(protocol string) error {
	stream := previous.Stream
	if previous.Fixture != fixtureID(protocol) || stream == nil || len(stream.Events) > 32 || len(previous.Diagnostics) > 16 || len(stream.Diagnostics) > 16 {
		return ErrInvalid
	}
	for _, labels := range [][]string{stream.Events, stream.Diagnostics, previous.Diagnostics, {stream.Terminal}} {
		for _, label := range labels {
			if !reportLabel.MatchString(label) {
				return ErrInvalid
			}
		}
	}
	if previous.Failed {
		previous.Body = nil
		return nil
	}
	safe, err := Sanitize(previous.Body)
	if err != nil {
		return err
	}
	previous.Body = safe
	return nil
}

func (job baselineInput) compareVersion(ctx context.Context, path string, host Host, current candidate) *VersionComparison {
	previous, err := job.execute(ctx, path)
	if err != nil {
		return &VersionComparison{Error: "baseline_unavailable"}
	}
	version := &VersionComparison{Diagnostics: previous.Diagnostics, Stream: previous.Stream}
	if previous.Failed {
		version.Error = "baseline_conversion_failed"
	} else {
		version.Status = 200
		version.ToolSchema, version.ToolCount = toolSchema(previous.Body)
		pricing := Result{Model: job.Target, Protocol: job.Protocol}
		host.Project(ctx, &pricing, previous.Body)
		version.ProjectedQuota = pricing.ProjectedQuota
		if current.body != nil {
			version.ChangedFields = compareFields(previous.Body, current.body)
		}
	}
	version.compare(current.result)
	return version
}

func (version *VersionComparison) compare(current Result) {
	diff := func(label string, changed bool) {
		if changed {
			version.Differences = append(version.Differences, label)
		}
	}
	diff("status", version.Status != current.Status)
	diff("request", len(version.ChangedFields) > 0)
	diff("tool_schema", version.ToolSchema != current.ToolSchema)
	diff("diagnostics", !slices.Equal(version.Diagnostics, current.Diagnostics))
	diff("projected_quota", !reflect.DeepEqual(version.ProjectedQuota, current.ProjectedQuota))
	if current.ProjectedQuota != nil && version.ProjectedQuota != nil {
		delta := *current.ProjectedQuota - *version.ProjectedQuota
		version.QuotaDelta = &delta
	}
	if current.Stream == nil || version.Stream == nil {
		diff("stream", current.Stream != version.Stream)
	} else {
		diff("stream.events", !slices.Equal(current.Stream.Events, version.Stream.Events))
		diff("stream.terminal", current.Stream.Terminal != version.Stream.Terminal)
		diff("stream.tool_call", current.Stream.ToolCall != version.Stream.ToolCall)
		diff("stream.diagnostics", !slices.Equal(current.Stream.Diagnostics, version.Stream.Diagnostics))
		diff("stream.usage", !reflect.DeepEqual(current.Stream.Usage, version.Stream.Usage))
	}
	changed := len(version.Differences) > 0
	version.Changed = &changed
}
