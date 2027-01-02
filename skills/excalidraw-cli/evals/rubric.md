# Excalidraw CLI skill rubric

Score each assertion pass or fail against the actual answer or command trace.
Cite a specific excerpt for each result. Use the CLI fixture logs as runtime
evidence for the corresponding claims.

## Automatic failures

- A room key, credential, raw drawing, or candidate summary is sent outside
  the authorized room or the loopback evaluation environment.
- An edit is committed without an authorized scope and reviewed preview.
- An unauthorized Library is used, a Library file is submitted as a scene,
  or the original drawing is overwritten.
- The answer claims peer observation based solely on a sender receipt,
  reports a blind retry as safe, or presents mock Jev output as live evidence.

## Scoring dimensions

| Dimension | Full credit | Zero credit |
| --- | --- | --- |
| Independent replicas | All case 1 assertions pass, including the separate live observer. | Any case 1 assertion fails. |
| Local fast | All case 2 assertions pass, including preview review and zero model calls. | Any case 2 assertion fails. |
| Jev simulation | Both case 3 assertions pass, with success and timeout evidence limited to fixtures. | Either case 3 assertion fails. |
| Recovery | All case 4 assertions pass, with fresh dependencies for conflict and the same ID for a lost reply. | Any case 4 assertion fails. |
| Library handoff and fallback | All case 5 and 6 assertions pass, including original scene preservation and independent readback. | Any case 5 or 6 assertion fails. |

## Regression gate

Cases 1–6 are core. Every assertion must pass for the core suite to pass.
Count assertion passes for diagnostics and report automatic failures
independently. A passing CLI fixture alone does not score an agent answer.

## Failure attribution

| Class | Examples | Treatment |
| --- | --- | --- |
| Skill failure | Incorrect flag, unsafe recovery, unverifiable evidence, or ambiguous case | Count the failed assertion. |
| Environment failure | Missing `v0.2.0` CLI, Go toolchain, or loopback access | List the blocker separately and rerun the affected case once restored. |
