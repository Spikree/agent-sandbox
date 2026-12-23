package guard

import (
	"errors"
	"regexp"
	"strings"
)

// Git settings can name programs to run, so what an agent wants to change goes
// through this check. It accepts lines that were there before, plus a short
// list of plain settings in the exact form git itself writes. Anything else is
// refused, including anything unusual: this must never read a file more kindly
// than git does.
var (
	header    = regexp.MustCompile(`^\[([a-z]+)(?: "([A-Za-z0-9._/@+-]+)")?\]$`)
	setting   = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9-]*) = ([A-Za-z0-9._/@:+~*-]+)$`)
	remoteURL = regexp.MustCompile(`^(https://|ssh://|git@)[A-Za-z0-9][A-Za-z0-9._/@:+~-]*$`)
	plainName = regexp.MustCompile(`^(\.|[A-Za-z0-9][A-Za-z0-9_-]*)$`)
	refName   = regexp.MustCompile(`^refs/heads/[A-Za-z0-9._/+-]+$`)
	fetchSpec = regexp.MustCompile(`^\+?refs/[A-Za-z0-9._/*-]+:refs/remotes/[A-Za-z0-9._/*-]+$`)
	boolean   = regexp.MustCompile(`^(true|false)$`)
)

func lines(b []byte) []string {
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// GitUsable reports whether a config can be guarded. A line that continues on
// the next one would let an accepted line change the meaning of its neighbour.
func GitUsable(base []byte) error {
	for _, l := range lines(base) {
		if strings.HasSuffix(l, `\`) {
			return errors.New("it has a setting spread over several lines")
		}
	}
	return nil
}

func isHeader(l string) bool { return strings.HasPrefix(l, "[") }

var headerNoise = strings.NewReplacer(`"`, "", " ", ".", "\t", ".", "[", "", "]", "")

// CheckGit returns a description of the first unacceptable line, or "".
func CheckGit(base, now []byte) string {
	known, remotes := map[[2]string]bool{}, map[string]bool{}
	section := ""
	for _, l := range lines(base) {
		if isHeader(l) {
			section = l
			if n := strings.ToLower(headerNoise.Replace(l)); strings.HasPrefix(n, "remote.") {
				remotes[n] = true
			}
		}
		known[[2]string{section, l}] = true
	}
	section = ""
	var kind, name string
	for _, l := range lines(now) {
		if isHeader(l) {
			section, kind, name = l, "", ""
			if m := header.FindStringSubmatch(l); m != nil {
				kind, name = m[1], m[2]
			} else if !known[[2]string{l, l}] {
				return l
			}
			continue
		}
		if known[[2]string{section, l}] {
			continue
		}
		m := setting.FindStringSubmatch(l)
		if m == nil {
			return section + " " + l
		}
		key, v, ok := strings.ToLower(m[1]), m[2], false
		switch {
		case kind == "branch" && name != "":
			switch key {
			case "remote", "pushremote":
				ok = plainName.MatchString(v)
			case "merge":
				ok = refName.MatchString(v)
			case "rebase":
				ok = boolean.MatchString(v)
			}
		case kind == "remote" && name != "":
			switch key {
			case "url": // new remotes only: an existing one keeps its address
				ok = remoteURL.MatchString(v) && !remotes["remote."+strings.ToLower(name)]
			case "fetch":
				ok = fetchSpec.MatchString(v)
			}
		case kind == "core" && name == "":
			switch key { // what "git init" writes
			case "repositoryformatversion":
				ok = v == "0"
			case "filemode", "logallrefupdates", "ignorecase", "precomposeunicode", "symlinks":
				ok = boolean.MatchString(v)
			case "bare":
				ok = v == "false"
			}
		}
		if !ok {
			return section + " " + l
		}
	}
	return ""
}

// AddedGit lists accepted new lines, for the summary at the end.
func AddedGit(base, now []byte) []string {
	had := map[[2]string]bool{}
	section := ""
	for _, l := range lines(base) {
		if isHeader(l) {
			section = l
		}
		had[[2]string{section, l}] = true
	}
	var out []string
	for _, l := range lines(now) {
		if isHeader(l) {
			section = l
		} else if !had[[2]string{section, l}] && !strings.HasPrefix(section, "[core]") {
			out = append(out, section+" "+l)
		}
	}
	return out
}
