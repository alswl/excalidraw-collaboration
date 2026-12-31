package agentroom

import (
	"encoding/json"
	"testing"
)

func TestIntentFieldComparison(t *testing.T) {
	for _, test := range []struct {
		name, field, base, live, desired, declared, want string
	}{
		{"omitted", "x", "10", "42", "", "10", "omitted"},
		{"already satisfied", "label", `"old"`, `"new"`, `"new"`, `"old"`, "satisfied"},
		{"within absolute tolerance", "x", "10", "10.0000004", "10", "10", "satisfied"},
		{"write only explicit new value", "x", "10", "10", "11", "10", "write"},
		{"preserve human after baseline advanced", "x", "42", "42", "10", "10", "preserved"},
		{"preserve human before baseline advanced", "x", "10", "42", "10", "10", "preserved"},
		{"both changed", "x", "10", "42", "11", "10", "conflict"},
		{"existing without baseline", "x", "", "42", "42", "", "unknown"},
		{"text exact", "label", `"Cafe"`, `"Cafe"`, `"Café"`, `"Cafe"`, "write"},
		{"binding identity exact", "startBinding", `{"elementId":"a"}`, `{"elementId":"b"}`, `{"elementId":"c"}`, `{"elementId":"a"}`, "conflict"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := compareIntentField(test.field, json.RawMessage(test.base), json.RawMessage(test.live), json.RawMessage(test.desired), json.RawMessage(test.declared))
			if got != test.want {
				t.Fatalf("got %s want %s", got, test.want)
			}
		})
	}
}

func TestGeometryToleranceIsRelativeToFixedTarget(t *testing.T) {
	const target = "120"
	for _, test := range []struct {
		actual string
		want   bool
	}{{"120.0000002", true}, {"120.0000008", true}, {"120.0000012", false}, {"119.999998", false}} {
		if got := matchesField("x", json.RawMessage(test.actual), json.RawMessage(target)); got != test.want {
			t.Fatalf("target %s actual %s: got %v want %v", target, test.actual, got, test.want)
		}
	}
}

func TestIntentIdentityAndUnsafeReferences(t *testing.T) {
	x, y, w, h := 40.0, 10.0, 120.0, 64.0
	text := "Worker"
	first := Intent{Operation: "first", Drawing: "pipeline", Nodes: []IntentNode{{ID: "job", X: &x, Y: &y, Width: &w, Height: &h, Label: &text}}}
	empty := Snapshot{State: "ready"}
	initial, err := first.Prepare(empty, "room", nil)
	if err != nil {
		t.Fatal(err)
	}
	key := initial.Identities["job"]
	second := first
	second.Operation = "different"
	again, err := second.Prepare(empty, "room", nil)
	if err != nil || again.Identities["job"] != key {
		t.Fatal("logical ID depends on operation ID")
	}
	second.Drawing = "other"
	other, err := second.Prepare(empty, "room", nil)
	if err != nil || other.Identities["job"] == key {
		t.Fatal("logical ID is shared across drawings")
	}

	live := Snapshot{State: "ready", Elements: []Element{initial.Draft.Edits[0].Create, initial.Draft.Edits[1].Create}}
	if plan, err := first.Prepare(live, "room", nil); Code(err) != "CONFLICT" || len(plan.Conflicts) != 1 {
		t.Fatal("an unowned native object was eligible for takeover")
	}
	record := initial.Next["job"]
	record.Baseline = intentFields(byID(live.Elements), key)
	known := map[string]IntentRecord{"job": record}
	partial := Snapshot{State: "ready", Elements: live.Elements[:1]}
	if _, err := first.Prepare(partial, "room", known); Code(err) != "UNSAFE_REFERENCE" {
		t.Fatalf("incomplete label reference: %v", err)
	}
	live.Elements[0].set("isDeleted", true)
	if plan, err := first.Prepare(live, "room", known); Code(err) != "CONFLICT" || len(plan.Draft.Edits) != 0 {
		t.Fatal("intent attempted to recreate a tombstoned object")
	}
}

func TestVisualOrderAndNativeIndexValidity(t *testing.T) {
	a := vectorElement("a", "a1", 1, 0, false)
	b := vectorElement("b", "a0", 1, 0, false)
	if !validNativeIndices([]Element{a, b}) || inNativeOrder([]Element{a, b}) {
		t.Fatal("valid keys should not hide a reversed layer order")
	}
	a.set("index", "!")
	if validNativeIndices([]Element{a, b}) || !inNativeOrder([]Element{a, b}) {
		t.Fatal("sorted layers should not make an invalid native index valid")
	}
}
