package agentroom

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestSelectorSharedBudget(t *testing.T) {
	tests := []struct {
		name                   string
		options                SelectionOptions
		failure                string
		wantHost, wantProvider bool
	}{
		{"local", SelectionOptions{}, "", false, false},
		{"standalone agent", SelectionOptions{Mode: "agent", Host: true}, "", true, false},
		{"agent missing", SelectionOptions{Mode: "agent"}, "", false, false},
		{"decision denied", SelectionOptions{Mode: "decision"}, "", false, false},
		{"decision fallback local", SelectionOptions{Mode: "decision", AllowSummary: true, Host: true}, "throttled", false, true},
		{"authorized shared fallback", SelectionOptions{Mode: "decision", AllowSummary: true, Host: true, FallbackAgent: true}, "invalid_choice", true, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tries := 0
			attempt := func(context.Context, []CandidateSummary, bool) (DecisionReply, error) {
				tries++
				if tc.failure != "" {
					return DecisionReply{}, SelectionFailure(tc.failure)
				}
				return DecisionReply{Choice: "c2"}, nil
			}
			now := time.Now()
			state := StartSelection(context.Background(), []CandidateSummary{{ID: "c1"}, {ID: "c2"}}, tc.options, now, attempt)
			if (state.Challenge != nil) != tc.wantHost || (tries > 0) != tc.wantProvider || tries > 1 {
				t.Fatalf("host or outbound mismatch: %+v tries=%d", state, tries)
			}
			if state.Challenge != nil {
				state = state.Answer("c2", time.Now())
				if state.Result.Choice != "c2" {
					t.Fatalf("host answer: %+v", state.Result)
				}
			}
		})
	}
}

func TestSelectorRejectsLateAndInvalidChoices(t *testing.T) {
	now := time.Now()
	candidates := []CandidateSummary{{ID: "c1"}, {ID: "c2"}}
	for _, answer := range []struct {
		value, want string
		at          time.Time
	}{
		{"c2", "late", now.Add(20 * time.Millisecond)},
		{"bad", "invalid_choice", now},
		{"", "abstained", now},
	} {
		s := StartSelection(context.Background(), candidates, SelectionOptions{Mode: "agent", Host: true, Budget: 10 * time.Millisecond, AgentBudget: 10 * time.Millisecond}, now, nil)
		got := s.Answer(answer.value, answer.at)
		if got.Result.Choice != "c1" || !reflect.DeepEqual(got.Result.Fallback, []string{answer.want}) {
			t.Fatalf("answer %q: %+v", answer.value, got.Result)
		}
	}
	tries := 0
	late := func(context.Context, []CandidateSummary, bool) (DecisionReply, error) {
		tries++
		time.Sleep(40 * time.Millisecond)
		return DecisionReply{Choice: "c2"}, nil
	}
	s := StartSelection(context.Background(), candidates, SelectionOptions{Mode: "decision", AllowSummary: true, Budget: 10 * time.Millisecond, FallbackAgent: true, Host: true}, time.Now(), late)
	if s.Challenge != nil || s.Result.Choice != "c1" || s.Result.ModelCalls != 1 {
		t.Fatalf("shared expired budget accepted a late result: %+v", s)
	}
}

func TestSoleAndEmptyCandidatesSkipSelection(t *testing.T) {
	failCall := func(context.Context, []CandidateSummary, bool) (DecisionReply, error) {
		t.Error("selector called with no choice to make")
		return DecisionReply{}, errors.New("unexpected attempt")
	}
	opts := SelectionOptions{Mode: "decision", AllowSummary: true, Host: true, FallbackAgent: true}
	for _, candidates := range [][]CandidateSummary{nil, {{ID: "c2"}}} {
		result := StartSelection(context.Background(), candidates, opts, time.Now(), failCall)
		if result.Challenge != nil || result.Result.ModelCalls != 0 || len(candidates) == 1 && result.Result.Choice != "c2" {
			t.Fatalf("choice gate: %+v", result)
		}
	}
}
