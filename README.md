# Excalidraw Collaboration

Self-hosted Excalidraw with live collaboration, scene storage, and a small set
of Docker Compose deployment examples.

## Try it online

- The [Railway demo](https://excalidraw-production-1dbf.up.railway.app) is live
  and has been verified with `alswl/excalidraw-room-go:v0.1.0`.

If the demo is unavailable, deploy your own instance from the Railway template:

[![Deploy on Railway](https://railway.com/button.svg)](https://railway.com/deploy/PjQnHs?referralCode=HM_ZCO&utm_medium=integration&utm_source=template&utm_campaign=generic)

## Snapshot

![Excalidraw collaboration snapshot](./_assets/snapshot.png)

## What is included

- An Excalidraw frontend configured through runtime environment variables.
- HTTP storage for scenes and files.
- A Socket.IO room service for real-time collaboration, powered by
  [excalidraw-room-go](https://github.com/alswl/excalidraw-room-go).
- A local Compose example and an HTTPS/Nginx production example.

```mermaid
flowchart LR
  Browser[Browser] --> Frontend[Excalidraw frontend]
  Browser -->|scenes and files| Storage[Storage backend]
  Browser <-->|Socket.IO| Room[Go room server]
  Nginx[Nginx + TLS] --> Frontend
  Nginx --> Storage
  Nginx --> Room
```

The exact service wiring is defined in [basic/docker-compose.yaml](basic/docker-compose.yaml)
and [advanced-nginx/compose.yml](advanced-nginx/compose.yml).

## Collaborative drawing CLI

`excalidraw-cli` joins a live room from a terminal. Inspect the scene, preview
and commit drawing edits, and verify updates through a second participant.
Install the `v0.2.0` release binary on macOS or Linux (amd64 or arm64).

```sh
curl -fsSL https://raw.githubusercontent.com/alswl/excalidraw-room-go/master/install.sh | EXCALIDRAW_CLI_VERSION=v0.2.0 sh
```

The installer verifies the release archive's SHA-256 and installs to
`EXCALIDRAW_CLI_INSTALL_DIR`, `XDG_BIN_HOME`, or `$HOME/.local/bin`, in that
order. Add the selected directory to `PATH` and run
`excalidraw-cli version --json` to verify the installed version. For the
default location, use `export PATH="$HOME/.local/bin:$PATH"`.

To build from source with Go 1.26.5 or later:

```sh
go install github.com/alswl/excalidraw-room-go/cmd/excalidraw-cli@v0.2.0
cli_bin=$(go env GOBIN)
[ -n "$cli_bin" ] || cli_bin="$(go env GOPATH | cut -d: -f1)/bin"
export PATH="$cli_bin:$PATH"
command -v excalidraw-cli
excalidraw-cli version --json
```

Set `RELAY_URL` to an authorized relay. Create a room in a private session
directory, then run `status` once the invitation file appears.

```sh
: "${RELAY_URL:?Set RELAY_URL to an authorized relay}"
work=$(mktemp -d /tmp/excalidraw-cli.XXXXXX)
excalidraw-cli serve --socket "$work/a.sock" --relay "$RELAY_URL" \
  --create --invite-out "$work/invite" &
# Wait for the private invitation file without printing it.
excalidraw-cli status --socket "$work/a.sock"
```

On a terminal, `status` prints a readable summary. Stdout redirected to a
pipe or file defaults to a JSON response. Use `--json` to pin that format
for scripts and agent tool calls.

See the [compatibility notes and two-participant example](docs/agent-cli-core.md)
and the [agent skill](skills/excalidraw-cli/SKILL.md).

## Quick start

Prerequisite: Docker Compose.

```sh
git clone https://github.com/alswl/excalidraw-collaboration.git
cd excalidraw-collaboration
docker-compose -f basic/docker-compose.yaml up -d
```

Open <http://127.0.0.1/>, select **Live Collaboration**, then share the room
link with another browser session.

| Service | Local address |
| --- | --- |
| Excalidraw | <http://127.0.0.1/> |
| Storage backend | <http://127.0.0.1:8081> |
| Room server | <http://127.0.0.1:8082> |

To stop the stack:

```sh
docker-compose -f basic/docker-compose.yaml down
```

## Deploy

### Local development

Use [basic/docker-compose.yaml](basic/docker-compose.yaml). It exposes the
frontend, storage backend, and room service on separate local ports.

### One-domain HTTPS deployment

Use [advanced-nginx/compose.yml](advanced-nginx/compose.yml) together with
[draw.example.com.conf](advanced-nginx/draw.example.com.conf). Copy
[.env-example](advanced-nginx/.env-example) to `.env`, set the host names and
database credentials, then configure the supplied Nginx virtual host.

The Nginx configuration forwards `/` to the frontend, `/storage/` to storage,
and `/socket.io/` to the room service with WebSocket upgrade headers. HTTPS is
required for browser crypto APIs used by collaboration.

### Public endpoints

For a public deployment, configure these frontend variables with your public
URLs:

- `VITE_APP_HTTP_STORAGE_BACKEND_URL`
- `VITE_APP_WS_SERVER_URL`

The values used by each example are visible in its Compose file. Keep the
room image pinned to a released version; the current examples use
`alswl/excalidraw-room-go:v0.1.0`.

### Traefik

A configurable Traefik-based Docker Compose example is available in
[Someone0nEarth/excalidraw-self-hosted](https://github.com/Someone0nEarth/excalidraw-self-hosted).

## Related projects

- [excalidraw-room-go](https://github.com/alswl/excalidraw-room-go) — Go
  implementation of the Excalidraw Socket.IO room server.
- [excalidraw-storage-backend](https://github.com/alswl/excalidraw-storage-backend)
  — storage backend used by this stack.
- [excalidraw](https://github.com/alswl/excalidraw) — self-hosting-focused
  Excalidraw fork used for the frontend image.
- [excalidraw.alswl.com](https://github.com/alswl/excalidraw.alswl.com) —
  static Excalidraw site with Chinese font support.
## Community and support

Questions, bug reports, and deployment experiences are welcome in
[GitHub Issues](https://github.com/alswl/excalidraw-collaboration/issues).
For a code change, please open a pull request with a short description and
the validation you ran.

## FAQ

### How do I deploy with separate public endpoints?

If frontend traffic, WebSocket traffic, and storage traffic are exposed through
separate load balancers, configure TLS for the WebSocket and storage endpoints.
Set `VITE_APP_HTTP_STORAGE_BACKEND_URL` to the storage endpoint and
`VITE_APP_WS_SERVER_URL` to the WebSocket endpoint.

For an AWS-oriented deployment discussion, see
[issue #22](https://github.com/alswl/excalidraw-collaboration/issues/22).

### Why does collaboration fail with `generateKey` errors?

```text
TypeError: Cannot read properties of undefined (reading 'generateKey')
```

Excalidraw uses browser cryptography APIs for collaboration. Open the site over
HTTPS, or use `http://localhost` for local development.

## Upgrade guide

### v0.15.0 → v0.16.1

Replace `REACT_APP_` environment variables with `VITE_APP_` variables.

## Roadmap

- [x] Self-hosting
- [x] Live collaboration
- [x] Docker Compose support
- [x] Dynamic frontend environment configuration
- [x] Docker Hub images
- [x] HTTPS demo and documentation
- [x] Railway one-click deployment
- [ ] S3 storage support
- [ ] SSO support
- [ ] Helm support

## Further reading

- [Self hosted online collaborative drawing platform Excalidraw | Log4D](https://en.blog.alswl.com/2022/10/self-hosted-excalidraw/)
- [私有化在线协同画图平台 Excalidraw | Log4D](https://blog.alswl.com/2022/10/self-hosted-excalidraw/)

## License

[MIT](LICENSE)

## Contributors

<a href="https://github.com/alswl/excalidraw-collaboration/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=alswl/excalidraw-collaboration" alt="Contributors" />
</a>
