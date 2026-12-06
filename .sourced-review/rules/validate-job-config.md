---
id: jf.validate-job-config
skill: correctness
scope: ["internal/server/**", "pkg/types/**"]
level: mandatory
source: "CLAUDE.md:69-71"
---
Job submission paths always call `validateJobConfig()` for consistent validation. For build jobs the required parameters are owner, repo_url, git_ref, dockerfile_path, image_name, image_tags, registry_url, which prevents runtime errors such as "invalid reference format" from malformed image names.
