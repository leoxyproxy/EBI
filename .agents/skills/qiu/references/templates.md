# QIU Templates

Timestamps ISO 8601. The Coordinator writes `.qiu/` files. Agents return text, except Investigation which also writes into its own investigation folder.

## Layout
```
.qiu/
  baseline.md
  runs/<YYYYMMDD-HHMMSS>-<slug>/
    00-scope.md
    01-intelligence-report.md
    02-investigation-report.md
    03-strategic-report.md
    events.md
    investigations/IR-###/        reproduction tests, outputs, evidence (Investigation only)
```

## 00-scope.md
```
Mode: Full | Delta | Targeted
Scope: <what>
Baseline commit: <sha or none>
Runtime: subagents | degraded
git status snapshot: <porcelain output>
```

## baseline.md
```
Updated: <ts> | Run: <run id>
HEAD: <sha>
Lockfile hashes: <file: hash>
Last advisory check: <ts>
Open findings: <ids and verdicts>
```

## events.md
`<ts> | <agent or coordinator> | <event> | <detail>` one per line, append-only.

## Intelligence Report (01)
```
# Intelligence Report | <mode> | <ts>
## Project picture
Architecture, dependencies, APIs, database, configuration summary (Full), or what changed since baseline (Delta).
## Potential Threats
### S-001: <title>
Status: SUSPECTED
Description: what looks wrong and why
Connected clues: other S ids or files that make it more worrying
Indicator strength: WEAK | MODERATE | STRONG   (strength of the signal, not impact)
Evidence: path:line | git:<sha> | advisory:<id>
## Risk Indicators
Signals not yet specific enough to be a suspicion (technical debt zones, doc-vs-code contradictions, dependency drift).
## Evidence References
Index of every reference used.
## Investigation Requests
### IR-001 (rank 1): <what to verify>
Suspicions: S-001, S-004
Question to answer: <specific>
Starting points: <files, flows>
```

## Investigation Report (02)
```
# Investigation Report | <ts>
## IR-001
Suspicions investigated: S-001
### Reproduction Steps
numbered, minimal, runnable in the local test environment
### Test Results
what ran, what happened (include command and result summary)
### Evidence
path:line, output excerpts, files under investigations/IR-001/ (secrets redacted)
### Verdict
S-001: CONFIRMED | FALSE_POSITIVE | INCONCLUSIVE
### Confidence Level
LOW | MEDIUM | HIGH, with the basis
### Conditions
Preconditions for the behavior to occur (who, what state, what access). For INCONCLUSIVE: what is missing.
### Out-of-scope observations
Noticed but not investigated.
```

## Verdict definitions
- **CONFIRMED:** the behavior was demonstrated or conclusively established from the code, with evidence.
- **FALSE_POSITIVE:** shown not to occur, or to be unreachable or already mitigated, with evidence.
- **INCONCLUSIVE:** could be neither shown nor refuted, with the reason.

## Strategic Intelligence Report (03)
```
# Strategic Intelligence Report | <ts>
## Executive picture
5 to 8 lines.
## Risk Assessment
Per finding: verdict (copied), impact on architecture, performance, security; direct risk; future risk.
Unverified suspicions are listed separately as PROVISIONAL, never as confirmed.
## Severity and Priority
| Finding | Verdict | Severity | Priority | Basis |
## Correlated Threats
### CT-001: <title>
Combines: S-001, S-004, S-007
Chain: how they interact
Individual severities vs combined severity
## Recommendations
### For Congress (decisions, scope, policy, planning changes)
### For Shoura (items to review or challenge)
Each: what, why, order, linked findings. No code.
## Confidence Assessment
Overall and per finding. Never higher than the Investigation confidence it rests on.
## Follow-up Requests
To Intelligence (discovery gaps) or Investigation (verification gaps), each specific, or none.
## Open items
```

## Severity scale (Analysis only)
- **Critical:** confirmed, broad impact (data exposure, auth bypass on sensitive data, full outage), few or no preconditions.
- **High:** confirmed, significant impact with limited preconditions.
- **Medium:** confirmed, needs notable preconditions or has contained impact.
- **Low:** confirmed, minor or hygiene.
- **Info:** not a defect, worth knowing.

## Priority scale (Analysis only)
P0 act now and block related work. P1 this cycle. P2 scheduled. P3 backlog.
