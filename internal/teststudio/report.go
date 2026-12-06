package teststudio

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ReportFiles is the set of files written for a test-studio export.
type ReportFiles struct {
	HTML  string
	Excel string
}

type reportCase struct {
	Case        Case
	Platform    Platform
	Status      string
	Detail      string
	EvidenceDir string
	Images      []string
	Files       []string
}

// ExportHTML writes a self-contained report. Images are embedded as data URLs,
// so the file remains useful after the run directory is moved or archived.
func ExportHTML(project Project, manifest *RunManifest, target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("HTML report path is required")
	}
	rows := collectReportCases(project, manifest)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	var b strings.Builder
	esc := html.EscapeString
	title := project.Name + " - 测试报告"
	fmt.Fprintf(&b, "<!doctype html><html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>%s</title>", esc(title))
	b.WriteString(`<style>body{font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;max-width:1180px;margin:28px auto;padding:0 24px;color:#1d1d22;background:#fff}h1{margin:0 0 8px}h2{margin:0 0 8px;font-size:20px}h3{margin:18px 0 8px;font-size:16px}small,.muted{color:#666}header{border-bottom:1px solid #ddd;padding-bottom:18px;margin-bottom:24px}.summary{display:flex;gap:10px;flex-wrap:wrap}.pill{border-radius:999px;background:#f0f2f5;padding:4px 10px}.case{border:1px solid #d9dde3;border-radius:12px;padding:18px;margin:0 0 18px;break-inside:avoid}.pass{color:#157347}.fail{color:#b42318}.pending{color:#8a5a00}.meta{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:8px;margin:12px 0}.meta div{background:#f7f8fa;border-radius:8px;padding:8px}.steps{padding-left:22px}.steps li{margin:7px 0}.evidence{display:flex;gap:12px;flex-wrap:wrap}.evidence figure{margin:0;width:220px}.evidence img{display:block;max-width:220px;max-height:420px;border:1px solid #ccd2da;border-radius:8px;background:#111}.evidence figcaption{font-size:12px;margin-top:4px;word-break:break-all}.files{font-size:12px;word-break:break-all;padding-left:20px}@media(max-width:720px){.meta{grid-template-columns:repeat(2,minmax(0,1fr))}}</style></head><body>`)
	fmt.Fprintf(&b, "<header><h1>%s</h1><p class=\"muted\">导出时间：%s</p><div class=\"summary\"><span class=\"pill\">用例：%d</span><span class=\"pill\">图片：%d</span><span class=\"pill\">来源：SpecX / Superman</span></div></header>", esc(title), time.Now().Format("2006-01-02 15:04:05"), len(rows), reportImageCount(rows))
	if len(rows) == 0 {
		b.WriteString("<p>当前没有可导出的测试用例。</p>")
	}
	for _, row := range rows {
		statusClass := "pending"
		if row.Status == ResultPass {
			statusClass = "pass"
		} else if row.Status == ResultBug || row.Status == ResultBlocked || strings.Contains(strings.ToLower(row.Status), "fail") {
			statusClass = "fail"
		}
		fmt.Fprintf(&b, "<article class=\"case\"><h2>%s</h2><div class=\"meta\"><div><b>平台</b><br>%s</div><div><b>状态</b><br><span class=\"%s\">%s</span></div><div><b>模块</b><br>%s</div><div><b>证据图片</b><br>%d</div></div>", esc(row.Case.CaseName), esc(string(row.Platform)), statusClass, esc(row.Status), esc(nonEmpty(row.Case.Module, row.Case.Feature)), len(row.Images))
		if row.Detail != "" {
			fmt.Fprintf(&b, "<p class=\"muted\">%s</p>", esc(row.Detail))
		}
		b.WriteString("<h3>测试步骤</h3><ol class=\"steps\">")
		for _, step := range row.Case.Steps {
			text := nonEmpty(step.SourceText, step.Action)
			if step.Assertion != "" {
				text += "；断言：" + step.Assertion
			}
			fmt.Fprintf(&b, "<li>%s</li>", esc(text))
		}
		b.WriteString("</ol>")
		if len(row.Images) > 0 {
			b.WriteString("<h3>截图证据</h3><div class=\"evidence\">")
			for _, path := range row.Images {
				if data, mime, err := imageDataURL(path); err == nil {
					fmt.Fprintf(&b, "<figure><img src=\"%s\" alt=\"%s\"><figcaption>%s</figcaption></figure>", data, esc(filepath.Base(path)), esc(filepath.Base(path)))
					_ = mime
				}
			}
			b.WriteString("</div>")
		}
		if len(row.Files) > 0 {
			b.WriteString("<h3>其他证据文件</h3><ul class=\"files\">")
			for _, path := range row.Files {
				fmt.Fprintf(&b, "<li>%s</li>", esc(path))
			}
			b.WriteString("</ul>")
		}
		b.WriteString("</article>")
	}
	b.WriteString("<footer class=\"muted\">Superman 移动端测试工作台 · HTML 报告包含内嵌截图</footer></body></html>")
	return os.WriteFile(target, []byte(b.String()), 0o600)
}

// ExportExcel writes a lightweight, dependency-free XLSX workbook that opens
// in Excel, WPS and LibreOffice. Each row represents one platform/case/step.
func ExportExcel(project Project, manifest *RunManifest, target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("Excel report path is required")
	}
	rows := collectReportCases(project, manifest)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return writeXLSX(target, rows)
}

func collectReportCases(project Project, manifest *RunManifest) []reportCase {
	var rows []reportCase
	for _, c := range project.Cases {
		platforms := c.Platforms
		if len(platforms) == 0 {
			platforms = []Platform{Android, IOS}
		}
		for _, platform := range platforms {
			root := ""
			if manifest != nil && manifest.RunRoots != nil {
				root = manifest.RunRoots[string(platform)]
			}
			evidence := locateEvidenceDir(root, c.CaseID)
			images, files := collectEvidence(evidence)
			status, detail := evidenceStatus(evidence)
			rows = append(rows, reportCase{Case: c, Platform: platform, Status: status, Detail: detail, EvidenceDir: evidence, Images: images, Files: files})
		}
	}
	return rows
}

func locateEvidenceDir(root, caseID string) string {
	if root == "" {
		return ""
	}
	candidates := []string{
		filepath.Join(root, "artifacts", caseID),
		filepath.Join(root, "work", caseID),
	}
	if matches, err := filepath.Glob(filepath.Join(root, "delivery", "artifacts", "*", caseID)); err == nil {
		candidates = append(candidates, matches...)
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func collectEvidence(dir string) (images, files []string) {
	if dir == "" {
		return nil, nil
	}
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" {
			images = append(images, path)
		} else {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(images)
	sort.Strings(files)
	return images, files
}

func evidenceStatus(dir string) (string, string) {
	if dir == "" {
		return ResultNotRun, "尚未关联执行批次或证据目录。"
	}
	var status, detail string
	_ = filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || status != "" || strings.ToLower(filepath.Ext(path)) != ".json" {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil || len(data) > 4<<20 {
			return nil
		}
		var value map[string]any
		if json.Unmarshal(data, &value) != nil {
			return nil
		}
		status, detail = statusFromMap(value)
		return nil
	})
	if status == "" {
		return ResultNotRun, "已准备证据目录，等待执行结果。"
	}
	return status, detail
}

func statusFromMap(value map[string]any) (string, string) {
	var walk func(map[string]any) (string, string)
	walk = func(m map[string]any) (string, string) {
		for _, key := range []string{"result", "status", "outcome"} {
			if raw, ok := m[key].(string); ok && strings.TrimSpace(raw) != "" {
				v := strings.TrimSpace(raw)
				if v == "completed" {
					v = ResultPass
				}
				detail := ""
				for _, detailKey := range []string{"summary", "message", "reason", "error"} {
					if text, ok := m[detailKey].(string); ok && strings.TrimSpace(text) != "" {
						detail = text
						break
					}
				}
				return v, detail
			}
		}
		for _, raw := range m {
			if child, ok := raw.(map[string]any); ok {
				if status, detail := walk(child); status != "" {
					return status, detail
				}
			}
		}
		return "", ""
	}
	return walk(value)
}

func imageDataURL(path string) (string, string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	mime := "image/png"
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		mime = "image/jpeg"
	case ".gif":
		mime = "image/gif"
	case ".webp":
		mime = "image/webp"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b), mime, nil
}

func reportImageCount(rows []reportCase) int {
	total := 0
	for _, row := range rows {
		total += len(row.Images)
	}
	return total
}

func nonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return "—"
}

func writeXLSX(target string, rows []reportCase) error {
	f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	z := zip.NewWriter(f)
	files := map[string]string{
		"[Content_Types].xml":        `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`,
		"_rels/.rels":                `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"xl/workbook.xml":            `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="测试报告" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
	}
	for name, content := range files {
		if err := zipText(z, name, content); err != nil {
			return err
		}
	}
	if err := zipText(z, "xl/worksheets/sheet1.xml", worksheetXML(rows)); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return f.Close()
}

func worksheetXML(rows []reportCase) string {
	headers := []string{"平台", "用例ID", "用例名称", "模块", "步骤", "操作", "预期结果", "状态", "证据目录", "图片数量", "其他证据"}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	writeXMLRow(&b, 1, headers)
	n := 2
	for _, row := range rows {
		if len(row.Case.Steps) == 0 {
			writeXMLRow(&b, n, []string{string(row.Platform), row.Case.CaseID, row.Case.CaseName, row.Case.Module, "", "", "", row.Status, row.EvidenceDir, fmt.Sprint(len(row.Images)), strings.Join(row.Files, ", ")})
			n++
			continue
		}
		for _, step := range row.Case.Steps {
			writeXMLRow(&b, n, []string{string(row.Platform), row.Case.CaseID, row.Case.CaseName, row.Case.Module, fmt.Sprint(step.Index), step.Action, step.Assertion, row.Status, row.EvidenceDir, fmt.Sprint(len(row.Images)), strings.Join(row.Files, ", ")})
			n++
		}
	}
	b.WriteString(`</sheetData></worksheet>`)
	return b.String()
}

func writeXMLRow(b *strings.Builder, row int, values []string) {
	fmt.Fprintf(b, `<row r="%d">`, row)
	for i, value := range values {
		col := columnName(i + 1)
		fmt.Fprintf(b, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, col, row, xmlEscape(value))
	}
	b.WriteString(`</row>`)
}

func columnName(n int) string {
	var out []byte
	for n > 0 {
		n--
		out = append([]byte{byte('A' + n%26)}, out...)
		n /= 26
	}
	return string(out)
}

func xmlEscape(value string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(value))
	return b.String()
}

func zipText(z *zip.Writer, name, content string) error {
	w, err := z.Create(name)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, content)
	return err
}
