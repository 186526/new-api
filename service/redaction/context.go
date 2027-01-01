package redaction

import "context"

type requestObservationKey struct{}
type claudeSafeguardsKey struct{}

// ClaudeSafeguards is retained only for local review, outside the rewritten
// request that will be forwarded to an upstream model.
func ClaudeSafeguards(ctx context.Context) []byte {
	body, _ := ctx.Value(claudeSafeguardsKey{}).([]byte)
	return body
}

type RequestObservation struct {
	Matches    int
	Categories int
}

func (s *Session) ProtectedContext(ctx context.Context) context.Context {
	if len(s.claudeSafeguards) > 0 {
		ctx = context.WithValue(ctx, claudeSafeguardsKey{}, s.claudeSafeguards)
	}
	observation := RequestObservation{Categories: len(s.counts)}
	for _, count := range s.counts {
		observation.Matches += count
	}
	return context.WithValue(ctx, requestObservationKey{}, observation)
}

func ObserveRequest(ctx context.Context) (RequestObservation, bool) {
	observation, protected := ctx.Value(requestObservationKey{}).(RequestObservation)
	return observation, protected
}

func IsProtectedRequest(ctx context.Context) bool {
	_, protected := ObserveRequest(ctx)
	return protected
}
