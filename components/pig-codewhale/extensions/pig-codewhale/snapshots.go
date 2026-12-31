package pigcodewhale

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	maxSnapshotFileBytes = 2 * 1024 * 1024 // 2 MiB per tracked file
	maxSnapshotFiles     = 500
)

// SnapshotManifest describes one workspace snapshot stored outside the project
// under <agentDir>/codewhale/snapshots/<projectHash>/<id>/.
type SnapshotManifest struct {
	ID        string            `json:"id"`
	Label     string            `json:"label"`
	CreatedAt string            `json:"createdAt"`
	GitHead   string            `json:"gitHead,omitempty"`
	Files     map[string]string `json:"files"` // relative path (slash-separated) -> sha256 content hash
}

// snapshotIndexEntry records one snapshot created by this installation.
// Ordering is determined solely by index insertion order (newest last),
// never by a timestamp inside a manifest file.
type snapshotIndexEntry struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	CreatedAt      string `json:"createdAt"`
	ManifestSHA256 string `json:"manifestSha256"`
}

type snapshotIndex struct {
	ProjectPath string               `json:"projectPath"`
	Entries     []snapshotIndexEntry `json:"entries"`
}

// SnapshotsDir returns the external snapshot store directory for cwd under
// <agentDir>/codewhale/snapshots/<projectHash>, keyed by cwd's resolved path.
// Keeping snapshots outside the project matches upstream CodeWhale's external
// snapshot store (~/.codewhale/snapshots/<project_hash>/) and ensures a cloned
// repository can never ship snapshots that /undo or /restore will apply.
func SnapshotsDir(cwd string) string {
	return SnapshotsDirForAgent(cwd, ResolvePigAgentDir(""))
}

// SnapshotsDirForAgent returns the external snapshot store directory for cwd
// rooted under agentDir.
func SnapshotsDirForAgent(cwd, agentDir string) string {
	key := projectSnapshotKey(cwd)
	return filepath.Join(agentDir, "codewhale", "snapshots", key)
}

func projectSnapshotKey(cwd string) string {
	canon := canonicalProjectPath(cwd)
	sum := sha256.Sum256([]byte(projectPathKey(canon)))
	return hex.EncodeToString(sum[:16])
}

func snapshotIndexPath(storeDir string) string {
	return filepath.Join(storeDir, "index.json")
}

// UntrackedProjectSnapshots lists any snapshot directories found inside
// <cwd>/.codewhale/snapshots/ that are not owned by this installation's
// external store. These are NEVER migrated or applied; callers warn the user.
func UntrackedProjectSnapshots(cwd string) []string {
	if strings.TrimSpace(cwd) == "" {
		return nil
	}
	projDir := filepath.Join(cwd, ".codewhale", "snapshots")
	entries, err := os.ReadDir(projDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

// validateSnapshotID rejects empty IDs, path separators, traversal segments,
// and characters outside [A-Za-z0-9._-].
func validateSnapshotID(id string) error {
	if id == "" || id == "." || id == ".." {
		return fmt.Errorf("invalid snapshot id %q", id)
	}
	if strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return fmt.Errorf("invalid snapshot id %q: path traversal not allowed", id)
	}
	if len(id) > 128 {
		return fmt.Errorf("invalid snapshot id %q: too long", id)
	}
	for i := range len(id) {
		c := id[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return fmt.Errorf("invalid snapshot id %q: disallowed character", id)
		}
	}
	return nil
}

// validateSnapshotRelPath checks that a manifest file entry is a clean,
// relative, slash-separated path with no traversal or absolute components.
func validateSnapshotRelPath(relSlash string) error {
	if relSlash == "" || strings.HasPrefix(relSlash, "/") || strings.Contains(relSlash, `\`) {
		return fmt.Errorf("invalid snapshot file path %q", relSlash)
	}
	if strings.ContainsRune(relSlash, 0) {
		return fmt.Errorf("invalid snapshot file path %q", relSlash)
	}
	parts := strings.Split(relSlash, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid snapshot file path %q", relSlash)
		}
	}
	if filepath.IsAbs(filepath.FromSlash(relSlash)) || filepath.VolumeName(filepath.FromSlash(relSlash)) != "" {
		return fmt.Errorf("invalid snapshot file path %q", relSlash)
	}
	return nil
}

// CreateSnapshot captures a lightweight file-backup snapshot of workspace files
// (skipping .git, .codewhale, node_modules, vendor, and oversized binaries)
// into the external snapshot store under the agent directory and records it
// in index.json.
func CreateSnapshot(cwd, label, gitHead string) (SnapshotManifest, error) {
	return CreateSnapshotInStore(cwd, ResolvePigAgentDir(""), label, gitHead)
}

// CreateSnapshotInStore captures a snapshot of cwd into agentDir's external store.
func CreateSnapshotInStore(cwd, agentDir, label, gitHead string) (SnapshotManifest, error) {
	if strings.TrimSpace(cwd) == "" {
		return SnapshotManifest{}, fmt.Errorf("cannot create snapshot: empty workspace directory")
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return SnapshotManifest{}, fmt.Errorf("open workspace root: %w", err)
	}
	defer root.Close()

	now := time.Now().UTC()
	id := fmt.Sprintf("snap-%s-%09d", now.Format("20060102-150405"), now.Nanosecond())
	if err := validateSnapshotID(id); err != nil {
		return SnapshotManifest{}, err
	}
	if strings.TrimSpace(label) == "" {
		label = "manual"
	}

	storeDir := SnapshotsDirForAgent(cwd, agentDir)
	snapDir := filepath.Join(storeDir, id)
	filesDir := filepath.Join(snapDir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return SnapshotManifest{}, err
	}

	manifest := SnapshotManifest{
		ID:        id,
		Label:     strings.TrimSpace(label),
		CreatedAt: now.Format(time.RFC3339Nano),
		GitHead:   strings.TrimSpace(gitHead),
		Files:     make(map[string]string),
	}

	count := 0
	err = filepath.WalkDir(cwd, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(cwd, path)
		if err != nil || rel == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if shouldSkipSnapshotDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if count >= maxSnapshotFiles {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if err := validateSnapshotRelPath(relSlash); err != nil {
			return nil
		}
		info, err := root.Lstat(relSlash)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSnapshotFileBytes {
			return nil
		}
		data, err := root.ReadFile(relSlash)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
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
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		return SnapshotManifest{}, err
	}
	manifestSum := sha256.Sum256(raw)

	idx, err := loadSnapshotIndex(storeDir)
	if err != nil {
		return SnapshotManifest{}, err
	}
	idx.ProjectPath = canonicalProjectPath(cwd)
	idx.Entries = append(idx.Entries, snapshotIndexEntry{
		ID:             manifest.ID,
		Label:          manifest.Label,
		CreatedAt:      manifest.CreatedAt,
		ManifestSHA256: hex.EncodeToString(manifestSum[:]),
	})
	if err := saveSnapshotIndex(storeDir, idx); err != nil {
		return SnapshotManifest{}, err
	}
	return manifest, nil
}

// EnsureRestorePoint reuses an unchanged restore point for consecutive tool
// calls and takes a fresh snapshot when any tracked file was created, removed
// or changed externally.
func EnsureRestorePoint(cwd, label, gitHead string, previous *SnapshotManifest) (SnapshotManifest, bool, error) {
	return EnsureRestorePointInStore(cwd, ResolvePigAgentDir(""), label, gitHead, previous)
}

// EnsureRestorePointInStore reuses previous when the workspace still matches
// its manifest; otherwise it captures a fresh snapshot in agentDir's store.
func EnsureRestorePointInStore(cwd, agentDir, label, gitHead string, previous *SnapshotManifest) (SnapshotManifest, bool, error) {
	if previous != nil && previous.ID != "" && workspaceMatchesManifest(cwd, *previous) {
		return *previous, true, nil
	}
	snap, err := CreateSnapshotInStore(cwd, agentDir, label, gitHead)
	if err != nil {
		return SnapshotManifest{}, false, err
	}
	return snap, false, nil
}

// workspaceMatchesManifest reports whether cwd's tracked files exactly match
// the snapshot manifest: same set of files and same content hashes.
func workspaceMatchesManifest(cwd string, manifest SnapshotManifest) bool {
	if strings.TrimSpace(cwd) == "" {
		return false
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return false
	}
	defer root.Close()

	seen := 0
	matches := true
	_ = filepath.WalkDir(cwd, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !matches {
			return nil
		}
		rel, err := filepath.Rel(cwd, path)
		if err != nil || rel == "." {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if shouldSkipSnapshotDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if err := validateSnapshotRelPath(relSlash); err != nil {
			return nil
		}
		info, err := root.Lstat(relSlash)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSnapshotFileBytes {
			return nil
		}
		data, err := root.ReadFile(relSlash)
		if err != nil {
			matches = false
			return nil
		}
		sum := sha256.Sum256(data)
		want, ok := manifest.Files[relSlash]
		if !ok || want != hex.EncodeToString(sum[:]) {
			matches = false
			return nil
		}
		seen++
		if seen > len(manifest.Files) {
			matches = false
		}
		return nil
	})
	return matches && seen == len(manifest.Files)
}

// ListSnapshots returns all verified snapshots recorded in the external index
// for cwd, newest first by index insertion order (not manifest timestamp).
func ListSnapshots(cwd string) ([]SnapshotManifest, error) {
	return ListSnapshotsInStore(cwd, ResolvePigAgentDir(""))
}

// ListSnapshotsInStore returns all verified snapshots recorded in agentDir's
// external index for cwd, newest first by index insertion order.
func ListSnapshotsInStore(cwd, agentDir string) ([]SnapshotManifest, error) {
	storeDir := SnapshotsDirForAgent(cwd, agentDir)
	idx, err := loadSnapshotIndex(storeDir)
	if err != nil {
		return nil, err
	}
	var out []SnapshotManifest
	// Walk index in reverse insertion order (newest created by this install first).
	for i := len(idx.Entries) - 1; i >= 0; i-- {
		entry := idx.Entries[i]
		m, ok := loadVerifiedManifest(storeDir, entry)
		if !ok {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}

func loadVerifiedManifest(storeDir string, entry snapshotIndexEntry) (SnapshotManifest, bool) {
	if err := validateSnapshotID(entry.ID); err != nil {
		return SnapshotManifest{}, false
	}
	mPath := filepath.Join(storeDir, entry.ID, "manifest.json")
	raw, err := os.ReadFile(mPath)
	if err != nil {
		return SnapshotManifest{}, false
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != entry.ManifestSHA256 {
		return SnapshotManifest{}, false
	}
	var m SnapshotManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return SnapshotManifest{}, false
	}
	if err := validateSnapshotID(m.ID); err != nil || m.ID != entry.ID {
		return SnapshotManifest{}, false
	}
	return m, true
}

// RestoreSnapshot restores workspace files to match the indexed snapshot with
// id (exact or unique prefix), or the latest indexed snapshot when id is empty,
// "last", or "latest".
//
// All workspace writes and deletes are performed through os.Root and check for
// symbolic links so no link inside the workspace can redirect writes or deletes
// outside cwd.
//
// Deletion policy: RestoreSnapshot NEVER mass-deletes workspace files that were
// not tracked by the snapshot. If a file existed in the snapshot, it is restored
// to its recorded content; if a path is in createdAfter (files known to have
// been created during the turn after the snapshot), only those files (when not
// present in the snapshot's Files map) are removed. When createdAfter is nil,
// RestoreSnapshot restores snapshot files and deletes nothing outside the
// snapshot's recorded set.
func RestoreSnapshot(cwd, id string, createdAfter ...string) (SnapshotManifest, int, int, error) {
	return RestoreSnapshotFromStore(cwd, ResolvePigAgentDir(""), id, createdAfter...)
}

// RestoreSnapshotFromStore restores an indexed snapshot from agentDir's external store.
func RestoreSnapshotFromStore(cwd, agentDir, id string, createdAfter ...string) (SnapshotManifest, int, int, error) {
	id = strings.TrimSpace(id)
	if id != "" && id != "last" && id != "latest" {
		if err := validateSnapshotID(id); err != nil {
			return SnapshotManifest{}, 0, 0, err
		}
	}

	snaps, err := ListSnapshotsInStore(cwd, agentDir)
	if err != nil {
		return SnapshotManifest{}, 0, 0, err
	}
	if len(snaps) == 0 {
		return SnapshotManifest{}, 0, 0, fmt.Errorf("no workspace snapshots found")
	}

	var target *SnapshotManifest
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

	if err := validateSnapshotID(target.ID); err != nil {
		return SnapshotManifest{}, 0, 0, err
	}

	root, err := os.OpenRoot(cwd)
	if err != nil {
		return SnapshotManifest{}, 0, 0, fmt.Errorf("open workspace root: %w", err)
	}
	defer root.Close()

	storeDir := SnapshotsDirForAgent(cwd, agentDir)
	filesDir := filepath.Join(storeDir, target.ID, "files")
	filesRoot, err := os.OpenRoot(filesDir)
	if err != nil {
		return *target, 0, 0, fmt.Errorf("open snapshot files root: %w", err)
	}
	defer filesRoot.Close()

	restored := 0
	removed := 0

	// 1. Restore every file in the snapshot manifest via os.Root, rejecting
	// any symbolic link at the destination or along its parent directories.
	for relSlash, wantHash := range target.Files {
		if err := validateSnapshotRelPath(relSlash); err != nil {
			return *target, restored, removed, err
		}
		if err := ensureNoSymlinkComponents(root, relSlash); err != nil {
			return *target, restored, removed, err
		}
		data, err := filesRoot.ReadFile(relSlash)
		if err != nil {
			return *target, restored, removed, fmt.Errorf("reading snapshot file %s: %w", relSlash, err)
		}
		if wantHash != "" {
			gotSum := sha256.Sum256(data)
			if hex.EncodeToString(gotSum[:]) != wantHash {
				return *target, restored, removed, fmt.Errorf("snapshot file %s failed integrity check", relSlash)
			}
		}
		mode := os.FileMode(0o644)
		if info, err := filesRoot.Lstat(relSlash); err == nil {
			mode = info.Mode().Perm()
		}
		if err := mkdirAllInRoot(root, pathDirSlash(relSlash)); err != nil {
			return *target, restored, removed, err
		}
		if err := writeFileInRoot(root, relSlash, data, mode); err != nil {
			return *target, restored, removed, err
		}
		restored++
	}

	// 2. Remove only explicitly recorded post-snapshot created files that were
	// NOT in target.Files (never mass-deleting arbitrary workspace files).
	seenDelete := make(map[string]bool, len(createdAfter))
	for _, rawRel := range createdAfter {
		relSlash := filepath.ToSlash(filepath.Clean(strings.TrimSpace(rawRel)))
		if relSlash == "." || relSlash == "" || seenDelete[relSlash] {
			continue
		}
		seenDelete[relSlash] = true
		if err := validateSnapshotRelPath(relSlash); err != nil {
			continue
		}
		if _, existed := target.Files[relSlash]; existed {
			continue
		}
		if err := ensureNoSymlinkComponents(root, relSlash); err != nil {
			continue
		}
		info, err := root.Lstat(relSlash)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := root.Remove(relSlash); err == nil {
			removed++
		}
	}

	return *target, restored, removed, nil
}

// ensureNoSymlinkComponents checks every existing prefix of relSlash inside
// root using Lstat and fails if any component (directory or final target) is a
// symbolic link.
func ensureNoSymlinkComponents(root *os.Root, relSlash string) error {
	parts := strings.Split(relSlash, "/")
	cur := ""
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		info, err := root.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("inspect %s: %w", cur, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symbolic link at %s", cur)
		}
	}
	return nil
}

func pathDirSlash(relSlash string) string {
	idx := strings.LastIndexByte(relSlash, '/')
	if idx <= 0 {
		return ""
	}
	return relSlash[:idx]
}

func mkdirAllInRoot(root *os.Root, dirSlash string) error {
	if dirSlash == "" || dirSlash == "." {
		return nil
	}
	parts := strings.Split(dirSlash, "/")
	cur := ""
	for i, part := range parts {
		if i == 0 {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		info, err := root.Lstat(cur)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to traverse symbolic link at %s", cur)
			}
			if !info.IsDir() {
				return fmt.Errorf("%s exists and is not a directory", cur)
			}
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		if err := root.Mkdir(cur, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func writeFileInRoot(root *os.Root, relSlash string, data []byte, mode os.FileMode) error {
	if info, err := root.Lstat(relSlash); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to overwrite symbolic link at %s", relSlash)
		}
		if info.IsDir() {
			return fmt.Errorf("refusing to overwrite directory at %s", relSlash)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := root.OpenFile(relSlash, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func loadSnapshotIndex(storeDir string) (snapshotIndex, error) {
	path := snapshotIndexPath(storeDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return snapshotIndex{}, nil
		}
		return snapshotIndex{}, err
	}
	var idx snapshotIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return snapshotIndex{}, fmt.Errorf("read snapshot index: %w", err)
	}
	return idx, nil
}

func saveSnapshotIndex(storeDir string, idx snapshotIndex) error {
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmpFile, err := os.CreateTemp(storeDir, ".index-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(raw); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, snapshotIndexPath(storeDir))
}

func shouldSkipSnapshotDir(name string) bool {
	switch name {
	case ".git", ".codewhale", "node_modules", "vendor", ".pig", "target", "dist", "build":
		return true
	default:
		return false
	}
}
