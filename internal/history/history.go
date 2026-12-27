package history

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"contain/internal/folder"
)

// Store keeps the contents. An id names the state of the whole project.
type Store interface {
	Save(entries []Entry) (id string, err error)
	// Load gives a text for every saved path that differs if the item differs.
	// Folders, if they are kept at all, have the text Folder.
	Load(id string) (map[string]string, error)
	// Write puts saved items back into the project, over what is there. Each is
	// written under the name temp first, so that it is never there by half.
	Write(id string, paths []string, temp string) error
	// Prune forgets every state that is not listed.
	Prune(keep []string) error
}

const Folder = "folder"

// State is the project at one moment.
type State struct {
	ID   string            `json:"id"`
	Left map[string]string `json:"left,omitempty"`
}

// left reports whether path was there without being saved.
func (s State) left(path string) string {
	for p := path; p != "."; p = filepath.Dir(p) {
		if why := s.Left[p]; why != "" {
			return why
		}
	}
	return ""
}

type Session struct {
	N       int       `json:"n"`
	Start   time.Time `json:"start"`
	Before  State     `json:"before"`
	After   *State    `json:"after,omitempty"` // missing if contain was cut off
	Changes int       `json:"changes"`
	Undone  bool      `json:"undone,omitempty"`
}

// step is one undo, kept so that it can be taken back.
type step struct {
	From     State    `json:"from"`
	To       State    `json:"to"`
	Paths    []string `json:"paths"`
	Sessions []int    `json:"sessions"`
}

// job is an undo or redo that is under way. As in a database, it is written
// down before the first file is touched and crossed out after the last one. If
// contain is cut off in between, Finish completes it.
type job struct {
	From     State  `json:"from"` // the project before
	Items    []part `json:"items"`
	Sessions []int  `json:"sessions"`
	Redo     bool   `json:"redo,omitempty"`
	Temp     string `json:"temp"`
}

type part struct {
	Path   string `json:"path"`
	ID     string `json:"id"` // the state that it is brought to
	Folder bool   `json:"folder,omitempty"`
}

type record struct {
	Last     int       `json:"last"`
	Sessions []Session `json:"sessions"`
	Redo     []step    `json:"redo,omitempty"`
	Job      *job      `json:"job,omitempty"`
}

type History struct {
	dir, work string
	store     Store
	rec       record
	files     map[string]map[string]string
}

// ErrRunning means that files may change under our hands.
var ErrRunning = errors.New("an agent is still running in this folder. Quit it first")

// Busy marks that an agent runs here, until the result is closed. alone is
// false if another one does already.
func Busy(dir string) (r Running, alone bool, err error) {
	f, err := openLock(dir, "running.lock")
	if err != nil {
		return Running{}, false, err
	}
	alone = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
	return Running{f}, alone, syscall.Flock(int(f.Fd()), syscall.LOCK_SH)
}

type Running struct{ f *os.File }

func (r Running) Close() { release(r.f) }

// release unlocks first: a program that is just being started can hold a copy
// of the open file for a moment.
func release(f *os.File) {
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	f.Close()
}

func openLock(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
}

// With opens the history kept in dir for as long as f runs. idle refuses while
// an agent is running.
func With(dir, work string, idle bool, f func(*History) error) error {
	if idle {
		run, err := openLock(dir, "running.lock")
		if err != nil {
			return err
		}
		defer release(run)
		if syscall.Flock(int(run.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			return ErrRunning
		}
	}
	l, err := openLock(dir, "history.lock")
	if err != nil {
		return err
	}
	defer release(l)
	if err := syscall.Flock(int(l.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	h := &History{dir: dir, work: work, files: map[string]map[string]string{}}
	b, err := os.ReadFile(h.file())
	if err == nil {
		err = json.Unmarshal(b, &h.rec)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the saved sessions cannot be read: %w", err)
	}
	if h.store, err = NewStore(filepath.Join(dir, "store"), work); err != nil {
		return err
	}
	return f(h)
}

func (h *History) file() string { return filepath.Join(h.dir, "history.json") }

func (h *History) write() error {
	b, err := json.Marshal(h.rec)
	if err != nil {
		return err
	}
	// Everything that was written before has to be on the disk before this is,
	// and this before contain goes on. Only then does it survive a power cut.
	if err := replace(h.file(), (*os.File).Sync, func(w io.Writer) error { _, err := w.Write(b); return err }); err != nil {
		return err
	}
	return syncFolder(os.Open(h.dir))
}

func syncFolder(d *os.File, err error) error {
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

func (h *History) save(s Scan) (State, error) {
	id, err := h.store.Save(s.Entries)
	return State{ID: id, Left: s.Left}, err
}

func (h *History) load(id string) (map[string]string, error) {
	if m, ok := h.files[id]; ok {
		return m, nil
	}
	m, err := h.store.Load(id)
	if err == nil {
		h.files[id] = m
	}
	return m, err
}

// Begin saves the project before a session and returns the session's number.
func (h *History) Begin(s Scan, alone bool) (int, error) {
	now, err := h.save(s)
	if err != nil {
		return 0, err
	}
	if alone { // sessions that were cut off ended here at the latest
		for i := range h.rec.Sessions {
			if o := &h.rec.Sessions[i]; o.After == nil {
				o.After = &now
				if d, err := h.diff(o.Before, now); err == nil {
					o.Changes = count(d)
				}
			}
		}
	}
	h.rec.Sessions = slices.DeleteFunc(h.rec.Sessions, func(o Session) bool { return o.After != nil && o.Changes == 0 })
	h.rec.Last++
	h.rec.Sessions = append(h.rec.Sessions, Session{N: h.rec.Last, Start: time.Now(), Before: now})
	h.rec.Redo = nil
	return h.rec.Last, h.write()
}

// End saves the project after session n and forgets sessions beyond keep. It
// returns how many files changed.
func (h *History) End(n int, s Scan, keep int) (int, error) {
	i := slices.IndexFunc(h.rec.Sessions, func(o Session) bool { return o.N == n })
	if i < 0 {
		return 0, fmt.Errorf("session %d is not in the history any more", n)
	}
	now, err := h.save(s)
	if err != nil {
		return 0, err
	}
	o := &h.rec.Sessions[i]
	d, err := h.diff(o.Before, now)
	if err != nil {
		return 0, err
	}
	o.After, o.Changes = &now, count(d)
	changes := o.Changes
	if changes == 0 { // nothing to take back
		h.rec.Sessions = slices.Delete(h.rec.Sessions, i, i+1)
	}
	old := max(0, len(h.rec.Sessions)-keep)
	h.rec.Sessions = slices.Delete(h.rec.Sessions, 0, old)
	if err := h.write(); err != nil || old == 0 {
		return changes, err
	}
	return changes, h.prune()
}

func (h *History) prune() error {
	var ids []string
	for _, s := range h.rec.Sessions {
		ids = append(ids, s.Before.ID)
		if s.After != nil {
			ids = append(ids, s.After.ID)
		}
	}
	for _, r := range h.rec.Redo {
		ids = append(ids, r.From.ID, r.To.ID)
	}
	if j := h.rec.Job; j != nil {
		ids = append(ids, j.From.ID)
		for _, i := range j.Items {
			ids = append(ids, i.ID)
		}
	}
	slices.Sort(ids)
	return h.store.Prune(slices.Compact(ids))
}

func (h *History) Sessions() []Session { return h.rec.Sessions }

// Kind is what happened, or will happen, to a file.
type Kind int

const (
	Added Kind = iota
	Changed
	Deleted
)

type Change struct {
	Path   string
	Kind   Kind
	folder bool
}

func count(d []Change) (n int) {
	for _, c := range d {
		if !c.folder {
			n++
		}
	}
	return n
}

// diff lists what differs between two states, except in folders that one of
// them did not look into.
func (h *History) diff(from, to State) ([]Change, error) {
	a, err := h.load(from.ID)
	if err != nil {
		return nil, err
	}
	b, err := h.load(to.ID)
	if err != nil {
		return nil, err
	}
	var out []Change
	for p, v := range a {
		if w, ok := b[p]; !ok {
			if to.left(filepath.Dir(p)) != "" {
				continue
			}
			k := Deleted
			if to.Left[p] != "" { // there, but not saved this time
				k = Changed
			}
			out = append(out, Change{p, k, v == Folder})
		} else if v != w {
			out = append(out, Change{p, Changed, v == Folder && w == Folder})
		}
	}
	for p, w := range b {
		if _, ok := a[p]; !ok {
			if from.left(filepath.Dir(p)) != "" {
				continue
			}
			k := Added
			if from.Left[p] != "" {
				k = Changed
			}
			out = append(out, Change{p, k, w == Folder})
		}
	}
	slices.SortFunc(out, func(x, y Change) int { return strings.Compare(x.Path, y.Path) })
	return out, nil
}

// last is the newest session that has not been undone.
func (h *History) last() (Session, bool) {
	for _, s := range slices.Backward(h.rec.Sessions) {
		if !s.Undone {
			return s, true
		}
	}
	return Session{}, false
}

func (h *History) find(n int) (Session, error) {
	for _, s := range h.rec.Sessions {
		if s.N == n {
			return s, nil
		}
	}
	return Session{}, fmt.Errorf("there is no saved session %d. See them with: contain history", n)
}

// ErrNone means that there is nothing to undo.
var ErrNone = errors.New("there is no saved session with changes in this folder")

// Changes lists what session n changed; 0 means the last one.
func (h *History) Changes(n int, now Scan) (Session, []Change, error) {
	s, ok := h.last()
	if n != 0 {
		var err error
		if s, err = h.find(n); err != nil {
			return s, nil, err
		}
	} else if !ok {
		return s, nil, ErrNone
	}
	after := s.After
	if after == nil {
		st, err := h.save(now)
		if err != nil {
			return s, nil, err
		}
		after = &st
	}
	d, err := h.diff(s.Before, *after)
	return s, slices.DeleteFunc(d, func(c Change) bool { return c.folder }), err
}

// Item is one file that a plan puts back.
type Item struct {
	Change
	Edited bool // changed again since, by someone else
	Final  bool // the present version cannot be saved, so there is no way back
	from   State
}

// Plan is an undo or redo that has not happened yet.
type Plan struct {
	Items  []Item
	Cannot map[string]string // files that stay as they are, and why
	Since  Session           // for undo: the first session taken back
	now    State
	names  map[string]map[string]bool // files by folder, as spelled on disk
	redo   *step
	marks  []int
}

func (p Plan) Files() []Item {
	return slices.DeleteFunc(slices.Clone(p.Items), func(i Item) bool { return i.folder })
}

func covers(path, p string) bool { return path == "" || p == path || strings.HasPrefix(p, path+"/") }

// there reports whether a file is at exactly this path. Asking for it directly
// would also find it through a link, or in other upper and lower case.
func (p *Plan) there(work, path string) bool {
	dir, name := filepath.Split(filepath.Join(work, path))
	dir = filepath.Clean(dir)
	names, ok := p.names[dir]
	if !ok {
		names = map[string]bool{}
		if c, err := folder.Canonical(dir); err == nil && c == dir {
			list, _ := os.ReadDir(dir)
			for _, d := range list {
				names[d.Name()] = !d.IsDir()
			}
		}
		if p.names == nil {
			p.names = map[string]map[string]bool{}
		}
		p.names[dir] = names
	}
	return names[name]
}

// add plans to bring one path to the state in from.
func (p *Plan) add(h *History, path string, from State, expect string, expected bool) error {
	then, err := h.load(from.ID)
	if err != nil {
		return err
	}
	now, err := h.load(p.now.ID)
	if err != nil {
		return err
	}
	want, had := then[path]
	cur, have := now[path]
	if had == have && want == cur {
		return nil
	}
	if !had {
		if why := from.left(path); why != "" {
			p.Cannot[path] = why
			return nil
		}
	}
	i := Item{Change: Change{Path: path, folder: (!had || want == Folder) && (!have || cur == Folder)}, from: from}
	i.Edited = have != expected || cur != expect
	switch {
	case !had:
		i.Kind = Added
	case !have:
		i.Kind = Deleted
		if p.there(h.work, path) { // but not saved
			if p.now.left(path) == "" {
				p.now.Left[path] = "not saved any more"
			}
			i.Kind, i.Final = Changed, true
		}
	default:
		i.Kind = Changed
	}
	p.Items = append(p.Items, i)
	return nil
}

// Undo plans to take back session n and everything after it, or only the last
// session if n is 0. With a path it is limited to that file or folder.
//
// Only what changed during those sessions is put back: work the user did in
// other files in between stays.
func (h *History) Undo(n int, path string, s Scan) (Plan, error) {
	p := Plan{Cannot: map[string]string{}}
	var err error
	if p.now, err = h.save(s); err != nil {
		return p, err
	}
	if n != 0 {
		if _, err := h.find(n); err != nil {
			return p, err
		}
	}
	type known struct {
		from   State  // before the first session that changed it
		expect string // after the last one
		there  bool
		edited bool
	}
	seen := map[string]*known{}
	for _, s := range slices.Backward(h.rec.Sessions) { // newest first
		if s.Undone || n != 0 && s.N < n {
			continue
		}
		after := p.now
		if s.After != nil {
			after = *s.After
		}
		d, err := h.diff(s.Before, after)
		if err != nil {
			return p, err
		}
		end, err := h.load(after.ID)
		if err != nil {
			return p, err
		}
		any := false
		for _, c := range d {
			if !covers(path, c.Path) {
				continue
			}
			any = true
			v, ok := end[c.Path]
			k := seen[c.Path]
			if k == nil {
				k = &known{expect: v, there: ok}
				seen[c.Path] = k
			} else if later, err := h.load(k.from.ID); err != nil {
				return p, err
			} else if w, had := later[c.Path]; had != ok || w != v {
				k.edited = true // between two sessions
			}
			k.from = s.Before
		}
		if any || path == "" {
			p.Since = s
			p.marks = append(p.marks, s.N)
		}
		if n == 0 && (any || path == "") {
			break
		}
	}
	if len(p.marks) == 0 {
		if path != "" {
			return p, fmt.Errorf("%q did not change in a saved session", path)
		}
		return p, ErrNone
	}
	if path != "" {
		p.marks = nil // the rest of the session is still there
	}
	for _, f := range slices.Sorted(maps.Keys(seen)) {
		k, before := seen[f], len(p.Items)
		if err := p.add(h, f, k.from, k.expect, k.there); err != nil {
			return p, err
		}
		if len(p.Items) > before && k.edited {
			p.Items[before].Edited = true
		}
	}
	return p, nil
}

// Redo plans to take back the last undo.
func (h *History) Redo(s Scan) (Plan, error) {
	p := Plan{Cannot: map[string]string{}}
	if len(h.rec.Redo) == 0 {
		return p, errors.New("there is nothing to redo. This works after \"contain undo\", until the next session starts")
	}
	var err error
	if p.now, err = h.save(s); err != nil {
		return p, err
	}
	r := h.rec.Redo[len(h.rec.Redo)-1]
	p.redo = &r
	left, err := h.load(r.To.ID)
	if err != nil {
		return p, err
	}
	for _, f := range r.Paths {
		v, ok := left[f]
		if err := p.add(h, f, r.From, v, ok); err != nil {
			return p, err
		}
	}
	return p, nil
}

// Apply carries out a plan. It returns what could not be put back; the rest has
// been. look takes a fresh scan, to check the outcome against the plan.
func (h *History) Apply(p Plan, look func() (Scan, error)) (failed map[string]string, err error) {
	j := &job{From: p.now, Sessions: p.marks, Temp: ".contain-" + rand.Text() + ".tmp"}
	if p.redo != nil {
		j.Sessions, j.Redo = p.redo.Sessions, true
	}
	for _, i := range p.Items {
		j.Items = append(j.Items, part{i.Path, i.from.ID, i.folder})
	}
	h.rec.Job = j
	if err := h.write(); err != nil {
		return nil, err
	}
	return h.run(look, nil, nil)
}

// Unfinished is "undo" or "redo" if one was cut off.
func (h *History) Unfinished() string {
	switch j := h.rec.Job; {
	case j == nil:
		return ""
	case j.Redo:
		return "redo"
	}
	return "undo"
}

// Finish completes an undo or redo that was cut off. Files that someone changed
// after that stay as they are. It returns how many files were put back in all.
func (h *History) Finish(look func() (Scan, error)) (files int, failed map[string]string, err error) {
	j := h.rec.Job
	root, err := os.OpenRoot(h.work)
	if err != nil {
		return 0, nil, err
	}
	defer root.Close()
	for _, i := range j.Items {
		remove(root, filepath.Join(filepath.Dir(i.Path), j.Temp))
	}
	s, err := look()
	if err != nil {
		return 0, nil, err
	}
	now, err := h.save(s)
	if err != nil {
		return 0, nil, err
	}
	have, err1 := h.load(now.ID)
	was, err2 := h.load(j.From.ID)
	if err := errors.Join(err1, err2); err != nil {
		return 0, nil, err
	}
	done, edited := map[string]bool{}, map[string]string{}
	for _, i := range j.Items {
		m, err := h.load(i.ID)
		if err != nil {
			return 0, nil, err
		}
		want, wanted := m[i.Path]
		cur, there := have[i.Path]
		old, before := was[i.Path]
		unsaved := now.left(i.Path) != ""
		switch {
		case i.Folder:
			done[i.Path] = there == wanted || unsaved || there && cur != Folder
		case there == wanted && cur == want && !unsaved:
			done[i.Path] = true
		case there && before && cur == old: // not its turn yet
		case !there && (!unsaved || j.From.left(i.Path) != ""):
		default:
			edited[i.Path] = "changed after the " + h.Unfinished() + " was cut off"
		}
	}
	for _, i := range j.Items {
		if !i.Folder {
			files++
		}
	}
	failed, err = h.run(look, done, edited)
	return files - len(failed), failed, err
}

// run carries out the job that is written down, except for what is done already
// or was edited since, and crosses it out.
func (h *History) run(look func() (Scan, error), done map[string]bool, edited map[string]string) (failed map[string]string, err error) {
	j := h.rec.Job
	failed = map[string]string{}
	maps.Copy(failed, edited)
	root, err := os.OpenRoot(h.work)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	want := map[string]string{} // path to what should be there
	write := map[string][]string{}
	var gone []part
	for _, i := range j.Items {
		m, err := h.load(i.ID)
		if err != nil {
			return nil, err
		}
		v, ok := m[i.Path]
		if ok {
			want[i.Path] = v
		}
		if done[i.Path] || edited[i.Path] != "" {
			continue
		}
		if ok {
			write[i.ID] = append(write[i.ID], i.Path)
		} else {
			gone = append(gone, i)
		}
	}
	// What has to go comes first, the deepest first, to make room.
	keep := map[string]map[string]bool{}
	for _, i := range slices.Backward(gone) {
		if keep[i.ID] == nil {
			keep[i.ID] = h.folders(i.ID)
		}
		if err := remove(root, i.Path); err != nil {
			failed[i.Path] = plain(err)
		} else {
			tidy(root, i.Path, keep[i.ID])
		}
	}
	var problems error
	for _, id := range slices.Sorted(maps.Keys(write)) {
		slices.Sort(write[id])
		ready := slices.DeleteFunc(write[id], func(f string) bool {
			err := makeRoom(root, f, want)
			if err != nil {
				failed[f] = plain(err)
			}
			return err != nil
		})
		problems = errors.Join(problems, h.store.Write(id, ready, j.Temp))
	}
	// Do not trust any of the above: look at what is there now.
	s, err := look()
	if err != nil {
		return failed, errors.Join(problems, err)
	}
	now, err := h.save(s)
	if err != nil {
		return failed, errors.Join(problems, err)
	}
	have, err := h.load(now.ID)
	if err != nil {
		return failed, errors.Join(problems, err)
	}
	st := step{From: j.From, To: now, Sessions: j.Sessions}
	for _, i := range j.Items {
		if edited[i.Path] != "" {
			continue // a redo must not touch it either
		}
		st.Paths = append(st.Paths, i.Path)
		v, ok := want[i.Path]
		if w, there := have[i.Path]; i.Folder || there == ok && w == v {
			delete(failed, i.Path)
		} else if failed[i.Path] == "" {
			failed[i.Path] = "it could not be written, or the saved copy is damaged"
		}
	}
	if len(failed) > 0 {
		st.Sessions = nil // not all of it, so it can be tried again
	}
	if j.Redo {
		if len(failed) == 0 {
			h.mark(j.Sessions, false)
			h.rec.Redo = h.rec.Redo[:len(h.rec.Redo)-1]
		}
	} else if len(st.Paths) > 0 || len(st.Sessions) > 0 {
		h.mark(st.Sessions, true)
		h.rec.Redo = append(h.rec.Redo, st)
	}
	h.rec.Job = nil
	// failed says it all, whatever the problems were.
	return failed, errors.Join(syncFolder(root.Open(".")), h.write())
}

// folders lists every folder that a state knows of.
func (h *History) folders(id string) map[string]bool {
	out := map[string]bool{}
	m, _ := h.load(id)
	for p, v := range m {
		if v == Folder {
			out[p] = true
		}
		for d := filepath.Dir(p); d != "." && !out[d]; d = filepath.Dir(d) {
			out[d] = true
		}
	}
	return out
}

// tidy removes folders that became empty, up to one that was there before.
func tidy(root *os.Root, path string, keep map[string]bool) {
	for d := filepath.Dir(path); d != "." && !keep[d]; d = filepath.Dir(d) {
		if remove(root, d) != nil {
			return
		}
	}
}

// makeRoom checks that path can be written without following a link, and
// without deleting anything that the plan does not mention.
func makeRoom(root *os.Root, path string, want map[string]string) error {
	for i, c := range path {
		if c != '/' {
			continue
		}
		st, err := root.Lstat(path[:i])
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !st.IsDir() && want[path[:i]] != Folder {
			return fmt.Errorf("%q is in the way", path[:i])
		}
	}
	if st, err := root.Lstat(path); err == nil && st.IsDir() && want[path] != Folder {
		return root.Remove(path) // only works if it is empty
	}
	return nil
}

func (h *History) mark(sessions []int, undone bool) {
	for i := range h.rec.Sessions {
		if slices.Contains(sessions, h.rec.Sessions[i].N) {
			h.rec.Sessions[i].Undone = undone
		}
	}
}

func plain(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err.Error()
	}
	return err.Error()
}
