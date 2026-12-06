---
id: jf.buildah-rootless
skill: security
scope: ["internal/nomad/**", "deploy/**"]
level: mandatory
source: "CLAUDE.md:64"
---
Buildah runs in rootless mode to minimize container privileges (also openspec/project.md:48). Check job specs and images that run Buildah for privileged or root execution.
