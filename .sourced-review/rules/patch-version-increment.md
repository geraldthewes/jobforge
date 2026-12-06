---
id: jf.patch-version-increment
skill: practices
scope: ["Makefile"]
level: mandatory
source: "CLAUDE.md:202"
coverage_unit: file
---
Each build increases the patch level: the Makefile derives the next patch version from the latest `vMAJOR.MINOR.PATCH` tag. Changes to the versioning targets preserve automatic patch increments, with manual major/minor bumps only on request (CLAUDE.md:196-200).
