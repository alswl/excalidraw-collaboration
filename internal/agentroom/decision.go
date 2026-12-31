package agentroom

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"net/http"
	"strings"
)

const decisionsEndpoint = "https://api.openai.com/v1/decisions"

// NewOpenAIDecision resolves credentials lazily from the application-provided
// source. The production destination and model are fixed.
func NewOpenAIDecision(credential func() string) DecisionAttempt {
	return decisionClient(singleRequestClient(), decisionsEndpoint, credential)
}

func singleRequestClient() *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func decisionClient(client *http.Client, endpoint string, credential func() string) DecisionAttempt {
	return choiceClient(client, endpoint, credential, decisionPayload, decodeDecision)
}

func choiceClient(client *http.Client, endpoint string, credential func() string,
	encode func([]CandidateSummary, bool) ([]byte, error), decode func([]byte) (DecisionReply, error)) DecisionAttempt {
	return func(ctx context.Context, candidates []CandidateSummary, allowPreview bool) (DecisionReply, error) {
		if err := ctx.Err(); err != nil {
			return DecisionReply{}, err
		}
		key := ""
		if credential != nil {
			key = strings.TrimSpace(credential())
		}
		if key == "" {
			return DecisionReply{}, SelectionFailure("missing_credentials")
		}
		wire, err := encode(candidates, allowPreview)
		if err != nil {
			return DecisionReply{}, SelectionFailure("invalid_preview")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(wire))
		if err != nil {
			return DecisionReply{}, SelectionFailure("provider_error")
		}
		req.GetBody = nil
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return DecisionReply{}, ctx.Err()
			}
			return DecisionReply{}, SelectionFailure("provider_error")
		}
		defer func() { _ = res.Body.Close() }()
		switch res.StatusCode {
		case http.StatusOK:
		case http.StatusTooManyRequests:
			return DecisionReply{}, SelectionFailure("throttled")
		case http.StatusUnauthorized, http.StatusForbidden:
			return DecisionReply{}, SelectionFailure("provider_auth_error")
		default:
			return DecisionReply{}, SelectionFailure("provider_error")
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
		if err != nil || len(data) > 64<<10 {
			return DecisionReply{}, SelectionFailure("invalid_response")
		}
		return decode(data)
	}
}

func decodeDecision(data []byte) (DecisionReply, error) {
	var envelope struct {
		Answers []struct{ Type, Name, Choice string } `json:"answers"`
		Usage   *DecisionUsage                        `json:"usage"`
	}
	if json.Unmarshal(data, &envelope) != nil || len(envelope.Answers) != 1 || envelope.Answers[0].Name != "layout" {
		return DecisionReply{}, SelectionFailure("invalid_response")
	}
	answer := envelope.Answers[0]
	if answer.Type == "refusal" {
		return DecisionReply{Usage: envelope.Usage}, SelectionFailure("refused")
	}
	return choiceReply(answer.Type, answer.Choice, envelope.Usage)
}

func choiceReply(kind, choice string, usage *DecisionUsage) (DecisionReply, error) {
	if kind != "choice" || choice == "" {
		return DecisionReply{}, SelectionFailure("invalid_response")
	}
	if choice == "abstain" {
		choice = ""
	}
	return DecisionReply{Choice: choice, Usage: usage}, nil
}

func decisionPayload(candidates []CandidateSummary, allowPreview bool) ([]byte, error) {
	content := []map[string]any{
		{"type": "input_text", "text": "Compare the readability of the validated arrow label placements. The text is a placeholder."},
		{"type": "input_json", "data": candidates},
	}
	choices := make([]map[string]string, 0, len(candidates)+1)
	for _, c := range candidates {
		choices = append(choices, map[string]string{"value": c.ID})
		if allowPreview {
			preview, err := sanitizedPreview(c)
			if err != nil {
				return nil, err
			}
			content = append(content, map[string]any{"type": "input_text", "text": "Candidate " + c.ID},
				map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(preview)})
		}
	}
	choices = append(choices, map[string]string{"value": "abstain", "description": "No preference among the validated placements."})
	return json.Marshal(map[string]any{
		"model": "gpt-6-luna",
		"input": []map[string]any{{"role": "user", "content": content}},
		"questions": []map[string]any{{"type": "choice", "name": "layout",
			"instructions": "Choose the placement that makes the arrow and its label easiest to read. Return abstain if there is no preference.", "choices": choices}},
	})
}

func sanitizedPreview(c CandidateSummary) ([]byte, error) {
	const width, height = 240, 120
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	ink := color.RGBA{32, 43, 61, 255}
	maxX := max(float64(c.LabelSize[0]/2+abs(c.Offset[0])), float64(abs(c.Segment[0]))/2, 1)
	maxY := max(float64(c.LabelSize[1]/2+abs(c.Offset[1])), float64(abs(c.Segment[1]))/2, 1)
	scale := min(float64(width/2-12)/maxX, float64(height/2-12)/maxY)
	vx, vy := float64(c.Segment[0])*scale/2, float64(c.Segment[1])*scale/2
	for i := range 240 {
		t := float64(i)/239*2 - 1
		x, y := width/2+int(math.Round(t*vx)), height/2+int(math.Round(t*vy))
		canvas.SetRGBA(x, y, ink)
		canvas.SetRGBA(x, y+1, ink)
	}
	x, y := width/2+int(float64(c.Offset[0])*scale), height/2+int(float64(c.Offset[1])*scale)
	w, h := max(5, int(float64(c.LabelSize[0])*scale/2)), max(3, int(float64(c.LabelSize[1])*scale/2))
	rect := image.Rect(x-w, y-h, x+w+1, y+h+1).Intersect(canvas.Bounds())
	draw.Draw(canvas, rect, image.NewUniform(ink), image.Point{}, draw.Src)
	draw.Draw(canvas, rect.Inset(1), image.NewUniform(color.White), image.Point{}, draw.Src)
	mid := image.Rect(x-max(1, w/2), y-1, x+max(1, w/2), y+1).Intersect(canvas.Bounds())
	draw.Draw(canvas, mid, image.NewUniform(ink), image.Point{}, draw.Src)
	var result bytes.Buffer
	err := png.Encode(&result, canvas)
	return result.Bytes(), err
}

func abs(value int) int { return max(value, -value) }
