package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

func TestNativeReviewElbowResize(t *testing.T) {
	p := startNativePair(t, false)
	drawing := json.RawMessage(`{"type":"excalidraw","version":2,"elements":[
		{"id":"elbow","type":"arrow","x":116,"y":70,"width":178,"height":100,"angle":0,"index":"a0",
		 "version":1,"versionNonce":13,"isDeleted":false,"elbowed":true,"points":[[0,0],[80,0],[80,100],[178,100]],
		 "fixedSegments":[{"index":2,"start":[80,0],"end":[80,100],"extension":"keep"}],
		 "groupIds":[],"boundElements":[{"id":"label","type":"text"}]},
		{"id":"label","type":"text","x":165.5,"y":70,"width":40,"height":20,"angle":0,"index":"a1",
		 "version":1,"versionNonce":14,"isDeleted":false,"groupIds":[],"containerId":"elbow","text":"Path",
		 "originalText":"Path","fontFamily":5,"fontSize":20,"labelPosition":0.25}],"files":{}}`)
	plan := p.preview("import", "review-elbow", map[string]any{"drawing": drawing})
	p.apply(plan.Operation)
	arrow, label := plan.Remapped.Elements["elbow"], plan.Remapped.Elements["label"]
	p.preview("edit", "review-elbow-resize", map[string]any{"kind": "resize", "id": arrow, "width": 356, "height": 150,
		"dependencies": map[string]string{arrow: p.a.inspect().Depends[arrow]}})
	p.apply("review-elbow-resize")
	after := p.b.inspect()
	t.Logf("resized path %s, fixedSegments %s, label x/y %s/%s",
		elementField(after, arrow, "points"), elementField(after, arrow, "fixedSegments"), elementField(after, label, "x"), elementField(after, label, "y"))
	assertField(t, after, arrow, "points", [][]int{{0, 0}, {160, 0}, {160, 150}, {356, 150}})
	assertField(t, after, arrow, "fixedSegments", json.RawMessage(`[{"index":2,"start":[160,0],"end":[160,150],"extension":"keep"}]`))
	assertField(t, after, label, "labelPosition", 0.25)
	assertField(t, after, label, "x", 222.5)
	assertField(t, after, label, "y", 60)
}

func TestNativeReviewLayoutReuse(t *testing.T) {
	p := startNativePair(t, false)
	p.preview("edit", "review-arrow", map[string]any{"kind": "create", "id": "review-arrow", "shape": "arrow", "x": 20, "y": 300, "points": [][]int{{0, 0}, {500, 0}}})
	p.apply("review-arrow")
	layout := func(operation string, flags ...string) commandResult {
		t.Helper()
		return p.a.command("layout", 0, map[string]any{"operation_id": operation, "drawing_id": "reuse", "arrow_id": "review-arrow",
			"label": "Route", "dependencies": map[string]string{"review-arrow": p.a.inspect().Depends["review-arrow"]}}, flags...)
	}
	type result struct {
		State     string                    `json:"state"`
		Selection agentroom.SelectionResult `json:"selection"`
	}
	initial := decode[result](t, layout("review-initial").Data)
	if initial.Selection.Choice != "c1" {
		t.Fatal("unexpected initial layout choice")
	}
	peer := nativePair{a: p.b, b: p.a}
	peer.preview("edit", "review-style", map[string]any{"kind": "style", "id": "review-arrow", "style": map[string]string{"strokeColor": "#a03030"},
		"dependencies": map[string]string{"review-arrow": p.b.inspect().Depends["review-arrow"]}})
	peer.apply("review-style")
	reused := decode[result](t, layout("review-reuse", "--selector", "agent", "--host").Data)
	t.Logf("layout after style update: state=%q selector=%q choice=%q", reused.State, reused.Selection.Selector, reused.Selection.Choice)
	if reused.State == "awaiting_host" || reused.Selection.Selector != "reused" || reused.Selection.Choice != "c1" || reused.Selection.ModelCalls != 0 {
		t.Fatal("style update caused a new selector attempt")
	}
	peer.preview("edit", "review-blocker", primitive("review-blocker", "rectangle", 215, 270))
	peer.apply("review-blocker")
	stale := decode[agentroom.Outcome](t, p.a.command("commit", 5, map[string]string{"operation_id": "review-reuse"}).Data)
	if stale.Frames != 0 {
		t.Fatal("a new obstacle did not invalidate the reused plan")
	}
	offer := decode[hostOffer](t, layout("review-new-choice", "--selector", "agent", "--host").Data)
	if offer.State != "awaiting_host" || len(offer.Candidates) < 2 {
		t.Fatalf("expected a new selection after the cached choice became illegal: %+v", offer)
	}
	for _, candidate := range offer.Candidates {
		if candidate.ID == "c1" {
			t.Fatal("the overlapping placement was offered again")
		}
	}
	p.a.command("choose", 0, map[string]string{"challenge_id": offer.Challenge, "candidate_id": offer.Candidates[0].ID})
	p.apply("review-new-choice")
	assertField(t, p.b.inspect(), "review-arrow", "strokeColor", "#a03030")
}

func TestNativeReviewBackgroundAndTakeover(t *testing.T) {
	dir := t.TempDir()
	body, err := os.ReadFile(makeImageSeed(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	seed := decode[map[string]any](t, body)
	seed["appState"] = map[string]string{"viewBackgroundColor": "#123456"}
	data, err := json.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "seed.excalidraw")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	base := startFileAPIFixture(t, "").server.URL + "/api/v2"
	a, gate, invite := startP1Creator(t, path, base)
	t.Run("background", func(t *testing.T) {
		doc := decode[agentroom.SeedDrawing](t, a.command("export", 0, nil).Data)
		t.Logf("online export appState: %v", doc.AppState)
		if string(doc.AppState["viewBackgroundColor"]) != `"#123456"` {
			t.Fatal("online export lost the original background")
		}
		pngPath, svgPath := filepath.Join(dir, "background.png"), filepath.Join(dir, "background.svg")
		a.command("export", 0, nil, "--format", "png", "--output", pngPath)
		a.command("export", 0, nil, "--format", "svg", "--output", svgPath)
		pngBytes, err := os.ReadFile(pngPath)
		if err != nil {
			t.Fatal(err)
		}
		raster, err := png.Decode(bytes.NewReader(pngBytes))
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := raster.At(0, 0).RGBA()
		if r>>8 != 0x12 || g>>8 != 0x34 || b>>8 != 0x56 {
			t.Fatal("PNG did not render the original background")
		}
		svg, err := os.ReadFile(svgPath)
		if err != nil || !bytes.Contains(svg, []byte(`fill="#123456"`)) {
			t.Fatalf("SVG did not render the original background: %v", err)
		}
		t.Log("live excalidraw, PNG and SVG export preserve #123456")
	})
	t.Run("takeover", func(t *testing.T) {
		release, arrivals := gate.hold()
		defer release()
		b := joinP1(t, a, gate.url, "b", invite, "--storage-url", base)
		select {
		case <-arrivals:
		case <-time.After(3 * time.Second):
			t.Fatal("handoff gate missed the initial snapshot")
		}
		a.checkReady("explicit_new_room", 2)
		b.checkReady("awaiting_initial", 2)
		a.command("leave", 1, nil)
		release()
		b.checkReady("scene_init", 2)
		fileID := decode[string](t, elementField(b.inspect(), "original-png", "fileId"))
		checkNativeImageBytes(t, b, fileID)
		b.command("export", 0, nil)
		a.command("leave", 0, nil)
		waitSocketGone(t, a)
		b.checkReady("scene_init", 1)
		b.command("leave", 1, nil)
	})
}

func TestNativeReviewCancelledInput(t *testing.T) {
	a, gate, _ := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	for _, test := range []struct {
		name   string
		signal os.Signal
		args   []string
	}{
		{"command-stdin", os.Interrupt, []string{"query", "--socket", a.socket}},
		{"export-stdin", syscall.SIGTERM, []string{"export", "--output", filepath.Join(filepath.Dir(a.socket), "cancelled.excalidraw")}},
		{"invite-stdin", os.Interrupt, []string{"serve", "--socket", filepath.Join(filepath.Dir(a.socket), "pending.sock"), "--relay", gate.url, "--invite", "-"}},
		{"stored-invite-stdin", syscall.SIGTERM, []string{"storage-snapshot", "--storage-url", gate.url + "/api/v2", "--invite", "-"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := exec.CommandContext(a.ctx, a.binary, test.args...)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = stdin.Close() }()
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			time.Sleep(100 * time.Millisecond)
			if err := cmd.Process.Signal(test.signal); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 {
					t.Fatalf("cancelled command exit: %v", err)
				}
				t.Log("cancelled invocation exited 1 while stdin was still open")
			case <-time.After(time.Second):
				_ = cmd.Process.Kill()
				<-done
				t.Fatal("signal did not interrupt open stdin")
			}
		})
	}
}

func TestNativeReviewInapplicableFlag(t *testing.T) {
	a, _, _ := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	for _, args := range [][]string{
		{"status", "--socket", a.socket, "--after", "0"},
		{"status", "--socket", a.socket, "--format", "excalidraw"},
		{"status", "--socket", a.socket, "--input", "-"},
		{"--version", "unexpected"},
	} {
		output, err := exec.CommandContext(a.ctx, a.binary, args...).CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("invalid args %v returned %v: %s", args, err, output)
		}
	}
}
