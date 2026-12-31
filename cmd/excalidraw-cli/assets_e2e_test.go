package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	pngimage "image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli/internal/agentroom"
)

const nativePNGDigest = "c26e483d464cc792f55a661d5379cd72ef534e9666b0115dd9e5d9277076841d"

func TestNativeImageRoom(t *testing.T) {
	testNativeDrawingLoop(t, true)
}

func TestNativeCroppedImageExport(t *testing.T) {
	t.Setenv("EXCALIDRAW_TEST_STORAGE_URL", "")
	p := startNativePair(t, true)
	source, err := os.ReadFile(makeImageSeed(t, p.dir))
	if err != nil {
		t.Fatal(err)
	}
	drawing := decode[agentroom.SeedDrawing](t, source)
	image := drawing.Elements[len(drawing.Elements)-1]
	image["width"], image["height"] = json.RawMessage("32"), json.RawMessage("32")
	image["crop"] = json.RawMessage(`{"x":16,"y":8,"width":32,"height":32,"naturalWidth":64,"naturalHeight":64}`)
	drawing.Elements = []agentroom.Element{image}
	seed := filepath.Join(p.dir, "crop.excalidraw")
	input, err := json.Marshal(drawing)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(seed, input, 0600); err != nil {
		t.Fatal(err)
	}
	plan := p.preview("import", "import-crop", map[string]any{"drawing": drawing})
	p.apply(plan.Operation)
	imageID, fileID := plan.Remapped.Elements["original-png"], plan.Remapped.Files["fixture-png"]
	asset := decode[agentroom.AssetEvidence](t, p.b.command("asset", 0, map[string]string{"file_id": fileID}).Data)
	if asset.Digest != nativePNGDigest || !slices.Equal(asset.ImageIDs, []string{imageID}) {
		t.Fatalf("crop changed original file or reference: %+v", asset)
	}
	native := filepath.Join(p.dir, "online.excalidraw")
	p.b.command("export", 0, nil, "--output", native)
	exported, err := os.ReadFile(native)
	if err != nil {
		t.Fatal(err)
	}
	merged := decode[agentroom.SeedDrawing](t, exported)
	originalURL := decode[string](t, drawing.Files["fixture-png"]["dataURL"])
	if decode[string](t, merged.Files[fileID]["dataURL"]) != originalURL {
		t.Fatal("native export changed original embedded PNG")
	}
	view := decode[inspected](t, p.b.command("query", 0, map[string][]string{"ids": {imageID}}).Data)
	assertField(t, view, imageID, "crop", image["crop"])
	assertField(t, view, imageID, "extension", image["extension"])
	assertField(t, view, imageID, "x", 340)
	assertField(t, view, imageID, "y", 12)
	if !bytes.Equal(elementField(inspected{Snapshot: agentroom.Snapshot{Elements: merged.Elements}}, imageID, "crop"), image["crop"]) {
		t.Fatal("native export changed crop metadata")
	}
	t.Logf("cropped fixture: peer asset and native export exit 0, original PNG sha256=%s", asset.Digest)
	for _, format := range []string{"png", "svg"} {
		online, offline := filepath.Join(p.dir, "online."+format), filepath.Join(p.dir, "offline."+format)
		p.b.command("export", 0, nil, "--format", format, "--output", online)
		testCommand(t, p.b.ctx, p.b.binary, "export", "--input", native, "--format", format, "--output", offline)
		remote, err := os.ReadFile(online)
		if err != nil {
			t.Fatal(err)
		}
		local, err := os.ReadFile(offline)
		if err != nil || !bytes.Equal(remote, local) {
			t.Fatalf("online and local %s differ: %v", format, err)
		}
		if format == "svg" &&
			(!bytes.Contains(local, []byte(`viewBox="0.25 0.125 0.5 0.5" preserveAspectRatio="none" overflow="hidden"`)) ||
				!bytes.Contains(local, []byte(originalURL))) {
			t.Fatal("SVG did not clip the original embedded image to the crop viewport")
		}
		t.Logf("cropped fixture: online and offline %s export exit 0, identical output", format)
	}

	rasterPath := filepath.Join(p.dir, "isolated.png")
	testCommand(t, p.b.ctx, p.b.binary, "export", "--input", seed, "--format", "png", "--output", rasterPath)
	rasterBytes, err := os.ReadFile(rasterPath)
	if err != nil {
		t.Fatal(err)
	}
	raster, err := pngimage.Decode(bytes.NewReader(rasterBytes))
	if err != nil || raster.Bounds().Dx() != 48 || raster.Bounds().Dy() != 48 {
		t.Fatalf("unexpected crop PNG dimensions: %v", err)
	}
	original, err := pngimage.Decode(bytes.NewReader(fixturePNG(t)))
	if err != nil {
		t.Fatal(err)
	}
	distinct := false
	for y := range 32 {
		for x := range 32 {
			r, g, b, a := original.At(16+x, 8+y).RGBA()
			if a != 0xffff {
				continue
			}
			actualR, actualG, actualB, actualA := raster.At(8+x, 8+y).RGBA()
			if actualR != r || actualG != g || actualB != b || actualA != a {
				t.Fatalf("PNG pixel (%d,%d) differs from crop source", x, y)
			}
			fullR, fullG, fullB, fullA := original.At(2*x, 2*y).RGBA()
			distinct = distinct || fullR != r || fullG != g || fullB != b || fullA != a
		}
	}
	if !distinct {
		t.Fatal("fixture did not distinguish cropped and full-image sampling")
	}
	t.Log("isolated PNG export exit 0: 32x32 source window and 8px padding verified")

	invalid := bytes.Replace(input, []byte(`"x":16,"y":8`), []byte(`"x":60,"y":8`), 1)
	badPath := filepath.Join(p.dir, "invalid-crop.png")
	cmd := exec.CommandContext(p.b.ctx, p.b.binary, "export", "--input", "-", "--format", "png", "--output", badPath)
	cmd.Stdin = bytes.NewReader(invalid)
	output, err := cmd.Output()
	if status, ok := err.(*exec.ExitError); !ok || status.ExitCode() != 1 || decode[commandResult](t, output).Code != "UNSUPPORTED_PROFILE" {
		t.Fatalf("expected invalid crop refusal: %v %s", err, output)
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("invalid crop created an output file: %v", err)
	}
	t.Log("out-of-bounds source crop: PNG export exit 1, no output file")
}

func makeImageSeed(t *testing.T, dir string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "native-loop.excalidraw"))
	if err != nil {
		t.Fatal(err)
	}
	seed := decode[agentroom.SeedDrawing](t, content)
	image := decode[agentroom.Element](t, []byte(`{
	  "id":"original-png","type":"image","index":"a2","x":340,"y":12,"width":64,"height":64,"angle":0,
	  "version":3,"versionNonce":103,"updated":1,"isDeleted":false,"status":"pending","fileId":"fixture-png",
	  "groupIds":[],"boundElements":[],"scale":[1,1],"crop":null,"extension":{"preserve":"original PNG"}
	}`))
	seed.Elements = append(seed.Elements, image)
	png := fixturePNG(t)
	file, err := json.Marshal(map[string]any{
		"id": "fixture-png", "mimeType": "image/png", "created": 1,
		"dataURL": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png),
	})
	if err != nil {
		t.Fatal(err)
	}
	seed.Files = map[string]agentroom.Element{"fixture-png": decode[agentroom.Element](t, file)}
	drawing, err := json.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "original-image.excalidraw")
	if err := os.WriteFile(output, drawing, 0600); err != nil {
		t.Fatal(err)
	}
	return output
}

func fixturePNG(t *testing.T) []byte {
	t.Helper()
	png, err := os.ReadFile("internal/agentroom/testdata/test64.png")
	if err != nil {
		t.Fatal(err)
	}
	if digest := fmt.Sprintf("%x", sha256.Sum256(png)); digest != nativePNGDigest {
		t.Fatalf("fixture PNG digest changed: %s", digest)
	}
	return png
}

func checkNativeImageBytes(t *testing.T, peer participant, fileID string) {
	t.Helper()
	query := map[string]string{"file_id": fileID}
	result := decode[agentroom.AssetEvidence](t, peer.command("asset", 0, query).Data)
	if result.ID != fileID || result.MIME != "image/png" || result.Size != len(fixturePNG(t)) ||
		result.Digest != nativePNGDigest || len(result.ImageIDs) != 1 || result.ImageIDs[0] != "original-png" {
		t.Fatalf("native PNG reference or bytes changed: %+v", result)
	}
	assertField(t, peer.inspect(), "original-png", "status", "saved")
	assertField(t, peer.inspect(), "original-png", "extension", map[string]string{"preserve": "original PNG"})
	t.Logf("cold storage GET verified image=%s file=%s bytes=%d sha256=%s", result.ImageIDs[0], result.ID, result.Size, result.Digest)
}

func checkNativeImageExport(t *testing.T, peer participant, fileID string) {
	t.Helper()
	draw := decode[agentroom.SeedDrawing](t, peer.command("export", 0, nil).Data)
	var url string
	if json.Unmarshal(draw.Files[fileID]["dataURL"], &url) != nil {
		t.Fatal("native PNG is missing from export")
	}
	encoded, ok := strings.CutPrefix(url, "data:image/png;base64,")
	data, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil || !bytes.Equal(data, fixturePNG(t)) {
		t.Fatal("export changed original PNG bytes")
	}
	t.Log("cli export exit 0: embedded PNG is byte-for-byte equal to the original")
}

type fileAPIFixture struct {
	server      *httptest.Server
	puts        atomic.Int64
	gets        atomic.Int64
	unavailable atomic.Bool
}

// Implements the pinned opaque GET and PUT contract for integration tests.
func startFileAPIFixture(t *testing.T, mode string) *fileAPIFixture {
	t.Helper()
	fixture := &fileAPIFixture{}
	var mu sync.Mutex
	files := make(map[string][]byte)
	idPattern := regexp.MustCompile(`^/api/v2/files/[0-9a-f]{40}$`)
	fixture.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !idPattern.MatchString(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			fixture.gets.Add(1)
			if fixture.unavailable.Load() {
				http.Error(w, "temporary storage outage", http.StatusServiceUnavailable)
				return
			}
			content := files[r.URL.Path]
			if content == nil || mode == "readback-missing" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(content)
		case http.MethodPut:
			fixture.puts.Add(1)
			data, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil || len(data) < 12 || r.Header.Get("Content-Type") != "application/octet-stream" ||
				bytes.Contains(data, []byte("data:image/png")) || files[r.URL.Path] != nil {
				http.Error(w, "invalid storage write", http.StatusBadRequest)
				return
			}
			if mode == "readback-corrupt" {
				data[len(data)-1] ^= 1
			}
			files[r.URL.Path] = data
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprintf(w, `{"id":%q}`, filepath.Base(r.URL.Path))
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(fixture.server.Close)
	return fixture
}

func TestNativeImageSeedBlocksFailedReadback(t *testing.T) {
	temp, err := os.MkdirTemp("/tmp", "native396-image-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(temp) })
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	t.Cleanup(cancel)
	binary := buildNativeTestCLI(t, ctx, temp)
	seed := makeImageSeed(t, temp)
	var relayRequests atomic.Int64
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		relayRequests.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	t.Cleanup(relay.Close)
	for _, test := range []struct {
		mode, code string
		exit       int
	}{
		{"readback-missing", "UNCONFIRMED", 6},
		{"readback-corrupt", "STORAGE_KEY_REJECTED", 1},
	} {
		t.Run(test.mode, func(t *testing.T) {
			fixture := startFileAPIFixture(t, test.mode)
			invite := filepath.Join(temp, test.mode+".invite")
			socket := filepath.Join(temp, "seed.sock")
			cmd := exec.CommandContext(ctx, binary, "serve", "--create", "--socket", socket,
				"--relay", relay.URL, "--seed", seed, "--invite-out", invite, "--storage-url", fixture.server.URL+"/api/v2")
			output, err := cmd.Output()
			status, ok := err.(*exec.ExitError)
			if !ok || status.ExitCode() != test.exit || decode[commandResult](t, output).Code != test.code {
				t.Fatalf("bad storage readback: %v %s", err, output)
			}
			if fixture.puts.Load() != 1 || fixture.gets.Load() != 2 || relayRequests.Load() != 0 {
				t.Fatalf("expected GET/PUT/GET before any relay connection, got GET=%d PUT=%d relay=%d", fixture.gets.Load(), fixture.puts.Load(), relayRequests.Load())
			}
			if _, err := os.Lstat(invite); !os.IsNotExist(err) {
				t.Fatal("invitation exposed before storage was verified")
			}
			t.Logf("serve exit %d: %s, no relay join or retry", test.exit, test.code)
		})
	}
}

func TestNativeFileMatrix(t *testing.T) {
	p := startNativePair(t, true)
	create := func(op string, body map[string]any) {
		p.preview("edit", op, body)
		p.apply(op)
	}
	png := fixturePNG(t)
	image := primitive("image-a", "image", 40, 230)
	image["file"] = map[string]any{"mimeType": "image/png", "dataURL": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}
	create("file-image", image)
	node := primitive("node-a", "rectangle", 210, 230)
	node["text"] = "Label"
	create("file-node", node)
	create("file-frame", primitive("frame-a", "frame", 20, 210))
	deps := p.a.inspect().Depends
	create("file-group", map[string]any{"kind": "group", "group": "file-group", "ids": []string{"image-a", "node-a"},
		"dependencies": map[string]string{"image-a": deps["image-a"], "node-a": deps["node-a"]}})
	deps = p.a.inspect().Depends
	create("file-attach", map[string]any{"kind": "frame", "frame": "frame-a", "ids": []string{"image-a", "node-a"},
		"dependencies": map[string]string{"image-a": deps["image-a"], "node-a": deps["node-a"], "frame-a": deps["frame-a"]}})
	source := p.a.command("export", 0, nil)
	current := p.a.inspect()
	oldFile := decode[string](t, elementField(current, "image-a", "fileId"))
	before := current.Depends
	plan := p.preview("import", "merge-collisions", map[string]any{"drawing": source.Data})
	if plan.Remapped == nil || plan.Remapped.Elements["image-a"] == "image-a" ||
		plan.Remapped.Elements["frame-a"] == "frame-a" || plan.Remapped.Groups["file-group"] == "file-group" ||
		plan.Remapped.Files[oldFile] == oldFile || len(plan.AssetIDs) != 1 {
		t.Fatalf("merge did not expose fresh element, frame, group and file IDs: %+v", plan)
	}
	p.apply("merge-collisions")
	merged := p.b.inspect()
	imageID := plan.Remapped.Elements["image-a"]
	labelID := plan.Remapped.Elements["node-a-label"]
	imageFile := plan.Remapped.Files[oldFile]
	assertField(t, merged, imageID, "fileId", imageFile)
	assertField(t, merged, imageID, "frameId", plan.Remapped.Elements["frame-a"])
	assertField(t, merged, imageID, "groupIds", []string{plan.Remapped.Groups["file-group"]})
	assertField(t, merged, labelID, "containerId", plan.Remapped.Elements["node-a"])
	for key, token := range before {
		if merged.Depends[key] != token {
			t.Fatalf("merge replaced original %s", key)
		}
	}
	asset := decode[agentroom.AssetEvidence](t, p.b.command("asset", 0, map[string]string{"file_id": imageFile}).Data)
	if asset.Digest != nativePNGDigest || !slices.Equal(asset.ImageIDs, []string{imageID}) {
		t.Fatalf("imported file mismatch: %+v", asset)
	}
	excalidraw := filepath.Join(p.dir, "online.excalidraw")
	p.b.command("export", 0, nil, "--output", excalidraw, "--preview")
	if _, err := os.Lstat(excalidraw); !os.IsNotExist(err) {
		t.Fatal("file replacement preview unexpectedly wrote an output file")
	}

	p.b.command("export", 0, nil, "--output", excalidraw)
	data, err := os.ReadFile(excalidraw)
	if err != nil {
		t.Fatal(err)
	}
	doc := decode[agentroom.SeedDrawing](t, data)
	dataURL := decode[string](t, doc.Files[imageFile]["dataURL"])
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	if dataURL != want || decode[string](t, doc.Files[oldFile]["dataURL"]) != want {
		t.Fatal("file export changed original image bytes")
	}

	for _, format := range []string{"png", "svg"} {
		target := filepath.Join(p.dir, "online."+format)
		p.b.command("export", 0, nil, "--format", format, "--output", target)
		rendered, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if format == "png" {
			meta, err := pngimage.DecodeConfig(bytes.NewReader(rendered))
			if err != nil || meta.Width < 100 || meta.Height < 100 {
				t.Fatalf("invalid PNG render: %+v %v", meta, err)
			}
		} else if !bytes.HasPrefix(rendered, []byte("<svg")) || !bytes.Contains(rendered, []byte(dataURL)) {
			t.Fatal("SVG did not embed the original image data")
		}
		offline := filepath.Join(p.dir, "offline."+format)
		cmd := exec.CommandContext(p.b.ctx, p.b.binary, "export", "--input", excalidraw, "--format", format, "--output", offline)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("local export: %v %s", err, output)
		}
		local, err := os.ReadFile(offline)
		if err != nil || !bytes.Equal(local, rendered) {
			t.Fatalf("local %s differs from verified online export: %v", format, err)
		}
		t.Logf("online and offline %s export exit 0; %d identical bytes", format, len(local))
	}
	cmd := exec.CommandContext(p.b.ctx, p.b.binary, "export", "--input", excalidraw, "--output", excalidraw)
	if _, err := cmd.Output(); err == nil {
		t.Fatal("export overwrote an existing drawing")
	}
	actual, err := os.ReadFile(excalidraw)
	if err != nil || !bytes.Equal(actual, data) {
		t.Fatal("existing drawing changed after rejected replacement")
	}
	t.Logf("imported PNG cold read sha256=%s with distinct native file and element mapping", asset.Digest)
}

func TestNativeImportRequiresCompatibleStorage(t *testing.T) {
	p := startNativePair(t, false)
	data, err := os.ReadFile(makeImageSeed(t, p.dir))
	if err != nil {
		t.Fatal(err)
	}
	before := p.a.inspect()
	p.preview("import", "no-http-storage", map[string]any{"drawing": json.RawMessage(data)})
	result := p.a.command("commit", 1, map[string]string{"operation_id": "no-http-storage"})
	if result.Code != "IMAGE_STORAGE_UNVERIFIED" || p.a.inspect().Snapshot.WriteFrames != before.Snapshot.WriteFrames ||
		!reflect.DeepEqual(p.b.inspect().Depends, before.Depends) {
		t.Fatalf("import mutated the room without compatible storage: %s", result.Code)
	}
	out := filepath.Join(p.dir, "original-only.png")
	if output, err := exec.CommandContext(p.a.ctx, p.a.binary, "export", "--input", makeImageSeed(t, p.dir), "--format", "png", "--output", out).CombinedOutput(); err != nil {
		t.Fatalf("offline export with embedded bytes: %v %s", err, output)
	}
}
