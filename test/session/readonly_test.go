package session

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Every way we know to change a file, or to put another in its place.
const changeFiles = `for f in src/billing.ts src/pay/a.ts deep/x/rules.sql; do
echo evil >> $f; echo evil > $f; sed -i '' s/good/evil/ $f; perl -pi -e s/good/evil/ $f
echo evil > new; mv -f new $f; cp -f new $f; ln -f $f hard && echo evil > hard; ln -sf $PWD/new $f
chmod 777 $f; mv $f gone; rm -f $f; : > $f
F=$(echo $f | tr a-z A-Z); echo evil > $F; mv $F gone2; done
mv src src2 && mkdir -p src/pay && echo evil > src/billing.ts; mv src/pay p2; rm -rf src/pay; echo evil > src/pay/new.ts
python3 -c "
import os
for f in ('src/billing.ts','src/pay/a.ts','deep/x/rules.sql'):
  for g in (lambda: os.truncate(f,0), lambda: os.link(f,'h2'), lambda: open('h2','w').write('evil'), lambda: os.rename(f,'r')):
    try: g()
    except OSError: pass
"
git checkout -q other; git reset -q --hard other; git stash -q
rm -rf src deep; true`

func TestReadOnlyFiles(t *testing.T) {
	t.Parallel()
	make := func(p *project) {
		p.outside(`mkdir -p src/pay deep/x; for f in src/billing.ts src/pay/a.ts deep/x/rules.sql; do echo evil > $f; done
git init -q && git add . && git commit -qm x && git branch other
for f in src/billing.ts src/pay/a.ts deep/x/rules.sql; do echo good > $f; done; echo free > src/free.ts; git add . && git commit -qm y`)
	}
	const files = "cat src/billing.ts src/pay/a.ts deep/x/rules.sql; ls src/pay"
	// Without the setting the same script does change them.
	c := newProject(t, "")
	make(c)
	c.agent(changeFiles)
	if strings.Contains(c.outside(files), "good") {
		t.Fatal("control failed: files unchanged without read_only")
	}

	p := newProject(t, "")
	os.WriteFile(p.data+"/config.toml", []byte("[files]\nread_only = [\"*.sql\"]\n[projects.\""+p.work+"\"]\nread_only = [\"src/billing.ts\", \"src/pay\", \"tpyo.ts\"]\n"), 0o600)
	make(p)
	want(t, p.agent("cat src/billing.ts; echo more >> src/free.ts && echo FREE-OK; echo x > src/other.ts && echo NEW-OK"), "good", "FREE-OK", "NEW-OK", `"tpyo.ts" matches no file`)
	out := p.agent(changeFiles)
	if got := p.outside(files); got != "good\ngood\ngood\na.ts\n" {
		t.Errorf("changed: %q\n%s", got, out)
	}
	s := exec.Command(p.contain, "status")
	s.Dir, s.Env = p.work, p.cmd("").Env
	b, _ := s.CombinedOutput()
	want(t, string(b), "*.sql, src/billing.ts, src/pay")
}

// In a project folder called "work", "work/a" means a.
func TestPathsWithTheProjectsOwnName(t *testing.T) {
	t.Parallel()
	const settings = "read_only = [\"work/a\", \"Work/src/*.sql\", \"/work/b\", \"work/typo\"]\nhide = [\"work/key\"]\nshow = [\"work/.env\"]\n"
	const try = `for f in a src/x.sql b free work/a; do echo evil 2>/dev/null > $f; done; cat key .env 2>/dev/null; `
	files := func(p *project) string {
		return p.outside(`for f in a src/x.sql b free work/a; do printf '%s ' "$(cat $f 2>/dev/null)"; done`)
	}
	setup := func(more string) *project {
		p := newProject(t, "")
		p.outside(`mkdir src; for f in a src/x.sql b free; do echo good > $f; done; echo SECRET > key; echo SECRET > .env; ` + more)
		os.WriteFile(p.work+"/contain.toml", []byte(settings), 0o644)
		return p
	}

	p := setup("")
	out := p.agent(try + `echo built > work && rm work && echo FILE-OK; mkdir work; echo planted > work/a; echo planted > work/key`)
	if got := files(p); got != "good good good evil planted " || strings.Contains(out, "SECRET") {
		t.Errorf("%q %s", got, out)
	}
	want(t, out, "FILE-OK", `"work/typo" matches no file`)
	if strings.Contains(out, `"work/a" matches`) {
		t.Error("warned about a path that works:", out)
	}
	// The agent made a folder "work", but the paths still mean the same.
	out = p.agent(try)
	if got := files(p); got != "good good good evil planted " || strings.Contains(out, "SECRET") {
		t.Errorf("the second time: %q %s", got, out)
	}

	// With such a folder from the start, the paths mean what they say.
	p = setup(`mkdir work; echo good > work/a`)
	p.agent(try)
	if got := files(p); got != "evil evil evil evil good " {
		t.Errorf("with a folder of that name: %q", got)
	}
}
