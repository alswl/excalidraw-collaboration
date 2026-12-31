# CLI compatibility and examples

Use the [README installation steps](../README.md#collaborative-drawing-cli)
to build the pinned preview from [excalidraw-room-go #4](https://github.com/alswl/excalidraw-room-go/pull/4).
Check that PR and the upstream release notes for release status before
choosing an installation revision. The pinned preview can be built directly
from its public source commit while the PR is open.

| Component | Profile used for the Skill checks |
| --- | --- |
| CLI | [4765d8d](https://github.com/alswl/excalidraw-room-go/tree/4765d8d2506cdb373631bc20c7c0fc4cc5c79659/cmd/excalidraw-cli), Go 1.26.5, Unix domain sockets |
| Relay | The same source tree includes the relay from [c0a55bf](https://github.com/alswl/excalidraw-room-go/commit/c0a55bf176786c5d00a2d96e6e299d7455cccbd5), using Socket.IO Go v3.0.6 |
| Storage and browser | The loopback drawing example uses an empty room and no storage. Use the upstream guide for image storage, browser compatibility, and the limits of existing checks. |
| Layout | Fast by default, with local selection when the session has no provider configured. Jev is exercised by loopback fixtures. |

The [upstream CLI guide](https://github.com/alswl/excalidraw-room-go/blob/4765d8d2506cdb373631bc20c7c0fc4cc5c79659/docs/agent-cli-core.md)
has the full command reference, storage requirements, and protocol details.
Use the [companion skill](../skills/excalidraw-cli/SKILL.md) for the agent
workflow and the [evaluation cases](../skills/excalidraw-cli/evals/README.md)
to check it.

## Verify a drawing through a second participant

For a disposable local relay, build and run the server from the same pinned
upstream checkout. Use an unused port and a trusted development environment.

```sh
relay_work=$(mktemp -d /tmp/excalidraw-relay.XXXXXX)
(cd excalidraw-room-go && go build -o "$relay_work/relay" ./cmd/server)
PORT=3002 "$relay_work/relay" &
export RELAY_URL=http://127.0.0.1:3002
```

Start participant A with the README example, then start B with its own socket
in the private directory. Wait for B to report `ready` with `scene_init` and
for both sessions to report two members.

```sh
excalidraw-cli serve --socket "$work/b.sock" --relay "$RELAY_URL" \
  --invite "$work/invite" &
excalidraw-cli status --socket "$work/b.sock"
excalidraw-cli members --socket "$work/a.sock"
```

Preview a synthetic node on A. After review, commit it and read back the
result on B. Exit 6 with `UNCONFIRMED` is expected after send.

```sh
excalidraw-cli draw --socket "$work/a.sock" <<'JSON'
{"operation_id":"example-node","kind":"nodes","nodes":[
  {"id":"example","label":"Example","x":40,"y":120,"width":130,"height":65}
]}
JSON

rc=0
printf '%s\n' '{"operation_id":"example-node"}' |
  excalidraw-cli commit --socket "$work/a.sock" > "$work/result.json" || rc=$?
if [ "$rc" -eq 6 ]; then
  excalidraw-cli readback --socket "$work/b.sock" --input "$work/result.json"
else
  printf 'Unexpected commit exit %s; inspect the result before retrying.\n' "$rc" >&2
fi
```

Look for `OBSERVED` in B's response. Preserve the operation ID if the
outcome is uncertain. For a stale preview, reread affected elements before
creating another preview. Use `status`, `members`, and `inspect` to
distinguish membership from having a complete scene. Export before the last
complete replica leaves.
