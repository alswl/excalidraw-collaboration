package agentroom

import (
	"encoding/json"
	"net/http"
)

const jevEndpoint = "https://api.typesafe.ai/v1/systemone"

func NewTypeSafeJev(credential func() string) DecisionAttempt {
	return jevClient(singleRequestClient(), jevEndpoint, credential)
}

func jevClient(client *http.Client, endpoint string, credential func() string) DecisionAttempt {
	return choiceClient(client, endpoint, credential, jevPayload, decodeJev)
}

func jevPayload(candidates []CandidateSummary, allowPreview bool) ([]byte, error) {
	if allowPreview {
		return nil, SelectionFailure("invalid_preview")
	}
	criteria := map[string]string{"abstain": "No preference among the validated placements."}
	for _, candidate := range candidates {
		criteria[candidate.ID] = "Placement with ID " + candidate.ID + " in state."
	}
	return json.Marshal(map[string]any{
		"model": "jev-latest",
		"state": candidates,
		"questions": map[string]any{"layout": map[string]any{
			"type": "choice", "criteria": criteria,
			"instructions": "Choose the placement that makes the arrow and its label easiest to read. The text is a placeholder. Abstain if there is no preference.",
		}},
	})
}

func decodeJev(data []byte) (DecisionReply, error) {
	var envelope struct {
		Answers map[string]struct{ Type, Choice string } `json:"answers"`
		Usage   *DecisionUsage                           `json:"usage"`
	}
	if json.Unmarshal(data, &envelope) != nil || len(envelope.Answers) != 1 {
		return DecisionReply{}, SelectionFailure("invalid_response")
	}
	answer := envelope.Answers["layout"]
	return choiceReply(answer.Type, answer.Choice, envelope.Usage)
}
