package githost

import "testing"

func TestParseRepoURL(t *testing.T) {
	tests := []struct {
		name  string
		raw   string
		host  string
		owner string
		repo  string
	}{
		{"https_github", "https://github.com/example/service.git", "github.com", "example", "service"},
		{"https_gitea_nested", "https://gitea.example.com/org/team/service", "gitea.example.com", "org/team", "service"},
		{"ssh_github", "git@github.com:example/service.git", "github.com", "example", "service"},
		{"trailing_slash_git", "https://github.com/example/service.git/", "github.com", "example", "service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, err := ParseRepoURL(tt.raw)
			if err != nil {
				t.Fatalf("ParseRepoURL(%q) error: %v", tt.raw, err)
			}
			if repo.Host != tt.host || repo.Owner != tt.owner || repo.Name != tt.repo {
				t.Errorf("ParseRepoURL(%q) = %+v, want host %q owner %q name %q", tt.raw, repo, tt.host, tt.owner, tt.repo)
			}
		})
	}
}

func TestParseRepoURLRejects(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"ssh_without_colon", "git@github.com"},
		{"missing_scheme", "example/service"},
		{"single_segment_https", "https://github.com/service"},
		{"single_segment_ssh", "git@github.com:service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, err := ParseRepoURL(tt.raw)
			if err == nil {
				t.Errorf("ParseRepoURL(%q) = %+v, want an error", tt.raw, repo)
			}
		})
	}
}

func TestCreatePullRequestGitHub(t *testing.T) {
	repo, err := ParseRepoURL("https://github.com/example/service.git")
	if err != nil {
		t.Fatal(err)
	}
	req, err := CreatePullRequest(ProviderGitHub, "", "gh-token", repo, PullRequest{
		Title: "jobforge: add health",
		Body:  "verdict: Ready",
		Head:  "agent/jobforge-abc",
		Base:  "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "POST"; req.Method != want {
		t.Errorf("CreatePullRequest(github, \"\") method = %q, want %q", req.Method, want)
	}
	if want := "https://api.github.com/repos/example/service/pulls"; req.URL != want {
		t.Errorf("CreatePullRequest(github, \"\") url = %q, want %q", req.URL, want)
	}
	if got, want := req.Headers["Authorization"], "Bearer gh-token"; got != want {
		t.Errorf("CreatePullRequest(github, \"\") Authorization = %q, want %q", got, want)
	}
	if got, want := req.Headers["Accept"], "application/vnd.github+json"; got != want {
		t.Errorf("CreatePullRequest(github, \"\") Accept = %q, want %q", got, want)
	}
	assertBodyField(t, req.Body, "head", "agent/jobforge-abc")
	assertBodyField(t, req.Body, "base", "main")
	assertBodyField(t, req.Body, "title", "jobforge: add health")
	assertBodyField(t, req.Body, "body", "verdict: Ready")
}

func TestCreatePullRequestGitea(t *testing.T) {
	repo, err := ParseRepoURL("https://gitea.example.com/example/service.git")
	if err != nil {
		t.Fatal(err)
	}
	apiURL := "https://gitea.example.com/api/v1/"
	req, err := CreatePullRequest(ProviderGitea, apiURL, "tea-token", repo, PullRequest{
		Title: "jobforge: add health",
		Body:  "body",
		Head:  "agent/jobforge-abc",
		Base:  "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://gitea.example.com/api/v1/repos/example/service/pulls"; req.URL != want {
		t.Errorf("CreatePullRequest(gitea, %q) url = %q, want %q", apiURL, req.URL, want)
	}
	if got, want := req.Headers["Authorization"], "token tea-token"; got != want {
		t.Errorf("CreatePullRequest(gitea, %q) Authorization = %q, want %q", apiURL, got, want)
	}
	if got, want := req.Headers["Accept"], "application/json"; got != want {
		t.Errorf("CreatePullRequest(gitea, %q) Accept = %q, want %q", apiURL, got, want)
	}
	assertBodyField(t, req.Body, "head", "agent/jobforge-abc")
	assertBodyField(t, req.Body, "base", "main")
	assertBodyField(t, req.Body, "title", "jobforge: add health")
	assertBodyField(t, req.Body, "body", "body")
	if _, err := CreatePullRequest(ProviderGitea, "", "tea-token", repo, PullRequest{Title: "t", Head: "h", Base: "b"}); err == nil {
		t.Fatal("expected gitea api_url to be required")
	}
}

func TestAuthenticatedCloneURL(t *testing.T) {
	github, err := AuthenticatedCloneURL(ProviderGitHub, "https://github.com/example/service.git", "sekret")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://x-access-token:sekret@github.com/example/service.git"; github != want {
		t.Errorf("AuthenticatedCloneURL(github) = %q, want %q", github, want)
	}
	gitea, err := AuthenticatedCloneURL(ProviderGitea, "https://gitea.example.com/example/service.git", "sekret")
	if err != nil {
		t.Fatal(err)
	}
	if want := "https://oauth2:sekret@gitea.example.com/example/service.git"; gitea != want {
		t.Errorf("AuthenticatedCloneURL(gitea) = %q, want %q", gitea, want)
	}
}

func TestDecodePullRequestURL(t *testing.T) {
	url, err := DecodePullRequestURL([]byte(`{"html_url":"https://github.com/example/service/pull/7"}`))
	if err != nil || url != "https://github.com/example/service/pull/7" {
		t.Errorf("DecodePullRequestURL(html_url only) = %q err %v, want %q", url, err, "https://github.com/example/service/pull/7")
	}
	both, err := DecodePullRequestURL([]byte(`{"url":"https://api.github.com/repos/example/service/pulls/7","html_url":"https://github.com/example/service/pull/7"}`))
	if err != nil || both != "https://github.com/example/service/pull/7" {
		t.Errorf("DecodePullRequestURL(url and html_url) = %q err %v, want the html_url", both, err)
	}
	urlOnly, err := DecodePullRequestURL([]byte(`{"url":"https://gitea.example.com/example/service/pulls/3"}`))
	if err != nil || urlOnly != "https://gitea.example.com/example/service/pulls/3" {
		t.Errorf("DecodePullRequestURL(url only) = %q err %v, want %q", urlOnly, err, "https://gitea.example.com/example/service/pulls/3")
	}
	if _, err := DecodePullRequestURL([]byte(`{"id":1}`)); err == nil {
		t.Error("DecodePullRequestURL with neither url field returned nil error")
	}
	if _, err := DecodePullRequestURL([]byte(`{`)); err == nil {
		t.Error("DecodePullRequestURL malformed JSON returned nil error")
	}
}

func TestCreatePullRequestRejects(t *testing.T) {
	repo := Repo{Host: "github.com", Owner: "example", Name: "service"}
	pr := PullRequest{Title: "t", Head: "h", Base: "b"}
	if _, err := CreatePullRequest(ProviderGitHub, "", "", repo, pr); err == nil {
		t.Error("empty token was accepted")
	}
	if _, err := CreatePullRequest(ProviderGitHub, "", "tok", Repo{}, pr); err == nil {
		t.Error("empty owner and name were accepted")
	}
	if _, err := CreatePullRequest(ProviderGitHub, "", "tok", repo, PullRequest{}); err == nil {
		t.Error("empty pull request fields were accepted")
	}
	if _, err := CreatePullRequest("gitlab", "", "tok", repo, pr); err == nil {
		t.Error("unknown provider was accepted")
	}
	req, err := CreatePullRequest(ProviderGitHub, "https://example.ghe.com/api/v3", "tok", repo, pr)
	if err != nil {
		t.Fatal(err)
	}
	if req.URL != "https://example.ghe.com/api/v3/repos/example/service/pulls" {
		t.Errorf("url = %s, want GitHub enterprise root", req.URL)
	}
	req, err = CreatePullRequest(ProviderGitea, "https://gitea.example.com/api/v1", "tok", repo, pr)
	if err != nil {
		t.Fatal(err)
	}
	if req.URL != "https://gitea.example.com/api/v1/repos/example/service/pulls" {
		t.Errorf("url = %s, want /api/v1 suffix trimmed once", req.URL)
	}
}

func TestAuthenticatedCloneURLRejects(t *testing.T) {
	raw, err := AuthenticatedCloneURL(ProviderGitHub, "https://github.com/example/service.git", "")
	if err != nil || raw != "https://github.com/example/service.git" {
		t.Errorf("empty token = %q err %v, want the raw URL", raw, err)
	}
	if _, err := AuthenticatedCloneURL(ProviderGitHub, "git@github.com:example/service.git", "tok"); err == nil {
		t.Error("non-http scheme was accepted")
	}
	if _, err := AuthenticatedCloneURL("gitlab", "https://github.com/example/service.git", "tok"); err == nil {
		t.Error("unknown provider was accepted")
	}
}

func assertBodyField(t *testing.T, body []byte, field, want string) {
	t.Helper()
	got, err := BodyField(body, field)
	if err != nil || got != want {
		t.Errorf("body %s = %q err %v, want %q", field, got, err, want)
	}
}
