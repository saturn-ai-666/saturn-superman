package teststudio

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ReportCheck is a result produced by the Test Studio's interface or data
// comparison tab. It is intentionally small so reports can include checks
// without coupling the report package to the desktop UI.
type ReportCheck struct {
	Kind, Name, Status, Expected, Actual, Detail string
}

// ExportValidationHTML writes the current API-to-UI validation as a small
// standalone report. It is separate from the full evidence report so a tester
// can validate mappings and export the result before running a whole suite.
func ExportValidationHTML(projectName string, checks []ReportCheck, target string) error {
	if strings.TrimSpace(target) == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	pass, failed := 0, 0
	for _, check := range checks {
		if check.Status == "通过" {
			pass++
		} else {
			failed++
		}
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>数据校验报告</title>`)
	b.WriteString(`<style>body{font:14px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;max-width:1180px;margin:28px auto;padding:0 24px;color:#1d1d22}header{border-bottom:1px solid #ddd;padding-bottom:18px;margin-bottom:20px}.summary{display:flex;gap:10px;flex-wrap:wrap}.pill{border-radius:999px;background:#f0f2f5;padding:5px 12px}.pass{color:#157347}.fail{color:#b42318}.muted{color:#666}table{width:100%;border-collapse:collapse}th,td{text-align:left;border-bottom:1px solid #e1e4e8;padding:10px 8px;vertical-align:top}th{background:#f7f8fa}code{white-space:pre-wrap;word-break:break-word}</style></head><body>`)
	fmt.Fprintf(&b, `<header><h1>数据校验报告</h1><p class="muted">项目：%s<br>生成时间：%s</p><div class="summary"><span class="pill">校验字段：%d</span><span class="pill pass">通过：%d</span><span class="pill fail">失败：%d</span></div></header>`, esc(projectName), time.Now().Format("2006-01-02 15:04:05"), len(checks), pass, failed)
	b.WriteString(`<table><thead><tr><th>校验项</th><th>接口数据</th><th>UI 数据</th><th>结果</th><th>说明</th></tr></thead><tbody>`)
	for _, check := range checks {
		class := "fail"
		if check.Status == "通过" {
			class = "pass"
		}
		fmt.Fprintf(&b, `<tr><td>%s</td><td><code>%s</code></td><td><code>%s</code></td><td class="%s">%s</td><td>%s</td></tr>`, esc(check.Name), esc(check.Expected), esc(check.Actual), class, esc(check.Status), esc(check.Detail))
	}
	b.WriteString(`</tbody></table><p class="muted">Superman 测试工作台 · 接口字段与 UI 控件映射校验</p></body></html>`)
	return os.WriteFile(target, []byte(b.String()), 0o600)
}

// ExportHTMLWithChecks extends the normal evidence report with the explicit
// interface and API-to-screen checks performed in the current desktop
// session. The ordinary ExportHTML API remains unchanged for queue exports.
func ExportHTMLWithChecks(project Project, manifest *RunManifest, target string, checks []ReportCheck) error {
	if err := ExportHTML(project, manifest, target); err != nil || len(checks) == 0 {
		return err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	var section strings.Builder
	section.WriteString(`<section class="case"><h2>接口测试与数据比对</h2><table><tr><th>类型</th><th>名称</th><th>状态</th><th>期望</th><th>实际</th><th>说明</th></tr>`)
	for _, check := range checks {
		section.WriteString(`<tr>`)
		for _, value := range []string{check.Kind, check.Name, check.Status, check.Expected, check.Actual, check.Detail} {
			section.WriteString(`<td>` + html.EscapeString(value) + `</td>`)
		}
		section.WriteString(`</tr>`)
	}
	section.WriteString(`</table></section>`)
	updated := strings.Replace(string(data), "<footer", section.String()+"<footer", 1)
	return os.WriteFile(target, []byte(updated), 0o600)
}
