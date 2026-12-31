# Native collaborative drawing CLI

The CLI uses an ordinary Excalidraw room connection. Each participant keeps its
own live replica. The relay forwards encrypted scene messages.

## Install

Use Go 1.26.5 or later on a system with Unix domain sockets.

```sh
go install github.com/alswl/excalidraw-collaboration/cmd/excalidraw-cli@master
excalidraw-cli --version
```

To build the current checkout, run `go install ./cmd/excalidraw-cli`.
Go places the binary in `GOBIN` or, by default, in `$(go env GOPATH)/bin`.
The relay is provided by [excalidraw-room-go](https://github.com/alswl/excalidraw-room-go).

## Validation inputs

| Input | Revision or profile |
| --- | --- |
| Go relay | [c0a55bf](https://github.com/alswl/excalidraw-room-go/commit/c0a55bf176786c5d00a2d96e6e299d7455cccbd5), official Socket.IO Go v3.0.6 |
| Go toolchain for product self-tests | Go 1.26.5, as declared in `go.mod`, with `GOTOOLCHAIN=local` |
| Upstream browser | [65d0ecd](https://github.com/excalidraw/excalidraw/tree/65d0ecd9010eb5aaba3e504ca7c5bf851e36489e) |
| Official relay | [03ff435](https://github.com/excalidraw/excalidraw-room/tree/03ff435860b508d7cd9e005cfc90f7977ae2a593) |
| Existing browser fork | [704168cd](https://github.com/alswl/excalidraw/tree/704168cd) |
| Reuse review | [83b0bee](https://github.com/alswl/excalidraw-room-go/tree/83b0bee) |
| Storage | In-memory room for the Go-relay self-test. Browser-configured remote storage and image cold reads require separate qualification. |

The Go draft supplied the bounded WebSocket transport, ordered Socket.IO
decoding and native scene envelope. The reconciliation vectors use the
upstream version, nonce and index rules. The draft's deletion-first merge
would diverge on both newer live revisions and equal-version nonce ties.

Use disposable rooms and synthetic inputs for A01–A18. The collaboration
fixture combines unrelated text and shapes with an opaque extension field.
The image variant requires a PNG with a recorded SHA-256 digest and a
compatible storage backend. Derive race fixtures from the same scene using
fixed version, nonce, index and deletion combinations. Use synthetic geometry
and labels for selector and Skill evaluation. Record the storage, fixture
revision and actual participant versions for each qualification run.

Pinned source review covers the [browser handshake](https://github.com/excalidraw/excalidraw/blob/65d0ecd9010eb5aaba3e504ca7c5bf851e36489e/excalidraw-app/collab/Portal.tsx),
[reconciliation](https://github.com/excalidraw/excalidraw/blob/65d0ecd9010eb5aaba3e504ca7c5bf851e36489e/packages/excalidraw/data/reconcile.ts),
and [official relay forwarding](https://github.com/excalidraw/excalidraw-room/blob/03ff435860b508d7cd9e005cfc90f7977ae2a593/src/index.ts).
Runtime compatibility requires a separate recorded run for each combination.

## Historical foundation self-test

On darwin/arm64, Go 1.26.11 built both binaries from the product tree. The
Go relay files matched `083f238`. `go test ./...` exited 0.

| CLI command | Exit | Key output |
| --- | ---: | --- |
| `--version` | 0 | `excalidraw-cli v0.1.0-dev (foundation)` |
| `status --socket A` | 0 | `ready`, `explicit_new_room` |
| `status --socket B` | 0 | `ready`, `scene_init`, distinct connection |
| `preview --socket A` | 0 | One rectangle creation |
| `commit --socket A` | 6 | `UNCONFIRMED`, one write frame |
| `readback --socket A` | 6 | Separate online replica required |
| `readback --socket B` | 0 | `OBSERVED`, expected token and fields match |
| `commit --socket A` with the same ID | 6 | Previous journal record, cumulative write count remains one |
| `reconnect --socket B` | 0 | Subsequent status shows a new connection and `scene_init` |
| `inspect --socket B` | 0 | Rectangle and original version/nonce recovered |

The browser, official relay, fork and remote file storage were outside this
run. The fixed upstream browser revision and installed application
dependencies were unavailable locally, and the configured Docker socket
was absent.

## Work with another participant

Run this example from the CLI checkout to use its seed fixture. Use a short
private directory to keep the Unix socket paths within the platform limit.
If you already have a relay, use its URL in each `serve` command.

```sh
work=$(mktemp -d /tmp/excalidraw-cli.XXXXXX)
GOBIN="$work" go install github.com/alswl/excalidraw-room-go/cmd/server@v0.1.1-0.20261231102908-c0a55bf17678
go build -o "$work/cli" ./cmd/excalidraw-cli
PORT=3002 "$work/server" &
"$work/cli" serve --socket "$work/a.sock" --relay http://127.0.0.1:3002 \
  --create --invite-out "$work/invite" --seed cmd/excalidraw-cli/testdata/native-loop.excalidraw &
```

Wait for A's invitation file and check that A reports `ready`. Then start B
in the same shell. Use `--invite` for joining and `--invite-out` for
creation. Passing either flag in the other mode exits 2.

```sh
"$work/cli" status --socket "$work/a.sock"
"$work/cli" serve --socket "$work/b.sock" --relay http://127.0.0.1:3002 --invite "$work/invite" &
"$work/cli" status --socket "$work/b.sock"
```

Wait for both live sessions to list two connections before submitting a write
for peer verification. Run the following in the same shell.

```sh
"$work/cli" draw --socket "$work/a.sock" <<'JSON'
{"operation_id":"nodes-a","kind":"nodes","nodes":[
  {"id":"ingress","label":"Ingress","x":40,"y":120,"width":130,"height":65},
  {"id":"worker","label":"Worker","x":340,"y":120,"width":130,"height":65}
]}
JSON

# After reviewing the preview, record the commit result. Exit 6 is expected.
printf '%s\n' '{"operation_id":"nodes-a"}' |
  "$work/cli" commit --socket "$work/a.sock" > "$work/nodes-result.json"
"$work/cli" readback --socket "$work/b.sock" --input "$work/nodes-result.json"

printf '%s\n' '{"ids":["ingress","worker"]}' |
  "$work/cli" query --socket "$work/b.sock" > "$work/nodes.json"
jq '.data.dependencies | {operation_id:"link-b",kind:"arrow",id:"dispatch",
  start:"ingress",end:"worker",label:"Dispatch",dependencies:.}' "$work/nodes.json" |
  "$work/cli" draw --socket "$work/b.sock"
```

Commit `link-b` on B and read it back on A. A can query the latest `ingress`
record, then submit a `draw` preview of kind `move` with its dependency token,
`"id":"ingress"` and an absolute `x` and `y`. The plan includes the affected
label and straight arrow geometry. Query accepts `ids` and `region` with
`[left, top, right, bottom]`; region matching uses element bounds. The
initial drawing commands cover labeled rectangles and straight arrows with
side midpoint bindings. The CLI rejects unsupported binding, framing and
group configurations before sending a change.

Keep one full replica online during each reconnect. `export` wraps the
drawing in `.data`. Save that field to an `.excalidraw` file before leaving the
last known complete replica. Membership alone does not establish a second
complete copy. Ordinary `leave` can check a ready CLI in the same private
socket directory for a matching full scene and current room connection.
That proof covers native element records, tombstones and image references.
Resource bytes belong to the configured storage or the original local
drawing. An exported file belongs to the session or caller that saved it.
The leave check uses the element replica. Use asset and export commands to
check resource and file availability.
It checks again on each departure and excludes a peer whose departure is
already in progress. Once leave is approved, commands waiting to submit
edits receive `LEAVE_IN_PROGRESS` while the service shuts down. When there is
no fresh evidence of another complete copy, `leave` requires `--allow-last-copy`.
A journal entry is scoped to its local session
directory. After a lost commit reply, run `commit` with the original operation
ID to recover its journaled result. The recovered result reports
`write_frames: 0` and preserves the original count in
`original_write_frames`. Pass it to `readback` for independent evidence.
An outcome reserved before transport completion has `write_pending: true`.
The final count advances after the complete native update is written to the
WebSocket. This count records local transport completion. Independent
readback establishes peer observation. An unreadable record or a journal
I/O error returns the original operation ID for reconciliation.
Use a new operation ID for a different preview. A peer retains a direct update witness across
reconnect when that revision was still current. Readback then checks the
matching native version, nonce and fields in the freshly synchronized scene.
On reconnect, the CLI checks each received initial scene independently with
the updates observed on that connection. A subsequent update can complete
a previously insufficient initial scene. Within the initial-frame buffer
limit, the CLI retains recent candidates and replaces duplicate scene
contents with the latest received frame. An oversized projection stays in
`awaiting_initial` with `LIMIT_EXCEEDED`. A later update can shrink a retained
candidate's projection. Under buffer pressure, candidates within the scene
limit take precedence over oversized candidates. Within each group, the CLI
keeps newer frames first. A projection within the scene limit that still
lacks known revisions or tombstones reports `STALE_INITIAL_SCENE`. When no
candidate qualifies, the warning describes the last candidate evaluated.
An INIT is evaluated on arrival. An UPDATE reevaluates retained candidates
from newest to oldest. Only a compatible projection within the limit enables
writes. Disconnect clears pending frames.
The last complete scene remains available for export. A receipt describes
its original initial scene and arrival time. Update witnesses keep their
own observation times.
An unattributed initial snapshot can show semantic satisfaction and leaves
independent observation uncertain.

### Verify an initial scene through a named local source

An observer with no direct update witness can ask the separate CLI that
served its current initial scene for a read-only handoff proof. Explicitly
choose the source's private local socket. For a commit result saved in
`result.json`, pass the envelope below to the observer.

```sh
jq --arg source "$work/c.sock" '{data:.data,initial_source_socket:$source}' result.json |
  "$work/cli" readback --socket "$work/b.sock"
```

For a managed intent, pass `initial_source_socket` alongside the existing
`operation_id` and `observer_socket` in the `verify` request on the
submitting CLI. The named source checks the exact initial frame, target
connection, full-scene digest and send time against the observer's accepted
frame and read time. The observer also checks the affected native revisions
and fields. Receipts expire after two minutes or when the accepted scene
no longer matches the current complete scene. A sender-served,
unattributed, expired or mismatched scene leaves readback `UNCONFIRMED`.
This proof uses only private local sockets and leaves the native room
messages unchanged.

## Two-CLI self-test and browser rerun

The rerun uses two independent CLI processes and an in-process relay from
the public Go server package pinned in `go.mod`. It builds the tested CLI
with the checkout's commit stamp. The fixture is
`cmd/excalidraw-cli/testdata/native-loop.excalidraw`. The original PNG input
is `internal/agentroom/testdata/test64.png`, SHA-256
`c26e483d464cc792f55a661d5379cd72ef534e9666b0115dd9e5d9277076841d`.

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom -run '^TestNative'
go test -count=1 ./...
```

The A01 scene-only run covers seed transfer, node labels, arrow bindings and
annotation, an absolute node move, original elements and unknown fields, and
reconnect in both directions with one replica online throughout. The PNG
test checks the original fixture digest and confirms image seed initialization
stops with `IMAGE_STORAGE_UNVERIFIED` before any network connection. A01
still needs verified image storage and independent PNG readback across
reconnect. The storage fixture profile cannot be qualified on the in-memory
Go relay alone.

For the A02 browser rerun, configure the build at the pinned upstream
revision to use the Go relay's URL and its normal storage configuration.
Open the private room invite in the browser and wait for the original
elements to render. Move or edit one of the visible nodes, then query its
native ID and bindings on the CLI. Preview and commit a new CLI edit and
capture the changed browser canvas. Record the browser revision, relay
revision, storage configuration, observed versions and nonces, exact CLI
invocations, results and before/after screenshots. With a compatible storage
profile, verify the PNG's full bytes independently from its rendered
visibility. Follow the same procedure for the pinned official relay and
fork after the upstream-browser and Go-relay run.

A02 remains pending. The installed fork checkout used Yarn and Vite 5.0.12.
The pinned upstream build requires pnpm and Vite 5.4.21. The configured Docker
socket was unavailable. Official-relay runtime, existing-fork runtime, remote
storage and independent browser and Skill acceptance remain unverified.

### Recorded results

The scene-only run on `71afa5d` exited 0, and the two-CLI test passed five
consecutive runs. The version invocation exited 0 with
`excalidraw-cli v0.1.0-dev (71afa5d)`.

| Command | Exit | Key output or assertion |
| --- | ---: | --- |
| `draw --socket A` for `nodes-a` | 0 | Four element additions in the preview |
| `draw --socket B` for `link-b` | 0 | Arrow, label and both reverse references in the preview |
| `draw --socket A` for `move-a` | 0 | Node, node label, arrow and arrow label in the preview |
| `commit --socket …` for each preview | 6 | `UNCONFIRMED`, one edit batch per commit |
| `readback --socket …` on each peer | 0 | `OBSERVED` for every expected element |
| `commit --socket A` after B changes the node | 5 | `CONFLICT`, A's write count stays at two |
| `reconnect --socket …` on B and then A | 0 | New connection IDs, fresh initial scenes, same element tokens |
| `leave --socket A` after B leaves | 1 | `LAST_COMPLETE_COPY` |
| `draw --socket alone` on first join of an existing invitation | 1 | `UNSYNCED` |

`go vet ./...` and the race-instrumented CLI and client tests exited 0.
One `go test -race ./...` run exited 1 after the existing
`TestSocketIODisconnect` waited for `broadcast-unfollow`. Repeating the
existing server suite with `go test -race -count=5 ./pkg/server` on
`083f238` reproduced the same timeout. A repeat full product run exited 0.

## Intent previews and conflict handling

Use `intent` when you own a labeled rectangular node and want to reapply
declared fields safely. It returns the same preview and dependency shape as
`draw`, together with logical-to-native identities. Use a stable `drawing_id`
and logical node `id`. Use a new `operation_id` for each explicit submission.
For a new logical node, provide `label`, `x`, `y`, `width`, and `height`.
Once you have independent evidence, later intents can specify only the
fields to change. Existing drawing commands remain available for explicit
native-ID edits. Intent compares and protects the state of its own mapped
nodes and reports a conflict when the mapping is uncertain or tombstoned.

Use the two running sessions from the earlier example.

```sh
"$work/cli" intent --socket "$work/a.sock" <<'JSON'
{"operation_id":"create-queue","drawing_id":"dispatch-flow","nodes":[
  {"id":"queue","label":"Queue","x":40,"y":280,"width":130,"height":64}
]}
JSON
printf '%s\n' '{"operation_id":"create-queue"}' |
  "$work/cli" commit --socket "$work/a.sock" > "$work/queue-result.json"

jq -n --arg socket "$work/b.sock" \
  '{operation_id:"create-queue",observer_socket:$socket}' |
  "$work/cli" verify --socket "$work/a.sock"
```

Review the preview before committing. Exit 6 after the single batch means
independent evidence is still required. `verify` asks the separate CLI on
the supplied private socket to check its live update and independently
observed node fields. Run it once that participant has received the update.
A timeout, partial match, or unavailable peer keeps the operation
`UNCONFIRMED`. A matching initial scene served by the submitting session
can reconcile actual fields and still leave the write unconfirmed.

In a newly created solo room, a local intent commit exits 6 with
`local_applied: true`, `semantic_satisfied: true` and zero write frames.
Continue from its journaled local fields. The independently verified baseline
is only advanced by an observed operation. Repeating satisfied intent with
a new operation ID exits 0 with `NOOP`.

The local journal beside the session socket persists the room, drawing,
stable object mapping, verified field baseline, last explicit declaration
and operation identity. Reuse the same socket path and journal across
restarts. Verification can advance the observed baseline without changing
what was last declared. A label-only preview uses the current node geometry.
If a later request repeats an old position declaration, a human's newer
position is preserved. The result includes the preserved fields and
`semantic_satisfied: false` when they differ from the declaration. A changed
declaration competing with a later change to the same field reports
`CONFLICT` and includes the baseline, current value and requested value.

Coordinates and sizes are absolute. An optional `dx` or `dy` is resolved
against the live position once for the operation ID. The absolute target
persists across restart, and commit rechecks the dependencies from preview.
Position, size and arrow point tolerances are `0.000001` canvas units. The
angle comparison tolerance is `0.000000001` radians. Label text, native
identities and binding references compare exactly. Resizing recomputes the
affected labels and straight arrow endpoints from the final node geometry.
This intent slice covers labeled rectangles and their supported straight
arrow dependencies. Grouped, framed and unsupported bindings require a
separate supported editing path.

### Convergence self-test

```sh
go test -v -count=1 ./cmd/excalidraw-cli -run '^TestNativeIntentConvergence$'
go test -count=1 ./...
```

For an exported source archive, set `EXCALIDRAW_CLI_TEST_COMMIT` to the
recorded revision to stamp the fixture binary. The convergence test runs two
separate CLI processes against the unchanged Go relay. A test-only WebSocket
gate holds two same-object updates until both local preflights have finished.

| Scenario | Product self-test evidence |
| --- | --- |
| A03 and A12, satisfied repeats | 100 fresh operation IDs return `NOOP` (0). Both participants retain the same native element state, versions and nonces. The rounds produce zero model calls and zero edit frames. |
| A04, manual movement and old position replay | The peer moves the node. The tracked label edit changes one element and independent verification captures the new position. Replaying the old coordinates returns `NOOP` with two preserved fields. |
| A05 and A09, stale and concurrent writes | A dependency edit after preview yields exit 5 and zero frames. Disjoint edits are both observed. Same-object writers can each send once before receiving the competing update. The lower nonce wins at equal version, and the losing write remains unconfirmed. |
| A10, native ordering | Unit vectors cover both delete arrival orders, version/nonce ties and editing protection. Visual order and native index validity are checked independently. |
| A11, uncertain delivery | Partial evidence and a matching sender-served initial scene stay `UNCONFIRMED` (6). Reconnect before commit invalidates the old connection and emits zero edit frames. |
| A13, geometry and identity | Absolute move and scale round trips restore the original geometry and bound endpoints. The same logical ID and resolved relative target survive reconnect or daemon restart. Unknown ownership, missing references and tombstones are ineligible. |

The manual edits in this run come from the second CLI. Browser-originated
edits, browser/archive rendering and online PNG storage remain separate
verification work. Selector-in-flight behavior and reuse of an evaluated
candidate require the optional selection slice.

## Seed a room with original image files

For the self-hosted HTTP storage profile, pass the API base used by the
browser, including its prefix. A direct service commonly uses
`http://127.0.0.1:8081/api/v2`. A deployment with a reverse proxy can use a
base such as `https://drawing.example/storage/api/v2`. Use HTTPS or a
numeric loopback HTTP address. The relay URL and the storage API base are
separate CLI inputs. The compatibility targets are the
[HTTP browser implementation](https://github.com/alswl/excalidraw/blob/704168cd6d1759b6393c827e2182dad71a2ac5ac/excalidraw-app/data/httpStorage.ts)
and the
[self-hosted file controller](https://github.com/alswl/excalidraw-storage-backend/blob/2c725040923a7ad8e60480d875792ca36f17ad33/src/files/files.controller.ts).

Start A with a drawing whose live image elements reference the original
embedded PNG or JPEG entries in its `files` map. Start B after A has printed
`OK` and written the private invitation.

```sh
"$work/cli" serve --socket "$work/a.sock" --relay http://127.0.0.1:3002 \
  --storage-url http://127.0.0.1:8081/api/v2 \
  --create --invite-out "$work/invite" --seed original.excalidraw &
# After the invite file is present and A is ready:
"$work/cli" serve --socket "$work/b.sock" --relay http://127.0.0.1:3002 \
  --storage-url http://127.0.0.1:8081/api/v2 --invite "$work/invite" &
```

For each referenced file, the creator validates the raster, checks a fresh
random ID for absence, performs a single encrypted PUT, then cold-reads the
file. The authenticated ID, MIME type and original bytes must match. Only
then does the client join the relay with the image marked saved and the
reference rewritten to the verified storage ID. The drawing file on disk
keeps its original ID and bytes. The existing storage service uses an
unconditional PUT. Fresh IDs and the absence check avoid knowingly replacing
a file. A failed multi-file seed can leave an encrypted upload in storage,
and the CLI stops without publishing any of that seed's references.

After both sessions show `ready`, inspect the image element's `fileId` on B.
Pass that ID to `asset` on each participant. This command requires a live
image reference and performs a fresh authenticated GET. It returns the
native file ID, referencing element IDs, MIME type, byte count and SHA-256
over the original raster. The independent file read and the scene reference
do not establish actual browser visibility.

```sh
printf '%s\n' '{"file_id":"FILE_ID_FROM_INSPECT"}' |
  "$work/cli" asset --socket "$work/b.sock"
"$work/cli" export --socket "$work/a.sock" | jq '.data' > "$work/roundtrip.excalidraw"
```

An initial-scene handoff forwards the existing scene and its image references.
Use `asset` or `export` to check resource availability through the configured
API. Export includes verified file records in `.data.files` and returns
`UNCONFIRMED` when image bytes are unavailable. Check the command's exit code
before treating the export as complete.

### Product rerun for FR-007 and A01

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom \
  -run '^Test(NativeTwoCLIs|NativeImage|StorageReadback)'
```

The stale submission test replays a previously previewed edit after a
different participant moves its dependency. The baseline `632cbfb`
returned exit 5, the conflicting IDs and zero write frames with an empty
message. The updated CLI returns the same conflict and instructs the caller
to reread using `inspect` or `query` before previewing a new operation.

The PNG test uses the same unchanged Go relay and two CLI processes as the
scene-only test. It cold-reads the same live native reference on both
participants before and after staggered reconnect. The original 9,001 bytes
from `internal/agentroom/testdata/test64.png` retain SHA-256
`c26e483d464cc792f55a661d5379cd72ef534e9666b0115dd9e5d9277076841d`.
The export retains byte-for-byte PNG fidelity. Missing, corrupted and
different authenticated storage bytes prevent publication.

By default the test uses a loopback fixture implementing the pinned file
API. Set `EXCALIDRAW_TEST_STORAGE_URL` to the compatible API base for an
authorized disposable storage instance to rerun `TestNativeImageRoom`
against that service. The test writes an encrypted fixture PNG under a fresh
random ID and leaves it in that instance. The product run used the HTTP
fixture. Running the deployed storage service and observing browser canvas
visibility remain separate verification steps.

## Drawing, structure, and file operations

Run `edit` to preview one scoped operation. Review `changes`,
`dependencies` and any `storage_file_ids`, then commit the same
`operation_id`. A separate online CLI can verify the result with
`readback`. The command supports these operation kinds.

| Kind | Input and scope |
| --- | --- |
| `create` | `shape`, `id`, `x`, `y`, and size or path points. Shapes include rectangle, diamond, ellipse, text, line, arrow, freedraw, image and frame. A multi-point line is a polyline. Use `text` for a label or annotation. A straight arrow can take `start` and `end` with both dependency tokens. |
| `move`, `resize`, `rotate` | Target an `id`, `ids`, or a complete `group` with current dependency tokens. Move accepts absolute `x` and `y` or relative `dx` and `dy`. Relative previews keep their resolved patch under the operation ID across a daemon restart. |
| `text`, `style`, `lock`, `unlock` | Target current native IDs. Style fields include stroke and fill colors, stroke width, fill and stroke style, opacity and roughness. Locked elements reject ordinary edits. |
| `group`, `ungroup`, `frame` | Group explicit members under a named group. Ungroup takes the group and its current member tokens. Frame membership uses `frame` and explicit members. An empty frame value detaches the members. Bound labels follow their containers. |
| `order`, `duplicate`, `delete` | Order supports front, back, forward and backward while keeping a bound label with its container. Duplicate returns remapped element and group IDs and preserves copied internal references. Delete tombstones the target and dependent labels and detaches affected links. |

For image creation, supply a `file` record with `mimeType` and `dataURL` as
in an embedded drawing file. The preview identifies the storage ID. Commit
checks the plan, verifies the original bytes through the configured HTTP
store and rechecks scope immediately before sending a native batch.

```sh
printf '%s\n' '{"operation_id":"shape-a","kind":"create","shape":"diamond","id":"input-a","x":40,"y":180,"width":130,"height":64,"text":"Input"}' |
  "$work/cli" edit --socket "$work/a.sock"
printf '%s\n' '{"operation_id":"shape-a"}' |
  "$work/cli" commit --socket "$work/a.sock"
```

Use `query` with `ids`, `region`, `types`, `group_id`, or `frame_id`.
A frame filter selects direct members. Avoid overlapping edits by checking
the target and its related elements before committing. At commit the CLI
also checks the reverse relationships, so new frame members, bindings and
group members can invalidate an older plan. Native races remain possible
after preflight and require peer readback.

Concurrent creates can propose the same layer index. The CLI orders ties
by element ID and fills the colliding range between the neighboring native
indices. This updates the local ordered view without submitting a repair
batch or changing native versions. Edit dependencies use the ordered view.

To reverse an operation submitted by the same local session, use `undo`
with a new `operation_id` and the recorded `original_operation_id`. This
previews the inverse from the local journal. Commit checks the post-edit
element versions, nonces and relevant scope again. An unrelated append can
change a projected index without invalidating an undo of the same native
revision. An undo with an explicit layer-order dependency still checks
that order. When the inverse is stale, reread the reported IDs.
Effects list removed fields in `removed_fields`. Readback requires those
keys to be absent. A key with an explicit JSON `null` remains present. Records written before inverse recording
became available have no undo data.

### Reproduce layer order, duplication and replacement refusal

Start a fresh disposable pair using the seed and sockets in [Work with
another participant](#work-with-another-participant). Use the
[JSON requests](../cmd/excalidraw-cli/testdata/native-public-examples.json)
from the checkout root. Fetch a fresh token for each target. The duplicate
request uses `id` as a seed for the new ID and `ids` for the source elements.

```sh
examples=cmd/excalidraw-cli/testdata/native-public-examples.json

preview_example() {
  jq -n --arg id "$2" '{ids:[$id]}' |
    "$work/cli" query --socket "$work/a.sock" > "$work/example-target.json" &&
  jq --arg example "$1" --slurpfile target "$work/example-target.json" \
    '.[$example] + {dependencies:$target[0].data.dependencies}' "$examples" |
    "$work/cli" edit --socket "$work/a.sock"
}

preview_example order original-text > "$work/order-plan.json"
cat "$work/order-plan.json"
# After reviewing the plan, expect exit 6 and one write frame.
rc=0
jq '{operation_id:.data.operation_id}' "$work/order-plan.json" |
  "$work/cli" commit --socket "$work/a.sock" > "$work/order-result.json" || rc=$?
test "$rc" -eq 6 && jq -e '.code == "UNCONFIRMED" and .data.write_frames == 1' "$work/order-result.json"
"$work/cli" readback --socket "$work/b.sock" --input "$work/order-result.json"
"$work/cli" inspect --socket "$work/b.sock" | jq '[.data.snapshot.elements[].id]'
# Expected back-to-front order: ["original-shape", "original-text"]

preview_example duplicate original-shape > "$work/duplicate-plan.json"
cat "$work/duplicate-plan.json"
# After reviewing the plan, expect exit 6 and one write frame.
rc=0
jq '{operation_id:.data.operation_id}' "$work/duplicate-plan.json" |
  "$work/cli" commit --socket "$work/a.sock" > "$work/duplicate-result.json" || rc=$?
test "$rc" -eq 6 && jq -e '.code == "UNCONFIRMED" and .data.write_frames == 1' "$work/duplicate-result.json"
"$work/cli" readback --socket "$work/b.sock" --input "$work/duplicate-result.json"
jq '{ids:[.data.remapped.elements["original-shape"]]}' "$work/duplicate-plan.json" |
  "$work/cli" query --socket "$work/b.sock" |
  jq '.data.snapshot.elements[] | {id,type,x,y,extension}'
# Expected: a new ellipse at (224, 36) with the original extension.
```

Both successful previews exit 0. Peer readback exits 0 with `OBSERVED`
once the peer sees the update. For the same live room, the following
negative example attempts the unsupported whole-scene `replace` operation.
The target and token are valid so the refusal comes from the operation kind.

```sh
rc=0
preview_example replace original-text > "$work/replace-result.json" || rc=$?
test "$rc" -eq 1 && jq -e '.code == "UNKNOWN_DRAWING_OPERATION"' "$work/replace-result.json"

rc=0
jq '.replace | {operation_id}' "$examples" |
  "$work/cli" commit --socket "$work/a.sock" > "$work/replace-commit.json" || rc=$?
test "$rc" -eq 1 && jq -e '.code == "PREVIEW_REQUIRED"' "$work/replace-commit.json"
```

The [product test](#a14a16-product-rerun) also checks that both replicas
retain every dependency token and their write-frame counters.

### Import, export and stored snapshots

`import` previews a merge into the current live room. Supply a native
drawing under `drawing` and an `operation_id`. The preview lists remapped
element, frame, group and file identities. The imported file IDs use a new
namespace so that storage writes cannot overwrite the source files.
Existing-room whole-scene replacement is unavailable. To start from a
whole drawing, create a separate room with `serve --create --seed`. To
preview a drawing replacement intended for a new file, use `export` with
`--preview` and a new output path.

```sh
jq -n --slurpfile drawing source.excalidraw \
  '{operation_id:"merge-a",drawing:$drawing[0]}' |
  "$work/cli" import --socket "$work/a.sock"
"$work/cli" export --socket "$work/a.sock" --format excalidraw --output "$work/room.excalidraw"
"$work/cli" export --input "$work/room.excalidraw" --format png --output "$work/room.png" --preview
"$work/cli" export --input "$work/room.excalidraw" --format png --output "$work/room.png"
"$work/cli" export --input "$work/room.excalidraw" --format svg --output "$work/room.svg"
```

Commit the reviewed import before exporting the merged room. The export
commands require a new output file and preserve an existing destination.
Local export reads embedded file bytes directly. Room export requires a
complete scene from a local seed or live synchronization. A retained
complete scene stays exportable during reconnect. A join without a complete
scene returns `UNSYNCED`. Room export cold-reads the resources referenced by
that snapshot. If a resource is unavailable, `UNCONFIRMED` includes scene
metadata and references in `.data`, and the command leaves the output path
absent. An image import also requires compatible storage before submission. An
initial-scene handoff sends existing references without cold-reading them
again. The receiver can inspect the scene and check resource availability
with `asset` or `export`. PNG and
SVG use the bounded CLI renderer. It reports approximations for typography,
rough strokes, frame clipping and related presentation details. Original
embedded bytes are kept in the native drawing and SVG data resource.
PNG and SVG render the visible region of a valid native image crop.
Room export on the session that opened the seed also keeps the seed's
`viewBackgroundColor` in all three formats. Native scene messages carry
elements and file references. Background settings remain local to the session.

`storage-snapshot --storage-url API --invite FILE` explicitly reads the
self-hosted API's encrypted stored scene. Its result is labeled
`storage_snapshot` and `online_write_ready: false`. It is useful for inspection
and cannot satisfy live-room write preflight or peer readback.

### A14–A16 product rerun

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom \
  -run '^Test(Native(DrawingMatrix|StructureAndUndoMatrix|PublicDrawingExamples|FrameMembershipPreflight|RelativeEditSurvivesRestart|FileMatrix|ImportRequiresCompatibleStorage)|StoredScene)'
```

| Row | Product evidence |
| --- | --- |
| A14 | Ten primitive cases, including a multi-point line, bound labels, a straight bound arrow, an original PNG and a frame. Each commit sent one batch with exit 6. Independent readback and ID queries exited 0. Region queries and original unrelated elements were checked. |
| A15 | Move, resize, rotate, style, layer order, lock and unlock, group and ungroup, frame membership, duplicate, delete and undo. A new frame member arriving after preview produced exit 5 and zero writes. Deletion and its bound label were restored by the owner's undo. Changed dependencies, another participant's undo and existing-room replacement were rejected. |
| A16 | An import collided with original element, group, frame and file IDs. The imported reference graph was remapped and the original element tokens were preserved. PNG cold read matched the original fixture digest. Raster and vector export ran from the room and the exported local drawing. Unavailable online storage blocked image import while embedded-source local export succeeded. |

The product run uses the loopback HTTP file API fixture unless a disposable
self-hosted storage URL is supplied. Browser canvas visibility, rendering
parity and independent acceptance remain separate checks.

### Reproduce native crop export and elbow endpoint movement

```sh
go test -v -count=1 ./cmd/excalidraw-cli \
  -run '^TestNative(CroppedImageExport|ElbowReroute)$'
```

The [parent fixture run](https://github.com/alswl/excalidraw-room-go/blob/79d53a3/docs/agent-cli-core.md#reproduce-cropped-image-and-elbowed-arrow-limits)
records exit 1 for cropped PNG and SVG rendering and for movement of an
elbow's bound node. The current tests use two CLI processes, a disposable
room and a loopback file store. The peer cold-reads the original PNG,
checks its digest and reference, and exports the native file with the
original crop metadata and embedded bytes. PNG and SVG export exit 0.
Online and local outputs match. The PNG test checks sampled source pixels
and the SVG test checks the crop viewport and original image resource.

Moving a bound node of a supported orthogonal elbow preserves its two
binding records and reverse references. The rerun moves each endpoint,
verifies the expected path and label coordinates through a second CLI, and
checks that an existing fixed run stays at the same world coordinates.
Moving an endpoint past the safe routing bounds is refused. A changed
endpoint or label dependency causes commit to exit 5 with affected IDs,
a reread instruction and zero new write frames. The test covers bound node
translation. Direct elbow transforms and specialized endpoint geometries
still require a supported route. Browser parity and real provider checks
remain separate.

Resizing an unbound elbow scales its fixed segments with the matching
path runs and preserves any extra segment fields. Explicit `labelPosition`
values use fractional distance along the elbow path. Labels without this
field use the native central vertex or segment midpoint. Direct transforms
of bound elbows still require a supported route.

### Reproduce the index, intent and scene handoff fixes

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom -run '^TestNativeP1'
```

Two CLI processes submit creates against the same tail and converge on
distinct indices while preserving both elements and the seed layers. The
solo intent fixture continues with zero write frames and rejects the
submitting session's initial scene as independent evidence. The reconnect
fixture retains the peer's actual update witness and rejects superseded
state and self-verification. The storage fixture fails file reads after
seed verification. The receiver accepts the initial scene during the
outage, and export reports unavailable bytes. A separate delayed join
keeps the sender's last-copy guard active until there is evidence that
the other participant holds the complete scene.

### Reproduce local handoff and operation recovery

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom \
  -run '^TestNative(LocalInitialProof|LocalInitialIntent|InitialReceiptChecks|LostCommitReply|CommitReplyUnavailable|ReusedOperationID|IntentSemanticReadback)$'
```

The handoff tests verify a write through a separate local source, including
an intent originally applied with zero write frames. They reject sender
echo, outdated receipts and changes to the full scene after handoff.
The commit tests discard the local reply and recover the original result
without adding a write frame. A different preview using a consumed ID is
rejected. An observed label change can report `semantic_satisfied: false`
when the same intent requested a position that the CLI preserved.

### Reproduce concurrent leave and stale reconnect guards

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom \
  -run '^TestNative(LeavePendingDisconnect|ReconnectRetainsTombstoneAfterDelayedDeparture|ReconnectRejectsIncompleteInitial|PendingInitialKeepsCandidateUnderOversizedPressure|PendingInitialRecoversAfterOversizedProjection|P1UnprovenPeerLeave)$'
```

The leave fixture keeps the first departing socket connected after its
successful reply. The second leave exits 1 with `LAST_COMPLETE_COPY`
despite the earlier full-scene UPDATE. The reconnect fixture delays a
synthetic delete until the connection drops. Rejoining through the stale
peer preserves the deleted element and rejects an edit with `UNSYNCED`.
Scene vectors cover older revisions, losing nonces and missing tombstones.
Readiness uses the initial scene and the already buffered updates from the
same connection.

### Reproduce departure follow-up fixes

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom \
  -run '^TestNative(UnreadableReceiptKeepsOperationID|ElbowTranslateAndRotation|SeedFIFOAndSubcommandHelp|CommitCountsOnlyQueuedUpdate)$'
```

The tests close a connection before queuing its update, recover an
unreadable journal record's ID, and move an elbow with equally translated
endpoints while preserving its fixed runs. A single selected elbow accepts
its current angle as `NOOP`. A request for a different angle returns
`INVALID_TARGET` during preview. SIGINT interrupts a seed FIFO before room
creation. Subcommand help shows usage and the flags that apply to that
command.

In a multi-selection rotation, the CLI includes an unbound elbow in the
selection bounds and preserves its valid orthogonal route, free endpoints
and fixed segments. Other selected shapes rotate around the selection
center. The pinned browser's rotation supplies the elbow's existing free
endpoints to its router and applies no element angle to the elbow. The CLI
fixture checks the stationary endpoint and angle behavior and independent
readback of the rotated shape.

### Reproduce drawing and CLI review fixes

```sh
go test -v -count=1 ./cmd/excalidraw-cli -run '^TestNative(Review|ElbowReroute)'
```

The fixtures verify fixed elbow segments and fractional label placement,
reuse after a peer style edit, and reselection after an obstacle blocks the
saved position. They also verify seeded backgrounds in live exports, plain
leave after a complete local takeover, and the last-copy guard before
takeover and after the original owner leaves. Ctrl-C and SIGTERM interrupt
command, export and invitation input while the producing stream remains
open. Flags that do not apply to the invoked command exit 2.

## Optional arrow-label selection

`layout` previews a label on an existing straight native arrow. Provide
the arrow ID and its current dependency token, a stable drawing ID, the
label text and an operation ID. The CLI checks candidate positions against
element bounds, overlaps and native bindings. If the arrow already has
the requested label, a repeated unadjusted intent needs no edit.
Use `adjust_label_id` and the label's dependency token only when the
user explicitly authorizes editing that existing label.

```sh
"$work/cli" layout --socket "$work/a.sock" --input layout-request.json
```

The input is a JSON object with `operation_id`, `drawing_id`, `arrow_id`,
`label`, and a `dependencies` map from native IDs to observed tokens.
An optional `bounds` array supplies `[left, top, right, bottom]` in scene
coordinates. The default `fast` selector uses deterministic local placement
when the session has no authorized provider. A sole legal candidate is
selected locally. An empty set returns `NO_LEGAL_CANDIDATES` with reasons.
A previously selected
position can be reused for the same intent while it remains legal in a
fresh local preview. Pure style changes can reuse a position without
starting a selector. Commit still uses the new preview's exact dependency
tokens. A stable satisfied intent returns `NOOP` when committed. A reused
position, sole candidate or satisfied intent needs zero provider requests.

### Fast layout with an authorized provider

At session startup, `serve --fast-provider openai` or
`serve --fast-provider typesafe` authorizes one provider for geometry
summaries in fast layout. When multiple legal positions remain, layout
makes one bounded attempt and uses local placement if it fails. The
default budget is 800 ms. Fast mode never escalates to a host or a
higher-reasoning model. Use `layout --selector local` for an individual
local-only layout, or omit `--fast-provider` when starting a local-only
session.

Use `layout --decision openai` or `layout --decision typesafe` to authorize
a provider for a single operation. This explicit provider takes precedence
over the session's fast provider. The session reads `OPENAI_API_KEY` only
for OpenAI and `TYPESAFE_API_KEY` only for TypeSafe. A credential by itself
does not authorize disclosure.

```sh
"$work/cli" layout --socket "$work/a.sock" --input layout-request.json
"$work/cli" layout --socket "$work/a.sock" --selector local --input local-layout-request.json
"$work/cli" layout --socket "$work/a.sock" --decision typesafe --input jev-layout-request.json
```

TypeSafe uses the Jev `jev-latest` model and a single System One Choice
question about the offered positions. Jev receives geometry summaries
only. Each example uses a distinct operation ID in its input file.
[TypeSafe System One API](https://docs.typesafe.ai/api/system-one)

### Current Codex or Claude host

For an explicitly available current host, use `--selector agent --host`.
If the response state is `awaiting_host`, the current host can inspect the
sanitized candidate IDs, relative differences and constraints. Return one
listed ID with the same challenge ID, or omit the candidate ID to
abstain. The host exchange is local CLI input and output. No subprocess
or model service is started for it.

```sh
"$work/cli" layout --socket "$work/a.sock" --selector agent --host --input layout-request.json
printf '%s\n' '{"challenge_id":"ID_FROM_OFFER","candidate_id":"c2"}' |
  "$work/cli" choose --socket "$work/a.sock"
```

Read the resulting local preview before explicitly submitting its
operation ID through `commit`. In an unattended shell, omit `--host`
and the CLI uses local placement. An expired or invalid host answer
cannot select a placement, and repeated challenge answers are rejected.
If the session receives no answer, asking for the same preview after the
deadline resolves the local fallback. A commit request at that point
returns the fallback preview for review before it can send an edit.

### Explicit OpenAI Decisions and host fallback

`--decision openai` authorizes the sanitized geometry summary for this
operation. Add `--decision-preview` only with authorization for local
sanitized candidate preview images. The API request uses
`gpt-6-luna` and a single choice question. The default fallback is local.
For the existing explicit workflow, allow the current host to evaluate the authorized summary after a
Decision failure, add `--fallback-agent --host`. The host fallback
receives the summary even when the provider was also authorized to
receive previews. [OpenAI Decisions request and answer formats](https://developers.openai.com/api/docs/guides/decisions#select-from-fixed-options).

```sh
"$work/cli" layout --socket "$work/a.sock" --input synthetic-layout.json \
  --decision openai --fallback-agent --host --budget-ms 2500 \
  --decision-ms 800 --agent-ms 1300
```

The 800 ms Decision cap applies by default. `--budget-ms` limits total
selector waiting, while `--decision-ms` and `--agent-ms` cap individual
attempts. The host receives only the remaining time within the overall
deadline. Each authorized selector can be attempted once. Missing
credentials, refusal, abstention, throttling, invalid IDs and timeouts
follow the configured fallback. Expired answers are discarded. The
provider adapter reads its key only when an authorized attempt is needed.
The journal stores operation
identities and selector results without storing credentials.

Only temporary choice IDs, relative displacement, label dimensions,
the local arrow vector and a fixed text placeholder are disclosed for
this annotation task. Authorized previews are schematic PNGs made from
those same fields. Original text, images, room links and keys, native
IDs, scene JSON and local paths remain local. Geometry can still reveal
structure. Obtain separate authorization for any existing real drawing.
The fixed product self-tests use synthetic inputs and a loopback HTTP
fixture, with no production credential access.

### Revalidation and self-test

Selection grants no write authority. The CLI rechecks binding
dependencies and occupied candidate regions after an answer and again
before commit. A changed dependency can return `CONFLICT` with zero
write frames even if a model returned a valid ID. Native write results
still require separate readback.

```sh
go test -v -count=1 ./cmd/excalidraw-cli ./internal/agentroom \
  -run '^Test(NativeLayoutCLI|NativeDecisionFallbackFixture|DecisionFixture|JevFixture|Selector|SoleAndEmpty)'
```

The selection trace records the chosen ID, attempt mode, fallback reason,
elapsed time, model-call count, and any usage fields returned by the
provider. The fixture tests cover local, authorized summary, authorized
preview, throttling, late and invalid answers, absent credentials,
abstention, empty and sole candidates, and stale dependencies. Real
provider latency, billed cost, blind preference and rework require the
separately authorized synthetic benchmark.
