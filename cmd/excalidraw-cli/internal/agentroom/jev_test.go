package agentroom

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestJevFixtureContract(t *testing.T) {
	candidates := []CandidateSummary{
		{ID: "c1", LabelSize: [2]int{50, 25}, Segment: [2]int{250, 0}, Placeholder: "LABEL"},
		{ID: "c2", Offset: [2]int{62, 0}, LabelSize: [2]int{50, 25}, Segment: [2]int{250, 0}, Placeholder: "LABEL"},
	}
	for _, tc := range []struct {
		name, key, answer, fallback string
		status, calls               int
	}{
		{"choice", "fixture-jev", "c2", "", 200, 1},
		{"unknown choice", "fixture-jev", "outside", "invalid_choice", 200, 1},
		{"abstain", "fixture-jev", "abstain", "abstained", 200, 1},
		{"malformed", "fixture-jev", "", "invalid_response", 200, 1},
		{"throttle", "fixture-jev", "", "throttled", 429, 1},
		{"redirect", "fixture-jev", "", "provider_error", 307, 1},
		{"missing credential", "", "", "missing_credentials", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				var wire struct {
					Model     string
					State     []CandidateSummary
					Questions map[string]struct {
						Type, Instructions string
						Criteria           map[string]string
					}
				}
				decoder := json.NewDecoder(req.Body)
				decoder.DisallowUnknownFields()
				if err := decoder.Decode(&wire); err != nil {
					t.Errorf("Jev request: %v", err)
				}
				q := wire.Questions["layout"]
				if req.Method != http.MethodPost || req.URL.Path != "/v1/systemone" || req.Header.Get("Authorization") != "Bearer fixture-jev" ||
					req.Header.Get("Content-Type") != "application/json" || req.Header.Get("TypeSafe-Danger-Zone-Images") != "" ||
					wire.Model != "jev-latest" || !reflect.DeepEqual(wire.State, candidates) ||
					len(wire.Questions) != 1 || q.Type != "choice" || q.Instructions == "" ||
					len(q.Criteria) != 3 || q.Criteria["c1"] == "" || q.Criteria["c2"] == "" || q.Criteria["abstain"] == "" {
					t.Error("Jev request differs from the fixed Choice contract")
				}
				w.Header().Set("Location", "/unexpected")
				w.WriteHeader(tc.status)
				if tc.answer == "" {
					_, _ = io.WriteString(w, `{"answers":{"other":{"type":"choice","choice":"c2"}}}`)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model": "jev-fixture", "answers": map[string]any{"layout": map[string]any{"type": "choice", "choice": tc.answer}},
					"usage": DecisionUsage{InputTokens: 31, OutputTokens: 4},
				})
			}))
			defer backend.Close()
			client := jevClient(singleRequestClient(), backend.URL+"/v1/systemone", func() string { return tc.key })
			state := StartSelection(t.Context(), candidates, SelectionOptions{Mode: "decision", AllowSummary: true}, time.Now(), client)
			wantChoice := "c2"
			if tc.fallback != "" {
				wantChoice = "c1"
			}
			if state.Result.Choice != wantChoice || state.Result.ModelCalls != tc.calls || calls.Load() != int64(tc.calls) ||
				(tc.fallback != "" && !reflect.DeepEqual(state.Result.Fallback, []string{tc.fallback})) ||
				(tc.fallback == "" && (state.Result.Attempts[0].Usage == nil || state.Result.Attempts[0].Usage.InputTokens != 31)) {
				t.Fatalf("result: %+v calls=%d", state.Result, calls.Load())
			}
		})
	}
	if _, err := jevPayload(candidates, true); err == nil {
		t.Fatal("Jev accepted image preview disclosure")
	}
}

func TestJevFixtureDeadline(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
			_, _ = io.WriteString(w, `{"answers":{"layout":{"type":"choice","choice":"c2"}}}`)
		}
	}))
	defer backend.Close()
	client := jevClient(singleRequestClient(), backend.URL, func() string { return "fixture-jev" })
	state := StartSelection(context.Background(), []CandidateSummary{{ID: "c1"}, {ID: "c2"}}, SelectionOptions{
		Mode: "decision", AllowSummary: true, DecisionBudget: 30 * time.Millisecond,
	}, time.Now(), client)
	if state.Result.Choice != "c1" || !reflect.DeepEqual(state.Result.Fallback, []string{"timeout"}) || state.Result.ModelCalls != 1 {
		t.Fatalf("timeout result: %+v", state.Result)
	}
}
