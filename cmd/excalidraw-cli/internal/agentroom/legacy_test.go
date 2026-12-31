package agentroom

import (
	"crypto/rand"
	"encoding/json"
	"slices"
	"testing"

	"github.com/zishang520/socket.io/v3/pkg/types"
)

func vectorElement(id, index string, version, nonce int64, deleted bool) Element {
	e := Element{}
	e.set("id", id)
	e.set("type", "rectangle")
	e.set("index", index)
	e.set("version", version)
	e.set("versionNonce", nonce)
	e.set("isDeleted", deleted)
	return e
}

func TestLegacyReconcile(t *testing.T) {
	for _, tc := range []struct {
		name                                                 string
		liveVersion, liveNonce, deletedVersion, deletedNonce int64
		wantDeleted                                          bool
	}{
		{"newer live", 3, 4, 2, 1, false},
		{"newer tombstone", 2, 1, 3, 4, true},
		{"lower live nonce", 3, 1, 3, 4, false},
		{"lower tombstone nonce", 3, 4, 3, 1, true},
		{"exact tie retains first", 3, 4, 3, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := vectorElement("a", "a0", tc.liveVersion, tc.liveNonce, false)
			deleted := vectorElement("a", "a0", tc.deletedVersion, tc.deletedNonce, true)
			for _, reverse := range []bool{false, true} {
				first, second := live, deleted
				if reverse {
					first, second = second, first
				}
				s := scene{}
				if err := s.merge([]Element{first}, nil); err != nil {
					t.Fatal(err)
				}
				if err := s.merge([]Element{second}, nil); err != nil {
					t.Fatal(err)
				}
				want := tc.wantDeleted || (reverse && tc.liveVersion == tc.deletedVersion && tc.liveNonce == tc.deletedNonce)
				if got := field[bool](s.elements[0], "isDeleted"); got != want {
					t.Fatalf("reverse=%v: deleted=%v want %v", reverse, got, want)
				}
			}
		})
	}
}

func TestLegacyOrderEditingAndBindings(t *testing.T) {
	s := scene{}
	a := vectorElement("a", "a2", 1, 0, false)
	b := vectorElement("b", "a1", 1, 0, false)
	c := vectorElement("c", "a1", 1, 0, false)
	if err := s.merge([]Element{a, c, b}, nil); err != nil {
		t.Fatal(err)
	}
	if got := ids(s.elements); !slices.Equal(got, []string{"b", "c", "a"}) {
		t.Fatalf("order: %v", got)
	}
	if err := s.merge([]Element{vectorElement("a", "a0", 2, 0, false)}, map[string]bool{"a": true}); err != nil {
		t.Fatal(err)
	}
	if id(s.elements[2]) != "a" || field[int64](s.elements[2], "version") != 1 {
		t.Fatal("edited element was replaced")
	}

	label := vectorElement("label", "a3", 1, 0, false)
	label.set("type", "text")
	label.set("containerId", "a")
	a.set("boundElements", []reference{{ID: "missing", Type: "text"}})
	repaired := repairedBindings([]Element{a, label})
	if got := field[[]reference](repaired[0], "boundElements"); !slices.Equal(got, []reference{{ID: "label", Type: "text"}}) {
		t.Fatalf("repaired references: %v", got)
	}
	if got := field[[]reference](a, "boundElements"); got[0].ID != "missing" {
		t.Fatal("repair modified the wire element")
	}
}

func TestNativeP1IndexRepairVectors(t *testing.T) {
	base := []Element{vectorElement("base", "a0", 2, 1, false), vectorElement("top", "a2", 3, 2, false)}
	overlap := []Element{
		vectorElement("b", "a1", 1, 0, false),
		vectorElement("c", "a1", 1, 0, true),
		vectorElement("d", "a1", 1, 0, false),
	}
	for _, arrival := range [][]Element{overlap, {overlap[2], overlap[0], overlap[1]}} {
		s := scene{}
		if err := s.merge(base, nil); err != nil {
			t.Fatal(err)
		}
		for _, item := range arrival {
			if err := s.merge([]Element{item}, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := checkOrder(s.elements); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(s.elements), []string{"base", "b", "c", "d", "top"}) {
			t.Fatalf("native layer order changed: %v", ids(s.elements))
		}
		for i, want := range []string{"a0", "a0V", "a1", "a1V", "a2"} {
			if got := field[string](s.elements[i], "index"); got != want {
				t.Fatalf("index at %d = %s, want %s", i, got, want)
			}
		}
		if !field[bool](s.elements[2], "isDeleted") || field[string](s.wire[3], "index") != "a1" {
			t.Fatal("index normalization changed a tombstone or wire revision")
		}
	}
}

func TestNativeP1HistoricalInitCannotReviveWitness(t *testing.T) {
	r := replica{ready: true, witnesses: make(map[string]witness)}
	update := sceneFrame{Type: "SCENE_UPDATE"}
	update.Payload.SocketID = "submitting-connection"
	old := vectorElement("a", "a0", 1, 0, false)
	update.Payload.Elements = []Element{old}
	if err := r.acceptScene(update, 0); err != nil {
		t.Fatal(err)
	}
	if r.witnesses["a"].token != token(old) {
		t.Fatal("missing original direct witness")
	}
	if err := r.merge([]Element{vectorElement("a", "a0", 2, 1, false)}, nil); err != nil {
		t.Fatal(err)
	}
	r.ready = false
	r.retainCurrentWitnesses()
	initial := sceneFrame{Type: "SCENE_INIT"}
	initial.Payload.Elements = []Element{old}
	if err := r.acceptScene(initial, 0); err != nil {
		t.Fatal(err)
	}
	if r.ready || r.snapshot.Warning != "STALE_INITIAL_SCENE" || r.witnesses["a"].token != "" {
		t.Fatal("historical snapshot recreated a superseded independent witness")
	}
}

func TestLegacyInitialBuffersAndAuthenticates(t *testing.T) {
	invite, err := ParseInvite(NewInvite())
	if err != nil {
		t.Fatal(err)
	}
	update := sceneFrame{Type: "SCENE_UPDATE"}
	update.Payload.Elements = []Element{vectorElement("a", "a0", 4, 10, true)}
	update.Payload.SocketID = "peer"
	initial := sceneFrame{Type: "SCENE_INIT"}
	initial.Payload.Elements = []Element{vectorElement("a", "a0", 3, 1, false)}
	iv := make([]byte, invite.aead.NonceSize())
	rand.Read(iv)
	data, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	args := []any{types.NewBytesBuffer(invite.aead.Seal(nil, iv, data, nil)), types.NewBytesBuffer(iv)}
	wrong, err := ParseInvite(NewInvite())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := openFrame(wrong.aead, args); Code(err) != "KEY_REJECTED" {
		t.Fatalf("wrong invitation: %v", err)
	}
	authenticated, size, err := openFrame(invite.aead, args)
	if err != nil {
		t.Fatal(err)
	}
	replica := replica{witnesses: make(map[string]witness)}
	if err := replica.acceptScene(authenticated, size); err != nil {
		t.Fatal(err)
	}
	if replica.ready || len(replica.elements) != 0 {
		t.Fatal("a delta established readiness before initial state")
	}
	if err := replica.acceptScene(initial, 0); err != nil {
		t.Fatal(err)
	}
	if !replica.ready || replica.snapshot.Buffered != 1 || len(replica.elements) != 1 ||
		!field[bool](replica.elements[0], "isDeleted") {
		t.Fatalf("initial scene did not merge the buffered tombstone: %+v", replica.snapshot)
	}
}

func TestNativeIndexAppendAcrossIntegerRanges(t *testing.T) {
	if nextIndex("Zz") != "a0" || nextIndex("a0V") != "a1" {
		t.Fatal("native integer boundary was not advanced")
	}
	index := ""
	for range 512 {
		next := nextIndex(index)
		if next <= index || !validLegacyIndex(next) {
			t.Fatalf("%q did not advance from %q", next, index)
		}
		index = next
	}
}
