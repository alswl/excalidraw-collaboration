package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

type selectionFlags struct {
	Mode          string `json:"mode,omitempty"`
	Decision      string `json:"decision,omitempty"`
	Preview       bool   `json:"preview,omitempty"`
	Host          bool   `json:"host,omitempty"`
	FallbackAgent bool   `json:"fallback_agent,omitempty"`
	BudgetMS      int    `json:"budget_ms,omitempty"`
	DecisionMS    int    `json:"decision_ms,omitempty"`
	AgentMS       int    `json:"agent_ms,omitempty"`
}

func (f selectionFlags) options(fastProvider string) (agentroom.SelectionOptions, string, error) {
	if f.Mode != "" && f.Mode != "fast" && f.Mode != "local" && f.Mode != "agent" ||
		f.Decision != "" && (!validDecisionProvider(f.Decision) || f.Mode == "agent") ||
		f.Decision == "" && (f.Preview || f.FallbackAgent) ||
		f.Decision == "typesafe" && (f.Preview || f.FallbackAgent) ||
		f.Mode == "fast" && f.FallbackAgent ||
		f.BudgetMS < 0 || f.BudgetMS > 120_000 || f.AgentMS < 0 || f.AgentMS > 120_000 ||
		f.DecisionMS < 0 || f.DecisionMS > 8_000 {
		return agentroom.SelectionOptions{}, "", errors.New("invalid selector flags")
	}
	mode := f.Mode
	provider := f.Decision
	if provider == "" && (mode == "" || mode == "fast") && !f.Host {
		provider = fastProvider
	}
	if provider != "" {
		mode = "decision"
	}
	return agentroom.SelectionOptions{
		Mode: mode, Host: f.Host, AllowSummary: provider != "", AllowPreview: f.Preview, FallbackAgent: f.FallbackAgent,
		Budget: time.Duration(f.BudgetMS) * time.Millisecond, DecisionBudget: time.Duration(f.DecisionMS) * time.Millisecond,
		AgentBudget: time.Duration(f.AgentMS) * time.Millisecond,
	}, provider, nil
}

func validDecisionProvider(provider string) bool {
	return provider == "openai" || provider == "typesafe"
}

type selectionJob struct {
	Input     agentroom.LayoutRequest
	Flags     selectionFlags
	Set       agentroom.LayoutSet
	State     agentroom.SelectionState
	Challenge string
	Plan      *agentroom.Plan
}

func (s *service) selectionPath(operation string) string {
	return filepath.Join(s.journal, operation+".selection")
}

func (s *service) layout(ctx context.Context, req request) response {
	var input agentroom.LayoutRequest
	if exactJSON(req.Input, &input) != nil || !journalID.MatchString(input.Operation) {
		return response{Code: "INVALID_INPUT"}
	}
	options, provider, err := req.Selection.options(s.fastProvider)
	if err != nil {
		return response{Code: "INVALID_SELECTION_OPTIONS"}
	}
	_, selectionErr := os.Stat(s.selectionPath(input.Operation))
	if selectionErr != nil && !errors.Is(selectionErr, os.ErrNotExist) {
		return journalUnavailable(input.Operation)
	}
	if current := s.selections[input.Operation]; current != nil {
		if current.Flags != req.Selection || !reflect.DeepEqual(current.Input, input) {
			return conflictIntent("Operation ID already names a different layout preview.")
		}
		if current.Plan != nil {
			return selectionPreview(*current.Plan, current.State.Result)
		}
		if current.State.Challenge != nil && time.Now().Before(current.State.Challenge.Deadline) {
			return response{Code: "CHOICE_ALREADY_REQUESTED", Message: "Answer the original host challenge once, or abstain."}
		}
		current.State = current.State.Answer("", time.Now())
		return s.finishSelection(ctx, current)
	}
	if _, exists := s.plans[input.Operation]; exists {
		return conflictIntent("Operation ID belongs to another preview.")
	}
	if len(s.selections) >= 128 {
		return response{Code: "PLAN_LIMIT"}
	}
	if previous, handled := s.intentWrite(ctx, "preview", agentroom.Draft{Operation: input.Operation}); handled {
		return previous
	}
	for _, file := range []string{
		filepath.Join(s.journal, input.Operation+".json"),
		filepath.Join(s.journal, input.Operation+".json.storage"),
		s.nativeMovePath(input.Operation),
	} {
		if _, err := os.Stat(file); err == nil {
			return conflictIntent("Operation ID belongs to another submission.")
		} else if !errors.Is(err, os.ErrNotExist) {
			return journalUnavailable(input.Operation)
		}
	}
	if selectionErr == nil {
		return response{Code: "PREVIEW_REQUIRED", Message: "A selector was already offered this operation. Use a new operation ID for a fresh preview."}
	}
	view, err := s.session.Snapshot(ctx)
	if err != nil {
		return responseError(err)
	}
	set, conflicts, err := input.Build(view, s.session.RoomTag())
	if err != nil {
		return response{Code: agentroom.Code(err), Message: layoutErrorMessage(agentroom.Code(err)), Data: map[string]any{"operation_id": input.Operation, "conflict_ids": conflicts}}
	}
	if set.Noop == nil && len(set.Candidates) == 0 {
		return response{Code: "NO_LEGAL_CANDIDATES", Data: map[string]any{"operation_id": input.Operation, "reasons": set.Reasons}}
	}
	job := &selectionJob{Input: input, Flags: req.Selection, Set: set}
	if s.selections == nil {
		s.selections = make(map[string]*selectionJob)
	}
	s.selections[input.Operation] = job
	if set.Noop != nil {
		job.State.Result = agentroom.SelectionResult{Selector: "local"}
		return s.finishSelection(ctx, job)
	}
	if choice := s.cachedChoice(input); choice != "" {
		if _, legal := set.Choice(choice); legal {
			job.State.Result = agentroom.SelectionResult{Selector: "reused", Choice: choice}
			return s.finishSelection(ctx, job)
		}
	}
	if len(set.Candidates) > 1 && (options.Mode == "decision" || options.Mode == "agent" && options.Host) {
		// Reserve before any model or host receives a candidate. Reloading
		// the daemon cannot retry disclosure for this operation ID.
		if err := privateWrite(s.selectionPath(input.Operation), []byte("selector-attempt\n")); err != nil {
			delete(s.selections, input.Operation)
			return journalUnavailable(input.Operation)
		}
	}
	attempt := s.decision
	if provider == "typesafe" {
		attempt = s.jev
	}
	job.State = agentroom.StartSelection(ctx, set.Summaries(), options, time.Now(), attempt)
	if job.State.Challenge != nil {
		fresh, err := s.session.Snapshot(ctx)
		if err != nil {
			delete(s.selections, input.Operation)
			return responseError(err)
		}
		if conflicts := set.Conflicts(fresh); len(conflicts) > 0 {
			return s.selectionConflict(job, conflicts)
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		job.Challenge = hex.EncodeToString(nonce[:])
		return response{Code: "OK", Data: struct {
			State       string `json:"state"`
			ChallengeID string `json:"challenge_id"`
			*agentroom.HostChallenge
			Previous agentroom.SelectionResult `json:"selection"`
		}{"awaiting_host", job.Challenge, job.State.Challenge, job.State.Result}}
	}
	return s.finishSelection(ctx, job)
}

func layoutErrorMessage(code string) string {
	if code == "LAYOUT_ADJUSTMENT_REQUIRED" {
		return "An existing label requires an explicit adjust_label_id and a current token before an edit."
	}
	return ""
}

func (s *service) choose(ctx context.Context, raw json.RawMessage) response {
	var input struct {
		Challenge string `json:"challenge_id"`
		Choice    string `json:"candidate_id"`
	}
	if exactJSON(raw, &input) != nil || len(input.Challenge) != 32 {
		return response{Code: "INVALID_INPUT"}
	}
	for _, job := range s.selections {
		if job.Challenge != input.Challenge || job.State.Challenge == nil {
			continue
		}
		job.State = job.State.Answer(input.Choice, time.Now())
		job.Challenge = ""
		return s.finishSelection(ctx, job)
	}
	return response{Code: "STALE_HOST_ANSWER", Message: "The host challenge has expired, already been answered, or belongs to another session."}
}

func (s *service) finishSelection(ctx context.Context, job *selectionJob) response {
	fresh, err := s.session.Snapshot(ctx)
	if err != nil {
		delete(s.selections, job.Input.Operation)
		return responseError(err)
	}
	if conflicts := job.Set.Conflicts(fresh); len(conflicts) > 0 {
		return s.selectionConflict(job, conflicts)
	}
	draft := job.Set.Noop
	if draft == nil {
		selected, ok := job.Set.Choice(job.State.Result.Choice)
		if !ok {
			delete(s.selections, job.Input.Operation)
			return response{Code: "NO_LEGAL_CANDIDATES", Data: job.State.Result}
		}
		draft = &selected
	}
	preview, err := s.session.Preview(ctx, *draft)
	if err != nil {
		delete(s.selections, job.Input.Operation)
		return response{Code: agentroom.Code(err), Data: map[string]any{"plan": preview, "selection": job.State.Result}}
	}
	if len(s.plans) >= 128 {
		delete(s.selections, job.Input.Operation)
		return response{Code: "PLAN_LIMIT"}
	}
	if job.State.Result.Choice != "" {
		if err := s.saveChoice(job.Input, job.State.Result.Choice); err != nil {
			delete(s.selections, job.Input.Operation)
			return journalUnavailable(job.Input.Operation)
		}
	}
	preview = preview.WithSelection(job.State.Result)
	job.Plan = &preview
	s.plans[job.Input.Operation] = preview
	return selectionPreview(preview, job.State.Result)
}

func (s *service) selectionConflict(job *selectionJob, ids []string) response {
	delete(s.selections, job.Input.Operation)
	trace := job.State.Result
	trace.Choice = ""
	trace.Fallback = append(trace.Fallback, "dependencies_changed")
	return response{Code: "CONFLICT", Data: map[string]any{
		"operation_id": job.Input.Operation, "conflict_ids": ids, "selection": trace, "write_frames": 0,
	}}
}

func selectionPreview(plan agentroom.Plan, trace agentroom.SelectionResult) response {
	return response{Code: "OK", Data: struct {
		agentroom.Plan
		Selection agentroom.SelectionResult `json:"selection"`
	}{plan, trace}}
}

func (s *service) choicePath(request agentroom.LayoutRequest) string {
	request.Operation = ""
	request.Depends = nil
	normalized, _ := json.Marshal(request)
	key := sha256.Sum256(append([]byte(s.session.RoomTag()+"/"), normalized...))
	return filepath.Join(s.journal, ".choice-"+hex.EncodeToString(key[:])+".json")
}

type savedChoice struct {
	ID string `json:"candidate_id"`
}

func (s *service) cachedChoice(request agentroom.LayoutRequest) string {
	file, err := os.Open(s.choicePath(request))
	if err != nil {
		return ""
	}
	defer func() { _ = file.Close() }()
	var choice savedChoice
	if readJSON(file, &choice) != nil {
		return ""
	}
	return choice.ID
}

func (s *service) saveChoice(request agentroom.LayoutRequest, choice string) error {
	data, err := json.Marshal(savedChoice{choice})
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(s.journal, ".choice-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), s.choicePath(request))
}
