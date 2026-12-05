package pigcodewhale

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	maxSnapshotFileBytes = 2 * 1024 * 1024 // 2 MiB per tracked file
	maxSnapshotFiles     = 500
)

// SnapshotManifest describes one workspace snapshot stored under .codewhale/snapshots/<id>/.
type SnapshotManifest struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`
	CreatedAt string            `json:"createdAt"`
	GitHead   string            `json:"gitHead,omitempty"`
	Files     map[string]string `json:"files"` // relative path -> sha256 content hash
}

// SnapshotsDir returns <cwd>/.codewhale/snapshots.
func SnapshotsDir(cwd string) string {
	return filepath.Join(cwd, ".codewhale", "snapshots")
}

// CreateSnapshot captures a lightweight file-backup snapshot of workspace files
// (skipping .git, .codewhale, node_modules, vendor, and oversized binaries)
// so /undo or /restore <id> cleanly restores the workspace without relying on
// mutable git stash indices.
func CreateSnapshot(cwd, label, gitHead string) (SnapshotManifest, error) {
	if strings.TrimSpace(cwd) == "" {
		return SnapshotManifest{}, fmt.Errorf("cannot create snapshot: empty workspace directory")
	}
	now := time.Now().UTC()
	id := fmt.Sprintf("snap-%s-%04d", now.Format("20060102-150405"), now.Nanosecond()/100000)
	if strings.TrimSpace(label) == "" {
		label = "manual"
	}

	snapDir := filepath.Join(SnapshotsDir(cwd), id)
	filesDir := filepath.Join(snapDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return SnapshotManifest{}, err
	}

	manifest := SnapshotManifest{
		ID:        id,
		Label:     strings.TrimSpace(label),
		CreatedAt: now.Format(time.RFC3339),
		GitHead:   strings.TrimSpace(gitHead),
		Files:     make(map[string]string),
	}

	count := 0
	err := filepath.WalkDir(cwd, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(cwd, path)
		if err != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			if shouldSkipSnapshotDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if count >= maxSnapshotFiles {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxSnapshotFileBytes {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		relSlash := filepath.ToSlash(rel)
		manifest.Files[relSlash] = hex.EncodeToString(sum[:])

		dst := filepath.Join(filesDir, filepath.FromSlash(relSlash))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, info.Mode().Perm()); err != nil {
			return err
		}
		count++
		return nil
	})
	if err != nil {
		return SnapshotManifest{}, err
	}

	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return SnapshotManifest{}, err
	}
	raw = append(raw, '\n')
	manifestPath := filepath.Join(snapDir, "manifest.json")
	manifestMode := os.FileMode(0o644)
	if info, err := os.Stat(manifestPath); err == nil {
		manifestMode = info.Mode().Perm()
	}
	if err := os.WriteFile(manifestPath, raw, manifestMode); err != nil {
		return SnapshotManifest{}, err
	}
	return manifest, nil
}

// ListSnapshots returns all snapshots under <cwd>/.codewhale/snapshots, newest first.
func ListSnapshots(cwd string) ([]SnapshotManifest, error) {
	dir := SnapshotsDir(cwd)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []SnapshotManifest
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		mPath := filepath.Join(dir, e.Name(), "manifest.json")
		raw, err := os.ReadFile(mPath)
		if err != nil {
			continue
		}
		var m SnapshotManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		if m.ID == "" {
			m.ID = e.Name()
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// RestoreSnapshot restores workspace files to match the snapshot with id (exact or unique prefix),
// removing files created after the snapshot and restoring modified/deleted files.
func RestoreSnapshot(cwd, id string) (SnapshotManifest, int, int, error) {
	snaps, err := ListSnapshots(cwd)
	if err != nil {
		return SnapshotManifest{}, 0, 0, err
	}
	if len(snaps) == 0 {
		return SnapshotManifest{}, 0, 0, fmt.Errorf("no workspace snapshots found")
	}

	var target *SnapshotManifest
	id = strings.TrimSpace(id)
	if id == "" || id == "last" || id == "latest" {
		target = &snaps[0]
	} else {
		var matches []SnapshotManifest
		for _, s := range snaps {
			if s.ID == id {
				cp := s
				target = &cp
				break
			}
			if strings.HasPrefix(s.ID, id) {
				matches = append(matches, s)
			}
		}
		if target == nil {
			if len(matches) == 1 {
				target = &matches[0]
			} else if len(matches) > 1 {
				return SnapshotManifest{}, 0, 0, fmt.Errorf("ambiguous snapshot prefix %q (%d matches)", id, len(matches))
			} else {
				return SnapshotManifest{}, 0, 0, fmt.Errorf("snapshot %q not found", id)
			}
		}
	}

	snapDir := filepath.Join(SnapshotsDir(cwd), target.ID)
	filesDir := filepath.Join(snapDir, "files")
	restored := 0
	removed := 0

	// 1. Restore every file in the snapshot manifest.
	for relSlash := range target.Files {
		src := filepath.Join(filesDir, filepath.FromSlash(relSlash))
		dst := filepath.Join(cwd, filepath.FromSlash(relSlash))
		// Prevent path traversal outside cwd.
		if !isWithinRoot(cwd, dst) {
			continue
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return *target, restored, removed, fmt.Errorf("reading snapshot file %s: %w", relSlash, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return *target, restored, removed, err
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(src); err == nil {
			mode = info.Mode().Perm()
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			return *target, restored, removed, err
		}
		restored++
	}

	// 2. Remove workspace files that did not exist when the snapshot was taken.
	_ = filepath.WalkDir(cwd, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(cwd, path)
		if err != nil || rel == "." {
			return nil
		}
		if d.IsDir() {
			if shouldSkipSnapshotDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if _, ok := target.Files[relSlash]; !ok {
			if err := os.Remove(path); err == nil {
				removed++
			}
		}
		return nil
	})

	return *target, restored, removed, nil
}

func shouldSkipSnapshotDir(name string) bool {
	switch name {
	case ".git", ".codewhale", "node_modules", "vendor", ".pig", "target", "dist", "build":
		return true
	default:
		return false
	}
}

func isWithinRoot(root, candidate string) bool {
	absRoot, err1 := filepath.Abs(root)
	absCand, err2 := filepath.Abs(candidate)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absCand)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
