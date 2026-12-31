package agentroom

import (
	"context"
	"time"
)

type Effect struct {
	ID      string   `json:"id"`
	Token   string   `json:"expected_token"`
	Fields  Element  `json:"expected_fields"`
	Removed []string `json:"removed_fields,omitempty"`
}

type ItemObservation struct {
	ID            string     `json:"id"`
	Expected      Element    `json:"expected_fields"`
	Removed       []string   `json:"removed_fields,omitempty"`
	Actual        Element    `json:"observed_fields,omitempty"`
	ObservedToken string     `json:"observed_token,omitempty"`
	Satisfied     bool       `json:"satisfied"`
	Independent   bool       `json:"independent"`
	Gap           string     `json:"gap,omitempty"`
	At            *time.Time `json:"observed_at,omitempty"`
}

type Outcome struct {
	Code              string             `json:"code"`
	Operation         string             `json:"operation_id"`
	Sender            string             `json:"sender,omitempty"`
	RoomTag           string             `json:"room_tag,omitempty"`
	Observer          string             `json:"observer,omitempty"`
	InitialEvidence   *InitialReceipt    `json:"initial_evidence,omitempty"`
	Effects           []Effect           `json:"effects,omitempty"`
	Items             []ItemObservation  `json:"items,omitempty"`
	Conflicts         []string           `json:"conflict_ids,omitempty"`
	Frames            int                `json:"write_frames"`
	QueuePending      bool               `json:"write_pending,omitempty"`
	OriginalFrames    *int               `json:"original_write_frames,omitempty"`
	SubmittedAt       *time.Time         `json:"submitted_at,omitempty"`
	Gap               string             `json:"gap,omitempty"`
	IntentIDs         map[string]string  `json:"intent_ids,omitempty"`
	IntentTargets     map[string]Element `json:"intent_targets,omitempty"`
	VerifiedBaseline  map[string]Element `json:"verified_baseline,omitempty"`
	Preserved         []IntentDifference `json:"preserved,omitempty"`
	ModelCalls        int                `json:"model_calls"`
	SemanticSatisfied *bool              `json:"semantic_satisfied,omitempty"`
	LocalApplied      bool               `json:"local_applied,omitempty"`
	Undo              *UndoRecord        `json:"undo,omitempty"`
	Selection         *SelectionResult   `json:"selection,omitempty"`
	localScene        map[string]Element
}

const localCommitGap = "Local scene changed. Export before leaving or keep this replica online."

func (o Outcome) IsLocalEdit() bool {
	return o.submittedFrames() == 0 && len(o.Effects) > 0 && (o.LocalApplied || o.Gap == localCommitGap)
}

func (o Outcome) MayHaveQueuedUpdate() bool { return o.submittedFrames() == 1 || o.QueuePending }

func (o Outcome) submittedFrames() int {
	if o.OriginalFrames != nil {
		return *o.OriginalFrames
	}
	return o.Frames
}

func (o Outcome) Recovered() Outcome {
	original := o.submittedFrames()
	o.OriginalFrames = &original
	o.Frames = 0
	return o
}

func (o Outcome) LocalIntentFields(key string) Element { return intentFields(o.localScene, key) }

// Recover older solo journals only from the same exact live revisions.
func (o Outcome) RecoverLocalIntentFields(snapshot Snapshot, key string, baseline Element) Element {
	if !o.IsLocalEdit() {
		return nil
	}
	current := byID(snapshot.Elements)
	fields := make(Element, 5)
	for _, effect := range o.Effects {
		if token(current[effect.ID]) != effect.Token {
			return nil
		}
		if effect.ID == key {
			for _, attr := range []string{"x", "y", "width", "height"} {
				if value := effect.Fields[attr]; value != nil {
					fields[attr] = value
				}
			}
		} else if effect.ID == key+"-label" && effect.Fields["text"] != nil {
			fields["label"] = effect.Fields["text"]
		}
	}
	for attr, value := range baseline {
		if fields[attr] == nil {
			fields[attr] = value
		}
	}
	if len(fields) != 5 || intentFields(current, key) == nil {
		return nil
	}
	return fields
}

func (s *Session) Readback(ctx context.Context, sent Outcome, initial *InitialReceipt) (Outcome, error) {
	result := Outcome{Code: "UNCONFIRMED", Operation: sent.Operation, Sender: sent.Sender, RoomTag: sent.RoomTag}
	err := s.call(ctx, func(r *replica) error {
		result.Observer = r.snapshot.Connection
		if sent.RoomTag != roomTag(s.invite.room) || !operationPattern.MatchString(sent.Operation) ||
			len(sent.Effects) == 0 || sent.Sender == "" || !sent.MayHaveQueuedUpdate() && !sent.IsLocalEdit() {
			result.Gap = "No attributable native update."
			return nil
		}
		if !r.ready || result.Observer == "" || r.connections[sent.Sender] || result.Observer == sent.Sender {
			result.Gap = "A separate online replica is required."
			return nil
		}
		all, satisfied := true, true
		current := byID(r.elements)
		wire := byID(r.wire)
		initialProof := initial != nil && initial.proves(r, sent)
		for _, expected := range sent.Effects {
			actual := current[expected.ID]
			row := ItemObservation{ID: expected.ID, Expected: expected.Fields, Removed: expected.Removed}
			if actual == nil {
				row.Gap = "Element missing from current replica."
			} else {
				row.Actual = make(Element, len(expected.Fields)+len(expected.Removed))
				row.Satisfied = true
				for key, value := range expected.Fields {
					found, present := actual[key]
					if present {
						row.Actual[key] = found
					}
					if key != "version" && key != "versionNonce" && key != "updated" {
						row.Satisfied = row.Satisfied && present && equalJSON(found, value)
					}
				}
				for _, key := range expected.Removed {
					if value, present := actual[key]; present {
						row.Actual[key] = value
						row.Satisfied = false
					}
				}
				row.ObservedToken = token(wire[expected.ID])
				w := r.witnesses[expected.ID]
				direct := sent.MayHaveQueuedUpdate() && w.sender == sent.Sender && w.token == expected.Token
				row.Independent = row.Satisfied && row.ObservedToken == expected.Token && (direct || initialProof)
				if row.Independent {
					if direct {
						row.At = &w.at
					} else {
						row.At = &initial.ReadAt
						evidence := *initial
						evidence.Frame = ""
						result.InitialEvidence = &evidence
					}
				} else {
					row.Gap = "No matching independent update or initial-scene proof."
				}
			}
			all = all && row.Independent
			satisfied = satisfied && row.Satisfied
			result.Items = append(result.Items, row)
		}
		semantic := satisfiesIntent(current, sent, satisfied)
		result.SemanticSatisfied = &semantic
		if all {
			result.Code = "OBSERVED"
			if len(sent.IntentIDs) > 0 {
				result.VerifiedBaseline = make(map[string]Element, len(sent.IntentIDs))
				for logical, key := range sent.IntentIDs {
					fields := intentFields(current, key)
					if fields == nil {
						result.Code = "UNCONFIRMED"
						result.Gap = "A requested baseline has missing or unsafe references."
						result.VerifiedBaseline = nil
						return nil
					}
					result.VerifiedBaseline[logical] = fields
				}
			}
		}
		return nil
	})
	return result, err
}

func satisfiesIntent(current map[string]Element, sent Outcome, effectsSatisfied bool) bool {
	if len(sent.IntentTargets) == 0 {
		for _, preserved := range sent.Preserved {
			if !matchesField(preserved.Field, intentFields(current, preserved.ID)[preserved.Field], preserved.Desired) {
				return false
			}
		}
		return effectsSatisfied
	}
	for key, desired := range sent.IntentTargets {
		actual := intentFields(current, key)
		for name, value := range desired {
			if !matchesField(name, actual[name], value) {
				return false
			}
		}
	}
	return true
}
