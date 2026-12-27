package session

import (
	"os"
	"strings"
	"testing"
)

// The lock cannot see what is inside a folder that is moved in, so contain has
// to notice it afterwards, also if it was prepared in an earlier session.
func TestPlantedRepositoryIsReported(t *testing.T) {
	t.Parallel()
	const warning = "new git repositories"
	p := newProject(t, "")
	p.outside(`git init -q; mkdir -p src lib/deep; echo code > src/a; git init -q lib/deep; git init -q lib/other`)

	out := p.agent(`cd "$HOME" && mkdir -p new old hooks && git init -q new && git init -q --bare bare && git init -q linked && echo prepared; echo x > hooks/pre-commit`)
	want(t, out, "prepared")
	if strings.Contains(out, "NOTE:") {
		t.Error("warned although nothing reached the project:", out)
	}

	out = p.agent(`mkdir -p many/new/folders; echo hi > many/new/folders/f
mv "$HOME/new" sub; mv "$HOME/bare" plain; ln -s "$HOME/linked" link
mv src "$HOME/src" && git init -q "$HOME/src" && mv "$HOME/src" src
mv lib/other lib/renamed
echo done`)
	want(t, out, "done", warning, `"sub"`, `"plain"`, `"link"`, `"src"`, `"lib/renamed"`)
	for _, no := range []string{"many", `"lib/deep"`, "/.git", "these files changed"} {
		if strings.Contains(out, no) {
			t.Errorf("should not mention %s: %s", no, out)
		}
	}

	// The same repository, now with other hooks.
	out = p.agent(`mv lib/deep "$HOME/deep" && rm -rf "$HOME/deep/.git/hooks" && mv "$HOME/hooks" "$HOME/deep/.git/hooks" && mv "$HOME/deep" lib/deep && echo done`)
	want(t, out, "done", "these files changed", `"lib/deep/.git/hooks/pre-commit"`)

	// A folder that git can use but contain cannot list.
	out = p.agent(`mkdir -p "$HOME/box/shut" && git init -q "$HOME/box/shut" && mv "$HOME/box" box && chmod 311 box && echo done`)
	want(t, out, "done", "could not look inside", `"box"`)
	os.Chmod(p.work+"/box", 0o755)

	if out = p.agent("true"); strings.Contains(out, "NOTE:") {
		t.Error("warned although nothing happened:", out)
	}
}
