# CLI compatibility and examples

Use the [README installation steps](../README.md#collaborative-drawing-cli)
to install the CLI from the pinned commit on the upstream `master` branch.

| Component | Profile used for the Skill checks |
| --- | --- |
| CLI | [3c367fd](https://github.com/alswl/excalidraw-room-go/tree/3c367fddb9b2cf061e947c361ac77282f51910c8/cmd/excalidraw-cli), Go 1.26.5, Unix domain sockets |
| Relay | The same source tree includes the relay from [c0a55bf](https://github.com/alswl/excalidraw-room-go/commit/c0a55bf176786c5d00a2d96e6e299d7455cccbd5), using Socket.IO Go v3.0.6 |
| Storage and browser | The loopback drawing example uses an empty room and no storage. Use the upstream guide for image storage, browser compatibility, and the limits of existing checks. |
| Layout | Fast by default, with local selection when the session has no provider configured. Jev is exercised by loopback fixtures. |

The [upstream CLI guide](https://github.com/alswl/excalidraw-room-go/blob/3c367fddb9b2cf061e947c361ac77282f51910c8/docs/agent-cli-core.md)
has the full command reference, storage requirements, and protocol details.
Use the [companion skill](../skills/excalidraw-cli/SKILL.md) for the agent
workflow and the [evaluation cases](../skills/excalidraw-cli/evals/README.md)
to check it.

## Build with a version stamp

`go install` writes to `GOBIN` when set, or to the first `GOPATH` entry
under `bin`. Put that directory on `PATH` or invoke the binary by path.
A versioned install reports the module version and its commit prefix.

For a binary stamped with the project version, Git commit and UTC build
time, use [the upstream `build-cli` target](https://github.com/alswl/excalidraw-room-go/blob/3c367fddb9b2cf061e947c361ac77282f51910c8/Makefile#L83-L89)
from a Git checkout of the pinned revision.

```sh
git clone https://github.com/alswl/excalidraw-room-go.git
git -C excalidraw-room-go checkout --detach 3c367fddb9b2cf061e947c361ac77282f51910c8
make -C excalidraw-room-go build-cli
excalidraw-room-go/bin/excalidraw-cli version --json
```

`make build-cli` leaves the binary under `bin/` in that checkout.
`version --json` reports `version`, `commit`, and `build_time`.
A versioned Go install can report `unknown` for `build_time`.

## Output and input

Cobra room commands default to readable output when stdout is a terminal
and to a JSON envelope when stdout is a pipe or file. Use `--json` for stable
structured output or `--plain` for compact human-readable output. Use
`command --help` to check command flags. For commands that accept JSON input,
`--input -` reads stdin and `--file` (`-f`) aliases `--input`.

Read result JSON from stdout and diagnostics from stderr. Keep the command's
exit status when piping or redirecting. For raw export bytes, use
`export --output -` or `export --stdout` and redirect stdout to a file.

## Verify a drawing through a second participant

For a disposable local relay, build and run the server from the pinned
checkout above. Use an unused port and a trusted development environment.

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
excalidraw-cli draw --socket "$work/a.sock" --json --input - <<'JSON'
{"operation_id":"example-node","kind":"nodes","nodes":[
  {"id":"example","label":"Example","x":40,"y":120,"width":130,"height":65}
]}
JSON

rc=0
printf '%s\n' '{"operation_id":"example-node"}' |
  excalidraw-cli commit --socket "$work/a.sock" --json --input - > "$work/result.json" || rc=$?
if [ "$rc" -eq 6 ]; then
  excalidraw-cli readback --socket "$work/b.sock" --json --input "$work/result.json"
else
  printf 'Unexpected commit exit %s; inspect the result before retrying.\n' "$rc" >&2
fi
```

Look for `OBSERVED` in B's response. Preserve the operation ID if the
outcome is uncertain. For a stale preview, reread affected elements before
creating another preview. Use `status`, `members`, and `inspect` to
distinguish membership from having a complete scene. Export before the last
complete replica leaves.

## Continue from a Library component

Use the browser Library panel to insert an authorized item, then use the CLI
on the live scene. Follow the [Library handoff procedure](../skills/excalidraw-cli/SKILL.md#hand-off-a-library-component)
for anchor inspection, scoped wiring and independent preservation checks.
