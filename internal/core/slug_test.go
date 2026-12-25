package core

import "testing"

func TestRepoSlug(t *testing.T) {
	t.Parallel()
	for remote, want := range map[string]string{
		"git@github.com:Yud/-minimill-sandbox-.git": "Yud/-minimill-sandbox-",
		"https://github.com/acme/app.git":           "acme/app",
		"https://github.com/acme/app/":              "acme/app",
		"ssh://git@github.example.com/acme/app.git": "acme/app",
		"github.com:acme/app":                       "acme/app",
		"/Users/ada/remote.git":                     "",
		"file:///Users/ada/remote.git":              "",
		"https://gitlab.com/group/sub/app.git":      "group/sub/app",
		"git@gitlab.com:group/sub/app.git":          "group/sub/app",
		"https://github.com/app":                    "",
		"https://github.com//app":                   "",
		"":                                          "",
	} {
		if got := repoSlug(remote); got != want {
			t.Errorf("repoSlug(%q) = %q, want %q", remote, got, want)
		}
	}
}

// TestRefPattern: {name} is one part of a reference, {name...} a path
// that may have slashes, such as a GitLab project in nested groups.
func TestRefPattern(t *testing.T) {
	t.Parallel()
	cases := []struct {
		ref, link string
		want      bool
	}{
		{"github:{owner}/{repo}#{number}", "github:acme/app#1", true},
		{"github:{owner}/{repo}#{number}", "github:acme/sub/app#1", false},
		{"gitlab:{project...}!{iid}", "gitlab:acme/app!7", true},
		{"gitlab:{project...}!{iid}", "gitlab:acme/platform/billing!12", true},
		{"gitlab:{project...}!{iid}", "gitlab:acme/app#7", false},
		{"gitlab:{project...}!{iid}", "gitlab:!7", false},
	}
	for _, c := range cases {
		if got := refPattern(c.ref).MatchString(c.link); got != c.want {
			t.Errorf("%s ~ %s = %v, want %v", c.ref, c.link, got, c.want)
		}
	}
}
