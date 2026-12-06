---
id: jf.test-before-commit
skill: practices
scope: ["cmd/**", "internal/**", "pkg/**", "test/**"]
level: mandatory
source: "CLAUDE.md:337"
coverage_unit: review
---
After implementing changes, tests are run to verify functionality: after new features, before committing, when tasks are complete, and after bug fixes (CLAUDE.md:380-385). Integration tests require the service to be deployed first (CLAUDE.md:339-342). Use recorded check results; do not infer that tests ran from missing evidence.
