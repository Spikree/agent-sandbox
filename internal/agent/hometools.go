package agent

import (
	"os"
	"path/filepath"
	"strings"

	"contain/internal/folder"
)

// Developer tools that live in the home folder. Only the folders holding
// programs are listed, never ones with settings or logins next to them, such as
// ~/.cargo/credentials.toml.
var homeTools = []string{
	".nvm/versions", ".nvm/alias", ".nvm/nvm.sh", ".fnm/node-versions", ".local/share/fnm/node-versions",
	"Library/Application Support/fnm/node-versions", ".volta/bin", ".volta/tools", ".npm-global/bin", ".npm-global/lib",
	".pyenv/bin", ".pyenv/libexec", ".pyenv/shims", ".pyenv/versions", ".rbenv/bin", ".rbenv/libexec", ".rbenv/shims", ".rbenv/versions",
	".cargo/bin", ".rustup/toolchains", ".rustup/settings.toml", ".bun/bin", ".bun/install/global", ".deno/bin", "go/bin",
	".local/share/uv/python", ".local/share/uv/tools", ".local/bin/uv", ".local/bin/uvx", ".local/bin/mise",
	".local/share/mise/installs", ".local/share/mise/shims", ".asdf/bin", ".asdf/lib", ".asdf/shims", ".asdf/installs", ".asdf/plugins",
	".sdkman/candidates", "Library/pnpm",
}

// HomeTools returns the tools that are installed. A link to somewhere else is
// skipped rather than followed.
func HomeTools(home string) []string {
	var out []string
	for _, t := range homeTools {
		p := filepath.Join(home, t)
		if c, err := folder.Canonical(p); err == nil && c == p {
			out = append(out, p)
		}
	}
	return out
}

// Path keeps the entries of the user's PATH that the agent can reach, in the
// same order, so it finds the same versions of tools as the user.
func Path(userPath string, first string, reachable []string) string {
	out, seen := []string{first}, map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, p := range filepath.SplitList(userPath) {
		c, err := folder.Canonical(p)
		if err != nil || strings.Contains(c, ":") {
			continue
		}
		for _, r := range reachable {
			if c == r || strings.HasPrefix(c, r+"/") {
				add(c)
			}
		}
	}
	for _, p := range []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/bin", "/bin", "/usr/sbin", "/sbin"} {
		if _, err := os.Stat(p); err == nil {
			add(p)
		}
	}
	return strings.Join(out, ":")
}
