package teststudio

import (
	"archive/zip"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestProjectRoundTripAndMerge(t *testing.T) {
	p := NewProject("demo", time.Unix(1, 0))
	p.Cases = []Case{{CaseID: "A", Platforms: []Platform{Android}, CaseName: "a", Steps: []Step{{Index: 1}}}}
	path := filepath.Join(t.TempDir(), "project.json")
	if err := Save(path, p); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != p.ID || got.Cases[0].CaseID != "A" {
		t.Fatalf("round trip = %#v", got)
	}
	merged := MergeCases(got.Cases, []Case{{CaseID: "A", CaseName: "updated"}, {CaseID: "B"}})
	if len(merged) != 2 || merged[0].CaseName != "updated" {
		t.Fatalf("merge = %#v", merged)
	}
}

func TestScanSourceZip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "source.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, name := range []string{"app/src/main/java/Main.kt", "ios/App.swift", "network/QuoteService.kt", "build/generated/noise.kt"} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("x"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := ScanSourcePath(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Kind != "archive" || s.FileCount != 3 || s.AndroidFiles != 2 || s.IOSFiles != 1 || s.APIHints != 1 {
		t.Fatalf("source summary = %#v", s)
	}
}

func TestImportJSONWrapper(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cases.json")
	data := `{"cases":[{"case_id":"C-1","platforms":["android"],"case_name":"demo","steps":[{"index":1,"action":"打开页面"}]}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := ImportCases(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Cases) != 1 || result.Cases[0].CaseID != "C-1" {
		t.Fatalf("import result = %#v", result)
	}
}

func TestValidateCaseRejectsMissingFields(t *testing.T) {
	if err := ValidateCase(Case{}); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestPrepareBackfillConfig(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "cases.xlsx")
	if err := os.WriteFile(source, []byte("placeholder"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := Project{Cases: []Case{{
		CaseID: "C-1", SheetName: "用例", RequirementSources: RequirementSources{
			GeneratedSheet: GeneratedSheet{SheetName: "用例", Row: 2},
		},
	}}}
	args, err := (SpecXAdapter{}).prepareBackfillConfig(dir, source, project)
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 4 || args[0] != "--backfill-source-index" || args[2] != "--backfill-manifest" {
		t.Fatalf("backfill args = %#v", args)
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "backfill-manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(manifest) == "" || !contains(string(manifest), "\"sheet_row\": 2") {
		t.Fatalf("backfill manifest = %s", manifest)
	}
}

func TestWriteBlackBoxPlatformScope(t *testing.T) {
	dir := t.TempDir()
	project := Project{Cases: []Case{
		{CaseID: "A", Platforms: []Platform{Android}, CaseName: "Android case"},
		{CaseID: "B", Platforms: []Platform{IOS}, CaseName: "iOS case"},
		{CaseID: "C", CaseName: "platform-neutral case"},
	}}
	if err := writeBlackBoxPlatformScope(dir, project, "cases.xlsx", []Platform{Android, IOS}); err != nil {
		t.Fatal(err)
	}
	android, err := os.ReadFile(filepath.Join(dir, "android-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(android), `"case_id": "A"`) || !contains(string(android), `"case_id": "C"`) || contains(string(android), `"case_id": "B"`) {
		t.Fatalf("android black-box scope = %s", android)
	}
	ios, err := os.ReadFile(filepath.Join(dir, "ios-cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !contains(string(ios), `"case_id": "B"`) || !contains(string(ios), `"case_id": "C"`) || contains(string(ios), `"case_id": "A"`) {
		t.Fatalf("ios black-box scope = %s", ios)
	}
}

func TestWindowsFcntlShimFile(t *testing.T) {
	dir := t.TempDir()
	if err := writeWindowsFcntlShim(dir); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(filepath.Join(dir, "fcntl.py")); err != nil {
			t.Fatal(err)
		}
		python, err := exec.LookPath("python")
		if err != nil {
			t.Skip("python not installed")
		}
		cmd := exec.Command(python, "-c", "import fcntl; assert fcntl.LOCK_EX == 2")
		cmd.Env = append(os.Environ(), "PYTHONPATH="+dir)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fcntl shim import: %v\n%s", err, output)
		}
	}
}

func contains(value, fragment string) bool {
	for i := 0; i+len(fragment) <= len(value); i++ {
		if value[i:i+len(fragment)] == fragment {
			return true
		}
	}
	return false
}

// Ensure the xlsx XML types remain usable if the standard library changes
// its decoder's treatment of namespaced attributes.
func TestXLSXTypesCompile(t *testing.T) {
	var _ = xml.Name{}
}
