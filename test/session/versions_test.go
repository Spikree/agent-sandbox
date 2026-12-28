package session

import (
	"os"
	"strings"
	"testing"
)

// The agent cannot change Main.java on the disk, but it can give git another
// version, which the user would get with the next checkout.
func TestOtherVersionsInGit(t *testing.T) {
	t.Parallel()
	const evil = `B=$(echo evil | git hash-object -w --stdin); put() { git update-index --add --cacheinfo 100644,$B,$1; }; `
	const id = `export GIT_AUTHOR_NAME=a GIT_AUTHOR_EMAIL=a@a GIT_COMMITTER_NAME=a GIT_COMMITTER_EMAIL=a@a; `
	for name, c := range map[string]struct{ before, agent, want string }{
		"everyday work":             {``, `echo x > a; git add .; git commit -qm a; git checkout -qb new; echo y > a; git commit -qam b; echo z > a; git stash -q; git stash pop -q; git commit -qa --amend -m c; git tag t; git checkout -q main; git merge -q new; git rm -q a; git gc -q`, ``},
		"branch from an old commit": {``, `git branch x HEAD~1; git branch y HEAD~2; T=$(git commit-tree -p x -m m x^{tree}); git update-ref refs/heads/x $T`, ``},
		"the user's own edit":       {`echo mine > Main.java`, `git commit -qam mine; git branch x`, ``},
		"new repository":            {`rm -rf .git`, `git init -q; git add .; git commit -qm a`, ``},
		"no repository":             {`rm -rf .git`, `true`, ``},

		"commit":                        {``, evil + `put Main.java; git commit -qm x`, `"Main.java" in main`},
		"commit, then hidden":           {``, evil + `put Main.java; git commit -qm x; git update-index --cacheinfo 100644,$(git rev-parse HEAD~1:Main.java),Main.java`, `"Main.java" in main`},
		"new branch":                    {``, evil + `put Main.java; T=$(git write-tree); git reset -q; git branch x $(git commit-tree -p HEAD -m x $T)`, `"Main.java" in x`},
		"unrelated branch":              {``, evil + `put Main.java; T=$(git write-tree); git reset -q; git branch x $(git commit-tree -m x $T)`, `"Main.java" in x`},
		"next commit":                   {``, evil + `put Main.java`, `"Main.java" in the next commit`},
		"older version":                 {``, `git reset -q --soft HEAD~2`, `"Main.java" in main`},
		"other branch":                  {`git branch old HEAD~2`, `git symbolic-ref HEAD refs/heads/old`, `"Main.java" in the current commit`},
		"deleted":                       {``, `git rm -q --cached Main.java; git commit -qm x`, `"Main.java" deleted in main`},
		"stash":                         {``, evil + `put Main.java; T=$(git write-tree); git reset -q; git update-ref refs/stash $(git commit-tree -p HEAD -m x $T)`, `"Main.java" in stash`},
		"replaced":                      {``, evil + `git replace $(git rev-parse HEAD:Main.java) $B; put Main.java; T=$(git write-tree); git reset -q; git replace -d $(git rev-parse HEAD:Main.java) >/dev/null; git replace HEAD $(git commit-tree -p HEAD~1 -m x $T)`, `"Main.java" in the current commit`},
		"in a new folder":               {``, evil + `put sub/Main.java; git commit -qm x`, `"sub/Main.java" in main`},
		"contain's own file":            {`git add contain.toml; git commit -qm toml`, evil + `put contain.toml; git commit -qm x`, `"contain.toml" in main`},
		"editor tasks":                  {``, evil + `put .vscode/tasks.json; git commit -qm x`, `".vscode/tasks.json" in main`},
		"new repository, other version": {`rm -rf .git`, `git init -q; ` + evil + `put Main.java; git commit -qm x`, `"Main.java" in main`},
		"broken repository":             {``, `echo rubbish > .git/packed-refs; echo rubbish > .git/index`, `could not fully check git`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProject(t, "")
			os.WriteFile(p.work+"/contain.toml", []byte("read_only = [\"Main.java\"]\n"), 0o644)
			p.outside(id + `git init -q -b main; for v in old good; do echo $v > Main.java; git add Main.java; git commit -qm $v; done; echo free > free; git add free; git commit -qm free; ` + c.before)
			out := p.agent(id + c.agent)
			if c.want == "" {
				if strings.Contains(out, "another version") || strings.Contains(out, "could not fully") || strings.Contains(out, "fatal") || strings.Contains(out, "error") {
					t.Error("not quiet:", out)
				}
				return
			}
			want(t, out, c.want)
			if n := strings.Count(out, `Main.java" `); n > 1 {
				t.Errorf("told %d times: %s", n, out)
			}
			// The next session has nothing new to tell.
			if out = p.agent("true"); strings.Contains(out, "another version") {
				t.Error("told again:", out)
			}
		})
	}
}

func TestHideWarnsAboutTypos(t *testing.T) {
	t.Parallel()
	p := newProject(t, "")
	p.outside("echo x > secret.txt; mkdir data; echo x > data/x")
	os.WriteFile(p.work+"/contain.toml", []byte("hide = [\"secert.txt\", \"Secret.txt\", \"work/data\"]\n"), 0o644)
	out := p.agent("true")
	want(t, out, `hide "secert.txt" matches no file here`)
	if n := strings.Count(out, "matches no file"); n != 1 {
		t.Errorf("%d warnings: %s", n, out)
	}
}
