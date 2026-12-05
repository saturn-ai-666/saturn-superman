package teststudio

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

var stepLineRE = regexp.MustCompile(`(?i)^\s*(?:step\s*)?(\d+)\s*[:：.]\s*(.+)$`)

// ImportCases reads a supported case source without changing the project.
// The caller can show the returned preview and then merge it explicitly.
func ImportCases(path string) (ImportResult, error) {
	if strings.TrimSpace(path) == "" {
		return ImportResult{}, errors.New("case source path is required")
	}
	ext := strings.ToLower(filepath.Ext(path))
	var (
		cases []Case
		sheet string
		err   error
	)
	switch ext {
	case ".json":
		cases, err = importJSON(path)
	case ".yaml", ".yml":
		cases, err = importYAML(path)
	case ".xlsx":
		cases, sheet, err = importXLSX(path)
	case ".md", ".markdown":
		cases, err = importMarkdown(path)
	default:
		return ImportResult{}, fmt.Errorf("unsupported case source %q; use xlsx, json, yaml or markdown", ext)
	}
	if err != nil {
		return ImportResult{}, err
	}
	warnings := make([]string, 0)
	valid := make([]Case, 0, len(cases))
	for _, c := range cases {
		if err := ValidateCase(c); err != nil {
			warnings = append(warnings, c.CaseID+": "+err.Error())
			continue
		}
		valid = append(valid, c)
	}
	if len(valid) == 0 && len(cases) != 0 {
		return ImportResult{Source: CaseSource{Path: path, Kind: ext[1:], Sheet: sheet, ImportedAt: time.Now()}, Cases: valid, Warnings: warnings}, errors.New("no executable cases found")
	}
	return ImportResult{Source: CaseSource{Path: path, Kind: ext[1:], Sheet: sheet, ImportedAt: time.Now(), CaseCount: len(valid)}, Cases: valid, Warnings: warnings}, nil
}

func importJSON(path string) ([]Case, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []Case
	if json.Unmarshal(b, &list) == nil {
		return list, nil
	}
	var wrapper struct {
		Cases []Case `json:"cases"`
	}
	if err := json.Unmarshal(b, &wrapper); err == nil && wrapper.Cases != nil {
		return wrapper.Cases, nil
	}
	var one Case
	if err := json.Unmarshal(b, &one); err != nil {
		return nil, fmt.Errorf("decode JSON cases: %w", err)
	}
	return []Case{one}, nil
}

func importYAML(path string) ([]Case, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var list []Case
	if yaml.Unmarshal(b, &list) == nil && len(list) > 0 {
		return list, nil
	}
	var wrapper struct {
		Cases []Case `yaml:"cases"`
	}
	if err := yaml.Unmarshal(b, &wrapper); err == nil && wrapper.Cases != nil {
		return wrapper.Cases, nil
	}
	var one Case
	if err := yaml.Unmarshal(b, &one); err != nil {
		return nil, fmt.Errorf("decode YAML cases: %w", err)
	}
	return []Case{one}, nil
}

func importMarkdown(path string) ([]Case, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	lines := splitNonEmpty(string(b))
	if len(lines) == 0 {
		return nil, errors.New("markdown case source is empty")
	}
	steps := make([]Step, 0)
	for _, line := range lines {
		if m := stepLineRE.FindStringSubmatch(line); m != nil {
			n, _ := strconv.Atoi(m[1])
			steps = append(steps, stepFromText(n, strings.TrimSpace(m[2]), ""))
		}
	}
	if len(steps) == 0 {
		return nil, errors.New("markdown source has no Step lines")
	}
	return []Case{{
		CaseID:    "MD-" + strings.ToUpper(strconv.FormatInt(time.Now().UnixNano(), 36)),
		Platforms: []Platform{Android, IOS}, CaseName: name, SheetName: name,
		Source:        SourceInfo{Generator: "superman-teststudio", Type: "requirements"},
		Preconditions: Preconditions{}, Steps: steps,
		ExpectedResult:    ExpectedResult{SourceText: string(b)},
		PlatformExecution: emptyPlatformExecution(),
		FinalStatusRules:  defaultFinalStatusRules(),
	}}, nil
}

// xlsx parsing uses only the standard library so importing a workbook does
// not require Excel, LibreOffice or a platform-specific driver.
func importXLSX(path string) ([]Case, string, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, "", fmt.Errorf("open xlsx: %w", err)
	}
	defer z.Close()
	shared, err := xlsxSharedStrings(z.File)
	if err != nil {
		return nil, "", err
	}
	sheetPath, sheetName, err := xlsxFirstSheet(z.File)
	if err != nil {
		return nil, "", err
	}
	f := findZipFile(z.File, sheetPath)
	if f == nil {
		return nil, "", fmt.Errorf("xlsx worksheet %s not found", sheetPath)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, "", err
	}
	defer rc.Close()
	var ws xlsxWorksheet
	if err := xml.NewDecoder(rc).Decode(&ws); err != nil {
		return nil, "", fmt.Errorf("decode xlsx worksheet: %w", err)
	}
	if len(ws.Rows) == 0 {
		return nil, sheetName, errors.New("xlsx worksheet is empty")
	}
	rows := make([][]string, 0, len(ws.Rows))
	for _, row := range ws.Rows {
		vals := make([]string, 0, len(row.Cells))
		for _, cell := range row.Cells {
			vals = append(vals, xlsxValue(cell, shared))
		}
		rows = append(rows, vals)
	}
	return casesFromRows(rows, path, sheetName), sheetName, nil
}

type xlsxWorksheet struct {
	Rows []xlsxRow `xml:"sheetData>row"`
}

type xlsxRow struct {
	Cells []xlsxCell `xml:"c"`
}

type xlsxCell struct {
	Ref    string     `xml:"r,attr"`
	Type   string     `xml:"t,attr"`
	Value  string     `xml:"v"`
	Inline xlsxInline `xml:"is"`
}

type xlsxInline struct {
	Text string `xml:"t"`
}

func xlsxValue(c xlsxCell, shared []string) string {
	if c.Type == "inlineStr" {
		return c.Inline.Text
	}
	if c.Type == "s" {
		i, err := strconv.Atoi(c.Value)
		if err == nil && i >= 0 && i < len(shared) {
			return shared[i]
		}
	}
	return c.Value
}

func xlsxSharedStrings(files []*zip.File) ([]string, error) {
	f := findZipFile(files, "xl/sharedStrings.xml")
	if f == nil {
		return nil, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var root struct {
		Items []struct {
			Parts []string `xml:"r>t"`
			Text  string   `xml:"t"`
		} `xml:"si"`
	}
	if err := xml.NewDecoder(rc).Decode(&root); err != nil {
		return nil, fmt.Errorf("decode xlsx shared strings: %w", err)
	}
	out := make([]string, len(root.Items))
	for i, item := range root.Items {
		if item.Text != "" {
			out[i] = item.Text
		} else {
			out[i] = strings.Join(item.Parts, "")
		}
	}
	return out, nil
}

func xlsxFirstSheet(files []*zip.File) (string, string, error) {
	wb := findZipFile(files, "xl/workbook.xml")
	rels := findZipFile(files, "xl/_rels/workbook.xml.rels")
	if wb == nil || rels == nil {
		return "", "", errors.New("xlsx workbook metadata is incomplete")
	}
	read := func(f *zip.File, dst any) error {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer rc.Close()
		return xml.NewDecoder(rc).Decode(dst)
	}
	var wr struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := read(wb, &wr); err != nil {
		return "", "", err
	}
	var rr struct {
		Relationships []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := read(rels, &rr); err != nil {
		return "", "", err
	}
	if len(wr.Sheets) == 0 {
		return "", "", errors.New("xlsx has no worksheets")
	}
	for _, rel := range rr.Relationships {
		if rel.ID == wr.Sheets[0].RID {
			target := strings.TrimPrefix(filepath.ToSlash(rel.Target), "/")
			if !strings.HasPrefix(target, "xl/") {
				target = "xl/" + target
			}
			return target, wr.Sheets[0].Name, nil
		}
	}
	return "", "", errors.New("xlsx first worksheet relationship is missing")
}

func findZipFile(files []*zip.File, name string) *zip.File {
	name = strings.TrimPrefix(filepath.ToSlash(name), "/")
	for _, f := range files {
		if filepath.ToSlash(f.Name) == name {
			return f
		}
	}
	return nil
}

func casesFromRows(rows [][]string, path, sheet string) []Case {
	if len(rows) < 2 {
		return nil
	}
	headers := make(map[string]int, len(rows[0]))
	for i, h := range rows[0] {
		headers[strings.TrimSpace(h)] = i
	}
	get := func(row []string, name string) string {
		i, ok := headers[name]
		if !ok || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	var out []Case
	for rowIndex, row := range rows[1:] {
		id := get(row, "用例 ID")
		name := get(row, "用例名称")
		if id == "" && name == "" {
			continue
		}
		if id == "" {
			id = fmt.Sprintf("XLSX-%d", rowIndex+2)
		}
		c := Case{
			CaseID: id, Platforms: []Platform{Android, IOS}, CaseName: firstNonEmpty(name, id),
			TestPage: TestPage{SourceType: "none"}, SheetName: firstNonEmpty(sheet, "移动端测试用例"),
			Module: get(row, "模块"), Feature: get(row, "功能点"), Priority: get(row, "优先级"),
			Source:             SourceInfo{Generator: "superman-teststudio", Type: "requirements", GeneratedAt: time.Now().Format(time.RFC3339)},
			RequirementSources: RequirementSources{GeneratedSheet: GeneratedSheet{SheetName: sheet, Row: rowIndex + 2}},
			Preconditions:      Preconditions{SourceText: get(row, "前置条件")},
			ExpectedResult:     ExpectedResult{SourceText: get(row, "预期结果")},
			Remarks:            get(row, "备注"), McokURL: get(row, "mcokurl"), MockDate: get(row, "mockdate"),
			PlatformExecution: PlatformExecution{
				Android: ExecutionTarget{Executor: get(row, "Android 执行人"), Result: firstNonEmpty(get(row, "Android 测试结果"), ResultNotRun), Screenshots: splitLines(get(row, "Android 截图"))},
				IOS:     ExecutionTarget{Executor: get(row, "iOS 执行人"), Result: firstNonEmpty(get(row, "iOS 测试结果"), ResultNotRun), Screenshots: splitLines(get(row, "iOS 截图"))},
			},
			FinalStatusRules: defaultFinalStatusRules(),
		}
		for _, line := range splitLines(get(row, "测试步骤")) {
			idx, text := parseStep(line, len(c.Steps)+1)
			c.Steps = append(c.Steps, stepFromText(idx, text, c.TestPage.SourceReference))
		}
		if len(c.Steps) == 0 {
			c.Steps = append(c.Steps, stepFromText(1, "执行当前用例步骤", ""))
		}
		c.ExpectedResult.Assertions = splitLines(get(row, "预期结果"))
		out = append(out, c)
	}
	return out
}

func stepFromText(index int, text, target string) Step {
	return Step{Index: index, SourceText: text, Action: text, TargetScreen: target,
		Evidence: EvidenceRequirement{Screenshot: true, StructuredPreferred: true, FallbackAllowed: true}}
}

func parseStep(line string, fallback int) (int, string) {
	if m := stepLineRE.FindStringSubmatch(line); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, strings.TrimSpace(m[2])
	}
	return fallback, strings.TrimSpace(line)
}

func defaultFinalStatusRules() FinalStatusRules {
	return FinalStatusRules{Pass: "前置满足且真实执行结果符合预期", PreconditionUnsatisfied: "账号切换、源码反查和可行 mock 后仍缺少当前用例具体条件", Bug: "前置满足且真实执行结果与预期不一致"}
}

func emptyPlatformExecution() PlatformExecution {
	return PlatformExecution{Android: ExecutionTarget{Result: ResultNotRun}, IOS: ExecutionTarget{Result: ResultNotRun}}
}

func splitNonEmpty(s string) []string {
	var out []string
	scanner := bufio.NewScanner(strings.NewReader(s))
	for scanner.Scan() {
		if line := strings.TrimSpace(strings.TrimLeft(scanner.Text(), "-•* ")); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func splitLines(s string) []string { return splitNonEmpty(s) }

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// Keep io and bytes referenced in this file on older Go XML implementations
// that expose Reader helpers differently; both are also useful to callers
// debugging malformed workbook parts.
var _ = bytes.NewReader
var _ = io.EOF
