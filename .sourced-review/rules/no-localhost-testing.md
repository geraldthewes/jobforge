---
id: jf.no-localhost-testing
skill: practices
scope: ["test/**", "scripts/**"]
level: mandatory
source: "CLAUDE.md:154-156"
coverage_unit: file
---
The service runs in Nomad, not locally: tests and scripts never target `localhost:8080`; they discover the service address through Consul (`consul catalog service jobforge-service`).
