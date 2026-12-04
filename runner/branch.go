package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andysu/collatz-game/ledger"
)

// BranchInfo is branch.json of a branch: where it comes from and what it
// changed (docs/ARCH.md 37). The parent run is only read.
type BranchInfo struct {
	Parent    string         `json:"parent"`   // absolute path of the parent run directory
	Snapshot  string         `json:"snapshot"` // file in the parent's snapshot directory
	SHA256    string         `json:"sha256"`
	StateHash string         `json:"state_hash"`
	Tick      uint64         `json:"tick"`
	Reason    string         `json:"reason"`
	Changes   []ConfigChange `json:"changes"` // empty for a control branch
	Created   time.Time      `json:"created"`
}

// ConfigChange is a configuration value of a branch that differs from its
// parent, named by its JSON path (e.g. world.vm.fuel).
type ConfigChange struct {
	Path string          `json:"path"`
	Old  json.RawMessage `json:"old"`
	New  json.RawMessage `json:"new"`
}

// BranchDirName is the directory name of a branch of the run in parent from
// the snapshot file snapshot: <parent name>-b<snapshot tick>-<UTC time>.
func BranchDirName(parent, snapshot string, start time.Time) string {
	tick := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(snapshot), "tick-"), ".json.gz")
	if t := strings.TrimLeft(tick, "0"); t != "" {
		tick = t
	} else {
		tick = "0"
	}
	if abs, err := filepath.Abs(parent); err == nil {
		parent = abs // "." when the snapshot path is relative to the run
	}
	return fmt.Sprintf("%s-b%s-%s", filepath.Base(parent), tick, start.UTC().Format("20060102T150405Z"))
}

// ParentSnapshot finds the snapshot file path in the manifest of its run and
// returns the run directory, the manifest entry and the run's configuration.
func ParentSnapshot(path string) (string, SnapshotEntry, Config, error) {
	sdir := filepath.Dir(path)
	if filepath.Base(sdir) != SnapshotDir {
		return "", SnapshotEntry{}, Config{}, fmt.Errorf("%w: %s is not in the %s directory of a run", ErrSnapshot, path, SnapshotDir)
	}
	parent := filepath.Dir(sdir)
	m, err := ReadManifest(parent)
	if err != nil {
		return "", SnapshotEntry{}, Config{}, err
	}
	i := slices.IndexFunc(m, func(e SnapshotEntry) bool { return e.File == filepath.Base(path) })
	if i < 0 {
		return "", SnapshotEntry{}, Config{}, fmt.Errorf("%w: %s is not in the manifest", ErrSnapshot, filepath.Base(path))
	}
	f, err := os.Open(filepath.Join(parent, "config.json"))
	if err != nil {
		return "", SnapshotEntry{}, Config{}, fmt.Errorf("runner: %w", err)
	}
	defer f.Close()
	cfg, err := LoadConfig(f)
	if err != nil {
		return "", SnapshotEntry{}, Config{}, err
	}
	if runConfigHash(cfg) != m[i].ConfigHash {
		return "", SnapshotEntry{}, Config{}, fmt.Errorf("%w: config.json of the parent differs from the configuration of the snapshot", ErrSnapshot)
	}
	return parent, m[i], cfg, nil
}

// Branch creates the run directory dir (its parent must exist, dir itself
// must not) as a branch of the run that wrote the snapshot file snapshot,
// with the configuration cfg, and runs it for cfg.Ticks ticks from the
// snapshot. The branch gets the parent's discovery ledger and run files up to
// the snapshot, the snapshot itself and branch.json; the parent stays as it
// is. A branch with the parent's configuration (a control branch) continues
// exactly as the parent would have. If the branch cannot start, dir is
// removed.
func Branch(ctx context.Context, snapshot string, cfg Config, dir, reason string, opt Options) (Summary, error) {
	sum := Summary{Dir: dir}
	if err := cfg.Validate(); err != nil {
		return sum, err
	}
	parent, e, pcfg, err := ParentSnapshot(snapshot)
	if err != nil {
		return sum, err
	}
	changes, err := configChanges(pcfg, cfg)
	if err != nil {
		return sum, err
	}
	abs, err := filepath.Abs(parent)
	if err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	if adir, err := filepath.Abs(dir); err != nil || adir == abs || strings.HasPrefix(adir, abs+string(filepath.Separator)) {
		return sum, fmt.Errorf("%w: the branch directory %s is inside its parent %s", ErrSnapshot, dir, parent)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	started := false
	defer func() {
		if !started {
			os.RemoveAll(dir) // created above: nothing else is in it
		}
	}()
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	info := BranchInfo{Parent: abs, Snapshot: e.File, SHA256: e.SHA256, StateHash: e.StateHash, Tick: e.Tick,
		Reason: reason, Changes: changes, Created: now().UTC()}
	if err := copyHistory(parent, dir, e); err != nil {
		return sum, err
	}
	e.Reason, e.ConfigHash = ReasonBranch, runConfigHash(cfg)
	line, _ := json.Marshal(e)
	if err := writeAtomic(filepath.Join(dir, SnapshotDir, "manifest.jsonl"), append(line, '\n')); err != nil {
		return sum, err
	}
	if err := writeJSON(filepath.Join(dir, "config.json"), cfg); err != nil {
		return sum, err
	}
	if err := writeJSON(filepath.Join(dir, "branch.json"), info); err != nil {
		return sum, err
	}
	sum, err = continueRun(ctx, dir, cfg, e, true, opt)
	started = err == nil || sum.Stopped != "" // the world ran: keep the branch
	return sum, err
}

// copyHistory copies the discovery ledger, the run files and the snapshot
// file of the parent as they were at the snapshot e.
func copyHistory(parent, dir string, e SnapshotEntry) error {
	if err := ledger.CopyPrefix(filepath.Join(parent, "ledger.jsonl"), filepath.Join(dir, "ledger.jsonl"), e.LedgerRecords, e.LedgerLastHash); err != nil {
		return fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	for _, name := range runFileNames {
		if _, ok := e.Files[name]; !ok && (name == KnowledgeFile || name == ArchiveFile) {
			// A snapshot made before the archive existed: the branch starts it empty.
			if err := createIfMissing(filepath.Join(dir, name)); err != nil {
				return fmt.Errorf("runner: %w", err)
			}
			continue
		}
		if err := copyPrefix(filepath.Join(parent, name), filepath.Join(dir, name), e.Files[name]); err != nil {
			return err
		}
	}
	if err := os.Mkdir(filepath.Join(dir, SnapshotDir), 0o755); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	if filepath.Base(e.File) != e.File {
		return fmt.Errorf("%w: bad file name %q", ErrSnapshot, e.File)
	}
	data, err := os.ReadFile(filepath.Join(parent, SnapshotDir, e.File))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	return writeAtomic(filepath.Join(dir, SnapshotDir, e.File), data) // its checksum is verified when it is read
}

// copyPrefix copies the first n bytes of src to the new file dst.
func copyPrefix(src, dst string, n int64) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	k, err := io.CopyN(out, in, n)
	if errors.Is(err, io.EOF) {
		err = fmt.Errorf("%w: %s has %d bytes, the snapshot expects %d", ErrSnapshot, filepath.Base(src), k, n)
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// configChanges lists the JSON values of b that differ from a, by path,
// except the number of ticks.
func configChanges(a, b Config) ([]ConfigChange, error) {
	fa, err := flatten(a)
	if err != nil {
		return nil, err
	}
	fb, err := flatten(b)
	if err != nil {
		return nil, err
	}
	out := []ConfigChange{}
	for p, nv := range fb {
		if ov := fa[p]; p != "ticks" && !bytes.Equal(ov, nv) { // the length of a run is not a rule
			out = append(out, ConfigChange{Path: p, Old: ov, New: nv})
		}
	}
	for p, ov := range fa { // a value left out of b (omitempty) is removed
		if _, ok := fb[p]; !ok {
			out = append(out, ConfigChange{Path: p, Old: ov})
		}
	}
	slices.SortFunc(out, func(x, y ConfigChange) int { return strings.Compare(x.Path, y.Path) })
	return out, nil
}

// flatten maps the JSON paths of the leaves of v to their JSON values.
func flatten(v any) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	out := map[string]json.RawMessage{}
	var walk func(prefix string, raw json.RawMessage) error
	walk = func(prefix string, raw json.RawMessage) error {
		var obj map[string]json.RawMessage
		if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
			if err := json.Unmarshal(raw, &obj); err != nil {
				return err
			}
			for k, sub := range obj {
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				if err := walk(p, sub); err != nil {
					return err
				}
			}
			return nil
		}
		out[prefix] = raw
		return nil
	}
	if err := walk("", b); err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	return out, nil
}
