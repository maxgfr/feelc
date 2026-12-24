package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/maxgfr/feelc/internal/atomicfile"
	"github.com/maxgfr/feelc/internal/strictjson"
)

// ErrPreconditionFailed is returned by the *IfMatch / *IfNoneMatch mutators when the caller's expected
// hash does not match the current module's hash (an optimistic-concurrency conflict — the module was
// modified since the caller last read it). The HTTP layer maps it to 412 Precondition Failed. The check
// is performed inside w.mu, atomically with the write, so it cannot race a concurrent mutation.
var ErrPreconditionFailed = errors.New("precondition failed: the module was modified by someone else (stale hash)")

// Workspace is a project rooted at a directory that supports mutation (edit / create / delete modules)
// and hot-reload. Every mutation follows the GOLDEN RULE: validate an in-memory candidate first, and
// only persist to disk + swap if it links (and, in strict mode, has no verification blockers). The
// current project is held behind a mutex; publishing the swapped project to the registry is the caller's
// job (the service owns the registry), so this type stays pure and unit-testable.
type Workspace struct {
	path        string // what was opened: a directory, or a single .rules file
	dir         string // where the modules are
	strict      bool
	hasManifest bool
	isDir       bool

	mu    sync.Mutex
	rev   uint64
	cur   *Project
	cache moduleCache // incremental-reload cache (dir projects): reuse unchanged modules by source hash
}

// OpenWorkspace loads a project directory (or a single .rules file) for mutation/hot-reload.
func OpenWorkspace(path string, strict bool) (*Workspace, error) {
	p, err := Load(path)
	if err != nil {
		return nil, err
	}
	if strict && p.Blockers() > 0 {
		return nil, fmt.Errorf("%d verification blocker(s) (strict mode) — project not opened", p.Blockers())
	}
	info, _ := os.Stat(path)
	w := &Workspace{path: path, dir: p.Dir, strict: strict, isDir: info != nil && info.IsDir()}
	if w.isDir {
		_, statErr := os.Stat(filepath.Join(path, ManifestName))
		w.hasManifest = statErr == nil
		w.cache = cacheOf(p.Modules)
	}
	w.swap(p)
	return w, nil
}

// swap makes p the current project (caller holds w.mu, or owns w).
func (w *Workspace) swap(p *Project) {
	w.rev++
	p.Revision = w.rev
	w.cur = p
}

// Current returns the current linked project (lock-free for the caller's snapshot).
func (w *Workspace) Current() *Project {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cur
}

// Reload re-reads the project from disk and swaps it in if valid (incremental for dir projects). Used by
// the watcher and the admin reload endpoint. On error the current project is kept. Taking the lock around
// the whole load serializes reloads against mutations, so a watcher reload cannot publish a stale view.
func (w *Workspace) Reload() (*Project, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reloadLocked()
}

// load reads the project from disk, reusing unchanged modules for a directory project (caller holds w.mu,
// which guards w.cache).
func (w *Workspace) load() (*Project, error) {
	if w.isDir {
		p, cache, err := loadCached(w.path, w.cache)
		if err != nil {
			return nil, err
		}
		w.cache = cache
		return p, nil
	}
	return Load(w.path) // single-file project: nothing to reuse
}

// PutModule replaces an existing module's source (last-writer-wins). See PutModuleIfMatch.
func (w *Workspace) PutModule(name, source string) (*Project, error) {
	return w.PutModuleIfMatch(name, source, "")
}

// PutModuleIfMatch replaces an existing module's source, validating that the whole project still links
// before writing. Returns the new project on success; on failure the on-disk project and current snapshot
// are untouched (golden rule). If ifMatch is non-empty it must equal the current module's SourceHash, else
// ErrPreconditionFailed — the optimistic-concurrency guard. The comparison happens inside w.mu, atomically
// with the write, so it closes the read-then-write TOCTOU window. Empty ifMatch ⇒ last-writer-wins.
func (w *Workspace) PutModuleIfMatch(name, source, ifMatch string) (*Project, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, ok := w.cur.Module(name)
	if !ok {
		return nil, fmt.Errorf("no such module %q (use create to add it)", name)
	}
	if err := w.checkMatch(m, ifMatch); err != nil {
		return nil, err
	}
	if err := w.validateCandidate(w.sourcesReplacing(name, source)); err != nil {
		return nil, err
	}
	if err := atomicfile.Write(filepath.Join(w.dir, m.Path), []byte(source)); err != nil {
		return nil, err
	}
	return w.reloadLocked()
}

// CreateModule adds a new module (no precondition). See CreateModuleIfNoneMatch.
func (w *Workspace) CreateModule(name, source string) (*Project, error) {
	return w.CreateModuleIfNoneMatch(name, source, false)
}

// CreateModuleIfNoneMatch adds a new module. With a manifest it also appends the module entry; without one
// the new file is picked up by auto-discovery. When ifNoneMatchStar is true (HTTP If-None-Match: *) and a
// module of that name already exists, it returns ErrPreconditionFailed (→ 412) instead of the plain
// "already exists" error (→ 422), giving the create the same optimistic-concurrency semantics as PUT.
func (w *Workspace) CreateModuleIfNoneMatch(name, source string, ifNoneMatchStar bool) (*Project, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := validateModuleName(name); err != nil {
		return nil, err
	}
	if _, ok := w.cur.Module(name); ok {
		if ifNoneMatchStar {
			return nil, ErrPreconditionFailed
		}
		return nil, fmt.Errorf("module %q already exists", name)
	}
	if !w.isDir {
		return nil, fmt.Errorf("this project is the single file %s: serve its directory to add modules", w.path)
	}
	path := name + ".rules"
	full := filepath.Join(w.dir, path)
	if _, err := os.Stat(full); err == nil {
		return nil, fmt.Errorf("a file %q already exists in the project directory", path)
	}
	cand := append(w.currentSources(), SourceModule{Name: name, Source: source})
	if err := w.validateCandidate(cand); err != nil {
		return nil, err
	}
	// Write the module file FIRST, then the manifest, so a failure can never leave the manifest
	// referencing a nonexistent module (which would make the whole project unloadable). Roll the file
	// back if the manifest write then fails.
	if err := atomicfile.Write(full, []byte(source)); err != nil {
		return nil, err
	}
	if _, err := w.editManifest(func(modules []*strictjson.Object) ([]*strictjson.Object, error) {
		added, err := strictjson.ParseObject([]byte("{}"))
		if err == nil {
			err = errors.Join(added.Set("name", name), added.Set("path", path))
		}
		return append(modules, added), err
	}); err != nil {
		_ = os.Remove(full)
		return nil, err
	}
	return w.reloadLocked()
}

// DeleteModule removes a module (no precondition). See DeleteModuleIfMatch.
func (w *Workspace) DeleteModule(name string) (*Project, error) {
	return w.DeleteModuleIfMatch(name, "")
}

// DeleteModuleIfMatch removes a module, rejecting the delete if another module's `uses` binding depends
// on it. If ifMatch is non-empty it must equal the module's current SourceHash, else ErrPreconditionFailed
// (optimistic-concurrency guard, checked under w.mu). Empty ifMatch ⇒ delete unconditionally.
func (w *Workspace) DeleteModuleIfMatch(name, ifMatch string) (*Project, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, ok := w.cur.Module(name)
	if !ok {
		return nil, fmt.Errorf("no such module %q", name)
	}
	if err := w.checkMatch(m, ifMatch); err != nil {
		return nil, err
	}
	// Someone may have bound a module to this one in the manifest since it was read. A project that is broken
	// on disk keeps the current one: deleting the module may be what repairs it.
	if p, err := w.reloadLocked(); err == nil {
		if m, ok = p.Module(name); !ok {
			return nil, fmt.Errorf("no such module %q", name)
		}
	}
	if deps := w.dependentsOf(name); len(deps) > 0 {
		return nil, fmt.Errorf("module %q is used by %s (remove the `uses` binding first)", name, strings.Join(deps, ", "))
	}
	var cand []SourceModule
	for _, sm := range w.currentSources() {
		if sm.Name != name {
			cand = append(cand, sm)
		}
	}
	if len(cand) == 0 {
		return nil, fmt.Errorf("cannot delete the last module of a project")
	}
	if err := w.validateCandidate(cand); err != nil {
		return nil, err
	}
	undo, err := w.editManifest(func(modules []*strictjson.Object) ([]*strictjson.Object, error) {
		var kept []*strictjson.Object
		for _, o := range modules {
			var ref ModuleRef
			text, err := o.Text()
			if err == nil {
				err = json.Unmarshal(text, &ref)
			}
			if err != nil {
				return nil, err
			}
			if ref.Name != name {
				kept = append(kept, o)
			}
		}
		if len(kept) == len(modules) {
			return nil, fmt.Errorf("%s no longer lists module %q", ManifestName, name)
		}
		return kept, nil
	})
	if err != nil {
		return nil, err
	}
	if !w.fileIsShared(m) {
		if err := os.Remove(filepath.Join(w.dir, m.Path)); err != nil && !os.IsNotExist(err) {
			return nil, errors.Join(err, undo())
		}
	}
	return w.reloadLocked()
}

// fileIsShared reports whether another module of the manifest is the same file (with other bindings, say).
func (w *Workspace) fileIsShared(m *Module) bool {
	file, err := os.Stat(filepath.Join(w.dir, m.Path))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(w.cur.Modules, func(o *Module) bool {
		other, err := os.Stat(filepath.Join(w.dir, o.Path))
		return o.Name != m.Name && err == nil && os.SameFile(file, other)
	})
}

// Watch hot-reloads the project on any .rules / manifest change in the project directory (fsnotify +
// 150ms debounce, mirroring loader.Watch). onReload is called with the swapped project (or the error).
func (w *Workspace) Watch(onReload func(*Project, error)) (func() error, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(w.dir)
	if err != nil {
		_ = watcher.Close()
		return nil, err
	}
	if err := watcher.Add(abs); err != nil {
		_ = watcher.Close()
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		var timer *time.Timer
		debounce := func() {
			p, err := w.Reload()
			if onReload != nil {
				onReload(p, err)
			}
		}
		for {
			select {
			case <-done:
				return
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if !relevantPath(ev.Name) {
					continue
				}
				if timer != nil {
					timer.Stop()
				}
				timer = time.AfterFunc(150*time.Millisecond, debounce)
			case _, ok := <-watcher.Errors:
				if !ok {
					return
				}
			}
		}
	}()
	return func() error { close(done); return watcher.Close() }, nil
}

// validateCandidate compiles+links an in-memory candidate and enforces strict mode, WITHOUT persisting.
// It reuses the workspace's compile cache, so validating an edit only recompiles the changed module.
func (w *Workspace) validateCandidate(srcs []SourceModule) error {
	cand, err := compileSourceModules(w.cur.Manifest.Name, srcs, w.cache)
	if err != nil {
		return err
	}
	if w.strict && cand.Blockers() > 0 {
		return fmt.Errorf("%d verification blocker(s) (strict mode) — change not applied", cand.Blockers())
	}
	return nil
}

// reloadLocked reloads from disk (incrementally for dir projects) and swaps cur (caller holds w.mu). It
// re-applies strict mode so no swap path can bypass it.
func (w *Workspace) reloadLocked() (*Project, error) {
	p, err := w.load()
	if err != nil {
		return nil, err
	}
	if w.strict && p.Blockers() > 0 {
		return nil, fmt.Errorf("%d verification blocker(s) (strict mode) — change not applied", p.Blockers())
	}
	w.swap(p)
	return p, nil
}

// currentSources snapshots the current modules as in-memory SourceModules (name, source, uses).
func (w *Workspace) currentSources() []SourceModule {
	out := make([]SourceModule, 0, len(w.cur.Modules))
	for _, m := range w.cur.Modules {
		out = append(out, SourceModule{Name: m.Name, Source: string(m.Source), Uses: m.Uses})
	}
	return out
}

// sourcesReplacing returns the current sources with one module's source replaced.
func (w *Workspace) sourcesReplacing(name, source string) []SourceModule {
	out := w.currentSources()
	for i := range out {
		if out[i].Name == name {
			out[i].Source = source
		}
	}
	return out
}

// dependentsOf returns the names of modules that bind (via `uses`) to a decision of the named module.
func (w *Workspace) dependentsOf(name string) []string {
	var deps []string
	for _, m := range w.cur.Modules {
		for _, target := range m.Uses {
			if tmod, _, err := splitRef(target); err == nil && tmod == name {
				deps = append(deps, m.Name)
				break
			}
		}
	}
	sort.Strings(deps)
	return deps
}

// editManifest rewrites the module list of the manifest, and nothing else: what a person wrote in the file,
// fields that feelc does not know included, stays. It returns how to put the previous text back. A manifest
// without a list needs no edit, its modules are the files of the directory.
func (w *Workspace) editManifest(edit func(modules []*strictjson.Object) ([]*strictjson.Object, error)) (undo func() error, err error) {
	path := filepath.Join(w.dir, ManifestName)
	undo = func() error { return nil }
	if !w.hasManifest {
		return undo, nil
	}
	before, err := os.ReadFile(path)
	if err != nil {
		return undo, err
	}
	man, err := strictjson.ParseObject(before)
	if err != nil {
		return undo, fmt.Errorf("%s: %w", ManifestName, err)
	}
	var texts []json.RawMessage
	if raw := man.Get("modules"); raw != nil {
		if err := json.Unmarshal(raw, &texts); err != nil {
			return undo, fmt.Errorf("%s: %w", ManifestName, err)
		}
	}
	if len(texts) == 0 {
		return undo, nil
	}
	modules := make([]*strictjson.Object, len(texts))
	for i, t := range texts {
		if modules[i], err = strictjson.ParseObject(t); err != nil {
			return undo, fmt.Errorf("%s: %w", ManifestName, err)
		}
	}
	if modules, err = edit(modules); err != nil {
		return undo, err
	}
	texts = texts[:0]
	for _, m := range modules {
		t, err := m.Text()
		if err != nil {
			return undo, err
		}
		texts = append(texts, t)
	}
	if err := man.Set("modules", texts); err != nil {
		return undo, err
	}
	after, err := man.Text()
	if err != nil {
		return undo, err
	}
	return func() error { return atomicfile.Write(path, before) }, atomicfile.Write(path, after)
}

// checkMatch compares the hash a caller read with the file as it is now, which someone may have edited
// without going through feelc. When it was, the project is read again: the caller will ask for the new text.
func (w *Workspace) checkMatch(m *Module, ifMatch string) error {
	if ifMatch == "" {
		return nil
	}
	now, err := os.ReadFile(filepath.Join(w.dir, m.Path))
	if err == nil && hashSource(now) == ifMatch {
		return nil
	}
	if err != nil || !bytes.Equal(now, m.Source) {
		if _, err := w.reloadLocked(); err != nil { // a broken file keeps the current project
			return fmt.Errorf("%w; %s on disk cannot be loaded: %v", ErrPreconditionFailed, m.Path, err)
		}
	}
	return ErrPreconditionFailed
}

// relevantPath reports whether a changed path is a module or manifest file (ignore temp/rename churn).
func relevantPath(name string) bool {
	base := filepath.Base(name)
	if strings.HasPrefix(base, atomicfile.Prefix) {
		return false // our own atomic-write temp files
	}
	return strings.HasSuffix(name, ".rules") || base == ManifestName
}
