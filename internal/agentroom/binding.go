package agentroom

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

type Drawing struct {
	Operation string            `json:"operation_id"`
	Kind      string            `json:"kind"`
	Nodes     []Node            `json:"nodes,omitempty"`
	ID        string            `json:"id,omitempty"`
	Start     string            `json:"start,omitempty"`
	End       string            `json:"end,omitempty"`
	Label     string            `json:"label,omitempty"`
	X         *float64          `json:"x,omitempty"`
	Y         *float64          `json:"y,omitempty"`
	Depends   map[string]string `json:"dependencies,omitempty"`
}

type Node struct {
	ID     string  `json:"id"`
	Label  string  `json:"label"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type fixedBinding struct {
	ElementID string     `json:"elementId"`
	Point     [2]float64 `json:"fixedPoint"`
	Mode      string     `json:"mode"`
}

func (d Drawing) Draft(snapshot Snapshot) (Draft, error) {
	result := Draft{Operation: d.Operation, Depends: maps.Clone(d.Depends)}
	if snapshot.State != "ready" {
		return result, failure("UNSYNCED")
	}
	if result.Depends == nil {
		result.Depends = make(map[string]string)
	}
	current := byID(snapshot.Elements)
	if conflicts := staleDependencies(current, result.Depends); len(conflicts) != 0 {
		// The normal preview path reports the affected IDs.
		return result, failure("CONFLICT")
	}
	var index string
	var last Element
	if len(snapshot.Elements) > 0 {
		last = snapshot.Elements[len(snapshot.Elements)-1]
		index = field[string](last, "index")
	}
	add := func(element Element) {
		if last != nil {
			result.Depends[id(last)] = token(last)
			last = nil
		}
		index = nextIndex(index)
		element.set("index", index)
		result.Edits = append(result.Edits, Edit{ID: id(element), Create: element})
	}
	observe := func(key string) (Element, error) {
		e := current[key]
		if e == nil || field[bool](e, "isDeleted") {
			return nil, failure("UNSAFE_REFERENCE")
		}
		result.Depends[key] = token(e)
		return e, nil
	}
	switch d.Kind {
	case "nodes":
		if len(d.Nodes) == 0 || len(d.Nodes) > 32 {
			return result, failure("INVALID_NODE_COUNT")
		}
		for _, item := range d.Nodes {
			if !operationPattern.MatchString(item.ID) || !validLabel(item.Label) ||
				!validPosition(item.X, item.Y) || !validPosition(item.Width, item.Height) || item.Width < 40 || item.Height < 30 {
				return result, failure("INVALID_NODE")
			}
			node := newDrawingElement(item.ID, "rectangle")
			setBounds(node, item.X, item.Y, item.Width, item.Height)
			label := newLabel(item.ID+"-label", id(node), item.Label, item.X+item.Width/2, item.Y+item.Height/2)
			if field[float64](label, "width")+10 > item.Width {
				return result, failure("LABEL_DOES_NOT_FIT")
			}
			node.set("boundElements", []reference{{id(label), "text"}})
			add(node)
			add(label)
		}
	case "arrow":
		if !operationPattern.MatchString(d.ID) || !validLabel(d.Label) || d.Start == d.End ||
			d.Depends[d.Start] == "" || d.Depends[d.End] == "" {
			return result, failure("INVALID_ARROW")
		}
		start, err := observe(d.Start)
		if err != nil {
			return result, err
		}
		end, err := observe(d.End)
		if err != nil {
			return result, err
		}
		if !supportedNode(start) || !supportedNode(end) {
			return result, failure("UNSUPPORTED_BINDING")
		}
		arrow := newDrawingElement(d.ID, "arrow")
		a := fixedBinding{d.Start, [2]float64{1, .5}, "orbit"}
		b := fixedBinding{d.End, [2]float64{0, .5}, "orbit"}
		if field[float64](start, "x") > field[float64](end, "x") {
			a.Point[0], b.Point[0] = 0, 1
		}
		arrow.set("startBinding", a)
		arrow.set("endBinding", b)
		arrow.set("startArrowhead", nil)
		arrow.set("endArrowhead", "arrow")
		arrow.set("elbowed", false)
		arrow.set("lastCommittedPoint", nil)
		x, y, err := routeArrow(arrow, start, end)
		if err != nil {
			return result, err
		}
		label := newLabel(d.ID+"-label", d.ID, d.Label, x, y)
		label.set("labelPosition", .5)
		arrow.set("boundElements", []reference{{id(label), "text"}})
		add(arrow)
		add(label)
		for _, node := range []Element{start, end} {
			before, err := rawReferences(node)
			if err != nil {
				return result, err
			}
			after := append(before, mustJSON(reference{d.ID, "arrow"}))
			patch := Element{}
			patch.set("boundElements", after)
			result.Edits = append(result.Edits, Edit{ID: id(node), Set: patch})
		}
	case "move":
		if d.X == nil || d.Y == nil || !validPosition(*d.X, *d.Y) || d.Depends[d.ID] == "" {
			return result, failure("INVALID_TARGET")
		}
		node, err := observe(d.ID)
		if err != nil {
			return result, err
		}
		if !supportedNode(node) {
			return result, failure("UNSUPPORTED_BINDING")
		}
		moved := maps.Clone(node)
		moved.set("x", *d.X)
		moved.set("y", *d.Y)
		current[d.ID] = moved
		result.Edits = append(result.Edits, Edit{ID: d.ID, Set: subfields(moved, "x", "y")})
		for _, ref := range field[[]reference](node, "boundElements") {
			target, err := observe(ref.ID)
			if err != nil {
				return result, err
			}
			switch ref.Type {
			case "text":
				x, y := center(moved)
				label, err := moveLabel(target, d.ID, x, y)
				if err != nil {
					return result, err
				}
				result.Edits = append(result.Edits, label)
			case "arrow":
				if field[string](target, "type") != "arrow" || field[bool](target, "elbowed") ||
					field[float64](target, "angle") != 0 || len(field[[][]float64](target, "points")) != 2 {
					return result, failure("UNSUPPORTED_BINDING")
				}
				a, b := field[fixedBinding](target, "startBinding"), field[fixedBinding](target, "endBinding")
				if a.ElementID != d.ID && b.ElementID != d.ID {
					return result, failure("UNSAFE_REFERENCE")
				}
				start, err := observe(a.ElementID)
				if err != nil {
					return result, err
				}
				end, err := observe(b.ElementID)
				if err != nil {
					return result, err
				}
				// The moved node belongs to the preview result. Keep its
				// dependency bound to the observed pre-move record.
				result.Depends[d.ID] = token(node)
				next := maps.Clone(target)
				_, _, err = routeArrow(next, start, end)
				if err != nil {
					return result, err
				}
				result.Edits = append(result.Edits, Edit{ID: ref.ID, Set: subfields(next, "x", "y", "width", "height", "points")})
				for _, labelRef := range field[[]reference](target, "boundElements") {
					label, err := observe(labelRef.ID)
					if err != nil {
						return result, err
					}
					lx, ly, err := arrowLabelCenter(next, label)
					if err != nil {
						return result, err
					}
					edit, err := moveLabel(label, ref.ID, lx, ly)
					if err != nil {
						return result, err
					}
					result.Edits = append(result.Edits, edit)
				}
			}
		}
	default:
		return result, failure("UNKNOWN_DRAWING_OPERATION")
	}
	for _, edit := range result.Edits {
		before := current[edit.ID]
		for _, element := range []Element{before, edit.Create} {
			refs, err := references(element)
			if err != nil {
				return result, err
			}
			for _, key := range refs {
				if current[key] == nil {
					continue
				}
				if key == d.ID && d.Kind == "move" {
					continue
				}
				if _, err := observe(key); err != nil {
					return result, err
				}
			}
		}
	}
	return result, nil
}

func subfields(e Element, keys ...string) Element {
	result := make(Element, len(keys))
	for _, key := range keys {
		result[key] = e[key]
	}
	return result
}

func validLabel(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= 80 &&
		!strings.ContainsAny(text, "\r\n\t")
}

func validPosition(a, b float64) bool { return math.Abs(a) <= 1e6 && math.Abs(b) <= 1e6 }

func nextIndex(index string) string {
	if index == "" {
		return "a0"
	}
	if !validLegacyIndex(index) {
		return ""
	}
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	head := index[0]
	size := int(head-'a') + 2
	if head < 'a' {
		size = int('Z'-head) + 2
	}
	integer := []byte(index[:size])
	for at := len(integer) - 1; at > 0; at-- {
		digit := strings.IndexByte(digits, integer[at])
		if digit+1 < len(digits) {
			integer[at] = digits[digit+1]
			return string(integer)
		}
		integer[at] = '0'
	}
	switch {
	case head == 'Z':
		return "a0"
	case head == 'z':
		return index + "V"
	case head < 'Z':
		return string(head+1) + strings.Repeat("0", size-2)
	default:
		return string(head+1) + strings.Repeat("0", size)
	}
}

func newDrawingElement(key, kind string) Element {
	e := make(Element)
	seed := sha256.Sum256([]byte(key))
	for name, value := range map[string]any{
		"id": key, "type": kind, "angle": 0, "strokeColor": "#1e1e1e", "backgroundColor": "transparent",
		"fillStyle": "solid", "strokeWidth": 2, "strokeStyle": "solid", "roughness": 1, "opacity": 100,
		"seed": binary.BigEndian.Uint32(seed[:]) & 0x7fffffff, "isDeleted": false, "locked": false,
		"groupIds": []string{}, "frameId": nil, "roundness": nil, "boundElements": []reference{}, "link": nil,
	} {
		e.set(name, value)
	}
	return e
}

func setBounds(e Element, x, y, w, h float64) {
	e.set("x", x)
	e.set("y", y)
	e.set("width", w)
	e.set("height", h)
}

func newLabel(key, parent, text string, x, y float64) Element {
	label := newDrawingElement(key, "text")
	for field, value := range map[string]any{
		"containerId": parent, "text": text, "originalText": text, "fontSize": 20, "fontFamily": 5,
		"textAlign": "center", "verticalAlign": "middle", "lineHeight": 1.25, "autoResize": true,
	} {
		label.set(field, value)
	}
	width := labelWidth(text, 20)
	setBounds(label, x-width/2, y-12.5, width, 25)
	return label
}

func center(e Element) (float64, float64) {
	return field[float64](e, "x") + field[float64](e, "width")/2, field[float64](e, "y") + field[float64](e, "height")/2
}

func moveLabel(label Element, parent string, x, y float64) (Edit, error) {
	if field[string](label, "type") != "text" || field[string](label, "containerId") != parent {
		return Edit{}, failure("UNSAFE_REFERENCE")
	}
	fields := Element{}
	fields.set("x", x-field[float64](label, "width")/2)
	fields.set("y", y-field[float64](label, "height")/2)
	return Edit{ID: id(label), Set: fields}, nil
}

func supportedNode(e Element) bool {
	return e != nil && field[string](e, "type") == "rectangle" && field[float64](e, "angle") == 0 &&
		!present(e, "frameId") && len(field[[]string](e, "groupIds")) == 0 &&
		field[float64](e, "width") > 0 && field[float64](e, "height") > 0
}

func anchor(node Element, binding fixedBinding) (float64, float64, bool) {
	if !supportedNode(node) || binding.Mode != "orbit" || binding.Point[1] != .5 ||
		(binding.Point[0] != 0 && binding.Point[0] != 1) {
		return 0, 0, false
	}
	x := field[float64](node, "x") + field[float64](node, "width")*binding.Point[0] + (2*binding.Point[0]-1)*6
	y := field[float64](node, "y") + field[float64](node, "height")/2
	return x, y, true
}

func routeArrow(arrow, start, end Element) (float64, float64, error) {
	x1, y1, ok1 := anchor(start, field[fixedBinding](arrow, "startBinding"))
	x2, y2, ok2 := anchor(end, field[fixedBinding](arrow, "endBinding"))
	if !ok1 || !ok2 || math.Hypot(x2-x1, y2-y1) < 1 {
		return 0, 0, failure("UNSUPPORTED_BINDING")
	}
	setBounds(arrow, x1, y1, math.Abs(x2-x1), math.Abs(y2-y1))
	arrow.set("points", [][2]float64{{0, 0}, {x2 - x1, y2 - y1}})
	return (x1 + x2) / 2, (y1 + y2) / 2, nil
}

func rawReferences(e Element) ([]json.RawMessage, error) {
	if !present(e, "boundElements") {
		return nil, nil
	}
	raw := field[[]json.RawMessage](e, "boundElements")
	if raw == nil {
		return nil, failure("INVALID_REFERENCE")
	}
	return slices.Clone(raw), nil
}

func mustJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}
