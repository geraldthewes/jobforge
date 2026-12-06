---
id: jf.kill-via-endpoint
skill: correctness
scope: ["cmd/**", "internal/**", "scripts/**", "test/**", "docs/**", "README.md"]
level: mandatory
source: "openspec/project.md:45-46"
exceptions:
  - "Restarting the service's own job (`make nomad-restart`, CLAUDE.md:246-249) is not terminating a build service job."
---
Build service jobs are never terminated with direct Nomad job commands (`nomad job stop`, `nomad job deregister`); termination goes through the service's `killJob` endpoint for graceful shutdown that avoids corruption during Docker and registry operations (openspec/project.md:42).
