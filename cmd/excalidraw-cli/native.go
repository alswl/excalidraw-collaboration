package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

func (s *service) nativePreview(ctx context.Context, req request) response {
	snapshot, err := s.session.Snapshot(ctx)
	if err != nil {
		return responseError(err)
	}
	if snapshot.State != "ready" {
		return response{Code: "UNSYNCED"}
	}
	var draft agentroom.Draft
	var conflicts []string
	var move *resolvedNativeMove
	switch req.Command {
	case "edit":
		var edit agentroom.NativeEdit
		if exactJSON(req.Input, &edit) != nil || !journalID.MatchString(edit.Operation) {
			return response{Code: "INVALID_INPUT"}
		}
		saved, exists, readErr := s.loadNativeMove(edit.Operation)
		if readErr != nil {
			return journalUnavailable(edit.Operation)
		}
		if exists {
			if saved.Room != s.session.RoomTag() || !reflect.DeepEqual(saved.Request, edit) {
				return response{Code: "CONFLICT", Message: "This operation ID already names a fixed relative move."}
			}
			draft = saved.Draft.RestoreNativeMove()
		} else {
			draft, conflicts, err = edit.Draft(snapshot, s.session.RoomTag())
			if edit.Kind == "move" && (edit.DX != nil || edit.DY != nil) {
				move = &resolvedNativeMove{Room: s.session.RoomTag(), Request: edit, Draft: draft}
			}
		}
	case "undo":
		var input struct {
			Operation string `json:"operation_id"`
			Original  string `json:"original_operation_id"`
		}
		if exactJSON(req.Input, &input) != nil || !journalID.MatchString(input.Original) || input.Original == input.Operation {
			return response{Code: "INVALID_INPUT"}
		}
		original, ok, readErr := s.submittedOutcome(input.Original)
		if readErr != nil {
			return journalUnavailable(input.Original)
		}
		if !ok || original.Undo == nil {
			return response{Code: "UNDO_UNAVAILABLE", Message: "Choose an operation from this session's local journal."}
		}
		draft, conflicts, err = original.Undo.Draft(input.Operation, snapshot)
	case "import":
		var input agentroom.NativeImport
		if exactJSON(req.Input, &input) != nil {
			return response{Code: "INVALID_INPUT"}
		}
		draft, err = input.Draft(snapshot, s.session.RoomTag())
	}
	if err != nil {
		return response{Code: agentroom.Code(err), Data: map[string]any{"operation_id": draft.Operation, "conflict_ids": conflicts}}
	}
	if !journalID.MatchString(draft.Operation) {
		return response{Code: "INVALID_INPUT"}
	}
	if result, handled := s.intentWrite(ctx, "preview", draft); handled {
		return result
	}
	if _, err := os.Stat(filepath.Join(s.journal, draft.Operation+".json")); err == nil {
		return response{Code: "CONFLICT", Message: "This operation ID already has a submission record."}
	} else if !errors.Is(err, os.ErrNotExist) {
		return journalUnavailable(draft.Operation)
	}
	if _, err := os.Stat(filepath.Join(s.journal, draft.Operation+".json.storage")); err == nil {
		return conflictIntent("Operation ID already belongs to a storage attempt.")
	} else if !errors.Is(err, os.ErrNotExist) {
		return journalUnavailable(draft.Operation)
	}
	if req.Command != "edit" {
		if _, exists, err := s.loadNativeMove(draft.Operation); err != nil {
			return journalUnavailable(draft.Operation)
		} else if exists {
			return response{Code: "CONFLICT", Message: "This operation ID belongs to a fixed relative move."}
		}
	}
	if s.selections[draft.Operation] != nil {
		return conflictIntent("Operation ID names a layout preview.")
	}
	if _, err := os.Stat(s.selectionPath(draft.Operation)); err == nil {
		return conflictIntent("Operation ID already names a selector attempt.")
	} else if !errors.Is(err, os.ErrNotExist) {
		return journalUnavailable(draft.Operation)
	}

	result := s.stage(ctx, draft)
	if result.Code == "OK" && move != nil {
		data, err := json.Marshal(move)
		if err != nil || privateWrite(s.nativeMovePath(draft.Operation), data) != nil {
			delete(s.plans, draft.Operation)
			return journalUnavailable(draft.Operation)
		}
	}
	return result
}

func (s *service) submittedOutcome(operation string) (agentroom.Outcome, bool, error) {
	var outcome agentroom.Outcome
	file, err := os.Open(filepath.Join(s.journal, operation+".json"))
	if err == nil {
		defer func() { _ = file.Close() }()
		if err := readJSON(file, &outcome); err != nil {
			return outcome, false, err
		}
		if outcome.Operation != operation {
			return outcome, false, errors.New("operation journal ID mismatch")
		}
		return outcome, outcome.RoomTag == s.session.RoomTag(), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return outcome, false, err
	}
	state, err := s.loadIntents()
	if err != nil {
		return outcome, false, err
	}
	op, ok := state.Operations[operation]
	return op.Result, ok && op.Result.RoomTag == s.session.RoomTag(), nil
}

type resolvedNativeMove struct {
	Room    string               `json:"room"`
	Request agentroom.NativeEdit `json:"request"`
	Draft   agentroom.Draft      `json:"draft"`
}

func (s *service) nativeMovePath(operation string) string {
	return filepath.Join(s.journal, operation+".move")
}

func (s *service) loadNativeMove(operation string) (resolvedNativeMove, bool, error) {
	var move resolvedNativeMove
	file, err := os.Open(s.nativeMovePath(operation))
	if errors.Is(err, os.ErrNotExist) {
		return move, false, nil
	}
	if err != nil {
		return move, false, err
	}
	defer func() { _ = file.Close() }()
	err = readJSON(file, &move)
	return move, true, err
}
