package agentroom

import (
	"encoding/json"
	"maps"
	"math"
	"slices"
)

const positionTolerance = 1e-6
const angleTolerance = 1e-9

func matchesField(key string, actual, target json.RawMessage) bool {
	if equalJSON(actual, target) {
		return true
	}
	switch key {
	case "x", "y", "width", "height":
		return nearNumber(actual, target, positionTolerance)
	case "angle":
		return nearNumber(actual, target, angleTolerance)
	case "points":
		var a, b [][]float64
		if json.Unmarshal(actual, &a) != nil || json.Unmarshal(target, &b) != nil || a == nil || b == nil || len(a) != len(b) {
			return false
		}
		for i := range a {
			if len(a[i]) != 2 || len(b[i]) != 2 || math.Abs(a[i][0]-b[i][0]) > positionTolerance || math.Abs(a[i][1]-b[i][1]) > positionTolerance {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func nearNumber(a, b json.RawMessage, tolerance float64) bool {
	var x, y *float64
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil &&
		x != nil && y != nil && math.Abs(*x-*y) <= tolerance
}

// geometryEdits derives every scoped dependent from the same final node
// geometry, even when both ends of an arrow move in one intent.
func geometryEdits(current map[string]Element, patches map[string]Element, labels map[string]string, depends map[string]string) ([]Edit, error) {
	final := maps.Clone(current)
	for key, patch := range patches {
		final[key] = maps.Clone(current[key])
		maps.Copy(final[key], patch)
	}
	edits := make(map[string]Element)
	observe := func(key string) (Element, error) {
		e := current[key]
		if e == nil || field[bool](e, "isDeleted") {
			return nil, failure("UNSAFE_REFERENCE")
		}
		depends[key] = token(e)
		return e, nil
	}
	reposition := func(key, parent string, x, y float64) error {
		label, err := observe(key)
		if err != nil {
			return err
		}
		next := maps.Clone(label)
		if text, changed := labels[key]; changed {
			next.set("text", text)
			next.set("originalText", text)
			next.set("width", labelWidth(text, field[float64](next, "fontSize")))
		}
		edit, err := moveLabel(next, parent, x, y)
		if err != nil {
			return err
		}
		if _, changed := labels[key]; changed {
			maps.Copy(edit.Set, subfields(next, "text", "originalText", "width"))
		}
		edits[key] = edit.Set
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(patches)) {
		e, err := observe(key)
		if err != nil {
			return nil, err
		}
		if !supportedNode(e) || !supportedNode(final[key]) {
			return nil, failure("UNSUPPORTED_BINDING")
		}
		edits[key] = patches[key]
		for _, ref := range field[[]reference](e, "boundElements") {
			target, err := observe(ref.ID)
			if err != nil {
				return nil, err
			}
			switch ref.Type {
			case "text":
				x, y := center(final[key])
				if err := reposition(ref.ID, key, x, y); err != nil {
					return nil, err
				}
			case "arrow":
				if _, done := edits[ref.ID]; done {
					continue
				}
				if field[string](target, "type") != "arrow" || field[bool](target, "elbowed") ||
					field[float64](target, "angle") != 0 || len(field[[][]float64](target, "points")) != 2 {
					return nil, failure("UNSUPPORTED_BINDING")
				}
				start, end := field[fixedBinding](target, "startBinding").ElementID, field[fixedBinding](target, "endBinding").ElementID
				if start != key && end != key {
					return nil, failure("UNSAFE_REFERENCE")
				}
				for _, endpoint := range []string{start, end} {
					node, err := observe(endpoint)
					if err != nil {
						return nil, err
					}
					if !slices.Contains(field[[]reference](node, "boundElements"), reference{ref.ID, "arrow"}) {
						return nil, failure("UNSAFE_REFERENCE")
					}
				}
				next := maps.Clone(target)
				_, _, err := routeArrow(next, final[start], final[end])
				if err != nil {
					return nil, err
				}
				edits[ref.ID] = subfields(next, "x", "y", "width", "height", "points")
				for _, bound := range field[[]reference](target, "boundElements") {
					label, err := observe(bound.ID)
					if err != nil {
						return nil, err
					}
					if bound.Type != "text" {
						return nil, failure("UNSUPPORTED_BINDING")
					}
					x, y, err := arrowLabelCenter(next, label)
					if err != nil {
						return nil, err
					}
					if err := reposition(bound.ID, ref.ID, x, y); err != nil {
						return nil, err
					}
				}
			default:
				return nil, failure("UNSAFE_REFERENCE")
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(labels)) {
		if _, done := edits[key]; done {
			continue
		}
		label, err := observe(key)
		if err != nil {
			return nil, err
		}
		parent := field[string](label, "containerId")
		node, err := observe(parent)
		if err != nil {
			return nil, err
		}
		if !supportedNode(node) || !slices.Contains(field[[]reference](node, "boundElements"), reference{key, "text"}) {
			return nil, failure("UNSAFE_REFERENCE")
		}
		x, y := center(final[parent])
		if err := reposition(key, parent, x, y); err != nil {
			return nil, err
		}
	}
	result := make([]Edit, 0, len(edits))
	for _, key := range slices.Sorted(maps.Keys(edits)) {
		for _, item := range []Element{current[key], final[key]} {
			refs, err := references(item)
			if err != nil {
				return nil, err
			}
			for _, target := range refs {
				if _, err := observe(target); err != nil {
					return nil, err
				}
			}
		}
		result = append(result, Edit{ID: key, Set: edits[key]})
	}
	return result, nil
}

func labelWidth(text string, size float64) float64 {
	return float64(len([]rune(text))) * size * .55
}
