package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

func TestNativeUnreadableReceiptKeepsOperationID(t *testing.T) {
	a, _, _ := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	const operation = "unreadable-receipt"
	if err := os.WriteFile(operationJournalPath(a, operation), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	recovered := a.command("commit", 6, map[string]string{"operation_id": operation})
	t.Logf("unreadable receipt exit 6: %s", recovered.Data)
	if recovered.Code != "UNCONFIRMED" || decode[agentroom.Outcome](t, recovered.Data).Operation != operation ||
		a.inspect().Snapshot.WriteFrames != 0 {
		t.Fatal("unreadable receipt lost identity or emitted an update")
	}
	const ioFailure = "journal-open-error"
	path := operationJournalPath(a, ioFailure)
	if err := os.Symlink(filepath.Base(path), path); err != nil {
		t.Fatal(err)
	}
	unavailable := a.command("commit", 1, map[string]string{"operation_id": ioFailure})
	t.Logf("journal open error exit 1: code=%s data=%s", unavailable.Code, unavailable.Data)
	if unavailable.Code != "JOURNAL_UNAVAILABLE" || decode[agentroom.Outcome](t, unavailable.Data).Operation != ioFailure ||
		a.inspect().Snapshot.WriteFrames != 0 {
		t.Fatal("journal open failure lost identity or emitted an update")
	}
}

func TestNativeElbowTranslateAndRotation(t *testing.T) {
	p := startNativePair(t, false)
	drawing := json.RawMessage(`{"type":"excalidraw","version":2,"elements":[
	  {"id":"left","type":"rectangle","x":10,"y":50,"width":100,"height":40,"index":"a0","version":1,"versionNonce":1,"isDeleted":false,"groupIds":[],"boundElements":[{"id":"elbow","type":"arrow"}]},
	  {"id":"right","type":"rectangle","x":300,"y":150,"width":100,"height":40,"index":"a1","version":1,"versionNonce":2,"isDeleted":false,"groupIds":[],"boundElements":[{"id":"elbow","type":"arrow"}]},
	  {"id":"elbow","type":"arrow","x":116,"y":70,"width":178,"height":100,"angle":0,"index":"a2","version":1,"versionNonce":3,"isDeleted":false,"groupIds":[],"elbowed":true,
	   "points":[[0,0],[80,0],[80,100],[178,100]],"fixedSegments":[{"index":2,"start":[80,0],"end":[80,100],"extension":"keep"}],
	   "startBinding":{"elementId":"left","fixedPoint":[1,0.5],"mode":"orbit"},"endBinding":{"elementId":"right","fixedPoint":[0,0.5],"mode":"orbit"}},
	  {"id":"free","type":"arrow","x":340,"y":420,"width":100,"height":80,"angle":0,"index":"a3","version":1,"versionNonce":4,"isDeleted":false,"groupIds":[],"elbowed":true,
	   "points":[[0,0],[40,0],[40,80],[100,80]]}],"files":{}}`)
	imported := p.preview("import", "followup-elbows", map[string]any{"drawing": drawing})
	p.apply(imported.Operation)
	ids := imported.Remapped.Elements
	t.Run("translation", func(t *testing.T) {
		q := p
		q.a.t = t
		current := q.a.inspect()
		targets := []string{ids["left"], ids["elbow"], ids["right"]}
		dependencies := make(map[string]string)
		for _, key := range targets {
			dependencies[key] = current.Depends[key]
		}
		q.preview("edit", "translate-together", map[string]any{"kind": "move", "ids": targets, "dx": 22, "dy": 25, "dependencies": dependencies})
		q.apply("translate-together")
		view := p.b.inspect()
		assertField(t, view, ids["elbow"], "x", 138)
		assertField(t, view, ids["elbow"], "y", 95)
		assertField(t, view, ids["left"], "x", 32)
		assertField(t, view, ids["right"], "x", 322)
		assertField(t, view, ids["elbow"], "points", elementField(current, ids["elbow"], "points"))
		assertField(t, view, ids["elbow"], "fixedSegments", elementField(current, ids["elbow"], "fixedSegments"))
		t.Log("both endpoints and the elbow translated by (22,25), retaining the local fixed run")
		q.preview("edit", "translate-only-nodes", map[string]any{"kind": "move",
			"ids": []string{ids["left"], ids["right"]}, "dx": 10, "dy": 15,
			"dependencies": map[string]string{ids["left"]: view.Depends[ids["left"]], ids["right"]: view.Depends[ids["right"]]}})
		q.apply("translate-only-nodes")
		after := p.b.inspect()
		assertField(t, after, ids["elbow"], "x", 148)
		assertField(t, after, ids["elbow"], "y", 110)
		assertField(t, after, ids["elbow"], "fixedSegments", elementField(current, ids["elbow"], "fixedSegments"))
	})
	t.Run("rotation", func(t *testing.T) {
		q := p
		q.a.t = t
		before := q.a.inspect()
		angled := q.a.command("edit", 1, map[string]any{"operation_id": "rotate-free-elbow", "kind": "rotate", "id": ids["free"], "angle": 1.57,
			"dependencies": map[string]string{ids["free"]: before.Depends[ids["free"]]}})
		if angled.Code != "INVALID_TARGET" {
			t.Fatalf("unfulfilled elbow rotation returned %s", angled.Code)
		}
		q.preview("edit", "keep-free-elbow-angle", map[string]any{"kind": "rotate", "id": ids["free"], "angle": 0,
			"dependencies": map[string]string{ids["free"]: before.Depends[ids["free"]]}})
		result := decode[agentroom.Outcome](t, q.a.command("commit", 0, map[string]string{"operation_id": "keep-free-elbow-angle"}).Data)
		after := q.a.inspect()
		if result.Code != "NOOP" || result.Frames != 0 || after.Depends[ids["free"]] != before.Depends[ids["free"]] {
			t.Fatal("satisfied elbow angle changed the path")
		}
		const box = "original-shape"
		plan := q.preview("edit", "rotate-with-free-elbow", map[string]any{"kind": "rotate", "ids": []string{box, ids["free"]}, "angle": math.Pi / 2,
			"dependencies": map[string]string{box: after.Depends[box], ids["free"]: after.Depends[ids["free"]]}})
		if len(plan.Changes) != 1 || plan.Changes[0].ID != box || plan.Depends[ids["free"]] != after.Depends[ids["free"]] {
			t.Fatalf("mixed rotation should require the elbow's baseline and only rotate the shape: %+v", plan)
		}
		q.apply("rotate-with-free-elbow")
		view := q.b.inspect()
		assertField(t, view, box, "angle", math.Pi/2)
		if view.Depends[ids["free"]] != before.Depends[ids["free"]] {
			t.Fatal("multi-selection applied a rigid rotation to the free elbow")
		}
	})
}

func TestNativeSeedFIFOAndSubcommandHelp(t *testing.T) {
	a, gate, _ := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	dir := filepath.Dir(a.socket)
	t.Run("fifo", func(t *testing.T) {
		path := filepath.Join(dir, "pending-seed")
		if output, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v %s", err, output)
		}
		cmd := exec.CommandContext(a.ctx, a.binary, "serve", "--socket", filepath.Join(dir, "pending.sock"), "--relay", gate.url,
			"--create", "--invite-out", filepath.Join(dir, "pending.invite"), "--seed", path)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		time.Sleep(100 * time.Millisecond)
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("cancelled seed exit: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "pending.invite")); !os.IsNotExist(err) {
				t.Fatalf("cancelled seed created an invite: %v", err)
			}
			t.Log("seed FIFO cancelled with exit 1 before creating a room or invitation")
		case <-time.After(time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Fatal("seed FIFO ignored SIGINT")
		}
	})
	t.Run("help", func(t *testing.T) {
		for _, test := range []struct{ command, want, omit string }{
			{"status", "excalidraw-cli status --socket", "--selector"},
			{"serve", "excalidraw-cli serve --socket", "--selector"},
			{"export", "excalidraw-cli export --input", "--after"},
			{"storage-snapshot", "excalidraw-cli storage-snapshot --storage-url", "--selector"},
		} {
			out, err := exec.CommandContext(a.ctx, a.binary, test.command, "--help").CombinedOutput()
			if err != nil || !strings.Contains(string(out), test.want) || strings.Contains(string(out), test.omit) {
				t.Errorf("help for %s: %v\n%s", test.command, err, out)
			}
		}
	})
}

func TestNativePreviewChecksSelectionJournalIO(t *testing.T) {
	a, _, _ := startP1Creator(t, "testdata/native-loop.excalidraw", "")
	makeLoop := func(operation string) {
		t.Helper()
		journal := (&service{journal: a.socket + ".operations"}).selectionPath(operation)
		if err := os.Symlink(filepath.Base(journal), journal); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("edit", func(t *testing.T) {
		p := a
		p.t = t
		const operation = "edit-selection-io"
		makeLoop(operation)
		reply := p.command("edit", 1, map[string]any{"operation_id": operation, "kind": "move", "id": "original-shape", "dx": 20,
			"dependencies": map[string]string{"original-shape": p.inspect().Depends["original-shape"]}})
		if reply.Code != "JOURNAL_UNAVAILABLE" || decode[agentroom.Outcome](t, reply.Data).Operation != operation {
			t.Fatal("edit accepted an unreadable selection journal")
		}
	})
	t.Run("intent", func(t *testing.T) {
		p := a
		p.t = t
		const operation = "intent-selection-io"
		makeLoop(operation)
		reply := p.command("intent", 1, map[string]any{"operation_id": operation, "drawing_id": "selection-test",
			"nodes": []map[string]any{{"id": "node", "label": "Node", "x": 300, "y": 300, "width": 120, "height": 60}}})
		if reply.Code != "JOURNAL_UNAVAILABLE" || decode[agentroom.Outcome](t, reply.Data).Operation != operation {
			t.Fatal("intent accepted an unreadable selection journal")
		}
	})
	t.Run("staged intent", func(t *testing.T) {
		p := a
		p.t = t
		const operation = "staged-intent-selection-io"
		input := map[string]any{"operation_id": operation, "drawing_id": "selection-test",
			"nodes": []map[string]any{{"id": "node", "label": "Node", "x": 300, "y": 300, "width": 120, "height": 60}}}
		p.command("intent", 0, input)
		makeLoop(operation)
		reply := p.command("intent", 1, input)
		if reply.Code != "JOURNAL_UNAVAILABLE" || decode[agentroom.Outcome](t, reply.Data).Operation != operation {
			t.Fatal("cached intent preview ignored an unreadable selection journal")
		}
	})
}

func TestNativeJoinRejectsSeedArgument(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), commandTimeout)
	defer cancel()
	binary := buildNativeTestCLI(t, ctx, dir)
	socket := filepath.Join(dir, "join.sock")
	for _, seedFlag := range []string{"--seed=fixture.excalidraw", "--seed="} {
		t.Run(seedFlag, func(t *testing.T) {
			cmd := exec.CommandContext(ctx, binary, "serve", "--socket", socket, "--relay", "http://127.0.0.1:1",
				"--invite", filepath.Join(dir, "unused-invite"), seedFlag)
			output, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("join with %s did not return an exit status: %v %s", seedFlag, err, output)
			}
			t.Logf("join with %s exit %d: %s", seedFlag, exit.ExitCode(), output)
			if exit.ExitCode() != 2 || !strings.Contains(string(output), "--seed") {
				t.Fatal("join with --seed must return an argument error")
			}
			for _, path := range []string{socket, socket + ".operations"} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("argument parsing created session state at %s: %v", path, err)
				}
			}
		})
	}
}

func TestNativeServeRejectsWrongModeInvitationFlags(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), commandTimeout)
	defer cancel()
	binary := buildNativeTestCLI(t, ctx, dir)
	socket := filepath.Join(dir, "room.sock")
	invite := filepath.Join(dir, "invite")
	output := filepath.Join(dir, "generated-invite")
	for _, tc := range []struct {
		name string
		args []string
		flag string
	}{
		{"join with invite-out", []string{"--invite", invite, "--invite-out", output}, "--invite-out"},
		{"join with empty invite-out", []string{"--invite", invite, "--invite-out="}, "--invite-out"},
		{"create with invite", []string{"--create", "--invite-out", output, "--invite", invite}, "--invite"},
		{"create with empty invite", []string{"--create", "--invite-out", output, "--invite="}, "--invite"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"serve", "--socket", socket, "--relay", "http://127.0.0.1:1"}, tc.args...)
			cmd := exec.CommandContext(ctx, binary, args...)
			body, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("serve %v: %v %s", args, err, body)
			}
			t.Logf("serve %v exit %d: %s", args, exit.ExitCode(), body)
			if exit.ExitCode() != 2 || !strings.Contains(string(body), tc.flag) {
				t.Fatalf("%s in the wrong mode must return an argument error", tc.flag)
			}
			for _, path := range []string{socket, socket + ".operations", output} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("argument parsing created state at %s: %v", path, err)
				}
			}
		})
	}
}
