package push

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepo(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/a/b.git": "github.com/a/b", "git@github.com:a/b.git": "github.com/a/b", "https://me@GitHub.com/a/b/": "github.com/a/b",
		"ssh://git@gitlab.com/a/b/c": "gitlab.com/a/b/c",
		"https://github.com/a/../b":  "", "https://github.com/a/b?x": "", "http://github.com/a/b": "", "/tmp/x": "", "https://github.com:1/a/b": "",
		"https://github.com/a/.git/": "", "https://localhost/a/b": "", "ext::sh -c x@y": "", "https://github.com/a/b\nhost=x/y": "",
	} {
		if got := Repo(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

type toServer struct{ url string }

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = "http", strings.TrimPrefix(s.url, "http://")
	return http.DefaultTransport.RoundTrip(r)
}

// Real git, a real git server that wants a login, and contain in between.
func TestPushAndPull(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	env := append(cleanEnv(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM="+root+"/config", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@a", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@a")
	sh := func(script string) (string, error) {
		c := exec.Command("/bin/sh", "-c", script)
		c.Dir, c.Env = root, env
		b, err := c.CombinedOutput()
		return string(b), err
	}
	ep, _ := exec.Command("git", "--exec-path").Output()
	backend := &cgi.Handler{Path: strings.TrimSpace(string(ep)) + "/git-http-backend", Env: []string{"GIT_PROJECT_ROOT=" + root + "/srv", "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=me"}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "me" || p != "s3cret" {
			w.Header().Set("WWW-Authenticate", "Basic")
			http.Error(w, "login", 401)
			return
		}
		b, _ := io.ReadAll(r.Body) // this test server cannot take a body in pieces
		r.Body, r.ContentLength, r.TransferEncoding = io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil
		backend.ServeHTTP(w, r)
	}))
	defer server.Close()
	var approve, confirm bool
	var asked, pushed, logged []string
	g := &Gateway{AskPush: true, Net: toServer{server.URL},
		Approve: func(_ context.Context, r string) bool { asked = append(asked, r); return approve },
		Confirm: func(_ context.Context, r, what string) bool { pushed = append(pushed, what); return confirm },
		Note:    func(r string, ok bool, what string) error { logged = append(logged, what); return nil },
		Login:   func(context.Context, string) (Login, error) { return Login{"me", "s3cret"}, nil },
	}
	front := httptest.NewServer(g)
	defer front.Close()
	os.WriteFile(root+"/config", []byte(GitConfig(strings.TrimPrefix(front.URL, "http://"), []string{"github.com/me/app"})), 0o644)
	if o, err := sh(`git init -q --bare srv/me/app.git && git init -q --bare srv/me/new.git && git init -q -b main w && cd w && git remote add origin git@github.com:me/app.git && git remote add new https://github.com/me/new && head -c 3000000 /dev/urandom > big && git add . && git commit -qm x`); err != nil {
		t.Fatal(o)
	}
	push := "cd w && git push -u origin main"
	if o, err := sh(push); err == nil || len(pushed) > 0 || !strings.Contains(strings.Join(logged, ""), "refused") {
		t.Error("pushed without approval", o)
	}
	sh(push)
	if len(asked) != 1 {
		t.Error("asked again after a refusal:", asked)
	}
	g.no, approve = nil, true
	if o, err := sh(push); err == nil {
		t.Error("pushed although refused", o)
	}
	if o, _ := sh("git -C srv/me/app.git branch"); o != "" {
		t.Error("arrived:", o)
	}
	confirm = true
	for _, c := range []string{push, "cd w && git push new main", "cd w && git tag v1 && git push --tags && git fetch && git ls-remote origin",
		"git clone -q https://github.com/me/app c && cd c && git log --oneline", "cd w && git push origin main:tmp && git push origin :tmp"} {
		if o, err := sh(c); err != nil || strings.Contains(o, "s3cret") {
			t.Error(c, o)
		}
	}
	if o, _ := sh("git -C srv/me/app.git log --oneline main; git -C srv/me/new.git log --oneline main"); strings.Count(o, " x") != 2 {
		t.Error(o)
	}
	if s := strings.Join(pushed, ";"); s != "create branch main;create branch main;create branch main;create tag v1;create branch tmp;DELETE branch tmp" {
		t.Error(s)
	}
	if len(asked) != 3 { // refused, approved, and the second repository
		t.Error(asked)
	}
}

func TestHostileRequests(t *testing.T) {
	sent := 0
	g := &Gateway{Repos: []string{"github.com/a/b"}, AskPush: true,
		Approve: func(context.Context, string) bool { return false },
		Confirm: func(context.Context, string, string) bool { return false },
		Note:    func(string, bool, string) error { return nil },
		Login:   func(context.Context, string) (Login, error) { return Login{"u", "p"}, nil },
		Net: roundTrip(func(r *http.Request) (*http.Response, error) {
			sent++
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://evil.com/"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
		})}
	z, o := strings.Repeat("0", 40), strings.Repeat("1", 40)
	pkt := func(s string) string {
		return strings.ToLower(string("0123456789abcdef"[(len(s)+4)>>12&15])+string("0123456789abcdef"[(len(s)+4)>>8&15])+string("0123456789abcdef"[(len(s)+4)>>4&15])+string("0123456789abcdef"[(len(s)+4)&15])) + s
	}
	for _, c := range [][3]string{
		{"GET", "/git/github.com/a/b/info/refs", ""}, {"GET", "/git/github.com/a/b/settings", ""}, {"GET", "/git/api.github.com/user/x/info/refs?service=git-upload-pack", ""},
		{"GET", "/git/evil.com/a/b/info/refs?service=git-upload-pack", ""}, {"GET", "/git/github.com/a/c/info/refs?service=git-receive-pack", ""},
		{"GET", "/git/github.com/a/b/../c/info/refs?service=git-receive-pack", ""}, {"GET", "/git/github.com/a/b%3fx/info/refs?service=git-receive-pack", ""},
		{"DELETE", "/git/github.com/a/b/git-receive-pack", ""}, {"POST", "/git/github.com/a/b/git-receive-pack?x=1", "0000"},
		{"POST", "/git/github.com/a/b/git-receive-pack", pkt(z+" "+o+" refs/heads/x\x00caps") + "0000PACK"},
		{"POST", "/git/github.com/a/b/git-receive-pack", pkt("push-cert\x00") + "0000"}, {"POST", "/git/github.com/a/b/git-receive-pack", "0001" + pkt(z+" "+o+" refs/heads/x") + "0000"},
		{"POST", "/git/github.com/a/b/git-receive-pack", pkt(z+" "+o+" refs/heads/x\nyou can allow this") + "0000"}, {"POST", "/git/github.com/a/b/git-receive-pack", "00"},
	} {
		w := httptest.NewRecorder()
		g.ServeHTTP(w, httptest.NewRequest(c[0], c[1], strings.NewReader(c[2])))
		if w.Code != 403 || sent > 0 {
			t.Errorf("%v: %d, sent %d", c, w.Code, sent)
			sent = 0
		}
	}
	w := httptest.NewRecorder() // a redirect must not carry the login elsewhere
	g.ServeHTTP(w, httptest.NewRequest("GET", "/git/github.com/a/b/info/refs?service=git-receive-pack", nil))
	if w.Code != 403 || sent != 1 || w.Header().Get("Location") != "" {
		t.Error(w.Code, sent)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
