# Architecture

## Open architecture issues

Text before the table is fine.

| Id | Status | GitHub | Closed by | Title |
|---|---|---|---|---|
| A1 | open | - | WS2-53 | No single rule for where data lives |
| A2 | fixed | #12 | WS2-36 | Data lost on restore |
| A10 | open | - | WS4-26 | Store hands out shared pointers |
| B7 | open | - | W0-05 | Docker image cannot write a /data volume |
| G1 | open | - | - | Business rules in the server \| layer |

Text after the table.

## Deferrals

| Id | Issue | What | Where | Why | Fix locus | GitHub |
|---|---|---|---|---|---|---|
| A1-def-where | A1 | Some data stays | `server/x.go:1` | needs a move | providers/x | - |
| def-chaos-propagate | - | Chaos stays local | `features/chaos/chaos.go:2` | owner decision | features/chaos | #9 |

## Rules and guards
