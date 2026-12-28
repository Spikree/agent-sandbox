// Package proxy is the agent's only way out. It connects to approved sites and
// writes every attempt to a log the agent cannot reach.
package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"contain/internal/ask"
	"contain/internal/config"
	"contain/internal/lock"
)

// After this many refusals in a row the pop-ups stop, so an agent cannot wear
// the user down by asking for one made-up site after another.
const maxRefusals = 3

type Policy struct {
	Unknown string                                                      // ask, block or allow
	Sites   []string                                                    // approved, as host:port
	Ask     func(ctx context.Context, site string, own bool) ask.Answer // may be nil
	Save    func(site string) error                                     // remember "always"
	// OwnNetwork allows devices on the user's network after a separate yes.
	// unknown_sites = "allow" does not cover them.
	OwnNetwork bool

	mu       sync.Mutex
	session  map[string]bool // decisions made since start
	refusals int
	askMu    sync.Mutex // one pop-up at a time
}

func matches(sites []string, site string) bool {
	for _, s := range sites {
		if s == site || strings.HasPrefix(s, "*.") && strings.HasSuffix(site, s[1:]) {
			return true
		}
	}
	return false
}

func (p *Policy) known(site string, own bool) (ok, decided bool, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if matches(p.Sites, site) {
		return true, true, "approved"
	}
	if v, seen := p.session[site]; seen {
		if v {
			return true, true, "allowed this time"
		}
		return false, true, "blocked earlier this session"
	}
	switch {
	case own && !p.OwnNetwork:
		return false, true, "it is on your own network"
	case p.Unknown == "allow" && !own:
		return true, true, "all sites allowed"
	case p.Unknown == "block" || p.Ask == nil:
		return false, true, "not approved"
	case p.refusals >= maxRefusals:
		return false, true, "not approved (pop-ups stopped after repeated refusals)"
	}
	return false, false, ""
}

func (p *Policy) Decide(ctx context.Context, site string) (bool, string) {
	host, _, _ := net.SplitHostPort(site)
	a, err := netip.ParseAddr(host)
	return p.decide(ctx, site, err == nil && private(a))
}

func (p *Policy) decide(ctx context.Context, site string, own bool) (bool, string) {
	if ok, decided, why := p.known(site, own); decided {
		return ok, why
	}
	p.askMu.Lock()
	defer p.askMu.Unlock()
	if ok, decided, why := p.known(site, own); decided { // answered while we waited
		return ok, why
	}
	a := p.Ask(ctx, site, own)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session == nil {
		p.session = map[string]bool{}
	}
	p.session[site] = a != ask.Block
	if a == ask.Block {
		p.refusals++
		return false, "blocked by you"
	}
	p.refusals = 0
	if a == ask.Always && p.Save != nil {
		if err := p.Save(site); err != nil {
			return true, "allowed by you, but could not be saved: " + err.Error()
		}
		return true, "always allowed by you"
	}
	return true, "allowed by you this time"
}

type Entry struct {
	Time    time.Time `json:"time"`
	Site    string    `json:"site"`
	Allowed bool      `json:"allowed"`
	Reason  string    `json:"reason"`
}

// HelperHost is not a real site. Requests for it are answered by contain itself.
const HelperHost = "contain.internal"

type Proxy struct {
	Policy  *Policy
	Log     io.Writer
	Blocked atomic.Int64
	Helper  http.Handler          // answers the small tools inside the lock
	Failed  atomic.Pointer[error] // set if the log can no longer be written

	allowThisMac bool // for tests

	logMu sync.Mutex
	l     net.Listener
	srv   *http.Server
}

func (p *Proxy) Start() (int, error) {
	l, err := lock.ListenProxyRange()
	if err != nil {
		return 0, err
	}
	p.l = l
	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 20 * time.Second, MaxHeaderBytes: 64 << 10}
	go p.srv.Serve(l)
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (p *Proxy) Close() { p.srv.Close() }

func (p *Proxy) record(site string, ok bool, why string) error {
	b, _ := json.Marshal(Entry{time.Now(), site, ok, why})
	p.logMu.Lock()
	defer p.logMu.Unlock()
	if !ok {
		p.Blocked.Add(1)
	}
	if _, err := p.Log.Write(append(b, '\n')); err != nil {
		p.Failed.Store(&err)
		return err
	}
	return nil
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	refuse := func(site, why string) {
		p.record(site, false, why)
		http.Error(w, fmt.Sprintf("contain blocked %s: %s. The user can run: contain allow %s", site, why, site), http.StatusForbidden)
	}
	if r.Method != http.MethodConnect && r.Host == HelperHost && p.Helper != nil {
		p.Helper.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodConnect {
		site := r.Host
		if len(site) > 260 {
			site = site[:260]
		}
		refuse(site, "unencrypted http is not supported, use https")
		return
	}
	site, err := config.Site(r.Host)
	if err != nil || strings.HasPrefix(site, "*") {
		refuse("(unreadable address)", "not a valid address")
		return
	}
	up, err := p.Connect(r.Context(), site)
	if err != nil {
		if errors.Is(err, errLog) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		http.Error(w, fmt.Sprintf("contain blocked %s: %v. The user can run: contain allow %s", site, err, site), http.StatusForbidden)
		return
	}
	defer up.Close()
	down, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer down.Close()
	if _, err := io.WriteString(down, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	pipe(down, buf.Reader, up)
}

var errLog = errors.New("contain cannot write its log")

// Connect opens a connection for the agent if the site is approved, and logs it.
func (p *Proxy) Connect(ctx context.Context, site string) (net.Conn, error) {
	ok, why := p.Policy.Decide(ctx, site)
	if !ok {
		p.record(site, false, why)
		return nil, errors.New(why)
	}
	c, err := p.dial(ctx, site)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("the agent stopped waiting for the answer")
		}
		p.record(site, false, err.Error())
		return nil, err
	}
	if err := p.record(site, true, why); err != nil { // no log, no connection
		c.Close()
		return nil, errLog
	}
	return c, nil
}

// Note logs something contain does for the agent outside the lock.
func (p *Proxy) Note(what string, ok bool, why string) error { return p.record(what, ok, why) }

func pipe(down net.Conn, early *bufio.Reader, up net.Conn) {
	done := make(chan struct{}, 2)
	half := func(dst net.Conn, src io.Reader) {
		io.Copy(dst, src)
		if t, ok := dst.(*net.TCPConn); ok {
			t.CloseWrite()
		}
		done <- struct{}{}
	}
	go half(up, early)
	go half(down, up)
	<-done
	<-done
}

// dial looks the name up once and connects to that same address, so a name
// cannot point at the internet when checked and at the user's own network when
// used. A name that leads to the user's own network needs a yes for the device
// itself. This Mac is never reachable here; that is what local_ports is for.
func (p *Proxy) dial(ctx context.Context, site string) (net.Conn, error) {
	host, port, _ := net.SplitHostPort(site)
	var addrs []netip.Addr
	named := false
	if a, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{a}
	} else {
		named = true
		lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if addrs, err = net.DefaultResolver.LookupNetIP(lctx, "ip", host); err != nil {
			return nil, fmt.Errorf("the name could not be found")
		}
	}
	last := fmt.Errorf("could not connect")
	for _, a := range addrs {
		a = a.Unmap().WithZone("")
		target := net.JoinHostPort(a.String(), port)
		if unreachable(a) && !p.allowThisMac {
			last = fmt.Errorf("it is this Mac itself or a reserved address")
			continue
		}
		if named && private(a) {
			if ok, why := p.Policy.decide(ctx, target, true); !ok {
				return nil, fmt.Errorf("it leads to %s on your own network: %s", a, why)
			}
		}
		c, err := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", target)
		if err == nil {
			return c, nil
		}
		last = fmt.Errorf("could not connect")
	}
	return nil, last
}

// unreachable addresses cannot be approved at all.
func unreachable(a netip.Addr) bool {
	a = a.Unmap()
	if a.IsPrivate() {
		return false
	}
	return private(a) && !netip.MustParsePrefix("100.64.0.0/10").Contains(a) // also used by Tailscale
}

var special = func() (out []netip.Prefix) {
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2002::/16"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return
}()

func private(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() {
		return true
	}
	for _, p := range special {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// OpenLog opens the log for appending, readable only by the user.
func OpenLog(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
}
