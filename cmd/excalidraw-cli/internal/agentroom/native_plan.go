package agentroom

import (
	"maps"
	"slices"
)

func (draft *Draft) captureNativeScope(before map[string]Element) {
	draft.observedScope = dependencyScope(before, plannedElements(before, draft.Edits), draft.Edits)
	if draft.Depends == nil {
		draft.Depends = make(map[string]string)
	}
	for key, value := range draft.observedScope {
		if _, supplied := draft.Depends[key]; !supplied {
			draft.Depends[key] = value
		}
	}
	if draft.checkOrder {
		draft.observedOrder = nativeOrderToken(before)
	}
}

func makeNativePlan(before map[string]Element, draft Draft, plan *Plan) error {
	seen := make(map[string]bool)
	plan.native = true
	plan.layout = draft.layout
	if extra := draft.layout.newObstacles(before); len(extra) > 0 {
		plan.Conflicts = extra
		return failure("CONFLICT")
	}
	plan.files = draft.files
	plan.Remapped = draft.remapped
	plan.checkOrder = draft.checkOrder
	plan.undo = draft.undo
	plan.undoWire = maps.Clone(draft.undoWire)
	for _, edit := range draft.Edits {
		if edit.ID == "" || seen[edit.ID] {
			return failure("INVALID_PLAN")
		}
		seen[edit.ID] = true
		old := before[edit.ID]
		if edit.Create != nil {
			if old != nil {
				plan.Conflicts = []string{edit.ID}
				return failure("CONFLICT")
			}
			if id(edit.Create) != edit.ID || len(edit.Set) != 0 || len(edit.Remove) != 0 ||
				!knownNativeType(field[string](edit.Create, "type")) {
				return failure("INVALID_CREATION")
			}
			plan.Changes = append(plan.Changes, edit)
			continue
		}
		if old == nil || !knownNativeType(field[string](old, "type")) ||
			(!draft.undo && (field[bool](old, "isDeleted") ||
				(field[bool](old, "locked") && (len(edit.Set) != 1 || field[*bool](edit.Set, "locked") == nil)))) {
			plan.Conflicts = []string{edit.ID}
			return failure("CONFLICT")
		}
		for key := range edit.Set {
			if !editableNativeField(key) {
				return failure("INVALID_PATCH")
			}
		}
		for _, key := range edit.Remove {
			if !editableNativeField(key) || !draft.undo {
				return failure("INVALID_PATCH")
			}
		}
		diff := changedElement(edit.ID, old, nativeAfter(old, edit))
		if len(diff.Set)+len(diff.Remove) > 0 {
			plan.Changes = append(plan.Changes, diff)
		}
	}
	after := plannedElements(before, plan.Changes)
	plan.scope = dependencyScope(before, after, plan.Changes)
	for key := range plan.scope {
		if !scopeContains(draft.observedScope, key) {
			plan.Conflicts = append(plan.Conflicts, key)
		}
	}
	if plan.checkOrder {
		plan.orderToken = nativeOrderToken(before)
		if plan.orderToken != draft.observedOrder {
			for _, edit := range plan.Changes {
				plan.Conflicts = append(plan.Conflicts, edit.ID)
			}
		}
	}
	if len(plan.Conflicts) > 0 {
		slices.Sort(plan.Conflicts)
		plan.Conflicts = slices.Compact(plan.Conflicts)
		return failure("CONFLICT")
	}
	maps.Copy(plan.Depends, plan.scope)
	for _, change := range plan.Changes {
		element := after[change.ID]
		if liveElement(element) {
			if field[string](element, "type") == "image" {
				plan.needsAssets = true
				plan.AssetIDs = append(plan.AssetIDs, field[string](element, "fileId"))
			}
			if err := validateNativeBounds(element); err != nil {
				return err
			}
		}
	}
	slices.Sort(plan.AssetIDs)
	plan.AssetIDs = slices.Compact(plan.AssetIDs)
	if err := validateNativeScope(after, plan.scope); err != nil {
		return err
	}
	return checkProposedOrder(after)
}

func nativeAfter(old Element, edit Edit) Element {
	if edit.Create != nil {
		return maps.Clone(edit.Create)
	}
	next := maps.Clone(old)
	if next == nil {
		next = make(Element)
	}
	maps.Copy(next, edit.Set)
	for _, key := range edit.Remove {
		delete(next, key)
	}
	return next
}

func plannedElements(before map[string]Element, changes []Edit) map[string]Element {
	after := maps.Clone(before)
	for _, edit := range changes {
		after[edit.ID] = nativeAfter(before[edit.ID], edit)
	}
	return after
}

func checkProposedOrder(after map[string]Element) error {
	elements := slices.Collect(maps.Values(after))
	sortScene(elements)
	return checkOrder(elements)
}

func nativeOrderToken(scene map[string]Element) string {
	record := make(Element, len(scene))
	for key, e := range scene {
		record[key] = e["index"]
	}
	return token(record)
}

func nativePlanConflicts(current map[string]Element, wire []Element, plan Plan) []string {
	conflicts := staleUndoDependencies(current, wire, plan.Depends, plan.undoWire)
	conflicts = append(conflicts, plan.layout.newObstacles(current)...)
	if len(conflicts) > 0 {
		return conflicts
	}
	proposed := plannedElements(current, plan.Changes)
	for id := range dependencyScope(current, proposed, plan.Changes) {
		if _, ok := plan.scope[id]; !ok {
			conflicts = append(conflicts, id)
		}
	}
	for _, edit := range plan.Changes {
		if edit.Create == nil && !present(edit.Set, "index") {
			continue
		}
		index := field[string](proposed[edit.ID], "index")
		for key, other := range proposed {
			if key != edit.ID && index == field[string](other, "index") {
				conflicts = append(conflicts, key, edit.ID)
			}
		}
	}
	if plan.checkOrder && nativeOrderToken(current) != plan.orderToken {
		for _, edit := range plan.Changes {
			conflicts = append(conflicts, edit.ID)
		}
	}
	slices.Sort(conflicts)
	return slices.Compact(conflicts)
}

func knownNativeType(kind string) bool {
	return knownDrawingType(kind) || slices.Contains([]string{"freedraw", "line", "image", "frame", "magicframe"}, kind)
}

func editableNativeField(key string) bool {
	return slices.Contains([]string{"x", "y", "width", "height", "angle", "points", "pressures", "text", "originalText", "fontSize", "index", "isDeleted",
		"locked", "boundElements", "containerId", "frameId", "groupIds", "startBinding", "endBinding", "strokeColor", "backgroundColor",
		"fillStyle", "strokeStyle", "strokeWidth", "roughness", "opacity", "labelPosition", "fixedSegments"}, key)
}

// RestoreNativeMove restores an already resolved, local preview. The saved
// dependencies still fence the fixed target and its membership scope.
func (draft Draft) RestoreNativeMove() Draft {
	draft.native = true
	draft.observedScope = maps.Clone(draft.Depends)
	return draft
}
