package githost

import (
	"encoding/json"
	"math/rand"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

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

// generatedRepo is a random repository identity for testing/quick. Owners have
// one to three segments, and segments include characters that URLs escape.
type generatedRepo Repo

func (generatedRepo) Generate(r *rand.Rand, _ int) reflect.Value {
	segment := func() string {
		alphabet := []rune("abcXYZ019-_. %+#?&é")
		out := make([]rune, 1+r.Intn(12))
		for i := range out {
			out[i] = alphabet[r.Intn(len(alphabet))]
		}
		return string(out)
	}
	owner := make([]string, 1+r.Intn(3))
	for i := range owner {
		owner[i] = segment()
	}
	return reflect.ValueOf(generatedRepo{
		Host:  []string{"github.com", "gitea.example.com"}[r.Intn(2)],
		Owner: strings.Join(owner, "/"),
		Name:  segment(),
	})
}

func TestRepoURLRoundTrip(t *testing.T) {
	property := func(g generatedRepo) bool {
		want := Repo(g)
		path := want.Owner + "/" + want.Name + ".git"
		https := url.URL{Scheme: "https", Host: want.Host, Path: "/" + path}
		for _, raw := range []string{https.String(), "git@" + want.Host + ":" + path} {
			if got, err := ParseRepoURL(raw); err != nil || got != want {
				t.Logf("ParseRepoURL(%q) = %+v, %v, want %+v", raw, got, err, want)
				return false
			}
		}
		for escaped, want := range map[string]string{want.EscapedOwner(): want.Owner, want.EscapedName(): want.Name} {
			if got, err := url.PathUnescape(escaped); err != nil || got != want || strings.Contains(escaped, "/") {
				t.Logf("PathUnescape(%q) = %q, %v, want %q from one path segment", escaped, got, err, want)
				return false
			}
		}
		return true
	}
	if err := quick.Check(property, nil); err != nil {
		t.Error(err)
	}
}

func TestDecodePullRequestURLPrefersHTMLURL(t *testing.T) {
	property := func(htmlURL, apiURL string) bool {
		body, err := json.Marshal(map[string]string{"html_url": htmlURL, "url": apiURL})
		if err != nil {
			t.Log(err)
			return false
		}
		want := htmlURL
		if want == "" {
			want = apiURL
		}
		got, err := DecodePullRequestURL(body)
		return got == want && (err != nil) == (want == "")
	}
	if err := quick.Check(property, nil); err != nil {
		t.Error(err)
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
	if _, err := CreatePullRequest(ProviderGitea, "", "tok", repo, pr); err == nil {
		t.Error("gitea without an api_url was accepted")
	}
}

func TestCreatePullRequestAPIRoot(t *testing.T) {
	repo := Repo{Host: "git.example.com", Owner: "example", Name: "service"}
	pr := PullRequest{Title: "t", Head: "h", Base: "b"}
	for _, tt := range []struct {
		name     string
		provider Provider
		apiURL   string
		want     string
	}{
		{"github_enterprise", ProviderGitHub, "https://example.ghe.com/api/v3", "https://example.ghe.com/api/v3/repos/example/service/pulls"},
		{"gitea_api_suffix", ProviderGitea, "https://gitea.example.com/api/v1", "https://gitea.example.com/api/v1/repos/example/service/pulls"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req, err := CreatePullRequest(tt.provider, tt.apiURL, "tok", repo, pr)
			if err != nil {
				t.Fatal(err)
			}
			if req.URL != tt.want {
				t.Errorf("CreatePullRequest(%s, %q) url = %q, want %q", tt.provider, tt.apiURL, req.URL, tt.want)
			}
		})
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
