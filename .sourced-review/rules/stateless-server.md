---
id: jf.stateless-server
skill: architecture
scope: ["internal/server/**", "cmd/server/**"]
level: mandatory
source: "CLAUDE.md:66"
---
The server stays stateless for horizontal scaling (also openspec/project.md:24): durable job state lives in external stores such as Consul, not process memory that a second instance or a restart would lose.
