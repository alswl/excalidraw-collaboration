package agentroom

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
)

type Intent struct {
	Operation string       `json:"operation_id"`
	Drawing   string       `json:"drawing_id"`
	Nodes     []IntentNode `json:"nodes"`
}

type IntentNode struct {
	ID     string   `json:"id"`
	Label  *string  `json:"label,omitempty"`
	X      *float64 `json:"x,omitempty"`
	Y      *float64 `json:"y,omitempty"`
	Width  *float64 `json:"width,omitempty"`
	Height *float64 `json:"height,omitempty"`
	DX     *float64 `json:"dx,omitempty"`
	DY     *float64 `json:"dy,omitempty"`
}

type IntentRecord struct {
	Native         string  `json:"native_id"`
	Baseline       Element `json:"verified_baseline,omitempty"`
	Local          Element `json:"local_baseline,omitempty"`
	LocalOperation string  `json:"local_operation,omitempty"`
	Last           Element `json:"last_declaration,omitempty"`
	Pending        string  `json:"pending_operation,omitempty"`
}

func (r IntentRecord) comparisonBaseline() Element {
	if r.Pending != "" {
		return nil
	}
	if r.Local != nil {
		return r.Local
	}
	return r.Baseline
}

type IntentDifference struct {
	ID       string          `json:"id"`
	Field    string          `json:"field"`
	Baseline json.RawMessage `json:"baseline,omitempty"`
	Live     json.RawMessage `json:"live,omitempty"`
	Desired  json.RawMessage `json:"desired,omitempty"`
}

type IntentPreview struct {
	Draft      Draft                   `json:"draft"`
	Identities map[string]string       `json:"identities"`
	Targets    map[string]Element      `json:"-"`
	Next       map[string]IntentRecord `json:"next"`
	Conflicts  []IntentDifference      `json:"field_conflicts,omitempty"`
	Preserved  []IntentDifference      `json:"preserved,omitempty"`
}

func compareIntentField(key string, base, live, desired, declared json.RawMessage) string {
	switch {
	case len(desired) == 0:
		return "omitted"
	case len(base) == 0 || len(live) == 0:
		return "unknown"
	case matchesField(key, live, desired):
		return "satisfied"
	case declared != nil && (equalJSON(declared, desired) ||
		(key != "label" && nearNumber(declared, desired, 0))):
		return "preserved"
	case matchesField(key, live, base):
		return "write"
	default:
		return "conflict"
	}
}

func intentNativeID(room, drawing, logical string) string {
	sum := sha256.Sum256([]byte(room + "/" + drawing + "/" + logical))
	return "n-" + hex.EncodeToString(sum[:16])
}

func (n IntentNode) fields() Element {
	fields := Element{}
	for key, val := range map[string]*float64{"x": n.X, "y": n.Y, "width": n.Width, "height": n.Height} {
		if val != nil {
			fields.set(key, *val)
		}
	}
	if n.Label != nil {
		fields.set("label", *n.Label)
	}
	return fields
}

func (intent Intent) Resolve(snapshot Snapshot, records map[string]IntentRecord) (Intent, bool, error) {
	resolved := intent
	resolved.Nodes = slices.Clone(intent.Nodes)
	current := byID(snapshot.Elements)
	relative := false
	for i, item := range resolved.Nodes {
		if item.DX == nil && item.DY == nil {
			continue
		}
		relative = true
		record, exists := records[item.ID]
		live := current[record.Native]
		if !exists || record.comparisonBaseline() == nil || live == nil || field[bool](live, "isDeleted") ||
			item.X != nil && item.DX != nil || item.Y != nil && item.DY != nil {
			return Intent{}, false, failure("INVALID_RELATIVE_TARGET")
		}
		if item.DX != nil {
			x := field[float64](live, "x") + *item.DX
			item.X = &x
		}
		if item.DY != nil {
			y := field[float64](live, "y") + *item.DY
			item.Y = &y
		}
		item.DX, item.DY = nil, nil
		resolved.Nodes[i] = item
	}
	return resolved, relative, nil
}

func (intent Intent) Prepare(snapshot Snapshot, room string, records map[string]IntentRecord) (IntentPreview, error) {
	preview := IntentPreview{
		Draft:      Draft{Operation: intent.Operation, Depends: make(map[string]string), intent: true},
		Identities: make(map[string]string), Next: make(map[string]IntentRecord), Targets: make(map[string]Element),
	}
	if snapshot.State != "ready" {
		return preview, failure("UNSYNCED")
	}
	if !operationPattern.MatchString(intent.Operation) || !operationPattern.MatchString(intent.Drawing) ||
		len(intent.Nodes) == 0 || len(intent.Nodes) > 32 {
		return preview, failure("INVALID_INTENT")
	}
	current := byID(snapshot.Elements)
	patches := make(map[string]Element)
	labels := make(map[string]string)
	var create []Node
	for _, item := range intent.Nodes {
		if !operationPattern.MatchString(item.ID) || preview.Identities[item.ID] != "" ||
			item.DX != nil || item.DY != nil {
			return preview, failure("INVALID_INTENT")
		}
		key := intentNativeID(room, intent.Drawing, item.ID)
		preview.Identities[item.ID] = key
		desired := item.fields()
		preview.Targets[key] = desired
		if len(desired) == 0 || (item.Label != nil && !validLabel(*item.Label)) {
			return preview, failure("INVALID_INTENT")
		}
		for _, value := range []*float64{item.X, item.Y, item.Width, item.Height} {
			if value != nil && !validPosition(*value, 0) {
				return preview, failure("INVALID_GEOMETRY")
			}
		}
		record, known := records[item.ID]
		e := current[key]
		if !known {
			if e != nil || current[key+"-label"] != nil {
				preview.Conflicts = append(preview.Conflicts, IntentDifference{ID: key, Field: "identity"})
				continue
			}
			if len(desired) != 5 {
				return preview, failure("INCOMPLETE_NODE")
			}
			create = append(create, Node{key, *item.Label, *item.X, *item.Y, *item.Width, *item.Height})
			preview.Next[item.ID] = IntentRecord{Native: key, Last: desired}
			continue
		}
		baseline := record.comparisonBaseline()
		if record.Native != key || baseline == nil || e == nil ||
			field[bool](e, "isDeleted") || field[bool](e, "locked") {
			preview.Conflicts = append(preview.Conflicts, IntentDifference{ID: key, Field: "identity"})
			continue
		}
		live := intentFields(current, key)
		if live == nil {
			return preview, failure("UNSAFE_REFERENCE")
		}
		preview.Draft.Depends[key] = token(e)
		preview.Draft.Depends[key+"-label"] = token(current[key+"-label"])
		record.Last = maps.Clone(record.Last)
		if record.Last == nil {
			record.Last = make(Element)
		}
		patch := Element{}
		for _, attr := range slices.Sorted(maps.Keys(desired)) {
			want := desired[attr]
			diff := IntentDifference{key, attr, baseline[attr], live[attr], want}
			switch compareIntentField(attr, diff.Baseline, diff.Live, want, record.Last[attr]) {
			case "satisfied":
				record.Last[attr] = want
			case "preserved":
				preview.Preserved = append(preview.Preserved, diff)
			case "write":
				record.Last[attr] = want
				if attr == "label" {
					labels[key+"-label"] = *item.Label
				} else {
					patch[attr] = want
				}
			default:
				preview.Conflicts = append(preview.Conflicts, diff)
			}
		}
		if len(patch) != 0 {
			patches[key] = patch
		}
		preview.Next[item.ID] = record
	}
	if len(preview.Conflicts) != 0 {
		return preview, failure("CONFLICT")
	}
	if len(create) != 0 {
		drawing := Drawing{Operation: intent.Operation, Kind: "nodes", Nodes: create}
		draft, err := drawing.Draft(snapshot)
		if err != nil {
			return preview, err
		}
		maps.Copy(preview.Draft.Depends, draft.Depends)
		preview.Draft.Edits = append(preview.Draft.Edits, draft.Edits...)
	}
	affectedLabels := maps.Clone(labels)
	for _, key := range slices.Sorted(maps.Keys(patches)) {
		node := maps.Clone(current[key])
		maps.Copy(node, patches[key])
		if field[float64](node, "width") < 40 || field[float64](node, "height") < 30 {
			return preview, failure("INVALID_GEOMETRY")
		}
		label := key + "-label"
		if _, changed := affectedLabels[label]; !changed {
			affectedLabels[label] = field[string](current[label], "text")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(affectedLabels)) {
		label := current[key]
		nodeID := field[string](label, "containerId")
		node := maps.Clone(current[nodeID])
		maps.Copy(node, patches[nodeID])
		width := field[float64](label, "width")
		if text, changed := labels[key]; changed {
			width = labelWidth(text, field[float64](label, "fontSize"))
		}
		if width+10 > field[float64](node, "width") {
			return preview, failure("LABEL_DOES_NOT_FIT")
		}
	}

	updates, err := geometryEdits(current, patches, labels, preview.Draft.Depends)
	if err != nil {
		return preview, err
	}
	preview.Draft.Edits = append(preview.Draft.Edits, updates...)
	return preview, nil
}

func intentFields(current map[string]Element, key string) Element {
	node, label := current[key], current[key+"-label"]
	if !supportedNode(node) || field[bool](node, "isDeleted") || label == nil || field[bool](label, "isDeleted") ||
		field[string](label, "containerId") != key || field[string](label, "type") != "text" ||
		!slices.Contains(field[[]reference](node, "boundElements"), reference{key + "-label", "text"}) ||
		field[*string](label, "text") == nil {
		return nil
	}
	projected := subfields(node, "x", "y", "width", "height")
	projected["label"] = label["text"]
	return projected
}
