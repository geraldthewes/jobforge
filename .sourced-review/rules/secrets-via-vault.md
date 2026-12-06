---
id: jf.secrets-via-vault
skill: security
scope: ["**/*.go", "deploy/**", "internal/nomad/scripts/**"]
level: mandatory
source: "CLAUDE.md:65"
---
All secrets are handled through Nomad's Vault integration; the server never handles raw credentials (also openspec/project.md:47). Check for credentials in API payloads, server memory or logs, images, and job specs outside Vault templates.
