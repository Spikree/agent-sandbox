package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"contain/internal/ask"
)

func connect(t *testing.T, port int, target string) (int, net.Conn) {
	t.Helper()
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	r, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	return r.StatusCode, c
}

func start(t *testing.T, p *Policy) (*Proxy, *bytes.Buffer, int) {
	var log bytes.Buffer
	px := &Proxy{Policy: p, Log: &log, allowThisMac: true}
	port, err := px.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(px.Close)
	return px, &log, port
}

func echo(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() { b := make([]byte, 64); n, _ := c.Read(b); c.Write(b[:n]); c.Close() }()
		}
	}()
	return l.Addr().String()
}

func TestApprovedSiteWorksAndIsLogged(t *testing.T) {
	site := echo(t)
	_, log, port := start(t, &Policy{Unknown: "block", Sites: []string{site}})
	code, c := connect(t, port, site)
	if code != 200 {
		t.Fatal(code)
	}
	c.Write([]byte("ping"))
	b := make([]byte, 4)
	if _, err := c.Read(b); err != nil || string(b) != "ping" {
		t.Fatal(string(b), err)
	}
	if !strings.Contains(log.String(), `"allowed":true`) {
		t.Fatal(log.String())
	}
}

// An agent that gives up while the pop-up is open must not look like a problem
// with the site.
func TestGivingUpIsLoggedAsSuch(t *testing.T) {
	var log bytes.Buffer
	ctx, giveUp := context.WithCancel(context.Background())
	px := &Proxy{Log: &log, Policy: &Policy{Unknown: "ask", Ask: func(context.Context, string, bool) ask.Answer {
		giveUp()
		return ask.Once
	}}}
	if _, err := px.Connect(ctx, "example.com:443"); err == nil {
		t.Fatal("connected")
	}
	if !strings.Contains(log.String(), "stopped waiting") {
		t.Error(log.String())
	}
}

func TestThisMacIsNeverReachable(t *testing.T) {
	site := echo(t)
	_, port, _ := net.SplitHostPort(site)
	px, log, pp := start(t, &Policy{Unknown: "allow", OwnNetwork: true, Sites: []string{site, "localhost:" + port}})
	px.allowThisMac = false
	for _, target := range []string{site, "localhost:" + port, "[::1]:" + port, "[::ffff:127.0.0.1]:" + port, "0.0.0.0:" + port} {
		if code, _ := connect(t, pp, target); code != 403 {
			t.Errorf("%s: %d", target, code)
		}
	}
	if strings.Contains(log.String(), `"allowed":true`) {
		t.Fatal(log.String())
	}
}

func TestPrivate(t *testing.T) {
	for a, want := range map[string]bool{"10.1.1.1": true, "192.168.1.1": true, "169.254.169.254": true, "100.64.0.1": true, "::ffff:10.0.0.1": true,
		"fe80::1": true, "fd00::1": true, "64:ff9b::a00:1": true, "224.0.0.1": true, "1.1.1.1": false, "2606:4700::1111": false} {
		if private(netip.MustParseAddr(a)) != want {
			t.Errorf("%s: want private=%v", a, want)
		}
	}
}

func TestNoLogNoConnection(t *testing.T) {
	site := echo(t)
	px := &Proxy{Policy: &Policy{Unknown: "block", Sites: []string{site}}, Log: badWriter{}, allowThisMac: true}
	port, _ := px.Start()
	defer px.Close()
	if code, _ := connect(t, port, site); code != 503 {
		t.Fatal(code)
	}
}

type badWriter struct{}

func (badWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestDecisions(t *testing.T) {
	asked := 0
	answer := ask.Block
	var saved []string
	p := &Policy{Unknown: "ask", Sites: []string{"*.good.com:443"},
		Ask:  func(context.Context, string, bool) ask.Answer { asked++; return answer },
		Save: func(s string) error { saved = append(saved, s); return nil }}
	d := func(s string) bool { ok, _ := p.Decide(context.Background(), s); return ok }
	if !d("a.good.com:443") || d("a.good.com:80") || d("evilgood.com:443") {
		t.Fatal("wildcard")
	}
	asked, p.refusals, p.session = 0, 0, nil
	if d("x.com:443") || d("x.com:443") || asked != 1 {
		t.Fatal("a refusal must be remembered, asked", asked)
	}
	answer = ask.Once
	if !d("y.com:443") || !d("y.com:443") || asked != 2 || len(saved) != 0 {
		t.Fatal("once")
	}
	answer = ask.Always
	if !d("z.com:443") || len(saved) != 1 {
		t.Fatal("always")
	}
	answer, asked = ask.Block, 0
	for i := range 10 {
		d(fmt.Sprintf("n%d.com:443", i))
	}
	if asked != maxRefusals {
		t.Fatal("pop-ups must stop after repeated refusals, asked", asked)
	}
}

func TestOwnNetworkNeedsItsOwnYes(t *testing.T) {
	asked, answer := 0, ask.Block
	p := &Policy{Unknown: "allow", OwnNetwork: true, Ask: func(_ context.Context, _ string, own bool) ask.Answer {
		if !own {
			t.Error("not marked as own network")
		}
		asked++
		return answer
	}}
	d := func(s string) bool { ok, _ := p.Decide(context.Background(), s); return ok }
	if !d("example.com:443") || asked != 0 {
		t.Fatal("ordinary sites must not ask when all are allowed")
	}
	if d("192.168.1.1:80") || asked != 1 {
		t.Fatal("own network must ask")
	}
	answer = ask.Once
	if !d("192.168.1.2:80") {
		t.Fatal("a yes must count")
	}
	p.OwnNetwork = false
	if d("192.168.1.3:80") || asked != 2 {
		t.Fatal("home_network = false must block without asking")
	}
	p = &Policy{Unknown: "block", OwnNetwork: true, Ask: p.Ask}
	if d("192.168.1.4:80") {
		t.Fatal("block must block")
	}
	for a, want := range map[string]bool{"127.0.0.1": true, "::1": true, "169.254.169.254": true, "0.0.0.0": true, "::ffff:127.0.0.1": true, "192.168.1.1": false, "10.0.0.1": false, "8.8.8.8": false} {
		if unreachable(netip.MustParseAddr(a)) != want {
			t.Errorf("%s: want unreachable=%v", a, want)
		}
	}
}
