---
id: jf.go-key-libraries
skill: architecture
scope: ["**/*.go", "go.mod"]
level: advisory
source: "CLAUDE.md:57-61"
---
Use `github.com/hashicorp/nomad/api` for Nomad, `github.com/sirupsen/logrus` for logging, `gopkg.in/yaml.v3` for YAML, and standard `net/http` for HTTP (WebSocket and SSE were removed). An alternative library for one of these concerns needs a reason.
