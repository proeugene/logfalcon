package storage

// ControllerOutcome describes the evidence about controller data after a copy.
type ControllerOutcome uint8

const (
	OutcomeUnknown     ControllerOutcome = iota // Missing or contradictory evidence.
	OutcomeNotRecorded                          // A legacy copy with no explicit outcome.
	OutcomeRetained
	OutcomeEraseUnconfirmed
	OutcomeErased
)

// InterpretOutcome applies the same rules to saved manifests and live status.
// Completion requires an attempt, and retention excludes both erase flags.
func InterpretOutcome(attempted, completed, retained bool) ControllerOutcome {
	switch {
	case completed && !attempted, retained && attempted:
		return OutcomeUnknown
	case completed:
		return OutcomeErased
	case attempted:
		return OutcomeEraseUnconfirmed
	case retained:
		return OutcomeRetained
	default:
		return OutcomeNotRecorded
	}
}

// ControllerOutcome interprets the manifest flags without checking file identity.
func (m *Manifest) ControllerOutcome() ControllerOutcome {
	if m == nil {
		return OutcomeUnknown
	}
	return InterpretOutcome(m.EraseAttempted, m.EraseCompleted, m.ControllerDataRetained)
}

// ControllerOutcomeFor validates the recorded identity and file metadata for
// a saved session. It does not rehash the file or check the controller today.
func (m *Manifest) ControllerOutcomeFor(fcDir string) ControllerOutcome {
	if m == nil || !m.publishedFor(fcDir) || m.FC.Variant != "BTFL" {
		return OutcomeUnknown
	}
	if _, err := captureReferenceName(m.FC.UID); err != nil {
		return OutcomeUnknown
	}
	return m.ControllerOutcome()
}
