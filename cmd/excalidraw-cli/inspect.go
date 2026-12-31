package main

import (
	"encoding/json"
	"math"
	"slices"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

type sceneQuery struct {
	IDs    []string  `json:"ids,omitempty"`
	Region []float64 `json:"region,omitempty"`
	Types  []string  `json:"types,omitempty"`
	Group  string    `json:"group_id,omitempty"`
	Frame  string    `json:"frame_id,omitempty"`
}

func queryScene(status agentroom.Snapshot, input json.RawMessage) response {
	var query sceneQuery
	if json.Unmarshal(input, &query) != nil || (len(query.Region) != 0 && len(query.Region) != 4) ||
		(len(query.Region) == 4 && (query.Region[0] > query.Region[2] || query.Region[1] > query.Region[3])) {
		return response{Code: "INVALID_QUERY", Message: "Use IDs or a region [left, top, right, bottom]."}
	}
	tokens := status.Tokens()
	selectedTokens := make(map[string]string)
	filtered := make([]agentroom.Element, 0, len(status.Elements))
	for _, element := range status.Elements {
		var native struct {
			ID      string      `json:"id"`
			Type    string      `json:"type"`
			Groups  []string    `json:"groupIds"`
			Frame   string      `json:"frameId"`
			X       float64     `json:"x"`
			Y       float64     `json:"y"`
			Width   float64     `json:"width"`
			Height  float64     `json:"height"`
			Angle   float64     `json:"angle"`
			Points  [][]float64 `json:"points"`
			Deleted bool        `json:"isDeleted"`
		}
		data, err := json.Marshal(element)
		if err != nil || json.Unmarshal(data, &native) != nil {
			continue
		}
		if len(query.IDs) > 0 && !slices.Contains(query.IDs, native.ID) {
			continue
		}
		if len(query.Types) > 0 && !slices.Contains(query.Types, native.Type) ||
			query.Group != "" && !slices.Contains(native.Groups, query.Group) ||
			query.Frame != "" && native.Frame != query.Frame {
			continue
		}
		if len(query.Region) == 4 {
			if native.Deleted {
				continue
			}
			if !intersectsRegion(native.X, native.Y, native.Width, native.Height, native.Angle, native.Points, query.Region) {
				continue
			}
		}
		filtered = append(filtered, element)
		selectedTokens[native.ID] = tokens[native.ID]
	}
	status.Elements = filtered
	return response{Code: "OK", Data: map[string]any{"snapshot": status, "dependencies": selectedTokens}}
}

func intersectsRegion(x, y, width, height, angle float64, points [][]float64, region []float64) bool {
	left, top, right, bottom := x, y, x+width, y+height
	if len(points) != 0 {
		left, top, right, bottom = x, y, x, y
		for _, point := range points {
			if len(point) != 2 {
				continue
			}
			left, top = min(left, x+point[0]), min(top, y+point[1])
			right, bottom = max(right, x+point[0]), max(bottom, y+point[1])
		}
	}
	cx, cy := (left+right)/2, (top+bottom)/2
	sin, cos := math.Sincos(angle)
	halfWidth, halfHeight := (right-left)/2, (bottom-top)/2
	extentX := math.Abs(cos)*halfWidth + math.Abs(sin)*halfHeight
	extentY := math.Abs(sin)*halfWidth + math.Abs(cos)*halfHeight
	return cx+extentX >= region[0] && cx-extentX <= region[2] && cy+extentY >= region[1] && cy-extentY <= region[3]
}
