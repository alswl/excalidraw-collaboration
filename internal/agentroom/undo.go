package agentroom

import (
	"maps"
	"slices"
)

type UndoRecord struct {
	Edits       []Edit            `json:"edits"`
	Depends     map[string]string `json:"dependencies"`
	WireDepends map[string]string `json:"wire_dependencies,omitempty"`
	CheckOrder  bool              `json:"check_order,omitempty"`
	Order       string            `json:"order,omitempty"`
}

func (record UndoRecord) Draft(operation string, snapshot Snapshot) (Draft, []string, error) {
	draft := Draft{Operation: operation, Depends: maps.Clone(record.Depends), Edits: record.Edits, native: true, checkOrder: record.CheckOrder, undo: true}
	current := byID(snapshot.Elements)
	var wireConflicts []string
	if !record.CheckOrder {
		draft.undoWire = make(map[string]string, len(record.Depends))
		for key, expected := range record.Depends {
			element := current[key]
			wire := element
			if index, projected := snapshot.wireIndices[key]; projected {
				wire = maps.Clone(element)
				wire["index"] = index
			}
			wireToken := token(wire)
			recorded, hasRecord := record.WireDepends[key]
			if hasRecord && wireToken != recorded {
				wireConflicts = append(wireConflicts, key)
				continue
			}
			projectedToken := token(element)
			if hasRecord || wireToken == expected || projectedToken == expected {
				draft.Depends[key] = projectedToken
				draft.undoWire[key] = wireToken
			}
		}
	}
	conflicts := append(staleDependencies(current, draft.Depends), wireConflicts...)
	for key := range dependencyScope(current, plannedElements(current, record.Edits), record.Edits) {
		if !scopeContains(record.Depends, key) {
			conflicts = append(conflicts, key)
		}
	}
	if record.CheckOrder && record.Order != nativeOrderToken(current) {
		for _, change := range record.Edits {
			conflicts = append(conflicts, change.ID)
		}
	}
	slices.Sort(conflicts)
	if len(conflicts) > 0 {
		return draft, slices.Compact(conflicts), failure("CONFLICT")
	}
	draft.captureNativeScope(current)
	return draft, nil, nil
}

// Undo preflight can tolerate a projected index change when the exact
// native element revision used to construct the undo still matches.
func staleUndoDependencies(current map[string]Element, wire []Element, depends, undoWire map[string]string) []string {
	if len(undoWire) == 0 {
		return staleDependencies(current, depends)
	}
	native := byID(wire)
	var conflicts []string
	for key, expected := range depends {
		element := current[key]
		if recorded, ok := undoWire[key]; ok {
			element, expected = native[key], recorded
		}
		if token(element) != expected {
			conflicts = append(conflicts, key)
		}
	}
	slices.Sort(conflicts)
	return conflicts
}
