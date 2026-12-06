---
id: jf.openspec-change-id
skill: practices
scope: ["openspec/changes/**"]
level: mandatory
source: "openspec/AGENTS.md:401-404"
coverage_unit: file
exceptions:
  - "Archived changes keep their `YYYY-MM-DD-` date prefix (openspec/AGENTS.md:61)."
---
A change ID is short, kebab-case and unique, preferring verb-led prefixes (`add-`, `update-`, `remove-`, `refactor-`); a taken ID gets `-2`, `-3` appended (also openspec/AGENTS.md:9).
