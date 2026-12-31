package agentroom

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"math"
	"slices"
	"strings"
)

type NativeEdit struct {
	Operation string            `json:"operation_id"`
	Kind      string            `json:"kind"`
	Shape     string            `json:"shape,omitempty"`
	ID        string            `json:"id,omitempty"`
	IDs       []string          `json:"ids,omitempty"`
	Group     string            `json:"group,omitempty"`
	Frame     *string           `json:"frame,omitempty"`
	Direction string            `json:"direction,omitempty"`
	X         *float64          `json:"x,omitempty"`
	Y         *float64          `json:"y,omitempty"`
	DX        *float64          `json:"dx,omitempty"`
	DY        *float64          `json:"dy,omitempty"`
	Width     *float64          `json:"width,omitempty"`
	Height    *float64          `json:"height,omitempty"`
	Angle     *float64          `json:"angle,omitempty"`
	Text      string            `json:"text,omitempty"`
	Points    [][]float64       `json:"points,omitempty"`
	Pressures []float64         `json:"pressures,omitempty"`
	Style     Element           `json:"style,omitempty"`
	Start     string            `json:"start,omitempty"`
	End       string            `json:"end,omitempty"`
	File      Element           `json:"file,omitempty"`
	Depends   map[string]string `json:"dependencies,omitempty"`
}

func (n NativeEdit) Draft(snapshot Snapshot, room string) (Draft, []string, error) {
	draft := Draft{Operation: n.Operation, Depends: maps.Clone(n.Depends), native: true}
	if snapshot.State != "ready" {
		return draft, nil, failure("UNSYNCED")
	}
	if !operationPattern.MatchString(n.Operation) {
		return draft, nil, failure("INVALID_INPUT")
	}
	if draft.Depends == nil {
		draft.Depends = make(map[string]string)
	}
	edit := newNativeEditor(snapshot, &draft)
	if conflicts := staleDependencies(edit.before, draft.Depends); len(conflicts) > 0 {
		return draft, conflicts, failure("CONFLICT")
	}
	if n.Kind == "create" {
		if edit.before[n.ID] != nil {
			return draft, []string{n.ID}, failure("CONFLICT")
		}
		if err := edit.createPrimitive(n, room); err != nil {
			return draft, nil, err
		}
		return draft, nil, edit.finish()
	}
	selected := make(map[string]bool)
	keys := slices.Clone(n.IDs)
	if n.ID != "" && n.Kind != "duplicate" {
		keys = append(keys, n.ID)
	}
	if n.Group != "" && n.Kind != "group" {
		for _, e := range edit.ordered {
			if liveElement(e) && slices.Contains(groupIDs(e), n.Group) {
				keys = append(keys, id(e))
			}
		}
	}
	for _, key := range keys {
		if !liveElement(edit.before[key]) || draft.Depends[key] == "" {
			return draft, []string{key}, failure("CONFLICT")
		}
		selected[key] = true
	}
	if len(selected) == 0 {
		return draft, nil, failure("INVALID_TARGET")
	}

	switch n.Kind {
	case "group", "ungroup", "frame":
		if err := edit.structure(n, selected); err != nil {
			return draft, nil, err
		}
	case "move", "resize", "rotate":
		if err := edit.transform(n, selected); err != nil {
			return draft, nil, err
		}
	case "lock", "unlock", "style", "text":
		for _, key := range slices.Sorted(maps.Keys(selected)) {
			e := edit.change(key)
			switch n.Kind {
			case "lock", "unlock":
				e.set("locked", n.Kind == "lock")
			case "style":
				if err := applyStyle(e, n.Style); err != nil {
					return draft, nil, err
				}
			case "text":
				if field[string](e, "type") != "text" || !validLabel(n.Text) {
					return draft, nil, failure("INVALID_TEXT")
				}
				e.set("text", n.Text)
				e.set("originalText", n.Text)
				e.set("width", labelWidth(n.Text, field[float64](e, "fontSize")))
				if parent := field[string](e, "containerId"); parent != "" {
					if err := edit.placeLabel(key, edit.after[parent]); err != nil {
						return draft, nil, err
					}
				}
			}
		}
	case "order":
		if err := edit.reorder(n.Direction, selected); err != nil {
			return draft, nil, err
		}
	case "delete":
		edit.deleteElements(selected)
	case "duplicate":
		if err := edit.duplicate(n, room, selected); err != nil {
			return draft, nil, err
		}
	default:
		return draft, nil, failure("UNKNOWN_DRAWING_OPERATION")
	}
	return draft, nil, edit.finish()
}

type nativeEditor struct {
	ordered       []Element
	before, after map[string]Element
	touched       map[string]bool
	added         []string
	last          string
	draft         *Draft
}

func newNativeEditor(snapshot Snapshot, draft *Draft) *nativeEditor {
	before := byID(snapshot.Elements)
	editor := &nativeEditor{ordered: snapshot.Elements, before: before, after: maps.Clone(before), touched: make(map[string]bool), draft: draft}
	if len(snapshot.Elements) > 0 {
		editor.last = id(snapshot.Elements[len(snapshot.Elements)-1])
	}
	return editor
}

func (e *nativeEditor) change(key string) Element {
	if !e.touched[key] {
		e.after[key] = maps.Clone(e.before[key])
		e.touched[key] = true
	}
	return e.after[key]
}

func (e *nativeEditor) add(element Element) error {
	key := id(element)
	if e.after[key] != nil {
		return failure("CONFLICT")
	}
	var previous string
	if len(e.added) > 0 {
		previous = e.added[len(e.added)-1]
	} else if e.last != "" {
		previous = e.last
		e.draft.Depends[previous] = token(e.before[previous])
	}
	element.set("index", nextIndex(field[string](e.after[previous], "index")))
	if !validLegacyIndex(field[string](element, "index")) {
		return failure("INVALID_NATIVE_ORDER")
	}
	e.added = append(e.added, key)
	e.after[key] = element
	return nil
}

func (e *nativeEditor) finish() error {
	for _, key := range slices.Sorted(maps.Keys(e.touched)) {
		if !liveElement(e.before[key]) {
			continue
		}
		diff := changedElement(key, e.before[key], e.after[key])
		if len(diff.Set) > 0 {
			e.draft.Edits = append(e.draft.Edits, diff)
		}
	}
	for _, key := range e.added {
		e.draft.Edits = append(e.draft.Edits, Edit{ID: key, Create: e.after[key]})
	}
	e.draft.captureNativeScope(e.before)
	return nil
}

func (e *nativeEditor) createPrimitive(n NativeEdit, room string) error {
	if !operationPattern.MatchString(n.ID) || !knownNativeType(n.Shape) || n.X == nil || n.Y == nil || !validPosition(*n.X, *n.Y) ||
		e.after[n.ID] != nil {
		return failure("INVALID_CREATION")
	}
	w, h := 0.0, 0.0
	if n.Width != nil {
		w = *n.Width
	}
	if n.Height != nil {
		h = *n.Height
	}
	shape := newDrawingElement(n.ID, n.Shape)
	setBounds(shape, *n.X, *n.Y, w, h)
	if n.Angle != nil {
		shape.set("angle", *n.Angle)
	}
	switch n.Shape {
	case "text":
		if !validLabel(n.Text) {
			return failure("INVALID_TEXT")
		}
		shape = newLabel(n.ID, "", n.Text, *n.X+labelWidth(n.Text, 20)/2, *n.Y+12.5)
		shape.set("containerId", nil)
		shape.set("textAlign", "left")
		shape.set("verticalAlign", "top")
	case "frame", "magicframe":
		shape.set("name", n.Text)
	case "line", "arrow", "freedraw":
		points := n.Points
		if n.Shape == "arrow" && (n.Start != "" || n.End != "") {
			start, end := e.before[n.Start], e.before[n.End]
			if n.Start == n.End || !liveElement(start) || !liveElement(end) ||
				e.draft.Depends[n.Start] == "" || e.draft.Depends[n.End] == "" || !nativeArrowTarget(start) || !nativeArrowTarget(end) {
				return failure("INVALID_BINDING")
			}
			shape.set("startBinding", fixedBinding{n.Start, [2]float64{1, .5}, "orbit"})
			shape.set("endBinding", fixedBinding{n.End, [2]float64{0, .5}, "orbit"})
			shape.set("points", [][2]float64{{0, 0}, {1, 0}})
			if err := rerouteNativeArrow(shape, e.after); err != nil {
				return err
			}
			for _, key := range []string{n.Start, n.End} {
				old, err := rawReferences(e.before[key])
				if err != nil {
					return err
				}
				e.change(key).set("boundElements", append(old, mustJSON(reference{n.ID, "arrow"})))
			}
		} else if err := setNativePath(shape, points, *n.X, *n.Y); err != nil {
			return err
		}
		if n.Shape == "freedraw" {
			if len(n.Pressures) != 0 && len(n.Pressures) != len(points) {
				return failure("INVALID_PRESSURES")
			}
			for _, value := range n.Pressures {
				if value < 0 || value > 1 {
					return failure("INVALID_PRESSURES")
				}
			}
			pressures := n.Pressures
			if pressures == nil {
				pressures = []float64{}
			}
			shape.set("pressures", pressures)
			shape.set("simulatePressure", len(n.Pressures) == 0)
			shape.set("lastCommittedPoint", nil)
		} else {
			shape.set("lastCommittedPoint", nil)
			shape.set("startArrowhead", nil)
			shape.set("endArrowhead", nil)
			if n.Shape == "line" {
				shape.set("polygon", false)
			}
			for _, fieldName := range []string{"startBinding", "endBinding"} {
				if !present(shape, fieldName) {
					shape.set(fieldName, nil)
				}
			}
			if n.Shape == "arrow" {
				shape.set("endArrowhead", "arrow")
				shape.set("elbowed", false)
			}
		}
	case "image":
		key := nativeAssetID(room, n.Operation, n.ID)
		file := maps.Clone(n.File)
		if file == nil {
			return failure("RESOURCE_UNAVAILABLE")
		}
		file.set("id", key)
		if _, err := parseImageFile(file, key); err != nil {
			return err
		}
		e.draft.files = map[string]Element{key: file}
		shape.set("fileId", key)
		shape.set("scale", []int{1, 1})
		shape.set("crop", nil)
		shape.set("status", "saved")
	}
	if len(n.Style) > 0 {
		if err := applyStyle(shape, n.Style); err != nil {
			return err
		}
	}
	hasLabel := n.Text != "" && (nativeNode(shape) || n.Shape == "arrow")
	if hasLabel {
		shape.set("boundElements", []reference{{n.ID + "-label", "text"}})
	}
	if err := e.add(shape); err != nil {
		return err
	}
	if n.Frame != nil {
		if target := *n.Frame; target != "" {
			if !liveElement(e.before[target]) || !frameElement(e.before[target]) || e.draft.Depends[target] == "" {
				return failure("INVALID_FRAME")
			}
			shape.set("frameId", target)
		}
	}
	if hasLabel {
		if !validLabel(n.Text) {
			return failure("INVALID_TEXT")
		}
		x, y := center(shape)
		label := newLabel(n.ID+"-label", n.ID, n.Text, x, y)
		label["frameId"] = shape["frameId"]
		label["groupIds"] = shape["groupIds"]
		if n.Shape == "arrow" {
			label.set("labelPosition", .5)
		}
		if err := e.add(label); err != nil {
			return err
		}
		return e.placeLabel(id(label), shape)
	}
	return nil
}

func applyStyle(e, values Element) error {
	for key, raw := range values {
		switch key {
		case "strokeColor", "backgroundColor":
			color := field[string](values, key)
			if color != "transparent" && (len(color) != 7 || !strings.HasPrefix(color, "#") || strings.ContainsFunc(color[1:], func(c rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF", c) })) {
				return failure("INVALID_STYLE")
			}
		case "fillStyle", "strokeStyle":
			choices := []string{"solid", "hachure", "cross-hatch", "zigzag"}
			if key == "strokeStyle" {
				choices = []string{"solid", "dashed", "dotted"}
			}
			if !slices.Contains(choices, field[string](values, key)) {
				return failure("INVALID_STYLE")
			}
		case "strokeWidth", "opacity", "roughness":
			value := field[*float64](values, key)
			limit := 100.0
			if key == "strokeWidth" {
				limit = 64
			}
			if key == "roughness" {
				limit = 2
			}
			if value == nil || *value < 0 || *value > limit || key == "strokeWidth" && *value == 0 {
				return failure("INVALID_STYLE")
			}
		default:
			return failure("INVALID_STYLE")
		}
		e[key] = raw
	}
	return nil
}

func setNativePath(e Element, points [][]float64, x, y float64) error {
	if len(points) < 2 || len(points) > 4096 {
		return failure("INVALID_POINTS")
	}
	origin := points[0]
	if len(origin) != 2 {
		return failure("INVALID_POINTS")
	}
	offsets := make([][2]float64, 0, len(points))
	minX, maxX, minY, maxY := 0.0, 0.0, 0.0, 0.0
	for _, p := range points {
		if len(p) != 2 || !validPosition(x+p[0], y+p[1]) {
			return failure("INVALID_POINTS")
		}
		dx, dy := p[0]-origin[0], p[1]-origin[1]
		offsets = append(offsets, [2]float64{dx, dy})
		minX, maxX, minY, maxY = min(minX, dx), max(maxX, dx), min(minY, dy), max(maxY, dy)
	}
	setBounds(e, x+origin[0], y+origin[1], maxX-minX, maxY-minY)
	e.set("points", offsets)
	return nil
}

func validateNativeBounds(e Element) error {
	if err := validateDrawingBounds(e); err != nil {
		kind := field[string](e, "type")
		if kind != "line" && kind != "freedraw" {
			return err
		}
	}
	x, y, w, h := field[float64](e, "x"), field[float64](e, "y"), field[float64](e, "width"), field[float64](e, "height")
	if !validPosition(x, y) || w < 0 || h < 0 || w > 2e6 || h > 2e6 || math.Abs(field[float64](e, "angle")) > 4*math.Pi {
		return failure("INVALID_GEOMETRY")
	}
	kind := field[string](e, "type")
	if kind == "line" || kind == "freedraw" || kind == "arrow" {
		test := make(Element)
		return setNativePath(test, field[[][]float64](e, "points"), x, y)
	}
	if w <= 0 || h <= 0 {
		return failure("INVALID_GEOMETRY")
	}
	return nil
}

func (e *nativeEditor) placeLabel(key string, parent Element) error {
	label := e.after[key]
	if !liveElement(parent) || label == nil || field[string](label, "containerId") != id(parent) {
		return failure("INVALID_REFERENCE")
	}
	if e.before[key] != nil {
		label = e.change(key)
	}
	x, y := center(parent)
	if field[string](parent, "type") == "arrow" {
		var err error
		if field[bool](parent, "elbowed") {
			x, y, err = elbowLabelCenter(parent, label)
		} else {
			x, y, err = arrowLabelCenter(parent, label)
		}
		if err != nil {
			return err
		}
	} else if field[float64](label, "width")+10 > field[float64](parent, "width") {
		return failure("LABEL_DOES_NOT_FIT")
	}
	label.set("x", x-field[float64](label, "width")/2)
	label.set("y", y-field[float64](label, "height")/2)
	return nil
}

func (e *nativeEditor) structure(n NativeEdit, selected map[string]bool) error {
	switch n.Kind {
	case "group":
		if !operationPattern.MatchString(n.Group) || len(selected) < 2 {
			return failure("INVALID_GROUP")
		}
		for _, item := range e.ordered {
			if !liveElement(item) {
				continue
			}
			if slices.Contains(groupIDs(item), n.Group) {
				return failure("CONFLICT")
			}
			if !selected[id(item)] && field[string](item, "containerId") == "" {
				for _, key := range slices.Sorted(maps.Keys(selected)) {
					for _, group := range groupIDs(e.before[key]) {
						if slices.Contains(groupIDs(item), group) {
							return failure("GROUP_SCOPE_REQUIRED")
						}
					}
				}
			}
		}
	case "ungroup":
		if n.Group == "" {
			return failure("INVALID_GROUP")
		}
	case "frame":
		if n.Frame == nil || *n.Frame != "" && (!liveElement(e.before[*n.Frame]) || !frameElement(e.before[*n.Frame]) || e.draft.Depends[*n.Frame] == "") {
			return failure("INVALID_FRAME")
		}
		if !e.wholeGroups(selected) {
			return failure("GROUP_SCOPE_REQUIRED")
		}
	}
	for _, item := range e.ordered {
		key := id(item)
		if !liveElement(item) {
			continue
		}
		parent := field[string](item, "containerId")
		if !selected[key] && !selected[parent] {
			continue
		}
		if selected[key] && parent != "" && !selected[parent] {
			return failure("BOUND_LABEL_SCOPE_REQUIRED")
		}
		updated := e.change(key)
		switch n.Kind {
		case "group":
			updated.set("groupIds", append(slices.Clone(groupIDs(item)), n.Group))
		case "ungroup":
			updated.set("groupIds", slices.DeleteFunc(slices.Clone(groupIDs(item)), func(g string) bool { return g == n.Group }))
		case "frame":
			if *n.Frame == "" {
				updated.set("frameId", nil)
			} else {
				updated.set("frameId", *n.Frame)
			}
		}
	}
	return nil
}

func (e *nativeEditor) dependentLabels(selected map[string]bool) {
	for _, item := range e.ordered {
		if liveElement(item) && selected[field[string](item, "containerId")] {
			selected[id(item)] = true
		}
	}
}

func (e *nativeEditor) deleteElements(selected map[string]bool) {
	e.dependentLabels(selected)
	for _, item := range e.ordered {
		if !liveElement(item) {
			continue
		}
		key := id(item)
		if selected[key] {
			e.change(key).set("isDeleted", true)
			continue
		}
		candidate := maps.Clone(item)
		detachReferences(candidate, selected)
		if len(changedElement(key, item, candidate).Set) > 0 {
			e.touched[key] = true
			e.after[key] = candidate
		}
	}
}

func (e *nativeEditor) duplicate(n NativeEdit, room string, selected map[string]bool) error {
	if !operationPattern.MatchString(n.ID) {
		return failure("INVALID_INPUT")
	}
	e.addFrameChildren(selected)
	e.dependentLabels(selected)
	mapped, groups := make(map[string]string), make(map[string]string)
	for key := range selected {
		mapped[key] = intentNativeID(room, n.Operation, n.ID+"/"+key)
	}
	dx, dy := 24.0, 24.0
	if n.DX != nil {
		dx = *n.DX
	}
	if n.DY != nil {
		dy = *n.DY
	}
	for _, item := range e.ordered {
		key := id(item)
		if !selected[key] {
			continue
		}
		copy := maps.Clone(item)
		copy.set("id", mapped[key])
		copy.set("x", field[float64](item, "x")+dx)
		copy.set("y", field[float64](item, "y")+dy)
		if err := mapRefs(copy, mapped, true); err != nil {
			return err
		}
		oldGroups := groupIDs(item)
		nextGroups := make([]string, 0, len(oldGroups))
		for _, group := range oldGroups {
			if groups[group] == "" {
				groups[group] = intentNativeID(room, n.Operation, "duplicate-group/"+group)
			}
			nextGroups = append(nextGroups, groups[group])
		}
		copy.set("groupIds", nextGroups)
		if err := e.add(copy); err != nil {
			return err
		}
	}
	e.draft.remapped = &NativeRemap{Elements: mapped, Groups: groups}
	return nil
}

func (e *nativeEditor) reorder(direction string, selected map[string]bool) error {
	for key := range selected {
		if parent := field[string](e.before[key], "containerId"); parent != "" && !selected[parent] {
			return failure("BOUND_LABEL_SCOPE_REQUIRED")
		}
	}
	if !e.wholeGroups(selected) {
		return failure("GROUP_SCOPE_REQUIRED")
	}
	e.dependentLabels(selected)
	var selectedItems, remaining []Element
	var live []Element
	first := -1
	for _, item := range e.ordered {
		if !liveElement(item) {
			continue
		}
		live = append(live, item)
		if selected[id(item)] {
			if first < 0 {
				first = len(remaining)
			}
			selectedItems = append(selectedItems, item)
		} else {
			remaining = append(remaining, item)
		}
	}
	var at int
	switch direction {
	case "front":
		at = len(remaining)
	case "back":
		at = 0
	case "forward", "backward":
		if direction == "forward" {
			at = min(len(remaining), first+1)
		} else {
			at = max(0, first-1)
		}
		// Never insert between a container and its native text label.
		if at > 0 && at < len(remaining) && field[string](remaining[at], "containerId") == id(remaining[at-1]) {
			if direction == "forward" {
				at++
			} else {
				at--
			}
		}
	default:
		return failure("INVALID_LAYER_DIRECTION")
	}
	ordered := slices.Concat(remaining[:at], selectedItems, remaining[at:])
	for i, item := range ordered {
		if id(item) != id(live[i]) {
			e.change(id(item))["index"] = live[i]["index"]
			e.draft.checkOrder = true
		}
	}
	return nil
}

func nativeAssetID(room, operation, source string) string {
	hash := sha256.Sum256([]byte(room + "/asset/" + operation + "/" + source))
	return hex.EncodeToString(hash[:20])
}

func (e *nativeEditor) wholeGroups(selected map[string]bool) bool {
	groups := make(map[string]bool)
	for key := range selected {
		for _, group := range groupIDs(e.before[key]) {
			groups[group] = true
		}
	}
	for _, item := range e.ordered {
		if !liveElement(item) || selected[id(item)] || selected[field[string](item, "containerId")] {
			continue
		}
		for _, group := range groupIDs(item) {
			if groups[group] {
				return false
			}
		}
	}
	return true
}
