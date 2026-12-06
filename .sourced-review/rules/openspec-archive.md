---
id: jf.openspec-archive
skill: practices
scope: ["openspec/changes/archive/**", "openspec/specs/**"]
level: mandatory
source: "openspec/AGENTS.md:59-64"
coverage_unit: file
---
After deployment, a separate PR moves `changes/<name>/` to `changes/archive/YYYY-MM-DD-<name>/` and updates `specs/` when capabilities changed, keeping specs and changes in sync (openspec/AGENTS.md:456). Tooling-only changes archive with `openspec archive <change-id> --skip-specs --yes`.
