package agentroom

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDecisionFixtureDisclosure(t *testing.T) {
	for _, wantPreview := range []bool{false, true} {
		t.Run(map[bool]string{false: "summary", true: "preview"}[wantPreview], func(t *testing.T) {
			var calls atomic.Int64
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				var request struct {
					Model string
					Input []struct {
						Content []struct {
							Type string
							URL  string `json:"image_url"`
						}
					}
					Questions []struct {
						Type    string
						Name    string
						Choices []struct{ Value string }
					}
				}
				if json.Unmarshal(body, &request) != nil || r.Method != "POST" || r.URL.Path != "/v1/decisions" ||
					request.Model != "gpt-6-luna" || len(request.Questions) != 1 || request.Questions[0].Type != "choice" {
					t.Error("invalid fixed-choice wire request")
				}
				images := 0
				for _, msg := range request.Input {
					for _, part := range msg.Content {
						if part.Type == "input_image" {
							images++
							if !strings.HasPrefix(part.URL, "data:image/png;base64,iVBORw0KGgo") {
								t.Error("nonlocal image in disclosure")
							}
						}
					}
				}
				if len(request.Questions) != 1 || len(request.Questions[0].Choices) != 3 ||
					(wantPreview && images != 2) || (!wantPreview && images != 0) ||
					strings.Contains(string(body), "fixture-only") {
					t.Error("unexpected disclosed payload")
				}
				_, _ = io.WriteString(w, `{"answers":[{"type":"choice","name":"layout","choice":"c2"}]}`)
			}))
			defer backend.Close()
			decision := decisionClient(backend.Client(), backend.URL+"/v1/decisions", func() string { return "fixture-only" })
			candidates := []CandidateSummary{
				{ID: "c1", LabelSize: [2]int{50, 25}, Segment: [2]int{250, 0}, Placeholder: "LABEL"},
				{ID: "c2", Offset: [2]int{-62, 0}, LabelSize: [2]int{50, 25}, Segment: [2]int{250, 0}, Placeholder: "LABEL"},
			}
			state := StartSelection(context.Background(), candidates, SelectionOptions{Mode: "decision", AllowSummary: true, AllowPreview: wantPreview}, time.Now(), decision)
			if state.Result.Choice != "c2" || state.Result.ModelCalls != 1 || calls.Load() != 1 {
				t.Fatalf("selection: %+v calls=%d", state, calls.Load())
			}
		})
	}
}

func TestDecisionFixtureFailurePaths(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		reason string
	}{
		{"throttle", 429, "", "throttled"},
		{"invalid ID", 200, `{"answers":[{"type":"choice","name":"layout","choice":"not-offered"}]}`, "invalid_choice"},
		{"refusal", 200, `{"answers":[{"type":"refusal","name":"layout"}]}`, "refused"},
		{"abstain", 200, `{"answers":[{"type":"choice","name":"layout","choice":"abstain"}]}`, "abstained"},
		{"malformed", 200, `{"answers":[{"type":"choice","name":"other","choice":"c2"}]}`, "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer backend.Close()
			opts := SelectionOptions{Mode: "decision", AllowSummary: true}
			state := StartSelection(context.Background(), []CandidateSummary{{ID: "c1"}, {ID: "c2"}}, opts, time.Now(),
				decisionClient(backend.Client(), backend.URL, func() string { return "fixture-only" }))
			if calls.Load() != 1 || state.Result.ModelCalls != 1 || state.Result.Choice != "c1" ||
				len(state.Result.Fallback) != 1 || state.Result.Fallback[0] != tc.reason {
				t.Fatalf("unexpected fallback: %+v", state)
			}
		})
	}
	credentialless := decisionClient(nil, "http://unused.invalid", func() string { return "" })
	state := StartSelection(context.Background(), []CandidateSummary{{ID: "c1"}, {ID: "c2"}}, SelectionOptions{Mode: "decision", AllowSummary: true}, time.Now(), credentialless)
	if state.Result.ModelCalls != 0 || state.Result.Choice != "c1" || state.Result.Fallback[0] != "missing_credentials" {
		t.Fatalf("credential check: %+v", state)
	}
}
