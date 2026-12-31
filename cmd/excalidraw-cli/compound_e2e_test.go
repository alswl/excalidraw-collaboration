package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
	"github.com/alswl/excalidraw-room-go/pkg/config"
	"github.com/alswl/excalidraw-room-go/pkg/server"
)

type nativePair struct {
	a, b  participant
	dir   string
	relay string
}

func startNativePair(t *testing.T, withStorage bool) nativePair {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix domain sockets")
	}
	dir, err := os.MkdirTemp("/tmp", "n396-matrix-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	binary := buildNativeTestCLI(t, ctx, dir)
	relay := server.New(config.Config{CORSOrigin: "*", StaticDir: t.TempDir()})
	web := httptest.NewServer(relay.Handler)
	t.Cleanup(func() { _ = relay.Close(); web.Close() })
	secret := filepath.Join(dir, "invite")
	aArgs := []string{"--create", "--invite-out", secret, "--seed", filepath.Join("testdata", "native-loop.excalidraw")}
	bArgs := []string{"--invite", secret}
	if withStorage {
		base := os.Getenv("EXCALIDRAW_TEST_STORAGE_URL")
		if base == "" {
			base = startFileAPIFixture(t, "").server.URL + "/api/v2"
		}
		aArgs = append(aArgs, "--storage-url", base)
		bArgs = append(bArgs, "--storage-url", base)
	}
	a := startParticipant(t, ctx, binary, web.URL, dir, "a", aArgs...)
	a.checkReady("explicit_new_room", 1)
	b := startParticipant(t, ctx, binary, web.URL, dir, "b", bArgs...)
	b.checkReady("scene_init", 2)
	a.checkReady("explicit_new_room", 2)
	return nativePair{a, b, dir, web.URL}
}

func (p nativePair) preview(command, op string, body map[string]any) agentroom.Plan {
	p.a.t.Helper()
	body["operation_id"] = op
	return decode[agentroom.Plan](p.a.t, p.a.command(command, 0, body).Data)
}

func (p nativePair) apply(op string) agentroom.Outcome {
	p.a.t.Helper()
	result := decode[agentroom.Outcome](p.a.t, p.a.command("commit", 6, map[string]string{"operation_id": op}).Data)
	if result.Frames != 1 || len(result.Effects) == 0 {
		p.a.t.Fatalf("commit %s did not emit a batch: %+v", op, result)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		view := p.b.inspect()
		matched := true
		for _, effect := range result.Effects {
			matched = matched && view.Depends[effect.ID] == effect.Token
		}
		if matched {
			break
		}
		if time.Now().After(deadline) {
			p.a.t.Fatalf("peer did not see %s", op)
		}
		time.Sleep(20 * time.Millisecond)
	}
	seen := decode[agentroom.Outcome](p.a.t, p.b.command("readback", 0, result).Data)
	if seen.Code != "OBSERVED" || len(seen.Items) != len(result.Effects) {
		p.a.t.Fatalf("incomplete %s readback", op)
	}
	p.a.t.Logf("%s: preview exit 0, commit exit 6 (%d frame), peer readback exit 0 (%d effects)", op, result.Frames, len(seen.Items))
	return result
}

func primitive(name, kind string, x, y float64) map[string]any {
	return map[string]any{"kind": "create", "id": name, "shape": kind, "x": x, "y": y, "width": 120, "height": 64}
}

func TestNativeDrawingMatrix(t *testing.T) {
	p := startNativePair(t, true)
	original := p.a.inspect()
	for i, kind := range []string{"rectangle", "diamond", "ellipse", "text", "line", "polyline", "arrow", "freedraw", "image", "frame"} {
		id := kind + "-1"
		shape := kind
		if kind == "polyline" {
			shape = "line"
		}
		body := primitive(id, shape, float64(40+(i%5)*170), float64(150+(i/5)*140))
		switch kind {
		case "rectangle", "diamond", "ellipse":
			body["text"] = "Label"
		case "text":
			body["text"] = "Standalone text"
		case "line":
			body["points"] = [][]float64{{0, 0}, {80, 20}}
		case "polyline", "freedraw":
			body["points"] = [][]float64{{0, 0}, {24, 30}, {57, -5}, {80, 20}}
			if kind == "freedraw" {
				body["pressures"] = []float64{.2, .4, .9, .5}
			}
		case "arrow":
			current := p.a.inspect().Depends
			body["start"] = "rectangle-1"
			body["end"] = "diamond-1"
			body["text"] = "Route"
			body["dependencies"] = map[string]string{"rectangle-1": current["rectangle-1"], "diamond-1": current["diamond-1"]}
		case "image":
			body["file"] = map[string]any{"mimeType": "image/png", "dataURL": "data:image/png;base64," + base64.StdEncoding.EncodeToString(fixturePNG(t))}
		case "frame":
			body["text"] = "Frame"
		}
		op := fmt.Sprintf("draw-%02d", i)
		if preview := p.preview("edit", op, body); len(preview.Changes) == 0 {
			t.Fatal("empty drawing preview")
		}
		p.apply(op)
		found := decode[inspected](t, p.b.command("query", 0, map[string]any{"ids": []string{id}}).Data)
		if len(found.Snapshot.Elements) != 1 {
			t.Fatalf("ID query did not find %s", id)
		}
		assertField(t, found, id, "type", shape)
		if kind == "image" {
			key := decode[string](t, elementField(found, id, "fileId"))
			asset := decode[agentroom.AssetEvidence](t, p.b.command("asset", 0, map[string]string{"file_id": key}).Data)
			if asset.Digest != nativePNGDigest || !reflect.DeepEqual(asset.ImageIDs, []string{id}) {
				t.Fatalf("image evidence: %+v", asset)
			}
		}
	}
	region := decode[inspected](t, p.b.command("query", 0, map[string]any{"region": []int{35, 145, 170, 220}}).Data)
	if region.Depends["rectangle-1"] == "" || region.Depends["image-1"] != "" {
		t.Fatal("region query returned the wrong shapes")
	}
	end := p.b.inspect()
	for key, expected := range original.Depends {
		if end.Depends[key] != expected {
			t.Fatalf("unrelated element changed: %s", key)
		}
	}
	assertField(t, end, "arrow-1-label", "text", "Route")
	assertField(t, end, "arrow-1", "startBinding", map[string]any{"elementId": "rectangle-1", "mode": "orbit", "fixedPoint": []float64{1, .5}})
}

func TestNativeStructureAndUndoMatrix(t *testing.T) {
	p := startNativePair(t, false)
	original := p.a.inspect()
	apply := func(op string, body map[string]any) {
		p.preview("edit", op, body)
		p.apply(op)
	}
	dep := func(keys ...string) map[string]string {
		tokens := p.a.inspect().Depends
		selected := make(map[string]string, len(keys))
		for _, key := range keys {
			selected[key] = tokens[key]
		}
		return selected
	}
	a := primitive("alpha", "rectangle", 20, 180)
	a["text"] = "Alpha"
	apply("add-alpha", a)
	apply("add-beta", primitive("beta", "diamond", 220, 180))
	apply("add-frame", primitive("frame-a", "frame", 0, 140))
	apply("group-ab", map[string]any{"kind": "group", "ids": []string{"alpha", "beta"}, "group": "test-group", "dependencies": dep("alpha", "beta")})
	assertField(t, p.b.inspect(), "alpha-label", "groupIds", []string{"test-group"})
	apply("move-group", map[string]any{"kind": "move", "group": "test-group", "dx": 10, "dependencies": dep("alpha", "alpha-label", "beta")})
	assertField(t, p.b.inspect(), "alpha", "x", 30.0)
	apply("move-group-back", map[string]any{"kind": "move", "group": "test-group", "dx": -10, "dependencies": dep("alpha", "alpha-label", "beta")})
	apply("attach-ab", map[string]any{"kind": "frame", "ids": []string{"alpha", "beta"}, "frame": "frame-a", "dependencies": dep("alpha", "beta", "frame-a")})
	assertField(t, p.b.inspect(), "alpha-label", "frameId", "frame-a")
	selected := decode[inspected](t, p.b.command("query", 0, map[string]any{"group_id": "test-group", "frame_id": "frame-a", "types": []string{"rectangle", "diamond"}}).Data)
	if len(selected.Depends) != 2 || selected.Depends["alpha"] == "" || selected.Depends["beta"] == "" {
		t.Fatal("group and frame query lost its scoped targets")
	}
	apply("move-frame", map[string]any{"kind": "move", "id": "frame-a", "dx": 40, "dy": 10, "dependencies": dep("frame-a")})
	assertField(t, p.b.inspect(), "alpha", "x", 60.0)
	assertField(t, p.b.inspect(), "beta", "x", 260.0)
	apply("ungroup-ab", map[string]any{"kind": "ungroup", "group": "test-group", "dependencies": dep("alpha", "alpha-label", "beta")})
	assertField(t, p.b.inspect(), "alpha-label", "groupIds", []string{})
	apply("resize-alpha", map[string]any{"kind": "resize", "id": "alpha", "width": 160, "height": 80, "dependencies": dep("alpha")})
	assertField(t, p.b.inspect(), "alpha", "width", 160.0)
	apply("rotate-beta", map[string]any{"kind": "rotate", "id": "beta", "angle": 0.5, "dependencies": dep("beta")})
	assertField(t, p.b.inspect(), "beta", "angle", 0.5)
	apply("style-alpha", map[string]any{"kind": "style", "id": "alpha", "style": map[string]any{"strokeColor": "#1075a9", "strokeWidth": 3, "opacity": 80}, "dependencies": dep("alpha")})
	assertField(t, p.b.inspect(), "alpha", "strokeColor", "#1075a9")
	apply("lock-alpha", map[string]any{"kind": "lock", "id": "alpha", "dependencies": dep("alpha")})
	assertField(t, p.b.inspect(), "alpha", "locked", true)
	if reject := p.a.command("edit", 5, map[string]any{"operation_id": "locked-move", "kind": "move", "id": "alpha", "dx": 4, "dependencies": dep("alpha")}); reject.Code != "CONFLICT" {
		t.Fatal("locked member was editable")
	}
	apply("unlock-alpha", map[string]any{"kind": "unlock", "id": "alpha", "dependencies": dep("alpha")})
	apply("bring-alpha-front", map[string]any{"kind": "order", "id": "alpha", "direction": "front", "dependencies": dep("alpha")})
	sorted := p.b.inspect().Snapshot.Elements
	if len(sorted) < 2 || decode[string](t, sorted[len(sorted)-2]["id"]) != "alpha" ||
		decode[string](t, sorted[len(sorted)-1]["id"]) != "alpha-label" {
		t.Fatal("layer move split the bound label")
	}

	clone := p.preview("edit", "copy-alpha", map[string]any{"kind": "duplicate", "id": "copy", "ids": []string{"alpha"}, "dependencies": dep("alpha")})
	if len(clone.Changes) != 2 {
		t.Fatal("copy omitted the bound label")
	}
	p.apply("copy-alpha")
	newID := clone.Changes[0].ID
	assertField(t, p.b.inspect(), clone.Changes[1].ID, "containerId", newID)
	apply("delete-alpha", map[string]any{"kind": "delete", "id": "alpha", "dependencies": dep("alpha")})
	assertField(t, p.b.inspect(), "alpha-label", "isDeleted", true)
	p.preview("undo", "undo-delete", map[string]any{"original_operation_id": "delete-alpha"})
	p.apply("undo-delete")
	assertField(t, p.b.inspect(), "alpha", "isDeleted", false)
	assertField(t, p.b.inspect(), "alpha-label", "isDeleted", false)

	p.preview("undo", "undo-with-stale-dependency", map[string]any{"original_operation_id": "undo-delete"})
	b := p.b.inspect()
	back := nativePair{p.b, p.a, p.dir, p.relay}
	back.preview("edit", "peer-label", map[string]any{"kind": "text", "id": "alpha-label", "text": "Peer", "dependencies": map[string]string{"alpha-label": b.Depends["alpha-label"]}})
	back.apply("peer-label")
	result := decode[agentroom.Outcome](t, p.a.command("commit", 5, map[string]string{"operation_id": "undo-with-stale-dependency"}).Data)
	if result.Frames != 0 || len(result.Conflicts) == 0 {
		t.Fatal("stale undo wrote or failed to report affected IDs")
	}
	assertField(t, p.a.inspect(), "alpha-label", "text", "Peer")
	if forbidden := p.b.command("undo", 1, map[string]any{"operation_id": "not-my-style", "original_operation_id": "style-alpha"}); forbidden.Code != "UNDO_UNAVAILABLE" {
		t.Fatal("another participant could access the owner's inverse")
	}
	if replace := p.a.command("edit", 1, map[string]any{"operation_id": "replace", "kind": "replace", "id": "alpha", "dependencies": dep("alpha")}); replace.Code != "UNKNOWN_DRAWING_OPERATION" {
		t.Fatal("existing-room replacement was accepted")
	}
	for key, value := range original.Depends {
		if value != p.b.inspect().Depends[key] {
			t.Fatalf("original unrelated element %s changed", key)
		}
	}
}

func TestNativeFrameMembershipPreflight(t *testing.T) {
	p := startNativePair(t, false)
	p.preview("edit", "new-frame", primitive("work", "frame", 40, 160))
	p.apply("new-frame")
	p.preview("edit", "new-child", primitive("child", "rectangle", 50, 170))
	p.apply("new-child")
	view := p.a.inspect()
	p.preview("edit", "stale-frame", map[string]any{"kind": "move", "id": "work", "dx": 20, "dependencies": map[string]string{"work": view.Depends["work"]}})
	back := nativePair{p.b, p.a, p.dir, p.relay}
	peer := p.b.inspect()
	back.preview("edit", "join-frame", map[string]any{"kind": "frame", "id": "child", "frame": "work",
		"dependencies": map[string]string{"work": peer.Depends["work"], "child": peer.Depends["child"]}})
	back.apply("join-frame")
	stale := decode[agentroom.Outcome](t, p.a.command("commit", 5, map[string]string{"operation_id": "stale-frame"}).Data)
	if stale.Frames != 0 || !reflect.DeepEqual(stale.Conflicts, []string{"child"}) {
		t.Fatalf("incoming frame membership was not detected: %+v", stale)
	}
}

func TestNativePublicDrawingExamples(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("testdata", "native-public-examples.json"))
	if err != nil {
		t.Fatal(err)
	}
	examples := decode[map[string]map[string]any](t, content)
	p := startNativePair(t, false)
	request := func(example, target string) map[string]any {
		t.Helper()
		body := examples[example]
		current := decode[inspected](t, p.a.command("query", 0, map[string][]string{"ids": {target}}).Data)
		if current.Depends[target] == "" {
			t.Fatalf("no current token for %s", target)
		}
		body["dependencies"] = current.Depends
		return body
	}

	initial := p.b.inspect()
	order := decode[agentroom.Plan](t, p.a.command("edit", 0, request("order", "original-text")).Data)
	p.apply(order.Operation)
	ordered := p.b.inspect()
	for _, view := range []inspected{initial, ordered} {
		if len(view.Snapshot.Elements) != 2 {
			t.Fatalf("expected two fixture elements, got %d", len(view.Snapshot.Elements))
		}
	}
	if decode[string](t, initial.Snapshot.Elements[0]["id"]) != "original-text" ||
		decode[string](t, ordered.Snapshot.Elements[0]["id"]) != "original-shape" ||
		decode[string](t, ordered.Snapshot.Elements[1]["id"]) != "original-text" {
		t.Fatal("order example did not bring the text to the front")
	}
	t.Log("peer order from back to front: original-shape, original-text")

	duplicate := decode[agentroom.Plan](t, p.a.command("edit", 0, request("duplicate", "original-shape")).Data)
	if duplicate.Remapped == nil || duplicate.Remapped.Elements["original-shape"] == "" {
		t.Fatal("duplicate preview did not remap the source ID")
	}
	copyID := duplicate.Remapped.Elements["original-shape"]
	p.apply(duplicate.Operation)
	copied := decode[inspected](t, p.b.command("query", 0, map[string][]string{"ids": {copyID}}).Data)
	assertField(t, copied, copyID, "type", "ellipse")
	assertField(t, copied, copyID, "x", 224)
	assertField(t, copied, copyID, "y", 36)
	assertField(t, copied, copyID, "extension", map[string]any{"fixture": []any{"keep", 7}})
	t.Log("peer query exit 0: remapped ellipse at (224, 36) retains its opaque extension")

	beforeA, beforeB := p.a.inspect(), p.b.inspect()
	if len(beforeB.Depends) != 3 || beforeB.Depends["original-text"] != ordered.Depends["original-text"] ||
		beforeB.Depends["original-shape"] != ordered.Depends["original-shape"] {
		t.Fatal("duplicate changed the originals or produced an unexpected number of elements")
	}
	if result := p.a.command("edit", 1, request("replace", "original-text")); result.Code != "UNKNOWN_DRAWING_OPERATION" {
		t.Fatalf("expected existing-room replacement refusal, got %s", result.Code)
	}
	if result := p.a.command("commit", 1, map[string]any{"operation_id": examples["replace"]["operation_id"]}); result.Code != "PREVIEW_REQUIRED" {
		t.Fatalf("rejected operation became committable: %s", result.Code)
	}
	afterA, afterB := p.a.inspect(), p.b.inspect()
	if !reflect.DeepEqual(beforeA.Depends, afterA.Depends) || !reflect.DeepEqual(beforeB.Depends, afterB.Depends) ||
		beforeA.Snapshot.WriteFrames != afterA.Snapshot.WriteFrames || beforeB.Snapshot.WriteFrames != afterB.Snapshot.WriteFrames {
		t.Fatal("replacement attempt changed dependencies or emitted a write frame")
	}
	t.Log("existing-room replacement produced zero additional write frames and zero token changes on both replicas")
}

func TestNativeElbowReroute(t *testing.T) {
	for _, test := range []struct {
		name, fixed, nextFixed string
		points                 [][]int
		labelX                 float64
		labelY                 int
		staleLabel             bool
		position               string
	}{
		{"sliding-leg", "null", "null", [][]int{{0, 0}, {60, 0}, {60, 80}, {158, 80}}, 176, 120, false, "null"},
		{"fractional-label", "null", "null", [][]int{{0, 0}, {60, 0}, {60, 80}, {158, 80}}, 175.5, 80, false, "0.25"},
		{"fixed-leg", `[{"index":2,"start":[80,0],"end":[80,100],"extension":"keep segment"}]`,
			`[{"index":4,"start":[60,-20],"end":[60,80],"extension":"keep segment"}]`,
			[][]int{{0, 0}, {30, 0}, {30, -20}, {60, -20}, {60, 80}, {158, 80}}, 161, 60, true, "null"},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := startNativePair(t, false)
			initial := p.b.inspect()
			drawing := json.RawMessage(fmt.Sprintf(`{
			  "type":"excalidraw","version":2,"elements":[
			    {"id":"left","type":"rectangle","x":10,"y":50,"width":100,"height":40,"angle":0,
			     "index":"a0","version":1,"versionNonce":101,"isDeleted":false,
			     "groupIds":[],"boundElements":[{"id":"elbow","type":"arrow"}]},
			    {"id":"right","type":"rectangle","x":300,"y":150,"width":100,"height":40,"angle":0,
			     "index":"a1","version":1,"versionNonce":102,"isDeleted":false,
			     "groupIds":[],"boundElements":[{"id":"elbow","type":"arrow"}]},
			    {"id":"elbow","type":"arrow","x":116,"y":70,"width":178,"height":100,"angle":0,
			     "index":"a2","version":1,"versionNonce":103,"isDeleted":false,"elbowed":true,
			     "points":[[0,0],[80,0],[80,100],[178,100]],"fixedSegments":%s,"groupIds":[],
			     "startBinding":{"elementId":"left","fixedPoint":[1,0.5],"mode":"orbit","extension":"keep anchor"},
			     "endBinding":{"elementId":"right","fixedPoint":[-0.06,0.5],"mode":"orbit"},
			     "boundElements":[{"id":"label","type":"text"}],"extension":{"route":"keep arrow"}},
			    {"id":"label","type":"text","x":176,"y":110,"width":40,"height":20,"angle":0,
			     "index":"a3","version":1,"versionNonce":104,"isDeleted":false,
			     "containerId":"elbow","groupIds":[],"text":"Elbow","originalText":"Elbow",
			     "fontSize":20,"fontFamily":5,"extension":"keep label","labelPosition":%s}
			  ],"files":{}
			}`, test.fixed, test.position))
			plan := p.preview("import", "import-elbow", map[string]any{"drawing": drawing})
			p.apply(plan.Operation)
			elbow, left, right, label := plan.Remapped.Elements["elbow"], plan.Remapped.Elements["left"], plan.Remapped.Elements["right"], plan.Remapped.Elements["label"]
			before := p.b.inspect()
			move := func(op, key string, dx, dy int) agentroom.Plan {
				t.Helper()
				return p.preview("edit", op, map[string]any{"kind": "move", "id": key, "dx": dx, "dy": dy,
					"dependencies": map[string]string{key: p.a.inspect().Depends[key]}})
			}
			plan = move("move-elbow-endpoint", left, 20, 20)
			for _, key := range []string{left, right, elbow, label} {
				if plan.Depends[key] == "" {
					t.Fatalf("missing dependency for affected element %s", key)
				}
			}
			p.apply(plan.Operation)
			view := p.b.inspect()
			assertField(t, view, left, "x", 30)
			assertField(t, view, left, "y", 70)
			assertField(t, view, elbow, "x", 136)
			assertField(t, view, elbow, "y", 90)
			assertField(t, view, elbow, "points", test.points)
			assertField(t, view, elbow, "fixedSegments", json.RawMessage(test.nextFixed))
			assertField(t, view, elbow, "extension", map[string]string{"route": "keep arrow"})
			assertField(t, view, label, "x", test.labelX)
			assertField(t, view, label, "y", test.labelY)
			assertField(t, view, label, "text", "Elbow")
			assertField(t, view, label, "extension", "keep label")
			for key, fields := range map[string][]string{
				elbow: {"startBinding", "endBinding", "boundElements"}, left: {"boundElements"},
				right: {"boundElements"}, label: {"containerId"},
			} {
				for _, field := range fields {
					assertField(t, view, key, field, elementField(before, key, field))
				}
			}
			for _, key := range []string{"original-text", "original-shape", right} {
				if view.Depends[key] != before.Depends[key] ||
					(initial.Depends[key] != "" && view.Depends[key] != initial.Depends[key]) {
					t.Fatalf("move changed an unrelated or stationary element: %s", key)
				}
			}
			t.Logf("peer verified world endpoints (136,90) and (294,170), path %v, label (%g,%d), fixed segments %s",
				test.points, test.labelX, test.labelY, test.nextFixed)

			staged := move("stale-elbow-move", left, 10, 5)
			changed := right
			if test.staleLabel {
				changed = label
			}
			peer := nativePair{p.b, p.a, p.dir, p.relay}
			peer.preview("edit", "peer-changes-dependency", map[string]any{"kind": "style", "id": changed,
				"style": map[string]string{"strokeColor": "#ff0000"}, "dependencies": map[string]string{changed: view.Depends[changed]}})
			peer.apply("peer-changes-dependency")
			beforeA, beforeB := p.a.inspect(), p.b.inspect()
			result := p.a.command("commit", 5, map[string]string{"operation_id": staged.Operation})
			conflict := decode[agentroom.Outcome](t, result.Data)
			if result.Code != "CONFLICT" || conflict.Frames != 0 || !slices.Contains(conflict.Conflicts, changed) ||
				!strings.Contains(strings.ToLower(result.Message), "reread") {
				t.Fatalf("stale move did not report the changed dependency with zero write frames: %+v", conflict)
			}
			afterA, afterB := p.a.inspect(), p.b.inspect()
			if !reflect.DeepEqual(beforeA.Depends, afterA.Depends) || !reflect.DeepEqual(beforeB.Depends, afterB.Depends) ||
				beforeA.Snapshot.WriteFrames != afterA.Snapshot.WriteFrames || beforeB.Snapshot.WriteFrames != afterB.Snapshot.WriteFrames {
				t.Fatal("stale reroute changed dependencies or emitted a write frame")
			}
			t.Log("stale endpoint or label dependency: commit exit 5, reread instruction, zero additional writes or token changes")

			other := move("move-other-elbow-endpoint", right, 10, 10)
			p.apply(other.Operation)
			view = p.b.inspect()
			assertField(t, view, elbow, "x", 136)
			assertField(t, view, elbow, "y", 90)
			points := decode[[][]int](t, elementField(view, elbow, "points"))
			if !slices.Equal(points[len(points)-1], []int{168, 90}) {
				t.Fatalf("other bound endpoint did not move to (304,180): %v", points)
			}
			assertField(t, view, elbow, "startBinding", elementField(before, elbow, "startBinding"))
			assertField(t, view, elbow, "endBinding", elementField(before, elbow, "endBinding"))
			assertField(t, view, elbow, "fixedSegments", json.RawMessage(test.nextFixed))
			t.Log("peer verified the other endpoint at (304,180) and retained both bindings and the fixed run")

			baseline := p.a.inspect()
			refusal := p.a.command("edit", 1, map[string]any{"operation_id": "unsafe-elbow-move", "kind": "move",
				"id": left, "dx": 240, "dependencies": map[string]string{left: baseline.Depends[left]}})
			if refusal.Code != "UNSUPPORTED_BINDING" {
				t.Fatalf("expected a refusal for a move through the opposite endpoint, got %s", refusal.Code)
			}
			current := p.a.inspect()
			if !reflect.DeepEqual(current.Depends, baseline.Depends) || current.Snapshot.WriteFrames != baseline.Snapshot.WriteFrames {
				t.Fatal("unsafe move affected the room")
			}
			t.Log("unsafe endpoint move: edit exit 1, unchanged tokens and zero additional writes")
		})
	}
}

func TestNativeRelativeEditSurvivesRestart(t *testing.T) {
	p := startNativePair(t, false)
	input := map[string]any{"kind": "move", "id": "original-shape", "dx": 12,
		"dependencies": map[string]string{"original-shape": p.a.inspect().Depends["original-shape"]}}
	first := p.preview("edit", "relative-durable", input)
	p.a.command("leave", 0, nil, "--allow-last-copy")
	waitSocketGone(t, p.a)
	p.a = startParticipant(t, p.a.ctx, p.a.binary, p.relay, p.dir, "a", "--invite", filepath.Join(p.dir, "invite"))
	p.a.checkReady("scene_init", 2)
	recovered := p.preview("edit", "relative-durable", input)
	if !reflect.DeepEqual(first, recovered) {
		t.Fatal("persisted relative preview changed its target")
	}
	p.apply("relative-durable")
	x := decode[float64](t, first.Changes[0].Set["x"])
	assertField(t, p.b.inspect(), "original-shape", "x", x)
	p.a.command("commit", 6, map[string]string{"operation_id": "relative-durable"})
	if p.a.inspect().Snapshot.WriteFrames != 1 {
		t.Fatal("repeating the original relative operation sent a second batch")
	}
}
