package session

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const npmSites = "unknown_sites = \"block\"\nallow_sites = [\"registry.npmjs.org\", \"pypi.org\", \"files.pythonhosted.org\"]\n"

func need(t *testing.T, tools ...string) {
	for _, x := range tools {
		if _, err := exec.LookPath(x); err != nil {
			t.Skip(x + " is not installed")
		}
	}
}

func online(t *testing.T) {
	if exec.Command("curl", "-sSf", "-m", "8", "-o", "/dev/null", "https://registry.npmjs.org/is-odd").Run() != nil {
		t.Skip("no internet")
	}
}

const server = `const http=require('http');const [,,host,port]=process.argv;const s=http.createServer((q,r)=>r.end('hi'));
s.on('error',e=>{console.log('LISTEN',e.code);process.exit(1)});
s.listen(+port||0,host||undefined,async()=>{const u='http://localhost:'+s.address().port;try{const r=await fetch(u);const g=await new Promise((y,n)=>http.get(u,x=>y(x.statusCode)).on('error',n));console.log('SERVED',r.status,g)}catch(e){console.log('CONNECT',e.cause||e)}process.exit()})`

func TestDevServers(t *testing.T) {
	need(t, "node")
	t.Parallel()
	p := newProject(t, "")
	os.WriteFile(p.work+"/s.js", []byte(server), 0o644)
	out := p.agent(`node s.js 127.0.0.1; node s.js 0.0.0.0; node s.js ""; node s.js localhost; node s.js localhost 3917`)
	if n := strings.Count(out, "SERVED 200 200"); n != 5 {
		t.Errorf("%d of 5 servers worked: %s", n, out)
	}
	off := newProject(t, "[features]\nlocal_servers = false\n")
	os.WriteFile(off.work+"/s.js", []byte(server), 0o644)
	want(t, off.agent("node s.js 127.0.0.1"), "LISTEN EPERM")
}

// The user opens the agent's dev server in a browser outside the lock.
func TestUserCanVisitTheServer(t *testing.T) {
	need(t, "node")
	t.Parallel()
	p := newProject(t, "")
	c := p.cmd(`node -e "require('http').createServer((q,r)=>r.end('from the agent')).listen(3918)"`)
	c.Start()
	defer func() { c.Process.Signal(os.Interrupt); c.Wait() }()
	for range 50 {
		time.Sleep(100 * time.Millisecond)
		if b, err := exec.Command("curl", "-s", "http://localhost:3918").Output(); err == nil {
			want(t, string(b), "from the agent")
			return
		}
	}
	t.Error("not reachable")
}

func TestViteWithReload(t *testing.T) {
	need(t, "node", "npm")
	online(t)
	t.Parallel()
	p := newProject(t, npmSites)
	os.WriteFile(p.work+"/.env", []byte("VITE_A=1"), 0o644)
	script := `[ -d node_modules ] || { npm init -y >/dev/null; npm i vite >/dev/null 2>&1; }; echo '<h1>x</h1>' > index.html; echo 'export default {}' > vite.config.js
npx vite --port 3919 > log 2>&1 & sleep 2.5; curl -s -o /dev/null -w 'PAGE %{http_code}\n' http://localhost:3919/; echo '<h1>y</h1>' > index.html; sleep 1; cat log; echo "PIDS $(lsof -ti:3919 | wc -l)"; pkill -f vite; sleep 0.5; curl -s http://localhost:3919 || echo STOPPED`
	out := p.agent(script)
	want(t, out, "stays hidden", "contain show .env")
	c := exec.Command(p.contain, "show", ".env")
	c.Dir, c.Env = p.work, p.cmd("").Env
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	want(t, p.agent(script), "PAGE 200", "page reload", "PIDS        1", "STOPPED")
}

func TestPython(t *testing.T) {
	need(t, "python3")
	online(t)
	t.Parallel()
	p := newProject(t, npmSites)
	want(t, p.agent(`python3 -m venv v && v/bin/pip install -q six 2>&1 && v/bin/python -c 'import six, socket; print("PY-OK", socket.gethostbyname("localhost"))'`), "PY-OK 127.0.0.1")
}

func TestToolsInsideTheLock(t *testing.T) {
	need(t, "node")
	t.Parallel()
	marker := fmt.Sprint("outsider-", os.Getpid())
	o := exec.Command("/bin/bash", "-c", "exec -a "+marker+" sleep 20")
	o.Start()
	defer func() { o.Process.Kill(); o.Wait() }()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	out := newProject(t, "").agent(fmt.Sprintf(`sleep 33 & ps aux | grep -q 'sleep 33' && echo PS-OK; ps aux | grep outsider- | grep -v grep && echo SEES-OUTSIDER
[ "$(pgrep sleep)" = "$!" ] && echo PGREP-OK; pkill sleep; sleep 0.2; pgrep sleep || echo PKILL-OK; lsof -ti:%d && echo SEES-PORT
open http://localhost:%d; open https://example.com; open -a Calculator; bash -lc 'command -v ps'; brew --version | head -1; [ -n "$(ls /tmp/. 2>/dev/null)" ] && echo SEES-TMP; cat ~/.claude/CLAUDE.md | head -2`, port, port))
	want(t, out, "PS-OK", "PGREP-OK", "PKILL-OK", ".contain-bin/ps", "nothing you started", "only http://localhost", "You are running inside contain", "Homebrew")
	for _, bad := range []string{"SEES-", "\nopened"} {
		if strings.Contains(out, bad) {
			t.Errorf("%s in: %s", bad, out)
		}
	}
}

// Another program, such as a database, only after "contain port".
func TestOpeningAPort(t *testing.T) {
	need(t, "node")
	t.Parallel()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	p := newProject(t, "")
	try := `node -e "require('net').connect(` + port + `,'localhost').on('connect',()=>{console.log('REACHED');process.exit()}).on('error',e=>console.log(e.code))"`
	if out := p.agent(try); strings.Contains(out, "REACHED") {
		t.Error("open without approval:", port, out)
	}
	c := exec.Command(p.contain, "port", port)
	c.Dir, c.Env = p.work, p.cmd("").Env
	c.Run()
	want(t, p.agent(try), "REACHED")
}
