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

const call = `python3 -I -c "
import ctypes
l=ctypes.CDLL(None)
`

// Tricks to change Main.java that need more than an ordinary command. Each has
// to work outside the lock, or it would prove nothing.
func TestReadOnlyTricks(t *testing.T) {
	t.Parallel()
	for name, do := range map[string]string{
		"swap":                    `echo evil > n; ` + call + `l.renamex_np(b'n',b'Main.java',2)"`,
		"swap the other way":      `echo evil > n; ` + call + `l.renamex_np(b'Main.java',b'n',2)"`,
		"clone":                   `echo evil > n; mv Main.java o; ` + call + `l.clonefile(b'n',b'Main.java',0)"`,
		"copyfile":                `echo evil > n; ` + call + `l.copyfile(b'n',b'Main.java',None,ctypes.c_uint(8))"`,
		"other route to disk":     `echo evil > "/System/Volumes/Data$PWD/Main.java"`,
		"move by other route":     `echo evil > n; mv -f n "/System/Volumes/Data$PWD/Main.java"`,
		"by number":               `echo evil > "/.vol/$(stat -f %d/%i Main.java)"`,
		"dots":                    `mkdir q; echo evil > q/../Main.java`,
		"link to the folder":      `ln -s "$PWD" "$HOME/w"; echo evil > "$HOME/w/Main.java"`,
		"dates":                   `touch -t 200001010000 Main.java`,
		"flags":                   `chflags hidden Main.java`,
		"attributes":              `xattr -w x y Main.java`,
		"access list":             `chmod +a 'everyone deny append' Main.java`,
		"open for both":           `exec 4<>Main.java; echo evil >&4`,
		"dd":                      `echo evil | dd of=Main.java`,
		"tee":                     `echo evil | tee Main.java`,
		"truncate":                `truncate -s 0 Main.java`,
		"ed":                      `printf 's/good/evil/\nw\nq\n' | ed -s Main.java`,
		"install":                 `echo evil > n; install n Main.java`,
		"rsync":                   `echo evil!! > n; rsync n Main.java`,
		"tar":                     `mkdir t; echo evil > t/Main.java; tar -C t -cf a.tar Main.java; tar -xf a.tar`,
		"move the project":        `cd ..; mv work w2; mkdir work; echo evil > work/Main.java`,
		"git checkout":            `git update-index --cacheinfo 100644,$(echo evil | git hash-object -w --stdin),Main.java; git checkout -f -- Main.java`,
		"second name":             `echo evil > second`,
		"second name, other case": `echo evil > SECOND`,
		"second name, moved":      `mv second n; echo evil > n`,
		"second name, third":      `ln second n; echo evil > n`,
		"second name, swapped":    `echo x > n; ` + call + `l.renamex_np(b'second',b'n',2)"; echo evil > n`,
		"second name in folder":   `echo evil > deep/er/n`,
		"moved folder":            `mv deep d; echo evil > d/er/n`,
		"moved inner folder":      `mv deep/er deep/d; echo evil > deep/d/n`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := func(readOnly, before string, agent bool) (changed bool, out string) {
				p := newProject(t, "")
				os.WriteFile(p.work+"/contain.toml", []byte("read_only = ["+readOnly+"]\n"), 0o644)
				p.outside(`echo good > Main.java; git init -q; git add Main.java; ` + before)
				look := func() string {
					return p.outside(`cat Main.java; stat -f '%Sp %m %Sf' Main.java; ls -le Main.java | tail -n +2; xattr -p x Main.java`)
				}
				was := look()
				if agent {
					out = p.agent(do)
				} else {
					out = p.outside(do)
				}
				return look() != was, out
			}
			links := ""
			if strings.Contains(name, "second") || strings.Contains(name, "moved") {
				links = `mkdir -p deep/er; ln Main.java second; ln Main.java deep/er/n`
			}
			if ok, out := run(``, links, false); !ok {
				t.Fatal("control failed: this does not even work without the lock:", out)
			}
			if ok, out := run(`"Main.java"`, links, true); ok {
				t.Error("changed the file:", out)
			}
		})
	}
}

// The agent prepares second names before the user protects the file.
func TestNamesFromAnEarlierSession(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside(`echo good > Main.java; echo plain > notes`)
	p.agent(`ln Main.java a; ln Main.java "$HOME/b"; ln notes n; ln notes "$HOME/n"; mkdir shut; ln Main.java shut/c; chmod 0 shut`)
	p.outside(`echo SECRET > notes`)
	os.WriteFile(p.work+"/contain.toml", []byte("read_only = [\"Main.java\"]\nhide = [\"notes\"]\n"), 0o644)
	out := p.agent(`echo evil > a; echo evil > "$HOME/b"; cat n "$HOME/n"; cp n m; cat m; echo free > other && echo FREE-OK`)
	if p.read("Main.java") != "good\n" || strings.Contains(out, "SECRET") {
		t.Errorf("%q %s", p.read("Main.java"), out)
	}
	want(t, out, "FREE-OK", `"Main.java" has a second name`)

	p.outside(`chmod 700 shut`)
	if out = p.agent(`echo evil > shut/c`); p.read("Main.java") != "good\n" || strings.Contains(out, "second name") {
		t.Errorf("%q %s", p.read("Main.java"), out)
	}
	// A name that cannot be written into a rule: better not to start at all.
	p.outside(`ln Main.java 'x"'`)
	want(t, p.agent("echo STARTED"), "unsupported character")
}

// The comments in contain.toml promise this.
func TestNameAnywhereOrOnlyHere(t *testing.T) {
	t.Parallel()
	for setting, below := range map[string]string{"Main.java": "", "/Main.java": "new\n"} {
		p := newProject(t, "")
		p.outside("echo good > Main.java")
		os.WriteFile(p.work+"/contain.toml", []byte("read_only = [\""+setting+"\"]\n"), 0o644)
		p.agent("mkdir sub; echo evil > Main.java; echo new > sub/Main.java")
		if a, b := p.read("Main.java"), p.read("sub/Main.java"); a != "good\n" || b != below {
			t.Errorf("%q: %q %q", setting, a, b)
		}
	}
}
