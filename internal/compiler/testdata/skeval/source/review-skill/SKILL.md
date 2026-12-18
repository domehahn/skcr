---
name: demo-skill
description: Review a repository safely.
version: "0.1.0"
since: "2026-12-18"
last_modified: "2026-12-18"
authors:
  - platform-engineering
stability: experimental
min_platform_version:
  codex: "unknown"
  claude-code: "unknown"
deprecated_since:
replaces:
supersedes: []
changelog:
  - version: "0.1.0"
    date: "2026-12-18"
    change: "Initial release"
license: MIT
---

# demo-skill

## Purpose

Review a repository safely.

## Goal and behavioral contract

The authoritative Goal and artifact references are defined in `skill.yaml`.
Capability boundaries, tool permissions, data boundaries, invariants, approval
requirements, output contract, and operational limits are defined in
`contract.yaml`.

Treat those declarations as mandatory execution constraints. `skcr`
validates the declaration but does not enforce it at runtime.

## When to use

- The task matches this skill's purpose or central routing selects $demo-skill.
- Repository evidence must be turned into concrete findings, implementation guidance, or validation steps.
- Security, governance, platform compatibility, release, or operational risk must be considered.
- The result needs a clear pass, conditional pass, block, or implementation-ready recommendation.
- A production-ready skill body is required rather than generic placeholder guidance.

## Operating model

1. Clarify the goal, scope, constraints, and expected output.
2. Inspect the minimum relevant repository context before making claims.
3. Apply the skill-specific review scope and checklist.
4. Classify findings using severity guidance.
5. Validate with repository-native checks where practical.
6. Summarize evidence, residual risk, and next actions.

## Spec-Driven Change Context

- Treat repository specs, ADRs, runbooks, change proposals, design notes, and task files as durable context that outlives a chat session.
- For non-trivial changes, prefer a checked-in change artifact or equivalent proposal/design/tasks record before implementation begins.
- Capture requirement deltas explicitly: added, modified, removed, deprecated, or unchanged behavior.
- Keep implementation tasks traceable to acceptance criteria, affected specs, validation commands, and owners.
- During verification, compare the implementation against the proposal, design decisions, task checklist, and spec deltas.
- After completion, sync or archive completed change artifacts so the repository's source of truth reflects the final behavior.
- If the repository has no spec workflow yet, report the missing artifact and provide a minimal proposal/spec/tasks outline instead of relying on chat-only intent.

## Skill-Specific Review Scope

- The stated purpose and domain boundaries of demo-skill.
- Repository files, generated outputs, workflows, or controls directly affected by the request.
- Security, governance, platform compatibility, validation, and rollback implications.
- Assumptions, dependencies, owners, and open decisions that affect safe completion.
- Evidence needed to support findings, recommendations, or implementation changes.

## Skill-Specific Checklist

- [ ] Confirm the request actually matches demo-skill and identify affected files, systems, or workflows.
- [ ] Check the concrete risks, edge cases, and validation needs implied by: Review a repository safely.
- [ ] Verify outputs are actionable for the target platform and do not rely on generic copy-paste guidance.
- [ ] Confirm platform compatibility metadata is present and does not invent versions.
- [ ] Check security and governance guardrails before claiming completion.
- [ ] Identify required validation commands or explain why validation cannot run.
- [ ] Check whether generated or synchronized files need updating.
- [ ] Verify changelog and version metadata when instructions change materially.
- [ ] Identify residual risks and follow-up owners.
- [ ] Confirm output is specific to this skill's purpose.

## Decision Rules

- Use this skill only when its purpose directly applies or central routing selects it.
- Escalate to a more specific reviewer skill when the dominant risk is security, secrets, CI/CD, dependencies, IaC, observability, release readiness, or compliance.
- Do not claim production readiness unless checklist, severity guidance, acceptance criteria, validation, and output requirements are satisfied.
- When required repository proof is unavailable, state the limitation and reduce confidence instead of assuming success.
- If a recommendation changes security, release, governance, or platform behavior, require explicit review.

## Finding Categories

- Unsupported claim or recommendation for the requested domain.
- Unsafe implementation, workflow, policy, or operational recommendation.
- Missing validation, test, sync, or generated-output consistency.
- Security, compliance, privacy, release, or operational risk.
- Unclear ownership, assumption, decision, or residual risk.

## Severity Guidance

- Critical: immediate risk to secrets, regulated data, production safety, release integrity, or destructive behavior.
- High: credible security, compliance, compatibility, rollback, or operational risk requiring owner action before merge or release.
- Medium: meaningful maintainability, validation, documentation, or process gap that should be tracked.
- Low: advisory improvement or clarity issue with limited immediate impact.

## DevSecOps Guardrails

- Do not read secrets, .env files, private keys, production credentials, masked CI/CD variables, database dumps, or sensitive logs unless explicitly required.
- Do not push, deploy, publish, merge, or create releases unless explicitly asked.
- Prefer merge requests, reviewable diffs, and auditable validation evidence.
- Prefer least privilege, minimal changes, and explicit rollback notes.
- Do not fabricate test results, repository state, commands, security findings, or validation outcomes.
- Report assumptions, uncertainty, residual risk, and validation gaps clearly.

## Output Requirements

- State the actions taken or analysis performed.
- List files, systems, workflows, controls, or artifacts reviewed or changed.
- Report validation performed, findings or risks, and the recommended next step.
- Include severity, evidence, and remediation for each significant finding.
- Separate confirmed facts from assumptions and open questions.

## Acceptance Criteria

- The result addresses the specific purpose of demo-skill rather than only restating the request.
- Findings or changes are backed by repository evidence, validation, or clearly stated assumptions.
- Security, governance, and platform compatibility constraints remain intact.
- Required sections, version metadata, and changelog are present.
- Residual risks and validation gaps are explicit.

## Anti-Patterns

- Creating a skill that only differs by name and description.
- Using generic checklist language that does not mention the skill domain.
- Claiming validation passed without running or naming validation.
- Hiding residual risk, assumptions, or missing evidence.
- Weakening governance or DevSecOps guardrails to simplify the output.

## Changelog

### 0.1.0 - 2026-12-18

- Initial release.
