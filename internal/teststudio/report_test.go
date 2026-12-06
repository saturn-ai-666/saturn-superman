package teststudio

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestExportReportsEmbedEvidenceAndWriteWorkbook(t *testing.T) {
	dir := t.TempDir()
	evidence := filepath.Join(dir, "run", "artifacts", "case-1")
	if err := os.MkdirAll(evidence, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidence, "step-001.png"), []byte("png-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evidence, "evidence.json"), []byte(`{"result":"通过","summary":"页面已显示"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := Project{Name: "报告测试", Cases: []Case{{
		CaseID: "case-1", CaseName: "显示页面", Platforms: []Platform{Android}, Module: "首页",
		Steps: []Step{{Index: 1, Action: "点击按钮", Assertion: "页面可见"}},
	}}}
	manifest := &RunManifest{RunID: "run-1", RunRoots: map[string]string{string(Android): filepath.Join(dir, "run")}, CreatedAt: time.Now()}
	htmlPath := filepath.Join(dir, "report.html")
	xlsxPath := filepath.Join(dir, "report.xlsx")
	if err := ExportHTML(project, manifest, htmlPath); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(htmlPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "data:image/png;base64,") || !strings.Contains(string(data), "页面已显示") {
		t.Fatalf("HTML report did not contain embedded evidence: %s", data)
	}
	if err := ExportExcel(project, manifest, xlsxPath); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(xlsxPath)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	seenSheet := false
	for _, file := range z.File {
		if file.Name == "xl/worksheets/sheet1.xml" {
			seenSheet = true
		}
	}
	if !seenSheet {
		t.Fatal("XLSX report has no worksheet")
	}
}

func TestExportValidationHTML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "validation.html")
	checks := []ReportCheck{
		{Name: "最新价", Status: "通过", Expected: "420.50", Actual: "420.50"},
		{Name: "涨跌幅", Status: "失败", Expected: "1.25", Actual: "1.52%"},
	}
	if err := ExportValidationHTML("行情测试", checks, path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"数据校验报告", "校验字段：2", "最新价", "1.52%"} {
		if !strings.Contains(text, want) {
			t.Fatalf("validation report missing %q", want)
		}
	}
}
