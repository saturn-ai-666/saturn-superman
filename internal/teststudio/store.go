package teststudio

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	ResultNotRun  = "未执行"
	ResultPass    = "通过"
	ResultBlocked = "条件不满足"
	ResultBug     = "条件满足有bug"
)

// NewProject returns an empty project with a stable ID.
func NewProject(name string, now time.Time) Project {
	if strings.TrimSpace(name) == "" {
		name = "Superman 移动端测试"
	}
	return Project{ID: newID("project"), Name: strings.TrimSpace(name), CreatedAt: now, UpdatedAt: now}
}

// DefaultProjectPath is the per-user location for the current workspace.
// The directory name intentionally follows the new Superman product name.
func DefaultProjectPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Superman", "test-studio", "project.json"), nil
}

// Load reads a project. A missing file returns a new empty project.
func Load(path string) (Project, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return NewProject("", time.Now()), nil
	}
	if err != nil {
		return Project{}, err
	}
	var p Project
	if err := json.Unmarshal(b, &p); err != nil {
		return Project{}, fmt.Errorf("decode test project: %w", err)
	}
	if p.ID == "" {
		p.ID = newID("project")
	}
	if p.Name == "" {
		p.Name = "Superman 移动端测试"
	}
	return p, nil
}

// Save writes a project atomically with user-only permissions where the OS
// supports them. Test cases can contain environment details, so the store
// must not create a world-readable file.
func Save(path string, p Project) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("test project path is required")
	}
	now := time.Now()
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now
	if p.ID == "" {
		p.ID = newID("project")
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("encode test project: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".project-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// LoadLatestRun restores the most recently created test-studio run manifest,
// allowing reports to be exported after Superman has been restarted.
func LoadLatestRun(projectPath string) (RunManifest, error) {
	dir := filepath.Join(filepath.Dir(projectPath), "runs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return RunManifest{}, err
	}
	var latest RunManifest
	found := false
	for _, entry := range entries {
		if entry.IsDir() || strings.ToLower(filepath.Ext(entry.Name())) != ".json" {
			continue
		}
		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			continue
		}
		var candidate RunManifest
		if json.Unmarshal(data, &candidate) != nil || candidate.RunID == "" {
			continue
		}
		if !found || candidate.CreatedAt.After(latest.CreatedAt) {
			latest, found = candidate, true
		}
	}
	if !found {
		return RunManifest{}, os.ErrNotExist
	}
	return latest, nil
}

// ValidateCase checks the parts of the SpecX contract that are needed before
// a case can enter the execution queue.
func ValidateCase(c Case) error {
	if strings.TrimSpace(c.CaseID) == "" {
		return errors.New("case_id is required")
	}
	if strings.TrimSpace(c.CaseName) == "" {
		return errors.New("case_name is required")
	}
	if len(c.Platforms) == 0 {
		return errors.New("platforms must not be empty")
	}
	seen := map[Platform]bool{}
	for _, p := range c.Platforms {
		if p != Android && p != IOS {
			return fmt.Errorf("unsupported platform %q", p)
		}
		if seen[p] {
			return fmt.Errorf("duplicate platform %q", p)
		}
		seen[p] = true
	}
	if len(c.Steps) == 0 {
		return errors.New("steps must not be empty")
	}
	for i, step := range c.Steps {
		if step.Index == 0 {
			c.Steps[i].Index = i + 1
		}
	}
	return nil
}

// MergeCases adds or replaces cases by case_id while preserving source order.
func MergeCases(existing, incoming []Case) []Case {
	out := slices.Clone(existing)
	indexes := make(map[string]int, len(out))
	for i, c := range out {
		indexes[c.CaseID] = i
	}
	for _, c := range incoming {
		if i, ok := indexes[c.CaseID]; ok {
			out[i] = c
			continue
		}
		indexes[c.CaseID] = len(out)
		out = append(out, c)
	}
	return out
}

func newID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

// NewRunManifest prepares an execution request without starting a device.
func NewRunManifest(p Project, platforms []Platform, now time.Time) RunManifest {
	ids := make([]string, 0, len(p.Cases))
	for _, c := range p.Cases {
		ids = append(ids, c.CaseID)
	}
	sources := make([]string, 0, len(p.SourcePaths))
	for _, s := range p.SourcePaths {
		sources = append(sources, s.Path)
	}
	return RunManifest{RunID: newID("run"), ProjectID: p.ID, CaseIDs: ids, Platforms: slices.Clone(platforms), SourcePaths: sources, CreatedAt: now, Status: "pending_specx_queue"}
}
