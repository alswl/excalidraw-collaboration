package agentroom

import (
	"context"
	"errors"
	"slices"
	"time"
)

type SelectionOptions struct {
	Mode           string
	Host           bool
	AllowSummary   bool
	AllowPreview   bool
	FallbackAgent  bool
	Budget         time.Duration
	DecisionBudget time.Duration
	AgentBudget    time.Duration
}

// CandidateSummary is the complete disclosure schema. Room and element IDs,
// text, files, and raw scene data never enter this representation.
type CandidateSummary struct {
	ID          string `json:"id"`
	Offset      [2]int `json:"label_center_relative_to_midpoint"`
	LabelSize   [2]int `json:"label_size"`
	Segment     [2]int `json:"arrow_vector"`
	Placeholder string `json:"text_placeholder"`
}

type SelectionAttempt struct {
	Selector  string         `json:"selector"`
	Reason    string         `json:"reason"`
	ElapsedMS int64          `json:"elapsed_ms"`
	Usage     *DecisionUsage `json:"usage,omitempty"`
}

type SelectionResult struct {
	Selector   string             `json:"selector"`
	Choice     string             `json:"choice,omitempty"`
	Fallback   []string           `json:"fallback,omitempty"`
	Attempts   []SelectionAttempt `json:"attempts,omitempty"`
	ModelCalls int                `json:"model_calls"`
	BudgetMS   int64              `json:"budget_ms,omitempty"`
	ElapsedMS  int64              `json:"elapsed_ms"`
}

type HostChallenge struct {
	Deadline    time.Time          `json:"deadline"`
	Candidates  []CandidateSummary `json:"candidates"`
	Constraints []string           `json:"constraints"`
}

type SelectionState struct {
	Result           SelectionResult
	Challenge        *HostChallenge
	candidates       []CandidateSummary
	start, hostStart time.Time
}

type SelectionFailure string

func (f SelectionFailure) Error() string { return string(f) }

type DecisionUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}
type DecisionReply struct {
	Choice string
	Usage  *DecisionUsage
}
type DecisionAttempt func(context.Context, []CandidateSummary, bool) (DecisionReply, error)

func StartSelection(ctx context.Context, candidates []CandidateSummary, options SelectionOptions, start time.Time, decision DecisionAttempt) SelectionState {
	state := SelectionState{candidates: candidates, start: start, Result: SelectionResult{Selector: "local"}}
	if len(candidates) < 2 {
		return state.local(start)
	}
	budget := options.Budget
	if budget <= 0 {
		budget = 800 * time.Millisecond
		if options.Host && (options.Mode == "agent" || options.FallbackAgent) {
			budget = 30 * time.Second
		}
	}
	deadline := start.Add(budget)
	state.Result.BudgetMS = budget.Milliseconds()
	if options.Mode == "decision" {
		switch {
		case !time.Now().Before(deadline):
			state.Result.Fallback = append(state.Result.Fallback, "budget_exhausted")
			return state.local(time.Now())
		case !options.AllowSummary:
			state.Result.Fallback = append(state.Result.Fallback, "authorization_required")
			return state.local(time.Now())
		case decision == nil:
			state.Result.Fallback = append(state.Result.Fallback, "missing_credentials")
		default:
			cap := options.DecisionBudget
			if cap <= 0 {
				cap = 800 * time.Millisecond
			}
			began := time.Now()
			cutoff := minTime(deadline, began.Add(cap))
			attemptCtx, cancel := context.WithDeadline(ctx, cutoff)
			type reply struct {
				value DecisionReply
				err   error
				at    time.Time
			}
			responses := make(chan reply, 1)
			go func() {
				value, err := decision(attemptCtx, candidates, options.AllowPreview)
				responses <- reply{value, err, time.Now()}
			}()
			var answer reply
			select {
			case answer = <-responses:
			case <-attemptCtx.Done():
				answer = reply{err: attemptCtx.Err(), at: time.Now()}
			}
			cancel()
			choice, err := answer.value.Choice, answer.err
			reason := "selected"
			var f SelectionFailure
			switch {
			case !answer.at.Before(cutoff) || errors.Is(err, context.DeadlineExceeded):
				reason = "timeout"
			case errors.As(err, &f):
				reason = string(f)
			case err != nil:
				reason = "provider_error"
			case choice == "":
				reason = "abstained"
			case !state.eligible(choice):
				reason = "invalid_choice"
			}
			if reason != "missing_credentials" {
				state.Result.ModelCalls++
			}
			state.Result.Attempts = append(state.Result.Attempts, SelectionAttempt{Selector: "decision", Reason: reason, ElapsedMS: time.Since(began).Milliseconds(), Usage: answer.value.Usage})
			if reason == "selected" {
				state.Result.Selector = "decision"
				state.Result.Choice = choice
				state.Result.ElapsedMS = time.Since(start).Milliseconds()
				return state
			}
			state.Result.Fallback = append(state.Result.Fallback, reason)
		}
	}
	if options.Mode == "agent" || options.Mode == "decision" && options.FallbackAgent {
		now := time.Now()
		if !options.Host {
			state.Result.Fallback = append(state.Result.Fallback, "host_unavailable")
		} else if !now.Before(deadline) {
			state.Result.Fallback = append(state.Result.Fallback, "budget_exhausted")
		} else {
			hostLimit := options.AgentBudget
			if hostLimit <= 0 {
				hostLimit = 30 * time.Second
			}
			state.hostStart = now
			state.Challenge = &HostChallenge{
				Deadline: minTime(deadline, now.Add(hostLimit)), Candidates: slices.Clone(candidates),
				Constraints: []string{"Only the annotation position may vary.", "Candidates already pass bounds, binding and overlap checks.", "Return a listed candidate ID or abstain."},
			}
			return state
		}
	}
	return state.local(time.Now())
}

func (s SelectionState) Answer(choice string, now time.Time) SelectionState {
	if s.Challenge == nil {
		return s
	}
	reason := "selected"
	switch {
	case !now.Before(s.Challenge.Deadline):
		reason = "late"
		if choice == "" {
			reason = "timeout"
		}
	case choice == "":
		reason = "abstained"
	case !s.eligible(choice):
		reason = "invalid_choice"
	}
	s.Challenge = nil
	s.Result.ModelCalls++
	s.Result.Attempts = append(s.Result.Attempts, SelectionAttempt{Selector: "agent", Reason: reason, ElapsedMS: max(0, now.Sub(s.hostStart).Milliseconds())})
	if reason == "selected" {
		s.Result.Choice = choice
		s.Result.Selector = "agent"
		s.Result.ElapsedMS = max(0, now.Sub(s.start).Milliseconds())
		return s
	}
	s.Result.Fallback = append(s.Result.Fallback, reason)
	return s.local(now)
}

func (s SelectionState) local(now time.Time) SelectionState {
	s.Result.ElapsedMS = max(0, now.Sub(s.start).Milliseconds())
	if len(s.candidates) > 0 {
		s.Result.Choice = s.candidates[0].ID
	}
	return s
}
func (s SelectionState) eligible(choice string) bool {
	return slices.ContainsFunc(s.candidates, func(c CandidateSummary) bool { return c.ID == choice })
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
