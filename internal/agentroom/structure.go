package agentroom

import (
	"encoding/json"
	"maps"
	"slices"
)

func liveElement(e Element) bool { return e != nil && !field[bool](e, "isDeleted") }
func frameElement(e Element) bool {
	return slices.Contains([]string{"frame", "magicframe"}, field[string](e, "type"))
}
func nativeNode(e Element) bool {
	return slices.Contains([]string{"rectangle", "diamond", "ellipse"}, field[string](e, "type"))
}
func boundID(e Element, key string) string { return field[fixedBinding](e, key).ElementID }

func groupIDs(e Element) []string { return field[[]string](e, "groupIds") }

func nativeRefs(e Element) ([]string, error) {
	if e == nil {
		return nil, nil
	}
	if present(e, "groupIds") {
		groups := groupIDs(e)
		if groups == nil {
			return nil, failure("INVALID_GROUP")
		}
		seen := make(map[string]bool, len(groups))
		for _, group := range groups {
			if group == "" || seen[group] {
				return nil, failure("INVALID_GROUP")
			}
			seen[group] = true
		}
	}
	copy := maps.Clone(e)
	delete(copy, "groupIds")
	return references(copy)
}

// dependencyScope covers both directions of bindings, frame membership and
// group membership in the previous and proposed scene.
func dependencyScope(before, after map[string]Element, changes []Edit) map[string]string {
	graph := make(map[string][]string)
	link := func(a, b string) { graph[a] = append(graph[a], b); graph[b] = append(graph[b], a) }
	for _, scene := range []map[string]Element{before, after} {
		for key, e := range scene {
			if !liveElement(e) {
				continue
			}
			// Read each relationship independently. One malformed field
			// cannot hide an otherwise valid incoming edge.
			for _, parent := range []string{field[string](e, "frameId"), field[string](e, "containerId"), boundID(e, "startBinding"), boundID(e, "endBinding")} {
				if parent != "" {
					link(key, parent)
				}
			}
			for _, ref := range field[[]reference](e, "boundElements") {
				if ref.ID != "" {
					link(key, ref.ID)
				}
			}
			for _, group := range groupIDs(e) {
				link(key, "\x00group/"+group)
			}
		}
	}
	result := make(map[string]string)
	seen := make(map[string]bool)
	queue := make([]string, 0, len(changes))
	for _, change := range changes {
		queue = append(queue, change.ID)
	}
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		if seen[key] {
			continue
		}
		seen[key] = true
		if len(key) > 0 && key[0] != 0 {
			result[key] = token(before[key])
		}
		queue = append(queue, graph[key]...)
	}
	return result
}

func validateNativeScope(scene map[string]Element, scope map[string]string) error {
	actual := make(map[string][]reference)
	labels := make(map[string]bool)
	for key, e := range scene {
		if !liveElement(e) {
			continue
		}
		if parent := field[string](e, "containerId"); parent != "" {
			if _, checked := scope[key]; checked || scopeContains(scope, parent) {
				target := scene[parent]
				if field[string](e, "type") != "text" || !liveElement(target) || (!nativeNode(target) && field[string](target, "type") != "arrow") ||
					labels[parent] || field[string](e, "frameId") != field[string](target, "frameId") ||
					!slices.Equal(groupIDs(e), groupIDs(target)) {
					return failure("INVALID_REFERENCE")
				}
				labels[parent] = true
			}
			actual[parent] = append(actual[parent], reference{key, "text"})
		}
		for i, fieldName := range []string{"startBinding", "endBinding"} {
			target := boundID(e, fieldName)
			if target != "" && (i == 0 || target != boundID(e, "startBinding")) {
				actual[target] = append(actual[target], reference{key, "arrow"})
			}
		}
	}
	frames := make(map[string]string)
	for key := range scope {
		e := scene[key]
		if !liveElement(e) {
			continue
		}
		refs, err := nativeRefs(e)
		if err != nil {
			return err
		}
		for _, target := range refs {
			if target == key || !liveElement(scene[target]) {
				return failure("INVALID_REFERENCE")
			}
		}
		if !sameReferences(field[[]reference](e, "boundElements"), actual[key]) {
			return failure("BINDING_REPAIR_REQUIRED")
		}
		if parent := field[string](e, "frameId"); parent != "" {
			if !frameElement(scene[parent]) {
				return failure("INVALID_FRAME")
			}
			frames[key] = parent
		}
		for _, f := range []string{"startBinding", "endBinding"} {
			if target := boundID(e, f); target != "" && (field[string](e, "type") != "arrow" || !nativeArrowTarget(scene[target])) {
				return failure("INVALID_REFERENCE")
			}
		}
		if field[string](e, "type") == "image" && !roomPattern.MatchString(field[string](e, "fileId")) {
			return failure("INVALID_FILE_REFERENCE")
		}
	}
	state := make(map[string]uint8)
	var visit func(string) bool
	visit = func(id string) bool {
		if state[id] == 1 {
			return false
		}
		if state[id] == 2 {
			return true
		}
		state[id] = 1
		if parent := frames[id]; parent != "" && !visit(parent) {
			return false
		}
		state[id] = 2
		return true
	}
	for id := range frames {
		if !visit(id) {
			return failure("FRAME_CYCLE")
		}
	}
	return nil
}

func scopeContains(scope map[string]string, id string) bool { _, ok := scope[id]; return ok }

func nativeArrowTarget(e Element) bool {
	switch field[string](e, "type") {
	case "rectangle", "diamond", "ellipse", "image", "frame", "magicframe", "iframe", "embeddable":
		return true
	case "text":
		return field[string](e, "containerId") == ""
	default:
		return false
	}
}

func mapRefs(e Element, mapping map[string]string, clearExternal bool) error {
	if _, err := nativeRefs(e); err != nil {
		return err
	}
	for _, key := range []string{"containerId", "frameId"} {
		old := field[string](e, key)
		if next := mapping[old]; next != "" {
			e.set(key, next)
		} else if old != "" && clearExternal {
			e.set(key, nil)
		}
	}
	for _, key := range []string{"startBinding", "endBinding"} {
		old := boundID(e, key)
		if next := mapping[old]; next != "" {
			binding := field[Element](e, key)
			binding.set("elementId", next)
			e.set(key, binding)
		} else if old != "" && clearExternal {
			e.set(key, nil)
		}
	}
	if present(e, "boundElements") {
		refs := field[[]Element](e, "boundElements")
		next := make([]Element, 0, len(refs))
		for _, ref := range refs {
			if key := mapping[id(ref)]; key != "" {
				ref.set("id", key)
			} else if clearExternal {
				continue
			}
			next = append(next, ref)
		}
		e.set("boundElements", next)
	}
	return nil
}

func changedElement(key string, before, after Element) Edit {
	result := Edit{ID: key, Set: make(Element)}
	for name, value := range after {
		if !equalJSON(value, before[name]) {
			result.Set[name] = value
		}
	}
	for name := range before {
		if _, ok := after[name]; !ok {
			result.Remove = append(result.Remove, name)
		}
	}
	slices.Sort(result.Remove)
	return result
}

func detachReferences(e Element, deleted map[string]bool) {
	for _, key := range []string{"frameId", "containerId"} {
		if deleted[field[string](e, key)] {
			e.set(key, nil)
		}
	}
	for _, key := range []string{"startBinding", "endBinding"} {
		if deleted[boundID(e, key)] {
			e.set(key, nil)
		}
	}
	raw := field[[]json.RawMessage](e, "boundElements")
	kept := slices.DeleteFunc(raw, func(ref json.RawMessage) bool {
		var item reference
		return json.Unmarshal(ref, &item) == nil && deleted[item.ID]
	})
	if len(kept) < len(raw) {
		e.set("boundElements", kept)
	}
}
