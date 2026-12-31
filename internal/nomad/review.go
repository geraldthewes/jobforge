package nomad

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	_ "embed"

	nomadapi "github.com/hashicorp/nomad/api"

	"nomad-mcp-builder/internal/githost"
	"nomad-mcp-builder/pkg/types"
)

//go:embed scripts/review-runner.sh
var reviewRunnerScript string

// reviewConfigName is the key of the sourced-review config below the service's
// Consul config prefix.
const reviewConfigName = "sourced_review"

// generateReviewLockKey locks reviews of one repository ref. It differs from
// GenerateAgentLockKey because a review never pushes.
func generateReviewLockKey(repoURL, gitRef string) string {
	return fmt.Sprintf("review-%s-%s", sanitizeLockPart(repoLockIdentity(repoURL)), sanitizeLockPart(gitRef))
}

// loadReviewConfig reads the cluster's sourced-review config from Consul.
func (nc *Client) loadReviewConfig() (string, error) {
	key := nc.config.Consul.KeyPrefix + "/config/" + reviewConfigName
	document, err := nc.storage.GetConfiguration(reviewConfigName)
	if err != nil {
		return "", fmt.Errorf("cannot read the sourced-review config from Consul key %s: %w", key, err)
	}
	if strings.TrimSpace(document) == "" {
		return "", fmt.Errorf("the sourced-review config in Consul key %s is empty", key)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(document), &object); err != nil || object == nil {
		return "", fmt.Errorf("the sourced-review config in Consul key %s is not a JSON object", key)
	}
	return document, nil
}

// reviewConfigTemplate writes the config to a file. The document can contain
// template delimiters, so the template is a single string constant, which Nomad
// prints unchanged. Nomad writes the file as root and the review runs as another
// user, so every user in the container can read it.
func reviewConfigTemplate(document string) *nomadapi.Template {
	return &nomadapi.Template{
		DestPath:     stringPtr("secrets/sourced-review.json"),
		EmbeddedTmpl: stringPtr("{{ " + strconv.Quote(document) + " }}"),
		ChangeMode:   stringPtr("noop"),
		Perms:        stringPtr("0444"),
	}
}

// reviewJobEnv is the environment of review-runner.sh.
func reviewJobEnv(job *types.Job) (map[string]string, error) {
	review := job.Config.Review
	if review == nil || review.Publish == nil {
		return nil, fmt.Errorf("review jobs require review.publish")
	}
	prURL := ""
	if review.PR != 0 {
		repo, err := githost.ParseRepoURL(job.Config.RepoURL)
		if err != nil {
			return nil, err
		}
		prURL = fmt.Sprintf("https://github.com/%s/%s/pull/%d", repo.Owner, repo.Name, review.PR)
	}
	return map[string]string{
		"JOB_ID":        job.ID,
		"REPO_URL":      job.Config.RepoURL,
		"GIT_REF":       job.Config.SourceRef(),
		"REVIEW_PR_URL": prURL,
		"REVIEW_BASE":   review.Base,
		"NOTE_B64":      base64.StdEncoding.EncodeToString([]byte(strings.TrimSpace(job.Config.Agent.Task))),
		"PUBLISH_S3":    "s3://" + review.Publish.Bucket + "/" + strings.Trim(review.Publish.Prefix, "/"),
		"AGENT_TIMEOUT": gnuTimeInterval(agentTimeout(job)),
	}, nil
}
