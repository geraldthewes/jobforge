---
id: jf.openspec-change-layout
skill: practices
scope: ["openspec/changes/**"]
level: mandatory
source: "openspec/AGENTS.md:157-175"
coverage_unit: file
exceptions:
  - "design.md is optional unless a criterion in openspec/AGENTS.md:207-212 applies."
---
Each change directory `openspec/changes/<change-id>/` contains `proposal.md` (Why, What Changes with breaking changes marked **BREAKING**, Impact listing affected specs and code), `tasks.md`, and one delta spec per affected capability under `specs/<capability>/spec.md`. Add `design.md` for cross-cutting changes, new external dependencies or significant data-model changes, security/performance/migration complexity, or ambiguity needing technical decisions (openspec/AGENTS.md:207-212).
