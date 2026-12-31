package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

type intentStore struct {
	Drawings   map[string]map[string]agentroom.IntentRecord `json:"drawings"`
	Operations map[string]intentOperation                   `json:"operations"`
	Resolved   map[string]resolvedIntent                    `json:"resolved_relative_operations"`
}

type resolvedIntent struct {
	Room     string           `json:"room"`
	Input    agentroom.Intent `json:"input"`
	Absolute agentroom.Intent `json:"absolute"`
}

type intentOperation struct {
	Drawing  string             `json:"drawing"`
	Input    agentroom.Intent   `json:"input"`
	Result   agentroom.Outcome  `json:"result"`
	Evidence *agentroom.Outcome `json:"evidence,omitempty"`
}

type stagedIntent struct {
	Input   agentroom.Intent
	Plan    agentroom.Plan
	Preview agentroom.IntentPreview
	Prior   map[string]agentroom.IntentRecord
}

type intentPlanResponse struct {
	agentroom.Plan
	Identities map[string]string            `json:"identities"`
	Preserved  []agentroom.IntentDifference `json:"preserved,omitempty"`
	Fields     []agentroom.IntentDifference `json:"field_conflicts,omitempty"`
}

func (s *service) intentPath() string { return filepath.Join(s.journal, ".intent-state.json") }

func (s *service) loadIntents() (intentStore, error) {
	store := intentStore{
		Drawings:   make(map[string]map[string]agentroom.IntentRecord),
		Operations: make(map[string]intentOperation),
		Resolved:   make(map[string]resolvedIntent),
	}
	file, err := os.Open(s.intentPath())
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return store, err
	}
	defer func() { _ = file.Close() }()
	if err := readJSON(file, &store); err != nil {
		return store, err
	}
	if store.Drawings == nil || store.Operations == nil || store.Resolved == nil {
		return store, errors.New("invalid intent journal")
	}
	return store, nil
}

func (s *service) saveIntents(store intentStore) error {
	data, err := json.Marshal(store)
	if err != nil {
		return err
	}
	if len(data) > 8<<20 {
		return errors.New("intent journal limit")
	}
	return replacePrivate(s.intentPath(), data)
}

func exactJSON(data []byte, result any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(result); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("extra JSON input")
	}
	return nil
}

func conflictIntent(message string) response {
	return response{Code: "CONFLICT", Message: message}
}

func previewResponse(plan agentroom.Plan, p agentroom.IntentPreview, code string) response {
	return response{Code: code, Data: intentPlanResponse{plan, p.Identities, p.Preserved, p.Conflicts}}
}

func (s *service) previewIntent(ctx context.Context, input json.RawMessage) response {
	var wanted agentroom.Intent
	if exactJSON(input, &wanted) != nil || !journalID.MatchString(wanted.Operation) {
		return response{Code: "INVALID_INPUT"}
	}
	state, err := s.loadIntents()
	if err != nil {
		return journalUnavailable(wanted.Operation)
	}
	_, selectionErr := os.Stat(s.selectionPath(wanted.Operation))
	if selectionErr != nil && !errors.Is(selectionErr, os.ErrNotExist) {
		return journalUnavailable(wanted.Operation)
	}
	if op, ok := state.Operations[wanted.Operation]; ok {
		if op.Result.RoomTag != s.session.RoomTag() || !reflect.DeepEqual(op.Input, wanted) {
			return conflictIntent("Operation ID already names a different intent.")
		}
		return recoveredOperation(op.Result)
	}
	if staged, ok := s.intentPlans[wanted.Operation]; ok {
		if !reflect.DeepEqual(staged.Input, wanted) {
			return conflictIntent("Operation ID already names a different preview.")
		}
		return previewResponse(staged.Plan, staged.Preview, "OK")
	}
	if _, exists, err := s.loadNativeMove(wanted.Operation); err != nil {
		return journalUnavailable(wanted.Operation)
	} else if exists {
		return conflictIntent("Operation ID already names a fixed relative move.")
	}
	if s.selections[wanted.Operation] != nil {
		return conflictIntent("Operation ID already names a layout preview.")
	}
	if selectionErr == nil {
		return conflictIntent("Operation ID already names a selector attempt.")
	}

	if _, ok := s.plans[wanted.Operation]; ok {
		return conflictIntent("Operation ID already names a drawing preview.")
	}
	if _, err := os.Stat(filepath.Join(s.journal, wanted.Operation+".json")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return journalUnavailable(wanted.Operation)
		}
		return conflictIntent("Operation ID belongs to a drawing command.")
	}
	if _, err := os.Stat(filepath.Join(s.journal, wanted.Operation+".json.storage")); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return conflictIntent("Operation ID already belongs to a storage attempt.")
		}
		return journalUnavailable(wanted.Operation)
	}
	if len(s.intentPlans)+len(s.plans) >= 128 {
		return response{Code: "PLAN_LIMIT"}
	}
	snapshot, err := s.session.Snapshot(ctx)
	if err != nil {
		return responseError(err)
	}
	if snapshot.State != "ready" {
		return response{Code: "UNSYNCED"}
	}
	room := s.session.RoomTag()
	original := state.Drawings[room+"/"+wanted.Drawing]
	records := maps.Clone(original)
	for _, node := range wanted.Nodes {
		logical := node.ID
		record := records[logical]
		op, exists := state.Operations[record.Pending]
		if exists && op.Result.RoomTag == room && op.Result.IntentIDs[logical] == record.Native {
			if fields := op.Result.RecoverLocalIntentFields(snapshot, record.Native, record.Baseline); fields != nil {
				record.Local, record.LocalOperation, record.Pending = fields, record.Pending, ""
				records[logical] = record
			}
		}
	}
	var absolute agentroom.Intent
	var relative bool
	if saved, ok := state.Resolved[wanted.Operation]; ok {
		if saved.Room != room || !reflect.DeepEqual(saved.Input, wanted) {
			return conflictIntent("Operation ID already has a different resolved target.")
		}
		absolute = saved.Absolute
	} else {
		absolute, relative, err = wanted.Resolve(snapshot, records)
		if err != nil {
			return responseError(err)
		}
	}
	next, err := absolute.Prepare(snapshot, room, records)
	if err != nil {
		var conflictIDs []string
		for _, item := range next.Conflicts {
			conflictIDs = append(conflictIDs, item.ID)
		}
		slices.Sort(conflictIDs)
		plan := agentroom.Plan{Operation: wanted.Operation, Conflicts: slices.Compact(conflictIDs)}
		return previewResponse(plan, next, agentroom.Code(err))
	}
	again, err := absolute.Prepare(snapshot, room, records)
	if err != nil || !reflect.DeepEqual(next, again) {
		return response{Code: "NONDETERMINISTIC_PLAN", Data: map[string]any{"first": next.Draft.Edits, "second": again.Draft.Edits}}
	}
	plan, err := s.session.Preview(ctx, next.Draft)
	if err != nil {
		return previewResponse(plan, next, agentroom.Code(err))
	}
	if relative {
		state.Resolved[wanted.Operation] = resolvedIntent{room, wanted, absolute}
		if err := s.saveIntents(state); err != nil {
			return journalUnavailable(wanted.Operation)
		}
	}
	if s.intentPlans == nil {
		s.intentPlans = make(map[string]stagedIntent)
	}
	prior := make(map[string]agentroom.IntentRecord, len(next.Next))
	for logical := range next.Next {
		prior[logical] = original[logical]
	}
	s.intentPlans[wanted.Operation] = stagedIntent{wanted, plan, next, prior}
	return previewResponse(plan, next, "OK")
}

func (s *service) intentWrite(ctx context.Context, command string, draft agentroom.Draft) (response, bool) {
	state, err := s.loadIntents()
	if err != nil {
		return journalUnavailable(draft.Operation), true
	}
	if op, ok := state.Operations[draft.Operation]; ok {
		if command != "commit" || len(draft.Edits) != 0 || len(draft.Depends) != 0 || op.Result.RoomTag != s.session.RoomTag() {
			return conflictIntent("Operation ID already belongs to an intent."), true
		}
		return recoveredOperation(op.Result), true
	}
	staged, ok := s.intentPlans[draft.Operation]
	if !ok {
		if _, relative := state.Resolved[draft.Operation]; relative {
			return response{Code: "PREVIEW_REQUIRED", Message: "Preview the same relative intent again to recover its fixed target."}, true
		}
		return response{}, false
	}
	if command != "commit" || len(draft.Edits) != 0 || len(draft.Depends) != 0 {
		return conflictIntent("Operation ID belongs to an intent preview."), true
	}
	drawing := s.session.RoomTag() + "/" + staged.Input.Drawing
	written := false
	pending := false
	reserveFailed := false
	previous := state.Drawings[drawing]
	addMetadata := func(outcome agentroom.Outcome) agentroom.Outcome {
		outcome.IntentIDs = staged.Preview.Identities
		outcome.IntentTargets = staged.Preview.Targets
		outcome.Preserved = staged.Preview.Preserved
		if outcome.Code == "NOOP" || outcome.LocalApplied {
			satisfied := len(outcome.Preserved) == 0
			outcome.SemanticSatisfied = &satisfied
		}
		return outcome
	}
	if stale := staleIntentRecords(state.Drawings[drawing], staged); len(stale) > 0 {
		commit := addMetadata(agentroom.Outcome{Code: "CONFLICT", Operation: draft.Operation, RoomTag: s.session.RoomTag(), Conflicts: stale, Gap: "An intent record changed after preview. Reread and preview with a new operation ID."})
		state.Operations[draft.Operation] = intentOperation{Drawing: drawing, Input: staged.Input, Result: commit}
		delete(state.Resolved, draft.Operation)
		if err := s.saveIntents(state); err != nil {
			return response{Code: "JOURNAL_UNAVAILABLE", Data: commit}, true
		}
		delete(s.intentPlans, draft.Operation)
		return response{Code: commit.Code, Data: commit}, true
	}
	commit, err := s.session.Commit(ctx, staged.Plan, func(outcome agentroom.Outcome) error {
		current := maps.Clone(state.Drawings[drawing])
		if current == nil {
			current = make(map[string]agentroom.IntentRecord)
		}
		for logical, value := range staged.Preview.Next {
			if outcome.LocalApplied {
				value.Local = outcome.LocalIntentFields(value.Native)
				if value.Local == nil {
					return errors.New("missing local intent fields")
				}
				value.Pending = ""
				value.LocalOperation = outcome.Operation
			} else if len(outcome.Effects) != 0 {
				value.Pending = outcome.Operation
			}
			current[logical] = value
		}
		state.Drawings[drawing] = current
		state.Operations[draft.Operation] = intentOperation{Drawing: drawing, Input: staged.Input, Result: addMetadata(outcome)}
		delete(state.Resolved, draft.Operation)
		err := s.saveIntents(state)
		written = err == nil
		pending = written && outcome.QueuePending
		reserveFailed = err != nil
		return err
	})
	commit = addMetadata(commit)
	if err != nil {
		code := agentroom.Code(err)
		if reserveFailed {
			code = "JOURNAL_UNAVAILABLE"
		}
		return response{Code: code, Data: commit}, true
	}
	if !written || pending {
		// A stale preflight or disconnect consumes the operation ID without
		// promoting any declaration or establishing a verified baseline.
		if pending && commit.Frames == 0 {
			if previous == nil {
				delete(state.Drawings, drawing)
			} else {
				state.Drawings[drawing] = previous
			}
		}
		state.Operations[draft.Operation] = intentOperation{Drawing: drawing, Input: staged.Input, Result: commit}
		delete(state.Resolved, draft.Operation)
		if err := s.saveIntents(state); err != nil {
			if pending {
				return response{Code: "UNCONFIRMED", Message: "The submission remains reserved. Reread before previewing another edit.", Data: commit}, true
			}
			return response{Code: "JOURNAL_UNAVAILABLE", Data: commit}, true
		}
	}
	delete(s.intentPlans, draft.Operation)
	return response{Code: commit.Code, Data: commit}, true
}

func staleIntentRecords(records map[string]agentroom.IntentRecord, staged stagedIntent) []string {
	var ids []string
	for logical, prior := range staged.Prior {
		if !reflect.DeepEqual(records[logical], prior) {
			ids = append(ids, staged.Preview.Identities[logical])
		}
	}
	slices.Sort(ids)
	return ids
}

func (s *service) verifyIntent(ctx context.Context, input json.RawMessage) response {
	var req struct {
		Operation string `json:"operation_id"`
		Peer      string `json:"observer_socket"`
		Source    string `json:"initial_source_socket,omitempty"`
	}
	if exactJSON(input, &req) != nil || !journalID.MatchString(req.Operation) || req.Peer == "" {
		return response{Code: "INVALID_INPUT"}
	}
	state, err := s.loadIntents()
	if err != nil {
		return journalUnavailable(req.Operation)
	}
	op, ok := state.Operations[req.Operation]
	if !ok || op.Result.RoomTag != s.session.RoomTag() {
		return response{Code: "UNKNOWN_OPERATION"}
	}
	if op.Evidence != nil {
		return response{Code: "OBSERVED", Message: "Returning recorded independent evidence.", Data: op.Evidence}
	}
	if len(op.Result.Effects) == 0 || !op.Result.MayHaveQueuedUpdate() && !op.Result.IsLocalEdit() {
		return response{Code: "UNCONFIRMED", Data: agentroom.Outcome{Code: "UNCONFIRMED", Operation: req.Operation, Gap: "No attributable native edit batch."}}
	}
	data, err := json.Marshal(readbackInput{Data: op.Result, Source: req.Source})
	if err != nil {
		return responseError(err)
	}
	wire, err := exchangeLocal(ctx, req.Peer, request{Command: "readback", Input: data})
	if err != nil {
		return response{Code: "UNCONFIRMED", Data: agentroom.Outcome{Code: "UNCONFIRMED", Operation: req.Operation, Gap: "The independent observer socket is unavailable."}}
	}
	var proof struct {
		Data agentroom.Outcome `json:"data"`
	}
	if json.Unmarshal(wire, &proof) != nil || proof.Data.Operation != req.Operation {
		return response{Code: "UNCONFIRMED", Data: agentroom.Outcome{Code: "UNCONFIRMED", Operation: req.Operation, Gap: "The independent observer did not return operation evidence."}}
	}
	evidence := proof.Data
	if evidence.Code != "OBSERVED" || evidence.RoomTag != op.Result.RoomTag || evidence.Sender != op.Result.Sender ||
		evidence.Observer == "" || evidence.Observer == op.Result.Sender || !fullEvidence(op.Result, evidence) {
		evidence.Code = "UNCONFIRMED"
		return response{Code: evidence.Code, Data: evidence}
	}
	for logical, id := range op.Result.IntentIDs {
		record := state.Drawings[op.Drawing][logical]
		fields := evidence.VerifiedBaseline[logical]
		local := op.Result.IsLocalEdit() && record.Pending == "" && record.Local != nil &&
			(record.LocalOperation == req.Operation || record.LocalOperation == "" && reflect.DeepEqual(record.Local, fields))
		if fields == nil || record.Native != id || record.Pending != req.Operation && !local {
			return conflictIntent("Intent ownership or observed dependencies changed before verification.")
		}
		record.Baseline = fields
		record.Local, record.LocalOperation = nil, ""
		record.Pending = ""
		state.Drawings[op.Drawing][logical] = record
	}
	op.Evidence = &evidence
	state.Operations[req.Operation] = op
	if err := s.saveIntents(state); err != nil {
		return journalUnavailable(req.Operation)
	}
	return response{Code: "OBSERVED", Data: evidence}
}

func fullEvidence(expected, actual agentroom.Outcome) bool {
	if len(expected.Effects) != len(actual.Items) {
		return false
	}
	for i, effect := range expected.Effects {
		item := actual.Items[i]
		if item.ID != effect.ID || item.ObservedToken != effect.Token || !item.Independent || !item.Satisfied || item.At == nil {
			return false
		}
	}
	return true
}
