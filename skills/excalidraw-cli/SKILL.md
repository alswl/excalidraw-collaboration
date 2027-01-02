---
name: excalidraw-cli
description: Collaborate in a native Excalidraw room with separate CLI sessions. Use for inspecting scenes, previewing labeled nodes and bound arrows, moving nodes, and verifying edits through a peer.
---

# Excalidraw collaborative drawing

Install `excalidraw-cli` using the [repository instructions](../../README.md#collaborative-drawing-cli).
Use the relay URL from your Excalidraw deployment.

Use `--json` whenever a room result will be parsed, saved, or shared for
readback. The CLI defaults to readable output on a terminal and to JSON
when stdout is redirected or piped. Keep stdout separate from stderr and
preserve the command's exit status. Commands that accept JSON input read
stdin by default (`--input -`) or take a file with `--input FILE`.

Work in fast mode by default. Start sessions without `--fast-provider` and
run `layout` without provider, preview-sharing, or host-selection flags.
Use `layout --selector local` when the user asks to explicitly pin local
placement. Keep drawings, labels, geometry summaries, previews, native IDs,
local paths, invitations, and credentials out of selector services.
Use only an authorized room relay for collaboration. For evaluation, use
synthetic rooms on loopback and simulate Jev through the upstream fixtures.

Keep one private local session per participant and use a different socket for
each agent. Share the invite through a restricted file or stdin. Pass the relay
URL separately. Keep invite contents out of prompts, command arguments, logs
and readback evidence.

Agree on responsibility by object ID. For a flow diagram, one agent can own the
nodes and labels while another owns the connecting arrows. Coordinate the
handoff before changing an object, its binding, or its label. Connecting an
arrow changes the reverse references on both endpoints, so include those
changes when agreeing on the edit.
Run independent edits in parallel only when their objects, references and
ordering dependencies are disjoint. Use small batches and a separate
operation ID for each batch.

1. Start `excalidraw-cli serve` once per participant. Use `--create --invite-out FILE`
   for a new random room and add `--seed FILE` if you have an eligible drawing.
   For an existing room use `--invite FILE` or `--invite -`. Use a socket in a
   mode-0700 directory. Keep the process running between commands.
2. Check `status --socket PATH` for `ready`. For an existing room, require
   `scene_init` after join or reconnect. Use `members` to check connections.
   Connection IDs change on reconnect. Use `watch --after REVISION` to wait
   for a scene or connection change and inspect the new state.
3. Run `inspect` or `query` and keep the dependency tokens for the IDs you
   plan to edit. Preview with `draw` for simple nodes and arrows, `edit` for
   scoped native edits, `intent` for managed nodes, or the dedicated
   `layout`, `import`, and `undo` commands. Use a new operation ID.
   Review all changed elements and references. Ask the user before overwriting
   another participant's changes. See the [command examples](../../docs/agent-cli-core.md).
4. Commit each reviewed batch within the user's authorized scope. Pass
   `{"operation_id":"..."}` to `commit --json` and read back through a live peer.
   Exit 6 with `UNCONFIRMED` means
   the outcome requires separate readback. Share the result JSON with another
   participant so they can pass it to `readback --json --input FILE` through their
   own live connection.
   If the commit reply was lost, recover the original ID with `commit`.
   Keep the original frame count separate from the recovery's zero new frames.
   Record the affected IDs, per-item evidence and time of observation.
   Report the outcome, affected IDs and any verification gap. Include full
   JSON only when requested or needed to recover an uncertain operation.
5. After exit 5 (`CONFLICT`) or an uncertain or partial result, reread the
   affected objects and compare each intended field. Reconnect when the live
   connection is unavailable and keep another complete replica online while
   you reconnect. Preserve the original operation ID in your report. Create
   a new preview only after you determine what still needs to change.
6. Export before the last known complete replica leaves. A single agent in a
   newly created room can draw and export while independent evidence is
   pending. A room join needs a complete scene for export. When resource
   bytes are unavailable, an export returns `UNCONFIRMED` with scene metadata.
   Keep the original drawing and PNG locally and report the gap.
   Use ordinary `leave` when a verified complete element replica remains
   online. That proof covers image references. Verify resource bytes with
   `asset` and confirm the output file separately with `export`.

`NOOP` means the submitted plan requires zero edits. `OBSERVED` means a
separate online participant saw the expected version, nonce and fields at the
reported time. A matching scene copied from the sender on reconnect can help
reconcile intent. Keep delivery marked uncertain if there is no attributable
peer update. An observed operation can still be changed later under native
collaboration rules.

For a managed labeled node, use `intent` with a stable drawing ID and logical
node ID. Declare only the fields the user wants to change. After a sent
intent, run `verify` on the submitting socket with the operation ID and
the peer's private live socket as `observer_socket`. Use the operation as a
verified baseline after the peer observes it. If an old position
declaration returns `NOOP` with preserved fields, report the retained human
position. Keep the same operation ID when checking an uncertain result.
An observed write can still leave `semantic_satisfied: false` when the room
preserves a field that differs from the intent.

When the observer received its initial scene from a known separate local CLI,
explicitly name that source with `initial_source_socket` to request read-only
handoff evidence. Follow the [upstream handoff example](https://github.com/alswl/excalidraw-room-go/blob/3c367fddb9b2cf061e947c361ac77282f51910c8/docs/agent-cli-core.md#verify-an-initial-scene-through-a-named-local-source).

When seeding a new room with embedded images, configure both participants
with the existing self-hosted HTTP storage API via `--storage-url`. Keep
the original drawing file. Initial-scene handoff forwards existing image
references. After `ready`, query the live image reference and
run `asset` on the other participant with `{"file_id":"..."}`. Compare the reported
SHA-256 with the original image bytes. Record the scene reference, storage
readback and any browser visibility check as separate evidence.

For compound drawing, use `edit` and supply the affected native IDs and
tokens. Query relevant groups or frames before preview. Review derived
geometry, references and layer changes in the preview before committing.
See the [upstream layer order and duplicate examples](https://github.com/alswl/excalidraw-room-go/blob/3c367fddb9b2cf061e947c361ac77282f51910c8/docs/agent-cli-core.md#reproduce-layer-order-duplication-and-replacement-refusal).
Use `undo` only for an operation in your local journal. If a dependency
changed, reread the affected elements and ask the user before proposing
another edit.

Use `import` to preview a merge and review the remapped IDs. An existing
room rejects whole-scene replacement. Use `serve --create --seed FILE` for
a separate room or `export --preview` with a new output path for a new
file. Use `storage-snapshot --storage-url API --invite FILE` to inspect the
stored scene over HTTP. Check live room preflight and peer readback through
live sessions.

## Hand off a Library component

When a suitable authorized Library item is available, have the browser
participant insert it into the shared scene using the Library panel. A
`.excalidrawlib` file is a reusable item collection. An `.excalidraw` file
is a drawing scene with elements and any associated files. Keep the
original scene file. Load the collection through the browser's Library
panel and use the CLI on the placed scene elements. If no suitable
authorized item is available, use default native shapes in the agreed scope.

Wait for the live placement, then use `inspect --json` and `query --json`
with the live IDs or `group_id`. Record the element types, group membership,
`containerId`, existing `boundElements` and connector bindings. Match
visible labels and the user's intended meaning to a specific live element ID
for each endpoint. Use fresh dependency tokens. IDs in the Library item can
change when inserted. Ask about ambiguity before choosing an anchor.

Agree on the arrow, annotation, and reverse-reference changes at the
endpoints. Use `draw` for supported ungrouped nodes or preview an `edit` for
a supported grouped endpoint. If the CLI rejects the geometry, keep the
component intact and coordinate a browser-side edit or an approved native
anchor. Review the preview before committing. Use a separate ready
participant for `readback --json` and query the arrow, label and endpoints.
Compare the live before and after records for existing shapes, groups,
bindings, and unaffected elements. Allow only the agreed changes and their
revision fields. Export to a new path, check that the original file is
unchanged, and verify referenced image bytes separately when present.

See the [Library handoff exercise](evals/library-handoff.md) for a
repeatable synthetic check and the evidence to capture from a browser run.

## Select an annotation position

Use `layout` for an existing straight arrow. An already satisfied intent,
a reusable legal position, and a single legal candidate are resolved locally.
When multiple legal candidates remain, fast mode uses local placement in a
session without a configured provider. Stop when no legal position exists.
Review the selected preview before committing. If the scene changes, reread
the dependencies and generate a fresh preview with a new operation ID.
