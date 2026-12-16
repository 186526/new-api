package common

// MarkRepairFramePending records that the relay is about to write the chunk it
// builds in place of a terminal the upstream never sent. A converter that runs
// inside that write reads it through RepairFramePending: the repair chunk
// carries a finish_reason the upstream never sent, so converting it as written
// would close the answer in the client's protocol before the bridge could tell
// the client the answer stopped short.
func (s *StreamStatus) MarkRepairFramePending() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairFramePending = true
}

// RepairFramePending reports whether the repair chunk is the frame being written
// right now.
func (s *StreamStatus) RepairFramePending() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repairFramePending
}

// ClearRepairFramePending drops a pending mark whose frame was never written, so
// the next frame of the attempt is not read as the relay's repair chunk.
func (s *StreamStatus) ClearRepairFramePending() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairFramePending = false
}

// MarkRepairFrameFlushed records that the chunk this relay wrote in place of a
// missing terminal reached the client. It is not a protocol completion: the
// upstream never said it finished, so terminalSeen and the outcome stay as they
// were and a bare EOF still reads as the cut through IncompleteEnd. It records
// one fact only, that the client read a frame ending the answer, which is what
// ClosingFrameDelivered reports.
func (s *StreamStatus) MarkRepairFrameFlushed() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repairFrameFlushed = true
	s.repairFramePending = false
}

// ClosingFrameDelivered reports whether the client read a frame that ends the
// answer: the delivered protocol completion DeliveredTerminal reports, or the
// repair chunk this relay wrote in its place. Only the decision about a failed
// write of a closing frame reads the repair half (finalFrameFailure in
// relay/channel/openai/helper.go), because such a frame carried nothing the
// client still needed and must not refund the request. The outcome predicates
// keep to DeliveredTerminal, so a repaired bare EOF is still a truncation.
func (s *StreamStatus) ClosingFrameDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.deliveredTerminal() || s.repairFrameFlushed
}

// RepairFrameDelivered reports whether the frame the client read was the repair
// chunk this relay wrote, not a protocol completion. It says nothing about the
// outcome: the upstream never finished, so Complete() stays false.
func (s *StreamStatus) RepairFrameDelivered() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.repairFrameFlushed
}
