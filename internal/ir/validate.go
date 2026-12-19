package ir

import (
	"errors"
	"fmt"
	"strings"
)

// ValidationError collects one or more IR schema/graph violations.
type ValidationError struct {
	Issues []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("ir validation failed (%d issues): %s", len(e.Issues), strings.Join(e.Issues, "; "))
}

// ValidateManifest checks required fields on Manifest.
func ValidateManifest(m Manifest) error {
	var issues []string
	if m.SchemaVersion == "" {
		issues = append(issues, "manifest.schema_version is required")
	} else if !strings.HasPrefix(m.SchemaVersion, "1.") {
		issues = append(issues, fmt.Sprintf("unsupported manifest.schema_version %q (expected 1.x)", m.SchemaVersion))
	}
	if strings.TrimSpace(m.UniSessionID) == "" {
		issues = append(issues, "manifest.uni_session_id is required")
	}
	if strings.TrimSpace(m.Source.Harness) == "" {
		issues = append(issues, "manifest.source.harness is required")
	}
	if strings.TrimSpace(m.Source.NativeSessionID) == "" {
		issues = append(issues, "manifest.source.native_session_id is required")
	}
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

// ValidateEvents checks event uniqueness, parent graph integrity (no dangling pointers or cycles),
// and kind-specific required fields.
func ValidateEvents(events []Event) error {
	var issues []string
	byID := make(map[string]Event, len(events))

	for i, ev := range events {
		if strings.TrimSpace(ev.EventID) == "" {
			issues = append(issues, fmt.Sprintf("event[%d]: event_id is required", i))
			continue
		}
		if _, dup := byID[ev.EventID]; dup {
			issues = append(issues, fmt.Sprintf("event[%d]: duplicate event_id %q", i, ev.EventID))
			continue
		}
		byID[ev.EventID] = ev

		if !ValidEventKinds[ev.Kind] {
			issues = append(issues, fmt.Sprintf("event %q: invalid kind %q", ev.EventID, ev.Kind))
		}
		if ev.Kind == KindReasoning && ev.Portability.PortableToAPI {
			issues = append(issues, fmt.Sprintf("event %q: reasoning event must have portability.portable_to_api=false", ev.EventID))
		}
		if ev.Kind == KindToolCall && strings.TrimSpace(ev.Payload.CallID) == "" {
			issues = append(issues, fmt.Sprintf("event %q: tool_call requires payload.call_id", ev.EventID))
		}
		if ev.Kind == KindToolResult && strings.TrimSpace(ev.Payload.CallID) == "" {
			issues = append(issues, fmt.Sprintf("event %q: tool_result requires payload.call_id", ev.EventID))
		}
	}

	// Verify parent references exist and contain no cycles.
	for _, ev := range events {
		if ev.ParentEventID == "" {
			continue
		}
		if _, ok := byID[ev.ParentEventID]; !ok {
			issues = append(issues, fmt.Sprintf("event %q: dangling parent_event_id %q", ev.EventID, ev.ParentEventID))
			continue
		}
		// Walk ancestor chain to detect cycles.
		visited := map[string]bool{ev.EventID: true}
		curr := ev.ParentEventID
		for curr != "" {
			if visited[curr] {
				issues = append(issues, fmt.Sprintf("event %q: cycle detected in parent_event_id chain", ev.EventID))
				break
			}
			visited[curr] = true
			parent, ok := byID[curr]
			if !ok {
				break
			}
			curr = parent.ParentEventID
		}
	}

	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

// ValidateHandoff checks required fields on a Handoff struct.
func ValidateHandoff(h *Handoff) error {
	if h == nil {
		return nil
	}
	var issues []string
	if strings.TrimSpace(h.Generator) == "" {
		issues = append(issues, "handoff.generator is required")
	}
	if strings.TrimSpace(h.Objective) == "" {
		issues = append(issues, "handoff.objective is required")
	}
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

// ValidateBundle runs manifest, event, and optional handoff validations.
func ValidateBundle(b *Bundle) error {
	if b == nil {
		return errors.New("bundle is nil")
	}
	var issues []string
	if err := ValidateManifest(b.Manifest); err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			issues = append(issues, ve.Issues...)
		} else {
			issues = append(issues, err.Error())
		}
	}
	if err := ValidateEvents(b.Events); err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			issues = append(issues, ve.Issues...)
		} else {
			issues = append(issues, err.Error())
		}
	}
	if err := ValidateHandoff(b.Handoff); err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			issues = append(issues, ve.Issues...)
		} else {
			issues = append(issues, err.Error())
		}
	}
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}
