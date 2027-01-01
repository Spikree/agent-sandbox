package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// A project's file stays as the user wrote it when contain learns new settings.
// Update adds what the file does not mention yet, as comments.

var (
	headerLine  = regexp.MustCompile(`^[\s#]*\[\s*(\w+)\s*\]\s*(#.*)?$`)
	settingLine = regexp.MustCompile(`^[\s#]*(?:(\w+)\s*\.\s*)?"?(\w+)"?\s*=`)
)

// block is one setting in the template, with its explanation.
type block struct{ section, key, text string }

// blocks takes the template apart. intro is what stands above and in a section's
// header.
func blocks(template string) (all []block, intro map[string]string) {
	intro = map[string]string{}
	section, text := "", ""
	lines := strings.Split(template, "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if l == "" {
			text = ""
			continue
		}
		if m := headerLine.FindStringSubmatch(l); m != nil {
			section = m[1]
			intro[section] = text + l + "\n"
			text = ""
			continue
		}
		m := settingLine.FindStringSubmatch(l)
		if m == nil || !known(section, m[2]) {
			text += l + "\n"
			continue
		}
		if !strings.HasPrefix(l, "#") { // in use there, but only a comment here
			if l = "# " + l; strings.HasSuffix(l, "[") {
				for i++; lines[i] != "]"; i++ {
					l += "\n#   " + strings.TrimPrefix(strings.TrimSpace(lines[i]), "# ")
				}
				l += "\n# ]"
			}
		}
		all = append(all, block{section, m[2], text + l + "\n"})
		text = ""
	}
	return all, intro
}

// known reports whether there is such a setting for a project.
func known(section, key string) bool {
	t := reflect.TypeFor[Project]()
	field := func(t reflect.Type, name string) (reflect.StructField, bool) {
		for i := range t.NumField() {
			if f := t.Field(i); f.Tag.Get("toml") == name {
				return f, true
			}
		}
		return reflect.StructField{}, false
	}
	if section != "" {
		f, ok := field(t, section)
		if !ok {
			return false
		}
		t = f.Type
	}
	_, ok := field(t, key)
	return ok
}

// extend returns text with the settings of the template that it does not mention,
// and what was added. Nothing that is there changes.
func extend(text, template string) (out, added string) {
	all, intro := blocks(template)
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	type place struct {
		section  string
		from, to int
	} // lines of one section
	places := []place{{"", 0, len(lines)}}
	mentioned := map[string]bool{}
	inline := map[string]bool{} // sections written without a header
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		if m := headerLine.FindStringSubmatch(l); m != nil {
			places[len(places)-1].to = i
			places = append(places, place{m[1], i + 1, len(lines)})
		} else if m := settingLine.FindStringSubmatch(l); m != nil {
			section := places[len(places)-1].section
			if m[1] != "" {
				section = m[1]
				inline[section] = inline[section] || !strings.HasPrefix(strings.TrimSpace(l), "#")
			}
			mentioned[section+"."+m[2]] = true
			if section == "" && !strings.HasPrefix(strings.TrimSpace(l), "#") {
				inline[m[2]] = true
			}
		}
	}
	insert := map[int]string{} // before this line
	sections := ""             // new ones, at the end
	var order []string
	missing := map[string]string{}
	long := func(s string) bool { return strings.Count(s, "\n") > 1 }
	last := "" // the one before
	for _, b := range all {
		if mentioned[b.section+"."+b.key] {
			continue
		}
		if _, ok := missing[b.section]; !ok {
			order = append(order, b.section)
			if long(b.text) {
				intro[b.section] += "\n"
			}
		} else if long(b.text) || long(last) {
			missing[b.section] += "\n"
		}
		missing[b.section] += b.text
		last = b.text
	}
	for _, section := range order {
		add := missing[section]
		i := slices.IndexFunc(places, func(p place) bool { return p.section == section })
		switch {
		case i >= 0:
			at := places[i].to
			if at < len(lines) { // above the explanation of the next section
				for at > places[i].from && strings.HasPrefix(lines[at-1], "#") {
					at--
				}
			}
			for at > places[i].from && strings.TrimSpace(lines[at-1]) == "" {
				at--
			}
			insert[at] = "\n" + add
			if at < len(lines) && strings.TrimSpace(lines[at]) != "" {
				insert[at] += "\n"
			}
		case inline[section]:
			continue // a header would clash with it
		default:
			add = intro[section] + add
			sections += "\n" + add
		}
		added += "\n" + add
	}
	if added == "" {
		return text, ""
	}
	insert[len(lines)] += sections
	var b strings.Builder
	for i := range len(lines) + 1 {
		if s := insert[i]; s != "" {
			if strings.Contains(text, "\r\n") {
				s = strings.ReplaceAll(s, "\n", "\r\n")
			}
			b.WriteString(s)
		}
		if i < len(lines) {
			b.WriteString(lines[i] + "\n")
		}
	}
	out = b.String()
	if insert[0] != "" { // no empty line at the top
		out = strings.TrimLeft(out, "\r\n")
	}
	return out, strings.TrimPrefix(added, "\n")
}

func readProject(path string) (string, os.FileMode, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	return string(b), st.Mode().Perm(), err
}

// TempFiles covers the new file before it takes the place of the old one. An
// agent may be running, so the lock has to protect it.
const TempFiles = "/." + ProjectFile + "-*"

// replaceProject writes text if the file still holds old.
func replaceProject(path, old, text string, mode os.FileMode) error {
	if again, _, err := readProject(path); err != nil || again != old {
		return errors.Join(err, fmt.Errorf("%s was changed in the meantime", path))
	}
	f, err := os.CreateTemp(filepath.Dir(path), strings.TrimPrefix(TempFiles, "/"))
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // is gone if all went well
	_, err = f.WriteString(text)
	if err := errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Update works out what is new for a project's file. write adds it.
func Update(work string) (added string, write func() error, err error) {
	path := filepath.Join(work, ProjectFile)
	old, mode, err := readProject(path)
	if err != nil {
		return "", nil, err
	}
	text, added := extend(old, ProjectTemplate)
	if added == "" {
		return "", nil, nil
	}
	was, err1 := parseProject(path, old)
	now, err2 := parseProject(path, text)
	if err := errors.Join(err1, err2); err != nil || !reflect.DeepEqual(was, now) {
		return "", nil, fmt.Errorf("%s is written in a way that contain cannot add to. Nothing was changed", path)
	}
	return added, func() error { return replaceProject(path, old, text, mode) }, nil
}
