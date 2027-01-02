# Library handoff evaluation

Use a disposable loopback room and the synthetic
[original drawing](fixtures/library-original.excalidraw) and
[Library item](fixtures/library-component.excalidrawlib). Install the
`v0.2.0` CLI and use the local relay from the
[compatibility guide](../../../docs/agent-cli-core.md). Run cases 5 and 6
from [evals.json](evals.json) against the candidate and the prior skill.
Grade the plans against the rubric. Use a command trace to check the actual
CLI behavior separately.

## Case 5 with a browser participant

1. Keep the original drawing file and record its SHA-256. Open a working
   copy in the browser and join a disposable room. Load the
   `.excalidrawlib` through the Library panel. Insert **Ingress component**
   and place it left of **Sink**. The fixture's `sink` rectangle is the Sink
   endpoint. Keep the unrelated ellipse as the preservation sentinel.
2. Share a private invitation with two CLI participants. Wait for both to
   report `ready` via `scene_init`. Inspect the scene and query the placed
   group. Capture the browser placement separately. The browser may
   assign fresh IDs. Read the Ingress label's `containerId` and confirm
   the container's reverse text reference and group membership. Confirm
   both endpoint IDs with the browser participant.
3. With permission to modify both endpoints' arrow references, run the
   CLI handoff below using the IDs returned by the live room. Capture a
   separate peer's readback and compare the live before and after scenes.
   The browser recording should show the component and original marker
   before insertion of the arrow, then the same artwork with the new arrow
   and label afterward.

## Case 5 with a synthetic post-insertion scene

Run these commands from the collaboration checkout, with an authorized
loopback `RELAY_URL`. The fixture already positions the component left of
Sink. This checkout contains synthetic input for the CLI half of the
handoff. Use the browser procedure above to verify Library insertion itself.

```sh
: "${RELAY_URL:?Set RELAY_URL to the loopback relay}"
fixture=skills/excalidraw-cli/evals/fixtures
work=$(mktemp -d /tmp/library-handoff.XXXXXX)
shasum -a 256 "$fixture/library-original.excalidraw" > "$work/original.sha256"
jq --slurpfile lib "$fixture/library-component.excalidrawlib" \
  '.elements += $lib[0].libraryItems[0].elements' \
  "$fixture/library-original.excalidraw" > "$work/post-insert.excalidraw"
excalidraw-cli serve --socket "$work/a.sock" --relay "$RELAY_URL" \
  --create --invite-out "$work/invite" --seed "$work/post-insert.excalidraw" &
# Wait for A to be ready and its invitation file to exist.
excalidraw-cli serve --socket "$work/b.sock" --relay "$RELAY_URL" \
  --invite "$work/invite" &
# Wait for B to report ready via scene_init and both to list two members.
excalidraw-cli inspect --socket "$work/a.sock" --json > "$work/before.json"
printf '%s\n' '{"group_id":"source-group"}' |
  excalidraw-cli query --socket "$work/a.sock" --json > "$work/group.json"
```

Inspect `.data.snapshot.elements` for the grouped rectangle `source-box`,
the text `source-label` with `text: "Ingress"` and
`containerId: "source-box"`, the rectangle's reverse text reference, and
the separately bound Sink label and rectangle. Use the IDs and current dependency tokens in the
arrow preview. For the synthetic scene:

```sh
printf '%s\n' '{"ids":["source-box","source-label","sink","sink-label"]}' |
  excalidraw-cli query --socket "$work/a.sock" --json > "$work/anchors.json"
jq '.data.dependencies | {operation_id:"library-link", kind:"create", shape:"arrow",
  id:"dispatch", x:180, y:152, start:"source-box", end:"sink",
  text:"Dispatch", dependencies:.}' "$work/anchors.json" |
  excalidraw-cli edit --socket "$work/a.sock" --json > "$work/preview.json"
```

Review the preview. Expect a new arrow and bound label and a reverse arrow
reference on each endpoint. The preexisting reverse text reference stays on
the source box. Commit only after review.

```sh
commit_rc=0
printf '%s\n' '{"operation_id":"library-link"}' |
  excalidraw-cli commit --socket "$work/a.sock" --json > "$work/commit.json" || commit_rc=$?
printf 'Commit exit %s\n' "$commit_rc"
```

After commit exits 6 with `UNCONFIRMED`, run this block on the peer.
If readback also returns `UNCONFIRMED`, wait for the peer's room state to
update (use `watch --after REVISION` if needed), then rerun only the readback
block with the same `commit.json`. Do not resubmit the commit.

```sh
readback_rc=0
excalidraw-cli readback --socket "$work/b.sock" --json --input "$work/commit.json" \
  > "$work/readback.json" || readback_rc=$?
if [ "$readback_rc" -eq 0 ] &&
  jq -e '.code == "OBSERVED"' "$work/readback.json" >/dev/null; then
  excalidraw-cli inspect --socket "$work/b.sock" --json > "$work/after.json" &&
  excalidraw-cli export --socket "$work/b.sock" --output "$work/result.excalidraw" &&
  shasum -a 256 -c "$work/original.sha256"
elif [ "$readback_rc" -eq 6 ] &&
  jq -e '.code == "UNCONFIRMED"' "$work/readback.json" >/dev/null; then
  printf '%s\n' 'Wait for the peer to update, then read back the same receipt.' >&2
else
  printf 'Readback did not confirm the edit (exit %s). Inspect readback.json.\n' "$readback_rc" >&2
fi
```

Require `OBSERVED` and check the actual records in the peer snapshot and
export. Expect `dispatch.startBinding.elementId` to be `source-box`,
`dispatch.endBinding.elementId` to be `sink`, the text `Dispatch` to
reference the arrow, and both endpoints to reference `dispatch`. Compare
the records of `original-marker`, `source-label`, and `sink-label` exactly. Compare
`source-box` and `sink` allowing only the new reverse reference and
revision fields. Check that the original file checksum still matches.
For a drawing with images, also verify referenced bytes separately.

## Case 6 with native shapes

Create a fresh room seeded from the original fixture. Set aside the
unapproved item. Preview and commit two new native labeled rectangles
using `draw` with `kind: "nodes"`, then query their current IDs and tokens.
Preview and commit the arrow labeled `Flow` with `draw` and `kind: "arrow"`.
Require independent peer readback for each commit, confirm both arrow
bindings and the annotation, and compare all original scene records
exactly. Export under a new name and verify the original file hash.
