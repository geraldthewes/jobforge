---
id: jf.openspec-proposal-required
skill: practices
scope: ["cmd/**", "internal/**", "pkg/**", "deploy/**"]
level: mandatory
source: "openspec/AGENTS.md:17-23"
coverage_unit: review
exceptions:
  - "Bug fixes restoring intended behavior, typos/formatting/comments, non-breaking dependency updates, configuration changes, and tests for existing behavior skip the proposal (openspec/AGENTS.md:36-41)."
---
A change that adds features or functionality, makes a breaking API or schema change, changes architecture or patterns, changes behavior to optimize performance, or updates security patterns has an OpenSpec change proposal under `openspec/changes/<change-id>/`. AGENTS.md:6-9 directs these requests to openspec/AGENTS.md.
