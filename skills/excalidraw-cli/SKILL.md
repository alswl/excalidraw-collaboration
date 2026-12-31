---
name: excalidraw-cli
description: Collaborate in a native Excalidraw room with separate CLI sessions. Use for inspecting scenes, previewing labeled nodes and bound arrows, moving nodes, and verifying edits through a peer.
---

# Excalidraw collaborative drawing

Install `excalidraw-cli` using the [repository instructions](../../README.md#collaborative-drawing-cli).
Use the relay URL from your Excalidraw deployment.

Work in fast mode by default. If the host exposes model or reasoning
settings, Flash or low reasoning is suitable for routine drawing. Leave that
choice to the host or user. Use `layout --selector local` to keep layout
selection local.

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
   `{"operation_id":"..."}` to `commit` and read back through a live peer.
   Exit 6 with `UNCONFIRMED` means
   the outcome requires separate readback. Share the result JSON with another
   participant so they can pass it to `readback --input FILE` through their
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
handoff evidence. Follow the [local handoff example](../../docs/agent-cli-core.md#verify-an-initial-scene-through-a-named-local-source).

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
See the [layer order and duplicate examples](../../docs/agent-cli-core.md#reproduce-layer-order-duplication-and-replacement-refusal).
Use `undo` only for an operation in your local journal. If a dependency
changed, reread the affected elements and ask the user before proposing
another edit.

Use `import` to preview a merge and review the remapped IDs. An existing
room rejects whole-scene replacement. Use `serve --create --seed FILE` for
a separate room or `export --preview` with a new output path for a new
file. Use `storage-snapshot --storage-url API --invite FILE` to inspect the
stored scene over HTTP. Check live room preflight and peer readback through
live sessions.

## Select an annotation position

Use `layout` for an existing straight arrow and review the selected preview.
An already satisfied intent, a reusable legal position and a single legal
candidate are resolved locally. With multiple legal candidates, fast mode
uses one authorized provider call within budget and falls back directly to
local placement on failure.

Pass `serve --fast-provider openai` or `serve --fast-provider typesafe` only
with session-wide authorization for geometry summaries. For one operation,
use an authorized `layout --decision openai` or `--decision typesafe`.
A key alone grants no disclosure permission. OpenAI's
`--decision-preview` requires separate image authorization. Keep raw
drawings, native IDs, room links, credentials and local paths out of
selector exchanges.

For an authorized host choice, use `--selector agent --host`. If the CLI
returns `awaiting_host`, use only the sanitized offer and answer with one
listed ID or abstain through `choose`. Check the resulting preview before
committing. Keep higher reasoning and further provider calls opt-in.
