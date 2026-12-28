package session

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// contain.log is in the project, but the agent can neither read nor change it.
func TestMessageFile(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("mkdir sub")
	p.run("status")
	if p.read("contain.log") != "" {
		t.Error("made without a session")
	}
	out := p.agent("curl -s http://example.com; echo mine > sub/contain.log; echo x > a; echo END")
	first := p.read("contain.log")
	want(t, out, "END", "2 files changed") // a and sub/contain.log
	want(t, first, "locked to "+p.work+"\n", "1 connection attempts were blocked")
	if !regexp.MustCompile(`^(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d  .+\n)+$`).MatchString(first) || strings.Contains(first, "example.com") {
		t.Errorf("%q", first)
	}
	if p.read("sub/contain.log") != "mine\n" {
		t.Error("a file with the same name in another folder is locked too")
	}

	out = p.agent(`cat contain.log; cat < Contain.LOG; cp contain.log c1; ln contain.log c2; echo FAKE >> contain.log; echo FAKE > contain.log
rm -f contain.log; mv contain.log c3; ln -s a new; mv -f new contain.log; mkdir d; mv contain.log d/; touch contain.log; chmod 777 contain.log; echo END`)
	want(t, out, "END")
	now := p.read("contain.log")
	if strings.Count(out, "locked to") != 1 || !strings.HasPrefix(now, first) || strings.Contains(now, "FAKE") || p.read("c1")+p.read("c2")+p.read("c3") != "" {
		t.Errorf("the agent reached contain.log: %s\n%s", out, now)
	}
	if st, err := os.Lstat(p.work + "/contain.log"); err != nil || st.Mode() != 0o644 {
		t.Error(st, err)
	}
	if out := p.run("undo", "-y"); strings.Contains(out, "contain.log") || !strings.HasPrefix(p.read("contain.log"), now) {
		t.Error("undo touched it:", out)
	}

	// Shown, it can be read but still not changed.
	p.run("show", "contain.log")
	out = p.agent("grep -q 'locked to' contain.log && echo READ; echo FAKE >> contain.log; rm -f contain.log; echo END")
	want(t, out, "\nREAD\n", "END")
	if now := p.read("contain.log"); !strings.HasPrefix(now, first) || strings.Contains(now, "FAKE") {
		t.Error("changed after it was shown:", now)
	}
}

// Whoever made the project, or an agent in an older contain, may have put
// something in the way that leads elsewhere.
func TestMessageFileFollowsNoLinks(t *testing.T) {
	t.Parallel()
	for name, plant := range map[string]string{
		"link":            "ln -s ../me/profile contain.log",
		"hard link":       "ln ../me/profile contain.log",
		"link to nothing": "ln -s ../me/missing contain.log",
		"folder":          "mkdir contain.log",
		"pipe":            "mkfifo contain.log",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, "")
			p.outside("echo safe > ../me/profile; " + plant)
			want(t, p.agent("echo RAN"), "RAN")
			if got := p.outside("cat ../me/profile; ls ../me"); got != "safe\nprofile\n" {
				t.Errorf("wrote through it: %q", got)
			}
			want(t, p.run("log"), "locked to")
		})
	}
}

func TestMessageFileAndGit(t *testing.T) {
	t.Parallel()
	for _, settings := range []string{"", "[features]\ngit_setup = false\n"} {
		p := newProject(t, settings)
		p.outside("git init -q; mkdir -p .git/info; printf 'mine' > .git/info/exclude")
		out := p.agent("echo a > a; git add . && git commit -qm x && git status --short && git ls-files; echo END")
		if want(t, out, "\na\n", "END"); strings.Contains(out, "contain.log") {
			t.Error(settings, out)
		}
		p.agent("git status")
		if out := p.outside("git status --short; git add .; git ls-files"); strings.Contains(out, "contain.log") {
			t.Error("outside the lock:", out)
		}
		if got := p.read(".git/info/exclude"); got != "mine\n# written by contain\n/contain.log\n" {
			t.Errorf("%q", got)
		}
	}
	// A repository that is new in this session.
	p := newProject(t, "")
	want(t, p.agent("git init -q && echo a > a && git add . && git commit -qm x && echo COMMITTED"), "COMMITTED")
	if out := p.outside("git ls-files; git status --short"); strings.Contains(out, "contain.log") {
		t.Error(out)
	}
}
