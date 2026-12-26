// Package push lets git inside the lock use the user's git login without ever
// seeing it. Git talks to contain, contain adds the login and passes the
// request on. Everything git sends is treated as hostile.
package push

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Prefix is where git finds this in contain's helper.
const Prefix = "/git/"

// Hosts are always covered, so that the first push of a new project works.
var Hosts = []string{"github.com", "gitlab.com", "bitbucket.org"}

var (
	hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	repoPath = regexp.MustCompile(`^[A-Za-z0-9_~][A-Za-z0-9._~-]*(/[A-Za-z0-9_~.-]*[A-Za-z0-9_~-][A-Za-z0-9._~-]*)+$`)
	refName  = regexp.MustCompile(`^refs/[\x21-\x7e]+$`)
	objectID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Repo turns a remote's address into "host/path", or "" if it is not one that
// can be used with a login over https.
func Repo(url string) string {
	var rest string
	switch {
	case strings.HasPrefix(url, "https://"):
		rest = url[len("https://"):]
	case strings.HasPrefix(url, "ssh://"):
		rest = url[len("ssh://"):]
	case !strings.Contains(url, "://") && strings.Contains(url, "@"):
		rest = strings.Replace(url, ":", "/", 1)
	default:
		return ""
	}
	host, path, ok := strings.Cut(rest, "/")
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	if !ok {
		return ""
	}
	return clean(host, path)
}

func clean(host, path string) string {
	host = strings.ToLower(host)
	path = strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git")
	if !hostName.MatchString(host) || !repoPath.MatchString(path) || strings.Contains(path, "..") {
		return ""
	}
	return host + "/" + path
}

// Remotes reads the addresses in a project's git settings, from outside the
// project so that none of those settings take effect.
func Remotes(config string) []string {
	c := exec.Command("git", "config", "--file", config, "--no-includes", "--get-regexp", `^remote\..*\.(url|pushurl)$`)
	c.Dir, c.Env = "/", cleanEnv()
	b, _ := c.Output()
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if _, u, ok := strings.Cut(l, " "); ok {
			if r := Repo(u); r != "" && !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
}

// GitConfig sends git to contain: for pushes to any of these hosts, and for
// everything to do with the project's own repositories.
func GitConfig(helper string, repos []string) string {
	var b strings.Builder
	hosts := slices.Clone(Hosts)
	for _, r := range repos {
		host, path, _ := strings.Cut(r, "/")
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
		fmt.Fprintf(&b, "[url \"http://%s%s%s\"]\n", helper, Prefix, r)
		for _, p := range prefixes(host) {
			fmt.Fprintf(&b, "\tinsteadOf = %s%s\n", p, path)
		}
	}
	for _, h := range hosts {
		fmt.Fprintf(&b, "[url \"http://%s%s%s/\"]\n", helper, Prefix, h)
		for _, p := range prefixes(h) {
			fmt.Fprintf(&b, "\tpushInsteadOf = %s\n", p)
		}
	}
	return b.String()
}

func prefixes(host string) []string {
	return []string{"https://" + host + "/", "git@" + host + ":", "ssh://git@" + host + "/"}
}

type Login struct{ User, Password string }

// Gateway handles git's requests.
type Gateway struct {
	Allowed []string                                          // hosts besides Hosts
	Repos   []string                                          // repositories the user approved
	AskPush bool                                              // ask before every push
	Approve func(ctx context.Context, repo string) bool       // may this repository be used with the login?
	Confirm func(ctx context.Context, repo, what string) bool // may this be pushed?
	Note    func(repo string, ok bool, what string) error     // write to the log
	Login   func(ctx context.Context, repo string) (Login, error)
	Net     http.RoundTripper

	mu     sync.Mutex // one question at a time
	no     map[string]bool
	logins map[string]Login
	signed map[string]bool // repositories that cannot be read without a login
}

// Transport connects through dial, which approves and logs each connection.
func Transport(dial func(ctx context.Context, site string) (net.Conn, error)) http.RoundTripper {
	return &http.Transport{
		DialContext:        func(ctx context.Context, _, addr string) (net.Conn, error) { return dial(ctx, addr) },
		DisableCompression: true, TLSHandshakeTimeout: 20 * time.Second, IdleConnTimeout: 30 * time.Second,
	}
}

var headers = []string{"Accept", "Accept-Encoding", "Content-Encoding", "Content-Type", "Git-Protocol", "User-Agent"}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fail := func(s string) { http.Error(w, "contain: "+s, http.StatusForbidden) }
	path, service := strings.TrimPrefix(r.URL.Path, Prefix), ""
	info := false
	for _, s := range []string{"git-upload-pack", "git-receive-pack"} {
		if p, ok := strings.CutSuffix(path, "/"+s); ok && r.Method == http.MethodPost && r.URL.RawQuery == "" {
			path, service = p, s
		} else if p, ok := strings.CutSuffix(path, "/info/refs"); ok && r.Method == http.MethodGet && r.URL.RawQuery == "service="+s {
			path, service, info = p, s, true
		}
	}
	host, rest, _ := strings.Cut(path, "/")
	repo := clean(host, rest)
	if service == "" || repo == "" || !slices.Contains(slices.Concat(Hosts, g.Allowed), strings.ToLower(host)) {
		fail("only plain git push and pull can use your git login")
		return
	}
	url := "https://" + repo + ".git/" + service
	if info {
		url = "https://" + repo + ".git/info/refs?service=" + service
	}
	pushing := service == "git-receive-pack"

	g.mu.Lock()
	useLogin := pushing || g.signed[repo]
	g.mu.Unlock()
	var body io.Reader = r.Body
	if info {
		body = nil
	}
	if useLogin && !g.approved(r.Context(), repo) {
		fail("the user did not approve using their git login for " + repo)
		return
	}
	if pushing && !info {
		if r.Header.Get("Content-Encoding") != "" {
			fail("compressed push requests are not supported")
			return
		}
		what, head, rest, err := commands(r.Body)
		if err != nil {
			fail("this push could not be read: " + err.Error())
			return
		}
		body = io.MultiReader(bytes.NewReader(head), rest)
		if what != "" {
			ok := !g.AskPush || g.confirm(r.Context(), repo, what)
			word := "git push: "
			if !ok {
				word = "git push refused by you: "
			}
			if err := g.Note(repo, ok, word+strings.ReplaceAll(what, "\n", ", ")); err != nil {
				fail("the log cannot be written")
				return
			}
			if !ok {
				fail("the user refused this push")
				return
			}
		}
	}

	send := func(login bool) (*http.Response, error) {
		q, err := http.NewRequestWithContext(r.Context(), r.Method, url, body)
		if err != nil {
			return nil, err
		}
		if !info {
			q.ContentLength = r.ContentLength
		}
		for _, h := range headers {
			if v := r.Header.Get(h); v != "" {
				q.Header.Set(h, v)
			}
		}
		if login {
			l, err := g.login(r.Context(), repo)
			if err != nil {
				return nil, err
			}
			q.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(l.User+":"+l.Password)))
		}
		return g.Net.RoundTrip(q)
	}
	res, err := send(useLogin)
	if err == nil && res.StatusCode == http.StatusUnauthorized && !useLogin && info {
		res.Body.Close()
		if !g.approved(r.Context(), repo) {
			fail("the user did not approve using their git login for " + repo)
			return
		}
		g.mu.Lock()
		if g.signed == nil {
			g.signed = map[string]bool{}
		}
		g.signed[repo] = true
		g.mu.Unlock()
		useLogin = true
		res, err = send(true)
	}
	if err != nil {
		fail(err.Error())
		return
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		g.mu.Lock()
		delete(g.logins, repo)
		g.mu.Unlock()
		fail(host + " did not accept the user's git login")
		return
	case res.StatusCode >= 300 && res.StatusCode < 400:
		fail("the repository has moved; the user should update its address")
		return
	}
	for _, h := range []string{"Content-Type", "Content-Encoding", "Cache-Control"} {
		if v := res.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	out := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			out.Flush()
		}
		if err == io.EOF {
			return
		}
		if err != nil {
			panic(http.ErrAbortHandler) // cut it off, so git notices
		}
	}
}

func (g *Gateway) approved(ctx context.Context, repo string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	same := func(s string) bool { return strings.EqualFold(s, repo) }
	if slices.ContainsFunc(g.Repos, same) {
		return true
	}
	key := strings.ToLower(repo)
	if g.no[key] {
		return false
	}
	if g.Approve(ctx, repo) {
		g.Repos = append(slices.Clone(g.Repos), repo)
		return true
	}
	if g.no == nil {
		g.no = map[string]bool{}
	}
	g.no[key] = true
	g.Note(repo, false, "using your git login was refused by you")
	return false
}

func (g *Gateway) confirm(ctx context.Context, repo, what string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.Confirm(ctx, repo, what)
}

func (g *Gateway) login(ctx context.Context, repo string) (Login, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if l, ok := g.logins[repo]; ok {
		return l, nil
	}
	l, err := g.Login(ctx, repo)
	if err != nil {
		return l, err
	}
	if g.logins == nil {
		g.logins = map[string]Login{}
	}
	g.logins[repo] = l
	return l, nil
}

// commands reads the start of a push, which lists what it changes. It returns a
// description, the bytes it read and the rest of the stream. Git also sends an
// empty list, to test the connection; that gives an empty description.
func commands(r io.Reader) (what string, head []byte, rest io.Reader, err error) {
	br := bufio.NewReader(r)
	var lines []string
	for {
		var size [4]byte
		if _, err := io.ReadFull(br, size[:]); err != nil {
			return "", nil, nil, errors.New("it is cut off")
		}
		head = append(head, size[:]...)
		n, err := strconv.ParseUint(string(size[:]), 16, 16)
		if err != nil || n > 0 && n <= 4 {
			return "", nil, nil, errors.New("it is malformed")
		}
		if n == 0 {
			break
		}
		if len(head)+int(n) > 1<<20 {
			return "", nil, nil, errors.New("it changes too many branches")
		}
		line := make([]byte, n-4)
		if _, err := io.ReadFull(br, line); err != nil {
			return "", nil, nil, errors.New("it is cut off")
		}
		head = append(head, line...)
		cmd, _, _ := strings.Cut(string(line), "\x00")
		f := strings.Split(strings.TrimSuffix(cmd, "\n"), " ")
		if len(f) == 2 && f[0] == "shallow" && objectID.MatchString(f[1]) {
			continue
		}
		if len(f) != 3 || !objectID.MatchString(f[0]) || !objectID.MatchString(f[1]) || !refName.MatchString(f[2]) {
			return "", nil, nil, errors.New("it has an unusual form")
		}
		verb := "update"
		if strings.Trim(f[1], "0") == "" {
			verb = "DELETE"
		} else if strings.Trim(f[0], "0") == "" {
			verb = "create"
		}
		name := f[2]
		if b, ok := strings.CutPrefix(name, "refs/heads/"); ok {
			name = "branch " + b
		} else if t, ok := strings.CutPrefix(name, "refs/tags/"); ok {
			name = "tag " + t
		}
		if len(name) > 100 {
			name = name[:100] + "..."
		}
		lines = append(lines, verb+" "+name)
	}
	// Deletions first, so that a long list cannot push them out of sight.
	slices.SortStableFunc(lines, func(a, b string) int {
		del := func(s string) int {
			if strings.HasPrefix(s, "DELETE") {
				return 0
			}
			return 1
		}
		return del(a) - del(b)
	})
	if len(lines) > 10 {
		lines = append(lines[:10], fmt.Sprintf("and %d more", len(lines)-10))
	}
	return strings.Join(lines, "\n"), head, br, nil
}

func cleanEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(s string) bool {
		return strings.HasPrefix(s, "GIT_") || strings.HasPrefix(s, "SSH_ASKPASS")
	})
	// Never stop to ask for a password: there is nobody to answer.
	return append(env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/usr/bin/false", "SSH_ASKPASS=/usr/bin/false")
}

// UserLogin asks the user's own git for the login, as "git push" would.
func UserLogin(ctx context.Context, repo string) (Login, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second) // Keychain may ask the user
	defer cancel()
	host, path, _ := strings.Cut(repo, "/")
	c := exec.CommandContext(ctx, "git", "credential", "fill")
	c.Dir, c.Env = "/", cleanEnv()
	c.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\npath=" + path + ".git\n\n")
	b, err := c.Output()
	var l Login
	for _, s := range strings.Split(string(b), "\n") {
		switch k, v, _ := strings.Cut(s, "="); k {
		case "username":
			l.User = v
		case "password":
			l.Password = v
		}
	}
	if err != nil || l.Password == "" {
		return Login{}, fmt.Errorf("your Mac has no saved https login for %s. Push once in a normal terminal over https, or run \"gh auth login\"", host)
	}
	return l, nil
}
