package nomad

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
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

// generateReviewLockKey locks reviews of one branch, tag, commit or pull request.
// It differs from GenerateAgentLockKey because a review never pushes. The hash
// separates refs and repositories that look the same after sanitizing.
func generateReviewLockKey(config *types.JobConfig) string {
	repo := strings.ToLower(repoLockIdentity(config.RepoURL))
	ref := strings.TrimPrefix(config.GitRef, "refs/heads/")
	if config.IsPullRequestReview() {
		ref = "refs/" + config.SourceRef() // a branch can be called pull/1/head
	}
	hash := sha256.Sum256([]byte(repo + "\n" + ref))
	return fmt.Sprintf("review-%s-%s-%x", sanitizeLockPart(repo), sanitizeLockPart(ref), hash[:6])
}

// reviewPublishURI is the S3 location below which a job's report goes.
func reviewPublishURI(publish *types.ReviewPublish) string {
	return "s3://" + publish.Bucket + "/" + strings.Trim(publish.Prefix, "/")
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
	err = json.Unmarshal([]byte(document), &object)
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		// Only the position: the error's text repeats a part of the document.
		return "", fmt.Errorf("the sourced-review config in Consul key %s is invalid JSON at byte %d", key, syntax.Offset)
	}
	if err != nil || object == nil {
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
		"PUBLISH_S3":    reviewPublishURI(review.Publish),
		"AGENT_TIMEOUT": gnuTimeInterval(agentTimeout(job)),
	}, nil
}
