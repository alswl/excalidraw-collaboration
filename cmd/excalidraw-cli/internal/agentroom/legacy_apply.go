package agentroom

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

var operationPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,80}$`)

type Edit struct {
	ID     string   `json:"id"`
	Create Element  `json:"create,omitempty"`
	Set    Element  `json:"set,omitempty"`
	Remove []string `json:"remove,omitempty"`
}

type Draft struct {
	Operation                string            `json:"operation_id"`
	Depends                  map[string]string `json:"dependencies"`
	Edits                    []Edit            `json:"edits"`
	intent                   bool
	native, checkOrder, undo bool
	undoWire                 map[string]string
	files                    map[string]Element
	remapped                 *NativeRemap
	observedScope            map[string]string
	observedOrder            string
	layout                   *layoutGuard
}

type Plan struct {
	Operation                string            `json:"operation_id"`
	Depends                  map[string]string `json:"dependencies"`
	Changes                  []Edit            `json:"changes"`
	Conflicts                []string          `json:"conflict_ids,omitempty"`
	connection               string
	native, checkOrder, undo bool
	undoWire                 map[string]string
	scope                    map[string]string
	orderToken               string
	files                    map[string]Element
	needsAssets              bool
	verifiedAssets           map[string]string
	Remapped                 *NativeRemap `json:"remapped,omitempty"`
	AssetIDs                 []string     `json:"storage_file_ids,omitempty"`
	layout                   *layoutGuard
	selection                *SelectionResult
}

func canonical(raw []byte) []byte {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil
	}
	data, _ := json.Marshal(value)
	return data
}

func equalJSON(a, b []byte) bool { return bytes.Equal(canonical(a), canonical(b)) }

func token(e Element) string {
	if e == nil {
		return ""
	}
	data, _ := json.Marshal(e)
	sum := sha256.Sum256(canonical(data))
	return hex.EncodeToString(sum[:])
}

func sceneRevision(elements []Element) string {
	revision := make(Element, len(elements))
	for _, element := range elements {
		revision.set(id(element), token(element))
	}
	return token(revision)
}

func roomTag(room string) string {
	sum := sha256.Sum256([]byte(room))
	return hex.EncodeToString(sum[:])
}

func byID(elements []Element) map[string]Element {
	result := make(map[string]Element, len(elements))
	for _, e := range elements {
		result[id(e)] = e
	}
	return result
}

func (v Snapshot) Tokens() map[string]string {
	result := make(map[string]string, len(v.Elements))
	for _, e := range v.Elements {
		result[id(e)] = token(e)
	}
	return result
}

func (s *Session) Preview(ctx context.Context, draft Draft) (Plan, error) {
	plan := Plan{Operation: draft.Operation, Depends: maps.Clone(draft.Depends), Changes: []Edit{}}
	err := s.call(ctx, func(r *replica) error {
		if !r.ready || len(r.snapshot.Members) == 0 {
			return failure("UNSYNCED")
		}
		if !operationPattern.MatchString(draft.Operation) || (len(draft.Edits) == 0 && !draft.intent && !draft.native) || len(draft.Edits) > 128 {
			return failure("INVALID_PLAN")
		}
		plan.connection = r.snapshot.Connection
		if draft.layout != nil && draft.layout.conn != plan.connection {
			plan.Conflicts = []string{draft.layout.arrow}
			return failure("CONFLICT")
		}
		if plan.Depends == nil {
			plan.Depends = make(map[string]string)
		}
		current := byID(r.elements)
		plan.Conflicts = staleUndoDependencies(current, r.wire, plan.Depends, draft.undoWire)
		if len(plan.Conflicts) > 0 {
			return failure("CONFLICT")
		}
		if err := checkOrder(r.elements); err != nil {
			return err
		}
		if draft.native {
			return makeNativePlan(current, draft, &plan)
		}
		seen := make(map[string]bool)
		after := maps.Clone(current)
		for _, edit := range draft.Edits {
			if edit.ID == "" || seen[edit.ID] || len(edit.Remove) != 0 {
				return failure("INVALID_PLAN")
			}
			seen[edit.ID] = true
			before := current[edit.ID]
			if edit.Create != nil {
				if before != nil {
					plan.Conflicts = []string{edit.ID}
					return failure("CONFLICT")
				}
				if len(edit.Set) != 0 || id(edit.Create) != edit.ID || field[bool](edit.Create, "isDeleted") ||
					field[string](edit.Create, "type") == "image" || present(edit.Create, "fileId") ||
					!knownDrawingType(field[string](edit.Create, "type")) {
					return failure("INVALID_CREATION")
				}
				plan.Depends[edit.ID] = ""
				after[edit.ID] = edit.Create
				plan.Changes = append(plan.Changes, edit)
				continue
			}
			if before == nil || plan.Depends[edit.ID] == "" || field[bool](before, "isDeleted") || field[bool](before, "locked") {
				plan.Conflicts = []string{edit.ID}
				return failure("CONFLICT")
			}
			if !knownDrawingType(field[string](before, "type")) {
				return failure("UNSUPPORTED_ELEMENT")
			}
			next := maps.Clone(before)
			changed := make(Element)
			for key, value := range edit.Set {
				if !validPatchField(key, value) {
					return failure("INVALID_PATCH")
				}
				same := equalJSON(value, before[key])
				if draft.intent {
					same = matchesField(key, before[key], value)
				}
				if !same {
					next[key] = value
					changed[key] = value
				}
			}
			if len(changed) == 0 {
				continue
			}
			after[edit.ID] = next
			plan.Changes = append(plan.Changes, Edit{ID: edit.ID, Set: changed})
		}
		for _, change := range plan.Changes {
			// Every linked element must be explicitly observed or created by this batch.
			for _, candidate := range []Element{current[change.ID], after[change.ID]} {
				targets, err := references(candidate)
				if err != nil {
					return err
				}
				for _, target := range targets {
					found := after[target]
					if found == nil || field[bool](found, "isDeleted") ||
						(current[target] != nil && plan.Depends[target] == "") {
						plan.Conflicts = append(plan.Conflicts, target)
					}
				}
			}
		}
		if len(plan.Conflicts) > 0 {
			return failure("CONFLICT")
		}
		if err := checkPlannedScene(after, plan.Changes); err != nil {
			return err
		}
		return nil
	})
	return plan, err
}

func staleDependencies(current map[string]Element, depends map[string]string) []string {
	var conflicts []string
	for key, expected := range depends {
		if token(current[key]) != expected {
			conflicts = append(conflicts, key)
		}
	}
	slices.Sort(conflicts)
	return conflicts
}

func (s *Session) Commit(ctx context.Context, plan Plan, reserve func(Outcome) error) (Outcome, error) {
	result := Outcome{Operation: plan.Operation, Code: "UNCONFIRMED", RoomTag: roomTag(s.invite.room)}
	err := s.call(ctx, func(r *replica) error {
		result.Sender = r.snapshot.Connection
		if plan.selection != nil {
			trace := *plan.selection
			result.Selection = &trace
			result.ModelCalls = trace.ModelCalls
		}
		if plan.connection == "" || !r.ready || len(r.snapshot.Members) == 0 || result.Sender != plan.connection {
			if result.Selection != nil {
				result.Selection.Choice = ""
				result.Selection.Fallback = slices.Concat(result.Selection.Fallback, []string{"connection_changed"})
			}
			result.Gap = "Reconnect and preview against a current online scene."
			return nil
		}
		current := byID(r.elements)
		result.Conflicts = staleDependencies(current, plan.Depends)
		if plan.native {
			result.Conflicts = nativePlanConflicts(current, r.wire, plan)
		}
		if len(result.Conflicts) > 0 {
			if result.Selection != nil {
				result.Selection.Choice = ""
				result.Selection.Fallback = slices.Concat(result.Selection.Fallback, []string{"dependencies_changed"})
			}
			result.Code = "CONFLICT"
			return nil
		}
		if len(plan.Changes) == 0 {
			result.Code = "NOOP"
			satisfied := true
			result.SemanticSatisfied = &satisfied
			return reserve(result)
		}
		if err := checkOrder(r.elements); err != nil {
			return err
		}
		indices := make(map[string]string, len(r.elements))
		for _, e := range r.elements {
			indices[field[string](e, "index")] = id(e)
		}
		for _, change := range plan.Changes {
			if plan.native || change.Create == nil {
				continue
			}
			at := field[string](change.Create, "index")
			if other := indices[at]; other != "" {
				result.Conflicts = append(result.Conflicts, other, change.ID)
			}
			indices[at] = change.ID
		}
		if len(result.Conflicts) > 0 {
			result.Code = "CONFLICT"
			return nil
		}
		if plan.needsAssets && len(plan.verifiedAssets) == 0 {
			return failure("IMAGE_STORAGE_UNVERIFIED")
		}
		patch := make([]Element, 0, len(plan.Changes))
		inverse := make([]Edit, 0, len(plan.Changes))
		wire := byID(r.wire)
		submittedAt := time.Now().UTC()
		now := submittedAt.UnixMilli()
		for _, change := range plan.Changes {
			next := maps.Clone(current[change.ID])
			var expected Element
			if change.Create != nil {
				next = maps.Clone(change.Create)
				expected = maps.Clone(next)
				// The allocated index can be normalized during reconciliation.
				delete(expected, "index")
				state := Element{}
				state.set("isDeleted", true)
				inverse = append(inverse, Edit{ID: change.ID, Set: state})
			} else {
				maps.Copy(next, change.Set)
				expected = maps.Clone(change.Set)
				if expected == nil {
					expected = make(Element)
				}
				for _, key := range change.Remove {
					delete(next, key)
				}
				inverse = append(inverse, changedElement(change.ID, next, current[change.ID]))
				if change.Set["index"] == nil && !slices.Contains(change.Remove, "index") {
					next["index"] = wire[change.ID]["index"]
				}
			}
			next.set("version", field[int64](current[change.ID], "version")+1)
			var random [4]byte
			rand.Read(random[:])
			next.set("versionNonce", binary.LittleEndian.Uint32(random[:])&0x7fffffff)
			next.set("updated", now)
			if next["isDeleted"] == nil {
				next.set("isDeleted", false)
			}
			patch = append(patch, next)
			for _, key := range []string{"version", "versionNonce", "isDeleted", "updated"} {
				expected[key] = next[key]
			}
			result.Effects = append(result.Effects, Effect{
				ID: change.ID, Token: token(next), Fields: expected, Removed: slices.Clone(change.Remove),
			})
		}
		next := r.scene
		if err := validateElements(patch); err != nil {
			return err
		}
		if err := next.merge(patch, nil); err != nil {
			return err
		}
		current = byID(next.elements)
		if plan.native {
			if err := checkProposedOrder(current); err != nil {
				return err
			}
			if err := validateNativeScope(current, plan.scope); err != nil {
				return err
			}
			if plan.checkOrder {
				proposed := slices.Collect(maps.Values(plannedElements(byID(r.elements), plan.Changes)))
				sortScene(proposed)
				if !slices.Equal(ids(proposed), ids(next.elements)) {
					for _, change := range plan.Changes {
						result.Conflicts = append(result.Conflicts, change.ID)
					}
					result.Code = "CONFLICT"
					result.Effects = nil
					result.Gap = "The current native indices cannot represent the proposed layer order."
					return nil
				}
			}
		} else if err := checkPlannedScene(current, plan.Changes); err != nil {
			return err
		}
		before := byID(r.elements)
		guard := dependencyScope(before, current, plan.Changes)
		maps.Copy(guard, plan.Depends)
		for _, e := range patch {
			guard[id(e)] = token(current[id(e)])
		}
		result.Undo = &UndoRecord{Edits: inverse, Depends: guard, CheckOrder: plan.checkOrder}
		if plan.checkOrder {
			result.Undo.Order = nativeOrderToken(current)
		} else {
			// An unrelated append can change projected indices without
			// editing the native revisions in the undo scope.
			result.Undo.WireDepends = make(map[string]string, len(guard))
			for _, element := range next.wire {
				if scopeContains(guard, id(element)) {
					result.Undo.WireDepends[id(element)] = token(element)
				}
			}
		}

		broadcast := !r.localOnly || len(r.snapshot.Members) > 1
		result.SubmittedAt = &submittedAt
		if broadcast {
			result.QueuePending = true
			result.Gap = "The operation was reserved. Reread before retrying an uncertain submission."
		} else {
			result.Gap = localCommitGap
			result.LocalApplied = true
			result.localScene = current
			satisfied := true
			result.SemanticSatisfied = &satisfied
		}
		if err := reserve(result); err != nil {
			result.QueuePending = false
			result.LocalApplied = false
			result.localScene = nil
			result.SemanticSatisfied = nil
			result.Gap = "Operation journal was unavailable."
			return err
		}
		if broadcast {
			result.QueuePending = false
			if _, err := r.native.broadcast(ctx, s.invite.aead, s.invite.room, "SCENE_UPDATE", result.Sender, patch); err != nil {
				result.Gap = "The complete native update was not sent. Reread before previewing a new operation."
				result.Undo = nil
				s.stop(r, err)
				return nil
			}
			result.Frames = 1
			result.Gap = "Verify the native update on a separate connection."
			r.snapshot.WriteFrames++
		}
		r.scene = next
		maps.Copy(r.verifiedFiles, plan.verifiedAssets)
		r.snapshot.Revision++
		return nil
	})
	return result, err
}

func present(e Element, key string) bool {
	return len(e[key]) != 0 && !bytes.Equal(e[key], []byte("null"))
}

func references(e Element) ([]string, error) {
	if e == nil {
		return nil, nil
	}
	var result []string
	for _, key := range []string{"frameId", "containerId", "startBinding", "endBinding", "boundElements", "groupIds"} {
		if !present(e, key) {
			continue
		}
		switch key {
		case "frameId", "containerId":
			ref := field[string](e, key)
			if ref == "" {
				return nil, failure("INVALID_REFERENCE")
			}
			result = append(result, ref)
		case "startBinding", "endBinding":
			ref := field[struct {
				ElementID string `json:"elementId"`
			}](e, key).ElementID
			if ref == "" {
				return nil, failure("INVALID_REFERENCE")
			}
			result = append(result, ref)
		case "boundElements":
			refs := field[[]reference](e, key)
			if refs == nil {
				return nil, failure("INVALID_REFERENCE")
			}
			for _, ref := range refs {
				if ref.ID == "" || (ref.Type != "arrow" && ref.Type != "text") {
					return nil, failure("INVALID_REFERENCE")
				}
				result = append(result, ref.ID)
			}
		case "groupIds":
			group := field[[]string](e, key)
			if group == nil || len(group) != 0 {
				return nil, failure("GROUP_SCOPE_REQUIRED")
			}
		}
	}
	return result, nil
}

func checkPlannedScene(scene map[string]Element, changes []Edit) error {
	elements := slices.Collect(maps.Values(scene))
	sortScene(elements)
	if err := checkOrder(elements); err != nil {
		return err
	}
	touched := make(map[string]bool, len(changes))
	for _, edit := range changes {
		touched[edit.ID] = true
	}
	view := repairedBindings(elements)
	for i, element := range elements {
		if !touched[id(element)] || field[bool](element, "isDeleted") {
			continue
		}
		if knownDrawingType(field[string](element, "type")) {
			if err := validateDrawingBounds(element); err != nil {
				return err
			}
		}
		if !sameReferences(field[[]reference](element, "boundElements"), field[[]reference](view[i], "boundElements")) {
			return failure("BINDING_REPAIR_REQUIRED")
		}
		for _, key := range []string{"containerId", "frameId", "startBinding", "endBinding"} {
			target := field[string](element, key)
			if key == "startBinding" || key == "endBinding" {
				target = field[struct {
					ElementID string `json:"elementId"`
				}](element, key).ElementID
			}
			if target != "" && (scene[target] == nil || target == id(element) || field[bool](scene[target], "isDeleted")) {
				return failure("INVALID_REFERENCE")
			}
		}
	}
	return nil
}

func validateDrawingBounds(element Element) error {
	for _, key := range []string{"x", "y", "width", "height"} {
		if field[*float64](element, key) == nil {
			return failure("INVALID_GEOMETRY")
		}
	}
	x, y := field[float64](element, "x"), field[float64](element, "y")
	width, height := field[float64](element, "width"), field[float64](element, "height")
	if !validPosition(x, y) || width < 0 || height < 0 || width > 2e6 || height > 2e6 {
		return failure("INVALID_GEOMETRY")
	}
	if field[string](element, "type") != "arrow" && (width <= 0 || height <= 0) {
		return failure("INVALID_GEOMETRY")
	}
	return nil
}

func checkSeed(seed []Element) error {
	changes := make([]Edit, 0, len(seed))
	for _, e := range seed {
		changes = append(changes, Edit{ID: id(e)})
	}
	return checkPlannedScene(byID(seed), changes)
}

func checkOrder(elements []Element) error {
	if !validNativeIndices(elements) || !inNativeOrder(elements) {
		return failure("INVALID_NATIVE_ORDER")
	}
	return nil
}

func validNativeIndices(elements []Element) bool {
	seen := make(map[string]bool, len(elements))
	for _, e := range elements {
		index := field[string](e, "index")
		if seen[index] || !validLegacyIndex(index) {
			return false
		}
		seen[index] = true
	}
	return true
}

func inNativeOrder(elements []Element) bool {
	return slices.IsSortedFunc(elements, func(a, b Element) int {
		return strings.Compare(field[string](a, "index"), field[string](b, "index"))
	})
}

func validLegacyIndex(index string) bool {
	if len(index) < 2 || len(index) > 128 {
		return false
	}
	var integer int
	switch head := index[0]; {
	case head >= 'a' && head <= 'z':
		integer = int(head-'a') + 2
	case head >= 'A' && head <= 'Z':
		integer = int('Z'-head) + 2
	default:
		return false
	}
	if len(index) < integer || (len(index) > integer && strings.HasSuffix(index, "0")) ||
		index == "A00000000000000000000000000" {
		return false
	}
	for _, digit := range index[1:] {
		if !strings.ContainsRune("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", digit) {
			return false
		}
	}
	return true
}

func knownDrawingType(kind string) bool {
	switch kind {
	case "rectangle", "diamond", "ellipse", "text", "arrow":
		return true
	default:
		return false
	}
}

func validPatchField(key string, value json.RawMessage) bool {
	test := Element{key: value}
	switch key {
	case "x", "y", "width", "height", "angle":
		return field[*float64](test, key) != nil
	case "text", "originalText":
		return field[*string](test, key) != nil
	case "points":
		points := field[[][]float64](test, key)
		return len(points) == 2 && len(points[0]) == 2 && len(points[1]) == 2
	case "boundElements":
		return field[[]reference](test, key) != nil
	default:
		return false
	}
}

func (p Plan) WithSelection(trace SelectionResult) Plan { p.selection = &trace; return p }
