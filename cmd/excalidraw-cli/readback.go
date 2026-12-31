package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

type readbackInput struct {
	Data   agentroom.Outcome `json:"data"`
	Source string            `json:"initial_source_socket,omitempty"`
}

type handoffRequest struct {
	Room      string                   `json:"room_tag"`
	Operation string                   `json:"operation_id"`
	Sender    string                   `json:"sender"`
	Received  agentroom.InitialReceipt `json:"received"`
}

func (s *service) readback(ctx context.Context, raw json.RawMessage) response {
	var input readbackInput
	if json.Unmarshal(raw, &input) != nil {
		return response{Code: "INVALID_INPUT"}
	}
	if input.Data.Operation == "" {
		if json.Unmarshal(raw, &input.Data) != nil || input.Data.Operation == "" {
			return response{Code: "INVALID_INPUT"}
		}
	}
	sent := input.Data
	if journalID.MatchString(sent.Operation) {
		own, exists, err := s.submittedOutcome(sent.Operation)
		if err != nil {
			return response{Code: "UNCONFIRMED", Data: agentroom.Outcome{
				Code: "UNCONFIRMED", Operation: sent.Operation, Gap: "Could not establish independence from the local operation journal.",
			}}
		}
		if exists && own.Sender == sent.Sender {
			return response{Code: "UNCONFIRMED", Data: agentroom.Outcome{
				Code: "UNCONFIRMED", Operation: sent.Operation, Gap: "The submitting session cannot verify its own operation.",
			}}
		}
	}
	result, err := s.session.Readback(ctx, sent, nil)
	if err != nil {
		return responseError(err)
	}
	if result.Code == "UNCONFIRMED" && input.Source != "" && sent.RoomTag == s.session.RoomTag() {
		if proof := s.readInitialProof(ctx, input); proof.Frame != "" {
			observed, err := s.session.Readback(ctx, sent, &proof)
			if err == nil {
				result = observed
			}
		}
	}
	return response{Code: result.Code, Data: result}
}

func (s *service) readInitialProof(ctx context.Context, input readbackInput) agentroom.InitialReceipt {
	received, err := s.session.ReceivedInitial(ctx)
	if err != nil || received.Frame == "" {
		return agentroom.InitialReceipt{}
	}
	in, err := json.Marshal(handoffRequest{input.Data.RoomTag, input.Data.Operation, input.Data.Sender, received})
	if err != nil {
		return agentroom.InitialReceipt{}
	}
	proofCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	wire, err := exchangeLocal(proofCtx, input.Source, request{Command: "initial-handoff-proof", Input: in})
	if err != nil {
		return agentroom.InitialReceipt{}
	}
	var result struct {
		Code string                   `json:"code"`
		Data agentroom.InitialReceipt `json:"data"`
	}
	if json.Unmarshal(wire, &result) != nil || result.Code != "OK" {
		return agentroom.InitialReceipt{}
	}
	return result.Data
}

func (s *service) initialHandoffProof(ctx context.Context, raw json.RawMessage) response {
	var input handoffRequest
	if exactJSON(raw, &input) != nil || !journalID.MatchString(input.Operation) || input.Room != s.session.RoomTag() {
		return response{Code: "UNCONFIRMED"}
	}
	if own, exists, err := s.submittedOutcome(input.Operation); err != nil || exists && own.Sender == input.Sender {
		return response{Code: "UNCONFIRMED"}
	}
	receipt, err := s.session.SentInitial(ctx, input.Received, input.Sender)
	if err != nil || receipt.Frame == "" {
		return response{Code: "UNCONFIRMED"}
	}
	return response{Code: "OK", Data: receipt}
}

func recoveredOperation(result agentroom.Outcome) response {
	return response{Code: result.Code, Message: "Returning the previous operation record. This command sent no frames.", Data: result.Recovered()}
}
