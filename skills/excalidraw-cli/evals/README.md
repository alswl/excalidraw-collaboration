# Skill evaluation

Use [evals.json](evals.json) for behavior prompts and [rubric.md](rubric.md)
for assertion-level grading. Run each prompt in the current local Codex
session against the [skill](../SKILL.md) and use only synthetic scene data.
Save per-case answers, command evidence, and grading in a temporary directory
outside the checkout. Keep invitation contents and credentials out of those
artifacts. An independent baseline or trigger evaluation is a separate run.

## Local CLI fixtures

Use the `v0.2.0` source listed in the [compatibility notes](../../../docs/agent-cli-core.md).
From that upstream checkout, verify that the toolchain and dependencies are
cached, then run with outbound network blocked except loopback. Clear
provider credentials from the test environment. For example, on macOS:

```sh
profile='(version 1)
(allow default)
(deny network*)
(allow network-bind (local ip "localhost:*"))
(allow network-inbound (local ip "localhost:*"))
(allow network-outbound (remote ip "localhost:*"))
(allow network* (local unix-socket))
(allow network* (remote unix-socket))'
sandbox-exec -p "$profile" \
  env -u OPENAI_API_KEY -u TYPESAFE_API_KEY \
  GOPROXY=off GOTOOLCHAIN=local GOWORK=off GOTELEMETRY=off \
  go test -v -count=1 ./cmd/excalidraw-cli ./pkg/cli/services ./internal/agentroom \
  -run '^(TestNative(TwoCLIs|LayoutCLI|DecisionFallbackFixture|LostCommitReply|ExportDashOutput)|TestJevFixture(Contract|Deadline)|TestRootCommand|TestStatusFromConfigPreservesWireEnvelope|TestExportOutputModes|TestInstalledVersion)$'
```

| Case | Evidence to retain |
| --- | --- |
| Private sessions and peer evidence | `TestNativeTwoCLIs` exercises two sockets and expects `scene_init`, commit exit 6, and separate readback exit 0. The smoke example uses explicit `--json` for the saved response and peer readback. |
| Default fast | `TestNativeLayoutCLI` checks the default selection, zero model calls, and the stale-placement guard. `TestNativeDecisionFallbackFixture` checks multiple candidates with no provider configured, also with zero calls. |
| Simulated Jev | `TestJevFixtureContract` checks one synthetic request and the offered choice. `TestJevFixtureDeadline` checks one mock attempt and timeout fallback. Both use an HTTP fixture on loopback. |
| Stale dependencies and lost replies | `TestNativeLayoutCLI` asserts zero writes on conflict. `TestNativeLostCommitReply` checks same-ID recovery with zero new frames and separate readback. |

Report which assertions the agent answer satisfied, which CLI checks ran,
and any remaining gaps. Use the [two-participant example](../../../docs/agent-cli-core.md#verify-a-drawing-through-a-second-participant)
for a direct smoke run.

Use the [Library handoff evaluation](library-handoff.md) for cases 5 and 6.
Record browser insertion and the synthetic CLI handoff as distinct evidence.

## Documentation check

Run `node scripts/check-cli-docs.mjs` at the repository root with Node 24.
It checks README install order, release consistency, and CLI documentation
links against the verified release references and local files. The check
runs offline and does not execute the installer.
