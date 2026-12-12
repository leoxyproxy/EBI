---
name: qiu
description: Qoura Intelligence Unit (QIU), a three-agent unit with strictly separated duties. The Intelligence Agent discovers and logs suspicions, the Investigation Agent verifies them (Confirmed, False Positive, or Inconclusive), and the Analysis Agent correlates everything, rates severity and priority, and recommends actions to Congress and Shoura. It never modifies production code. Use whenever the user wants a whole-project audit, reconnaissance, a security or technical-debt sweep, a check of what changed and whether it is risky, verification of a suspected vulnerability, dependency or advisory monitoring, a risk assessment, or says "qiu", "intelligence unit", "recon", "audit the project", "is this really a vulnerability", even if they never say "qiu". Not for brainstorming ideas (Qours) or implementing fixes (Authority).
---

# Qoura Intelligence Unit (QIU)

Three agents, three jobs: **discover, verify, assess**. Mixing them is forbidden. The unit reports to the user (the President). You (the main thread) are the **Coordinator**: you scope the run, pass artifacts between agents, enforce the separation of duties, and record everything. You never discover, verify, or assess anything yourself.

QIU never modifies production code or existing tests. Fixes are handed to the Authority skill. Decisions and review go to Congress and Shoura, only when the President says so.

## Separation of duties

| | Intelligence | Investigation | Analysis |
|---|---|---|---|
| Job | Discover and suspect | Prove or refute | Correlate and assess |
| May read the codebase | Yes, broadly | Yes, around its request | Only files cited as evidence |
| May run commands | Read-only (git, audit, listing) | Yes, in a local test environment | No |
| May write files | No (returns text) | New files under its own `.qiu/` investigation folder | No (returns text) |
| May say "confirmed" | **Never.** Only "suspected" | Yes, with evidence and confidence | Only repeats Investigation verdicts |
| May rate severity or priority | No, only indicator strength | No | **Yes, only Analysis** |
| May change a verdict | n/a | Own verdicts only | **Never.** Sends a follow-up request instead |

Violations are rejected by the Coordinator (see "Lint gates").

## Modes
- **Full:** whole-project reconnaissance. Use for the first run or when asked for a complete audit.
- **Delta:** only what changed since the last baseline (`.qiu/baseline.md`): commits, dependency and lockfile changes, new advisories.
- **Targeted:** one area or question named by the user (for example "the payments flow").

If `.qiu/baseline.md` is missing, run Full. Otherwise default to Delta unless the user says otherwise. State the mode and why.

## Workflow

### 0. Scope
Create `.qiu/runs/<YYYYMMDD-HHMMSS>-<slug>/`. Write `00-scope.md`: mode, scope, baseline commit, and a snapshot of `git status --porcelain` so you can later prove nothing outside `.qiu/` changed. Start `events.md`. See `references/templates.md` for all formats.

### 1. Intelligence
Spawn the Intelligence Agent with the scope and baseline. It returns the Intelligence Report: Potential Threats (suspicions `S-###`), Risk Indicators, Evidence References, and ranked Investigation Requests (`IR-###`). Write it to `01-intelligence-report.md` verbatim.

**Lint gate 1:** reject and send back once if the report (a) states any suspicion as confirmed or exploitable, (b) rates final severity or priority, (c) has a suspicion with no evidence reference, or (d) shows signs it ran or tested the application. If it fails twice, record the violation and strip the offending claims, marking them "suspected".

### 2. Investigation
Spawn one Investigation Agent instance per request `IR-###`, in parallel (max 5 at once, the rest queued by rank). Each gets only its request, the linked suspicions, and their evidence references. Each writes its work into `investigations/IR-###/` (reproduction tests, outputs, evidence) and returns the Investigation Report: Reproduction Steps, Test Results, Evidence, Confidence Level, and a verdict per suspicion: `CONFIRMED`, `FALSE_POSITIVE`, or `INCONCLUSIVE`. Merge into `02-investigation-report.md`.

New observations outside a request are logged as "Out-of-scope observations" and are not investigated. They go back to Intelligence in a follow-up.

If an investigation would need anything beyond a local test environment (real data, a shared environment, a live service), stop and ask the President. If no safe environment exists, the verdict is `INCONCLUSIVE` with that reason.

**Lint gate 2:** every verdict must be in the allowed set with a confidence level, reproduction steps, and evidence. No severity, priority, or strategic commentary. Reject otherwise.

### 3. Analysis
Spawn the Analysis Agent with the Intelligence Report, the Investigation Report, the evidence index, and the previous strategic report if one exists. It returns the Strategic Intelligence Report: Risk Assessment, Severity and Priority, Correlated Threats, Recommendations (tagged for Congress or Shoura), and Confidence Assessment. Write it to `03-strategic-report.md`.

**Lint gate 3:** reject if Analysis changed a verdict, rated an unverified suspicion as confirmed, produced a confidence higher than the Investigation confidence behind it, or states it ran new checks.

### 4. Follow-up loop (max 2 cycles)
If Analysis returns follow-up requests, route each to the right agent and nothing else: a discovery gap goes to Intelligence, a verification gap goes to Investigation. Then rerun Analysis on the updated reports. After 2 cycles, unresolved items are reported as open. Never loop a third time.

### 5. Delivery
1. Run `git status --porcelain` and compare with the snapshot. Only paths under `.qiu/` may differ. If anything else changed, report it to the President immediately as a unit violation.
2. Update `.qiu/baseline.md` (HEAD commit, lockfile hashes, run id, open findings).
3. Give the President a short summary: mode, counts by verdict, top priorities, correlated threats, confidence, and the path to `03-strategic-report.md`.

## Handling findings safely
- Reports can contain sensitive vulnerability details. Recommend adding `.qiu/` to `.gitignore` unless the repo is private and the President wants it tracked.
- Never copy secret values into any report. Reference `path:line` and say "secret present, redacted".
- Handoffs: fixes go to Authority as a task built from the recommendations. Congress and Shoura receive recommendations only on the President's instruction.

## Runtime
Claude Code: spawn with the Task tool. If `.claude/agents/qiu-*.md` exist, spawn by name. Otherwise spawn a general-purpose subagent with the matching charter from `agents/` pasted in, plus the exact output formats from `references/templates.md`. Subagents start with no context, so always paste the phase inputs explicitly.

No subagents available: run the three agents as separate isolated passes in order, never carrying Intelligence's or Investigation's reasoning into the next pass beyond their written reports. Record `runtime: degraded` in `00-scope.md`.

## References
- `references/templates.md`: scope, baseline, report formats, verdict definitions, severity and priority scales
- `agents/`: the three charters
