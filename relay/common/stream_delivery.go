package common

// MarkOutputDelivered is called after a content-bearing frame has flushed.
// A heartbeat, message_start, or a converter buffering content is not output.
func (s *StreamStatus) MarkOutputDelivered() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outputDelivered = true
}

func (s *StreamStatus) OutputDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outputDelivered
}

// EmptyFailure excludes closed clients, failed writes, successful empty
// answers and a connection that broke after its terminal was delivered.
func (s *StreamStatus) EmptyFailure() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.observation.CancelSource {
	case StreamCancelSourceClientContext, StreamCancelSourcePingFailure, StreamCancelSourceWriteError:
		return false
	}
	if s.endReason == StreamEndReasonClientGone || s.endReason == StreamEndReasonPingFail {
		return false
	}
	return !s.outputDelivered && !s.deliveredTerminal() && s.incompleteEnd()
}
