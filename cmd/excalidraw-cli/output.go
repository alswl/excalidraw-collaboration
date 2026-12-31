package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

type response struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
}

func responseError(err error) response {
	return response{Code: agentroom.Code(err)}
}

func exitCode(code string) int {
	switch code {
	case "OK", "NOOP", "OBSERVED":
		return 0
	case "CONFLICT":
		return 5
	case "UNCONFIRMED":
		return 6
	default:
		return 1
	}
}

func writeResponse(out io.Writer, result response) int {
	if result.Code == "CONFLICT" {
		const reread = "Reread the affected elements with inspect or query, then preview again with a new operation ID."
		if result.Message != "" {
			result.Message += " "
		}
		result.Message += reread
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return 1
	}
	return exitCode(result.Code)
}

func writeLocalError(out io.Writer, message string) int {
	_, _ = fmt.Fprintln(out, message)
	return 1
}

func readJSON(in io.Reader, destination any) error {
	data, err := io.ReadAll(io.LimitReader(in, (8<<20)+1))
	if err != nil || len(data) > 8<<20 || json.Unmarshal(data, destination) != nil {
		return errors.New("invalid or oversized JSON")
	}
	return nil
}
