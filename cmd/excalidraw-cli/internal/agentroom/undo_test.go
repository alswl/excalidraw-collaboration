package agentroom

import (
	"encoding/json"
	"maps"
	"testing"
)

func TestNativeUndoProjectionKeepsRevisionFence(t *testing.T) {
	wire := vectorElement("append", "a2", 1, 3, false)
	projected := maps.Clone(wire)
	projected.set("index", "a3")
	view := Snapshot{Elements: []Element{projected}, wireIndices: map[string]json.RawMessage{"append": wire["index"]}}
	undo := UndoRecord{
		Edits:   []Edit{{ID: "append", Set: Element{"isDeleted": json.RawMessage("true")}}},
		Depends: map[string]string{"append": token(wire)},
	}
	// A journal created before wire dependencies were stored can still use
	// its original token when it is an exact match for the native revision.
	if draft, conflicts, err := undo.Draft("undo-old-record", view); err != nil || draft.Depends["append"] != token(projected) {
		t.Fatalf("index projection invalidated an unchanged native revision: %v %v", conflicts, err)
	}
	projected.set("version", 2)
	if _, conflicts, err := undo.Draft("undo-changed", view); Code(err) != "CONFLICT" || len(conflicts) != 1 || conflicts[0] != "append" {
		t.Fatalf("changed revision was accepted: %v %v", conflicts, err)
	}
}

func TestNativeUndoCommitKeepsReferenceAndOrderFences(t *testing.T) {
	target := vectorElement("item", "a0", 1, 3, false)
	setBounds(target, 10, 10, 100, 64)
	neighbor := vectorElement("neighbor", "a1", 1, 3, false)
	before := []Element{target, neighbor}
	current := byID(before)
	extra := vectorElement("new", "a2", 1, 3, false)
	label := maps.Clone(extra)
	label.set("type", "text")
	label.set("containerId", "item")
	for _, test := range []struct {
		name       string
		extra      Element
		checkOrder bool
		want       string
	}{
		{"unrelated append", extra, false, ""},
		{"new binding", label, false, "new"},
		{"explicit order dependency", extra, true, "item"},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := UndoRecord{Edits: []Edit{{ID: "item", Set: Element{"x": json.RawMessage("40")}}},
				Depends: map[string]string{"item": token(target)}, CheckOrder: test.checkOrder, Order: nativeOrderToken(current)}
			draft, conflicts, err := record.Draft("undo", Snapshot{Elements: before})
			if err != nil {
				t.Fatalf("unexpected preview conflict: %v %v", conflicts, err)
			}
			plan := Plan{Depends: maps.Clone(draft.Depends)}
			if err := makeNativePlan(current, draft, &plan); err != nil {
				t.Fatal(err)
			}
			latest := []Element{target, neighbor, test.extra}
			conflicts = nativePlanConflicts(byID(latest), latest, plan)
			if test.want == "" && len(conflicts) != 0 ||
				test.want != "" && (len(conflicts) != 1 || conflicts[0] != test.want) {
				t.Fatalf("conflicts=%v, expected %q", conflicts, test.want)
			}
		})
	}
}
