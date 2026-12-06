---
id: jf.design-considerations
skill: architecture
scope: ["internal/**"]
level: advisory
source: "CLAUDE.md:179-183"
---
Build-test-publish is treated as one atomic operation; logs stay detailed and accessible for agent self-correction; the test phase keeps network access for external services; Buildah layer caching is preserved; jobs and temporary images are garbage-collected.
