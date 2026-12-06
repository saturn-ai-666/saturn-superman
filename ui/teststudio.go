package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mg "github.com/egoist/mygo/ui"

	"github.com/saturn-ai-666/saturn-superman/cmd/superman/locales"
	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
	"github.com/saturn-ai-666/saturn-superman/internal/screen"
	"github.com/saturn-ai-666/saturn-superman/internal/teststudio"
)

type testStudioTab int

const (
	testStudioAPI testStudioTab = iota
	testStudioUI
	testStudioCompare
	testStudioReport
)

type testStudioCompareRow struct {
	CaseID, Rule, Request, JSONPath, Locator string
	APIValue, UIValue, Result, Detail        string
}

type testStudioObserver interface {
	TestStudioObserve(context.Context, string) (*screen.Screen, error)
}

// testStudioState is deliberately local to the desktop client. The gateway
// remains responsible for phone transport; the SpecX adapter owns the formal
// queue, lease, evidence and finalization protocol.
type testStudioState struct {
	path         string
	project      teststudio.Project
	lastRun      *teststudio.RunManifest
	loaded       bool
	picking      bool
	running      bool
	status       string
	lastImport   *teststudio.ImportResult
	liveDeviceID string
	liveCaseID   string
	liveCaseName string
	livePlatform teststudio.Platform
	liveSince    time.Time
	liveResult   string
	liveSummary  string
	liveShot     string
	liveSource   string
	tab          testStudioTab
	apiMethod    string
	apiURL       string
	apiHeaders   string
	apiBody      string
	apiExpected  string
	apiBusy      bool
	apiResult    *teststudio.APIResult
	apiError     string
	compareBusy  bool
	compareAt    time.Time
	compareRows  []testStudioCompareRow
}

func (s *testStudioState) init() {
	path, err := teststudio.DefaultProjectPath()
	if err != nil {
		s.status = err.Error()
		return
	}
	s.path = path
	p, err := teststudio.Load(path)
	if err != nil {
		s.status = err.Error()
		p = teststudio.NewProject("", time.Now())
	}
	s.project, s.loaded = p, true
	s.apiMethod, s.apiExpected = "GET", "200"
	s.apiHeaders = "Accept: application/json"
	if run, runErr := teststudio.LoadLatestRun(path); runErr == nil {
		s.lastRun = &run
	}
}

func (a *app) testStudioPage(c *mg.Context) {
	p := pal(c)
	s := &a.studio
	pageHeader(c, func() {
		pageTitle(c, locales.TestStudioTitle())
		mg.Spacer(c)
		if button(c, locales.TestStudioStart(), btnOpt{icon: icPlay, kind: btnPrimary, small: true}).
			Disabled(len(s.project.Cases) == 0 || s.picking || s.running).Clicked() {
			a.prepareTestStudioRun()
		}
	})
	m := mg.Scroll(c).Grow(1).MinHeight(0).Padding(sp6, sp8).Gap(sp5).Label(locales.TestStudioTitle())
	m.Children(func() {
		mg.Column(c).Gap(sp2).Children(func() {
			mg.Text(c, locales.TestStudioIntro()).FontSize(fsBody).TextColor(p.ink2)
			mg.Text(c, locales.TestStudioProject()+": "+s.project.Name).FontSize(fsCaption).TextColor(p.ink3)
		})

		mg.Row(c).Gap(sp3).Children(func() {
			if button(c, locales.TestStudioAddSource(), btnOpt{icon: icPlug, small: true}).Clicked() {
				a.chooseTestStudioSource()
			}
			if button(c, locales.TestStudioImportCases(), btnOpt{icon: icInbox, small: true}).Clicked() {
				a.chooseTestStudioCases()
			}
			if button(c, locales.TestStudioExportHTML(), btnOpt{icon: icExport, small: true}).
				Disabled(len(s.project.Cases) == 0 || s.picking || s.running).Clicked() {
				a.exportTestStudioReport("html")
			}
			if button(c, locales.TestStudioExportExcel(), btnOpt{icon: icExport, small: true}).
				Disabled(len(s.project.Cases) == 0 || s.picking || s.running).Clicked() {
				a.exportTestStudioReport("xlsx")
			}
		})

		if s.status != "" {
			mg.Text(c, s.status).FontSize(fsSmall).TextColor(p.ink2).Role(mg.RoleStatus)
		}

		mg.Row(c).Gap(2).Children(func() {
			for _, item := range []struct {
				tab   testStudioTab
				label string
			}{{testStudioAPI, "接口测试"}, {testStudioUI, "UI 自动化"}, {testStudioCompare, "数据比对"}, {testStudioReport, "测试报告"}} {
				tab, label := item.tab, item.label
				b := mg.ButtonBase(c.Key(fmt.Sprintf("test-studio-tab-%d", tab))).Padding(sp2, sp4).Radius(rControl).Label(label)
				if s.tab == tab {
					b.Background(p.accentTint).TextColor(p.green).FontWeight(fwSemibold)
				}
				if b.Clicked() {
					s.tab = tab
				}
			}
		})

		switch s.tab {
		case testStudioAPI:
			a.testStudioAPIPanel(c, p)
		case testStudioUI:
			a.testStudioUIPanel(c, p)
		case testStudioCompare:
			a.testStudioComparePanel(c, p)
		case testStudioReport:
			a.testStudioReportPanel(c, p)
		}

		if s.lastImport != nil && len(s.lastImport.Warnings) > 0 {
			mg.Column(c).Padding(sp4).Gap(sp2).Radius(rCard).Background(p.redTint).Border(1, p.redLine).Children(func() {
				mg.Text(c, strings.Join(s.lastImport.Warnings, "\n")).FontSize(fsSmall).TextColor(p.red).LineHeight(1.35)
			})
		}
	})
}

func (a *app) testStudioUIPanel(c *mg.Context, p *palette) {
	s := &a.studio
	mg.Row(c).Gap(sp5).AlignItems(mg.Stretch).Children(func() {
		studioCard(c, locales.TestStudioSources(), func() {
			if len(s.project.SourcePaths) == 0 {
				mg.Text(c, "未绑定源码：可以按黑盒模式执行，仍会保存真实设备证据。").FontSize(fsSmall).TextColor(p.ink2)
				return
			}
			for _, source := range s.project.SourcePaths {
				mg.Column(c).Gap(2).Padding(0, 0, sp3, 0).Children(func() {
					mg.Text(c, filepath.Base(source.Path)).FontSize(fsBody).FontWeight(fwMedium)
					mg.Text(c, sourceSummary(source)).FontSize(fsCaption).TextColor(p.ink2)
				})
			}
		})
		studioCard(c, locales.TestStudioCases(), func() {
			mg.Text(c, locales.TestStudioReady(len(s.project.Cases))).FontSize(fsHeadline).FontWeight(fwSemibold)
			if len(s.project.Cases) == 0 {
				mg.Text(c, locales.TestStudioNoCases()).FontSize(fsSmall).TextColor(p.ink2)
			}
			for _, source := range s.project.CaseSources {
				mg.Text(c, fmt.Sprintf("%s · %d", filepath.Base(source.Path), source.CaseCount)).FontSize(fsCaption).TextColor(p.ink2)
			}
		})
	})
	mg.Column(c).Padding(sp4).Gap(sp2).Radius(rCard).Background(p.amberTint).Border(1, p.amberLine).Children(func() {
		mg.Text(c, "正式执行：Superman 内置 Agent + SpecX Skill 队列。UI 步骤使用 Superman 的真实手机观察和操作，截图、控件树、日志、HTTP/WebSocket 证据写入用例目录。未绑定源码时仍可按黑盒用例测试。 ").FontSize(fsSmall).TextColor(p.amber)
	})
	a.testStudioLivePanel(c)
}

func (a *app) testStudioAPIPanel(c *mg.Context, p *palette) {
	s := &a.studio
	studioCard(c, "接口测试", func() {
		mg.Text(c, "独立接口校验不会替代手机抓包；它用于验证指定 HTTP/HTTPS 接口，手机真实请求请到右侧接口监控查看。").FontSize(fsSmall).TextColor(p.ink2).LineHeight(1.3)
		mg.Row(c).Gap(sp2).Children(func() {
			mg.Select(c.Key("test-studio-api-method"), &s.apiMethod, []string{"GET", "POST", "PUT", "PATCH", "DELETE"}).Label("方法").Width(110)
			mg.TextInput(c.Key("test-studio-api-url"), &s.apiURL).Label("接口地址").Placeholder("https://example.test/api/quote").Grow(1).MinWidth(0)
			mg.TextInput(c.Key("test-studio-api-status"), &s.apiExpected).Label("期望状态").Placeholder("200").Width(100)
		})
		mg.TextInput(c.Key("test-studio-api-headers"), &s.apiHeaders).Label("请求头（每行 Name: Value）").Placeholder("Accept: application/json").FillWidth()
		mg.TextInput(c.Key("test-studio-api-body"), &s.apiBody).Label("请求正文").Placeholder("JSON 或表单正文").FillWidth()
		if button(c, "发送接口请求", btnOpt{icon: icPlay, kind: btnPrimary, small: true}).Disabled(s.apiBusy).Clicked() {
			a.runTestStudioAPI()
		}
		if s.apiBusy {
			mg.Text(c, "请求执行中…").FontSize(fsSmall).TextColor(p.ink2)
		}
		if s.apiError != "" {
			mg.Text(c, s.apiError).FontSize(fsSmall).TextColor(p.red).LineHeight(1.3)
		}
		if s.apiResult != nil {
			r := s.apiResult
			status := fmt.Sprintf("%d %s · %d ms", r.Status, r.StatusText, r.Duration.Milliseconds())
			if r.Passed {
				status += " · PASS"
			} else {
				status += " · FAIL"
			}
			statusColor := p.red
			if r.Passed {
				statusColor = p.green
			}
			mg.Text(c, status).FontSize(fsHeadline).FontWeight(fwSemibold).TextColor(statusColor)
			if r.Error != "" {
				mg.Text(c, r.Error).FontSize(fsSmall).TextColor(p.red)
			}
			if len(r.Headers) > 0 {
				mg.Text(c, "响应头").FontSize(fsSmall).FontWeight(fwMedium).TextColor(p.ink2)
				mg.Text(c, strings.Join(r.Headers, "\n")).Font("monospace").FontSize(11).TextColor(p.ink3).Selectable().LineHeight(1.2)
			}
			if r.Body != "" {
				label := "响应正文"
				if r.BodyCut {
					label += "（已截断）"
				}
				mg.Text(c, label).FontSize(fsSmall).FontWeight(fwMedium).TextColor(p.ink2)
				mg.Text(c, r.Body).Font("monospace").FontSize(11).TextColor(p.ink2).Selectable().LineHeight(1.25)
			}
		}
	})
}

func (a *app) testStudioReportPanel(c *mg.Context, p *palette) {
	s := &a.studio
	studioCard(c, "测试报告", func() {
		if s.lastRun == nil {
			mg.Text(c, "尚未启动测试批次。UI 自动化执行完成后，这里可以导出包含截图和控件树索引的 HTML/Excel 报告。").FontSize(fsSmall).TextColor(p.ink2).LineHeight(1.3)
		} else {
			mg.Text(c, "最近批次："+s.lastRun.RunID).FontSize(fsHeadline).FontWeight(fwSemibold)
			mg.Text(c, fmt.Sprintf("状态：%s · 用例：%d · 平台：%s", s.lastRun.Status, len(s.lastRun.CaseIDs), strings.Join(platformNames(s.lastRun.Platforms), "、"))).FontSize(fsSmall).TextColor(p.ink2)
			mg.Text(c, "HTML 报告会内嵌截图；Excel 报告提供用例、平台、步骤、状态和证据路径。网络正文和 WebSocket 帧受当前本机原始数据开关控制。").FontSize(fsSmall).TextColor(p.ink2).LineHeight(1.3)
		}
		mg.Row(c).Gap(sp2).Children(func() {
			if button(c, "导出 HTML 报告", btnOpt{icon: icExport, small: true}).Disabled(len(s.project.Cases) == 0 || s.picking || s.running).Clicked() {
				a.exportTestStudioReport("html")
			}
			if button(c, "导出 Excel 报告", btnOpt{icon: icExport, small: true}).Disabled(len(s.project.Cases) == 0 || s.picking || s.running).Clicked() {
				a.exportTestStudioReport("xlsx")
			}
		})
	})
}

func platformNames(platforms []teststudio.Platform) []string {
	out := make([]string, 0, len(platforms))
	for _, platform := range platforms {
		if platform == teststudio.Android {
			out = append(out, "Android")
		} else if platform == teststudio.IOS {
			out = append(out, "iOS")
		}
	}
	return out
}

func (a *app) runTestStudioAPI() {
	s := &a.studio
	if s.apiBusy {
		return
	}
	status := 0
	if parsed, err := strconv.Atoi(strings.TrimSpace(s.apiExpected)); err == nil && parsed > 0 {
		status = parsed
	}
	request := teststudio.APIRequest{Method: s.apiMethod, URL: s.apiURL, Body: s.apiBody, ExpectedStatus: status, Timeout: 15 * time.Second,
		Headers: parseTestStudioHeaders(s.apiHeaders)}
	if err := teststudio.ValidateAPIRequest(request); err != nil {
		s.apiError = err.Error()
		return
	}
	s.apiBusy, s.apiError, s.apiResult = true, "", nil
	go func() {
		result := teststudio.RunAPI(context.Background(), request)
		a.post(func() {
			s.apiBusy = false
			s.apiResult = &result
		})
	}()
}

func parseTestStudioHeaders(text string) map[string]string {
	result := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if ok && strings.TrimSpace(name) != "" {
			result[strings.TrimSpace(name)] = strings.TrimSpace(value)
		}
	}
	return result
}

func (a *app) testStudioComparePanel(c *mg.Context, p *palette) {
	s := &a.studio
	studioCard(c, "数据比对", func() {
		mg.Text(c, "用例中的 network_assertions 把接口响应 JSONPath 与页面控件绑定。点击刷新会重新观察真机控件树，并读取当前手机已抓取的 HTTP/HTTPS 响应；WebSocket 规则使用同一面板里的帧证据。").FontSize(fsSmall).TextColor(p.ink2).LineHeight(1.35)
		if button(c, "执行数据校验", btnOpt{icon: icPlay, kind: btnPrimary, small: true}).Disabled(s.compareBusy).Clicked() {
			a.runTestStudioCompare()
		}
		if len(s.compareRows) > 0 {
			pass, failed := testStudioCompareCounts(s.compareRows)
			mg.Row(c).Gap(sp4).Children(func() {
				mg.Text(c, fmt.Sprintf("校验字段 %d", len(s.compareRows))).FontSize(fsSmall).FontWeight(fwSemibold)
				mg.Text(c, fmt.Sprintf("通过 %d", pass)).FontSize(fsSmall).FontWeight(fwSemibold).TextColor(p.green)
				mg.Text(c, fmt.Sprintf("失败 %d", failed)).FontSize(fsSmall).FontWeight(fwSemibold).TextColor(p.red)
			})
			if button(c, "生成校验报告", btnOpt{icon: icExport, small: true}).Clicked() {
				a.exportTestStudioValidationReport()
			}
		}
		if s.compareBusy {
			mg.Text(c, "正在读取真机控件树和接口响应…").FontSize(fsSmall).TextColor(p.ink2)
		}
		if len(s.compareRows) == 0 {
			mg.Text(c, "当前用例没有可执行的比对规则。请在导入用例中配置：request.method/host/path、response.json_path、screen.locator、screen.extract。").FontSize(fsSmall).TextColor(p.ink3).LineHeight(1.35)
			mg.Text(c, `示例：接口返回 $.data.price，页面定位 accessibility id=quote_price，extract=label。`).Font("monospace").FontSize(11).TextColor(p.ink3).Selectable()
			return
		}
		mg.Text(c, "最近比对："+s.compareAt.Format("2006-01-02 15:04:05")).FontSize(fsCaption).TextColor(p.ink3)
		for _, row := range s.compareRows {
			color := p.red
			if row.Result == "通过" {
				color = p.green
			}
			mg.Column(c).Padding(sp3).Gap(2).Radius(rSmall).Background(p.bg2).Border(1, p.line).Children(func() {
				mg.Row(c).Gap(sp2).Children(func() {
					mg.Text(c, row.Result).FontWeight(fwSemibold).TextColor(color)
					mg.Text(c, row.CaseID+" · "+row.Rule).FontSize(fsSmall).TextColor(p.ink2)
				})
				mg.Text(c, row.Request+" · "+row.JSONPath+" ↔ "+row.Locator).Font("monospace").FontSize(10.5).TextColor(p.ink3).LineHeight(1.25)
				mg.Text(c, "接口："+firstNonEmptyText(row.APIValue, "未读取")+"\n页面："+firstNonEmptyText(row.UIValue, "未读取")).FontSize(fsSmall).TextColor(p.ink2).LineHeight(1.3).Selectable()
				if row.Detail != "" {
					mg.Text(c, row.Detail).FontSize(fsCaption).TextColor(p.ink3)
				}
			})
		}
	})
}

func testStudioCompareCounts(rows []testStudioCompareRow) (pass, failed int) {
	for _, row := range rows {
		if row.Result == "通过" {
			pass++
		} else {
			failed++
		}
	}
	return pass, failed
}

func (a *app) runTestStudioCompare() {
	s := &a.studio
	if s.compareBusy {
		return
	}
	deviceID := s.liveDeviceID
	if deviceID == "" && a.sel != allPhones {
		deviceID = a.sel
	}
	observer, ok := a.api.(testStudioObserver)
	reader, trafficOK := a.api.(testStudioTrafficDisplayReader)
	if !ok || !trafficOK || deviceID == "" {
		s.status = "数据比对需要已连接真机和已开启接口监控"
		return
	}
	cases := append([]teststudio.Case(nil), s.project.Cases...)
	if len(s.project.Mappings) > 0 {
		mappingCase := teststudio.Case{CaseID: "PROJECT-MAPPINGS", CaseName: "项目接口与 UI 字段映射"}
		for _, mapping := range s.project.Mappings {
			mappingCase.NetworkAssertions = append(mappingCase.NetworkAssertions, teststudio.NetworkAssertion{
				Name:    mapping.Name,
				Request: mapping.Request, Response: mapping.Response, Screen: mapping.Screen,
				Transform: mapping.Transform, Rule: mapping.Rule,
			})
		}
		cases = append(cases, mappingCase)
	}
	s.compareBusy = true
	go func() {
		observed, err := observer.TestStudioObserve(context.Background(), deviceID)
		rows := compareTestStudioCases(cases, reader.TestStudioTrafficSnapshotForDisplay(deviceID, time.Time{}, true, false), observed, err)
		a.post(func() {
			s.compareBusy = false
			s.compareAt = time.Now()
			s.compareRows = rows
			if err != nil {
				s.status = "数据比对读取失败：" + err.Error()
			}
		})
	}()
}

func compareTestStudioCases(cases []teststudio.Case, trafficRows []gateway.TestStudioTraffic, observed *screen.Screen, observeErr error) []testStudioCompareRow {
	var out []testStudioCompareRow
	for _, current := range cases {
		for _, assertion := range current.NetworkAssertions {
			row := testStudioCompareRow{CaseID: current.CaseID, Rule: firstNonEmptyText(assertion.Name, assertion.Rule), JSONPath: assertion.Response.JSONPath, Locator: assertion.Screen.Locator,
				Request: assertion.Request.Method + " " + assertion.Request.Host + assertion.Request.Path}
			if row.Rule == "" {
				row.Rule = "接口与页面字段一致性"
			}
			match := findTestStudioTraffic(trafficRows, assertion)
			if match == nil {
				row.Result, row.Detail = "未找到", "没有匹配到已抓取的请求，请先开启接口监控并重新操作手机。"
				out = append(out, row)
				continue
			}
			row.APIValue = testStudioJSONPath(match.ResponseBody, assertion.Response.JSONPath)
			if observed != nil {
				row.UIValue = testStudioScreenValue(observed, assertion.Screen.Locator, assertion.Screen.Extract)
			}
			switch {
			case observeErr != nil:
				row.Result, row.Detail = "无法比对", "控件树读取失败："+observeErr.Error()
			case row.APIValue == "":
				row.Result, row.Detail = "无法比对", "接口响应中没有找到 JSONPath："+assertion.Response.JSONPath
			case row.UIValue == "":
				row.Result, row.Detail = "无法比对", "控件树中没有找到定位器："+assertion.Screen.Locator
			case compareTestStudioValue(assertion.Rule, row.APIValue, row.UIValue):
				row.Result, row.Detail = "通过", "接口字段与页面字段一致"
			default:
				row.Result, row.Detail = "失败", "接口字段与页面字段不一致"
			}
			out = append(out, row)
		}
	}
	return out
}

func findTestStudioTraffic(rows []gateway.TestStudioTraffic, assertion teststudio.NetworkAssertion) *gateway.TestStudioTraffic {
	for i := range rows {
		row := &rows[i]
		if assertion.Request.Method != "" && !strings.EqualFold(row.Method, assertion.Request.Method) {
			continue
		}
		if assertion.Request.Host != "" && !strings.Contains(strings.ToLower(row.Host+row.URL), strings.ToLower(assertion.Request.Host)) {
			continue
		}
		if assertion.Request.Path != "" && !strings.Contains(row.URL, assertion.Request.Path) {
			continue
		}
		if assertion.AfterStep > 0 && row.StepIndex < assertion.AfterStep {
			continue
		}
		return row
	}
	return nil
}

func testStudioJSONPath(body, path string) string {
	var value any
	if json.Unmarshal([]byte(body), &value) != nil {
		return ""
	}
	path = strings.TrimSpace(strings.TrimPrefix(path, "$."))
	if path == "$" || path == "" {
		return formatTestStudioValue(value)
	}
	for _, part := range strings.Split(path, ".") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if bracket := strings.Index(part, "["); bracket >= 0 {
			name, indexText := part[:bracket], strings.TrimSuffix(part[bracket+1:], "]")
			if name != "" {
				object, ok := value.(map[string]any)
				if !ok {
					return ""
				}
				value = object[name]
			}
			index, err := strconv.Atoi(indexText)
			items, ok := value.([]any)
			if err != nil || !ok || index < 0 || index >= len(items) {
				return ""
			}
			value = items[index]
			continue
		}
		object, ok := value.(map[string]any)
		if !ok {
			return ""
		}
		value = object[part]
	}
	return formatTestStudioValue(value)
}

func formatTestStudioValue(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value)
	}
	return string(data)
}

func testStudioScreenValue(observed *screen.Screen, locator, extract string) string {
	locator = strings.TrimSpace(locator)
	if locator == "" {
		return ""
	}
	if _, equal, ok := strings.Cut(locator, "="); ok {
		locator = strings.TrimSpace(equal)
	}
	for _, element := range observed.Elements {
		if locator != "" && element.ID != locator && element.Label != locator && element.Hint != locator && !strings.Contains(element.Path, locator) {
			continue
		}
		if strings.EqualFold(extract, "content") || strings.EqualFold(extract, "value") {
			return firstNonEmptyText(element.Content, element.Label)
		}
		if strings.EqualFold(extract, "number") || strings.EqualFold(extract, "numeric") {
			return firstScreenNumber(firstNonEmptyText(element.Content, element.Label))
		}
		return firstNonEmptyText(element.Label, element.Content)
	}
	return ""
}

var screenNumberPattern = regexp.MustCompile(`[-+]?\d+(?:,\d{3})*(?:\.\d+)?`)

func firstScreenNumber(text string) string {
	match := screenNumberPattern.FindString(text)
	return strings.ReplaceAll(match, ",", "")
}

func compareTestStudioValue(rule, left, right string) bool {
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	switch strings.ToLower(strings.TrimSpace(rule)) {
	case "exists":
		return left != "" && right != ""
	case "contains":
		return strings.Contains(left, right) || strings.Contains(right, left)
	}
	if left == right {
		return true
	}
	left = strings.TrimSuffix(strings.ReplaceAll(left, ",", ""), "%")
	right = strings.TrimSuffix(strings.ReplaceAll(right, ",", ""), "%")
	leftNumber, leftErr := strconv.ParseFloat(left, 64)
	rightNumber, rightErr := strconv.ParseFloat(right, 64)
	if leftErr != nil || rightErr != nil {
		return false
	}
	tolerance := 0.000001
	if strings.EqualFold(strings.TrimSpace(rule), "numeric_tolerance") {
		tolerance = 0.01
	}
	return math.Abs(leftNumber-rightNumber) <= tolerance
}

func studioCard(c *mg.Context, title string, body func()) {
	p := pal(c)
	mg.Column(c).Grow(1).MinWidth(0).Padding(sp4).Gap(sp3).Radius(rCard).Background(p.card).Border(1, p.line).Children(func() {
		mg.Text(c, title).FontSize(fsHeadline).FontWeight(fwSemibold)
		body()
	})
}

func sourceSummary(s teststudio.SourcePath) string {
	return fmt.Sprintf("%s · %d files · Android %d · iOS %d · API hints %d", s.Kind, s.FileCount, s.AndroidFiles, s.IOSFiles, s.APIHints)
}

func (a *app) chooseTestStudioSource() {
	if a.studio.picking {
		return
	}
	a.studio.picking = true
	open := a.openDialog
	if open == nil {
		open = mygo.Dialog.Open
	}
	go func() {
		paths, err := open(mygo.OpenDialogOptions{Title: locales.TestStudioAddSource(), Directory: true, Multiple: false})
		var source teststudio.SourcePath
		if err == nil && len(paths) > 0 {
			source, err = teststudio.ScanSourcePath(paths[0])
		}
		a.post(func() {
			a.studio.picking = false
			if err != nil {
				a.studio.status = locales.TestStudioFailed(err.Error())
				return
			}
			if source.Path == "" {
				return
			}
			for _, old := range a.studio.project.SourcePaths {
				if old.Path == source.Path {
					return
				}
			}
			a.studio.project.SourcePaths = append(a.studio.project.SourcePaths, source)
			if err := teststudio.Save(a.studio.path, a.studio.project); err != nil {
				a.studio.status = locales.TestStudioFailed(err.Error())
				return
			}
			a.studio.status = locales.TestStudioSourceAdded(filepath.Base(source.Path))
		})
	}()
}

func (a *app) chooseTestStudioCases() {
	if a.studio.picking {
		return
	}
	a.studio.picking = true
	open := a.openDialog
	if open == nil {
		open = mygo.Dialog.Open
	}
	go func() {
		paths, err := open(mygo.OpenDialogOptions{
			Title: locales.TestStudioImportCases(), Multiple: false,
			Filters: []mygo.FileFilter{{Name: "Test cases", Extensions: []string{"xlsx", "json", "yaml", "yml", "md", "markdown"}}},
		})
		var result teststudio.ImportResult
		if err == nil && len(paths) > 0 {
			result, err = teststudio.ImportCases(paths[0])
		}
		a.post(func() {
			a.studio.picking = false
			if err != nil {
				a.studio.status = locales.TestStudioFailed(err.Error())
				return
			}
			if result.Source.Path == "" {
				return
			}
			a.studio.lastImport = &result
			a.studio.project.Cases = teststudio.MergeCases(a.studio.project.Cases, result.Cases)
			a.studio.project.CaseSources = append(a.studio.project.CaseSources, result.Source)
			if err := teststudio.Save(a.studio.path, a.studio.project); err != nil {
				a.studio.status = locales.TestStudioFailed(err.Error())
				return
			}
			a.studio.status = locales.TestStudioImported(len(result.Cases), filepath.Base(result.Source.Path))
		})
	}()
}

func (a *app) prepareTestStudioRun() {
	if len(a.studio.project.Cases) == 0 {
		a.studio.status = locales.TestStudioNoCases()
		return
	}
	if len(a.studio.project.CaseSources) == 0 {
		a.studio.status = "请先导入测试用例来源文件"
		return
	}
	project := a.studio.project
	casesPath := project.CaseSources[len(project.CaseSources)-1].Path
	manifest := teststudio.NewRunManifest(project, []teststudio.Platform{teststudio.Android, teststudio.IOS}, time.Now())
	runDir := filepath.Join(filepath.Dir(a.studio.path), "runs")
	path := filepath.Join(runDir, manifest.RunID+".json")
	data, err := jsonMarshal(manifest)
	if err != nil {
		a.studio.status = locales.TestStudioFailed(err.Error())
		return
	}
	if err := writePrivateFile(path, data); err != nil {
		a.studio.status = locales.TestStudioFailed(err.Error())
		return
	}
	a.studio.running = true
	a.studio.status = "正在接入 SpecX 执行队列…"
	var builtin *builtinPilotAgent
	if a.opt.Pilot != nil {
		phones := make([]builtinTestPhone, 0, len(a.devices))
		for _, device := range a.devices {
			if device.Info.ID == "" || string(device.Info.State) == "offline" || string(device.Status) != "idle" {
				continue
			}
			phones = append(phones, builtinTestPhone{id: device.Info.ID, name: device.Info.Name, platform: string(device.Info.Platform)})
		}
		builtin = &builtinPilotAgent{pilot: a.opt.Pilot, cfg: a.settings.PilotConfig(), phones: phones, post: a.post,
			event: func(event teststudio.BuiltinEvent) {
				a.post(func() { a.applyTestStudioEvent(event) })
			}}
	}
	go func() {
		adapter, startErr := teststudio.DiscoverSpecXAdapter()
		var run teststudio.SpecXRun
		if startErr == nil {
			if builtin != nil {
				run, startErr = adapter.StartBuiltin(context.Background(), project, manifest, casesPath, builtin)
			} else {
				run, startErr = adapter.Start(context.Background(), project, manifest, casesPath)
			}
		}
		a.post(func() {
			a.studio.running = false
			if startErr != nil {
				a.studio.status = locales.TestStudioFailed(startErr.Error())
				return
			}
			now := time.Now()
			manifest.StartedAt = &now
			manifest.Status = "specx_running"
			manifest.SkillRoot = adapter.SkillRoot
			manifest.RunRoots = make(map[string]string, len(run.Runs))
			manifest.WorkerIDs = make(map[string]string, len(run.Runs))
			platforms := make([]string, 0, len(run.Runs))
			for _, platformRun := range run.Runs {
				manifest.RunRoots[string(platformRun.Platform)] = platformRun.RunRoot
				manifest.WorkerIDs[string(platformRun.Platform)] = platformRun.WorkerID
				platforms = append(platforms, string(platformRun.Platform))
			}
			if encoded, saveErr := jsonMarshal(manifest); saveErr == nil {
				_ = writePrivateFile(path, encoded)
			}
			a.studio.lastRun = &manifest
			mode := "SpecX 队列"
			if builtin != nil {
				mode = "Superman 内置 Agent / SpecX 队列"
			}
			if len(project.SourcePaths) == 0 {
				mode += " / 黑盒模式"
			}
			a.studio.status = fmt.Sprintf("%s 已启动：%s（平台：%s）", mode, run.RunID, strings.Join(platforms, "、"))
		})
	}()
}

func (a *app) applyTestStudioEvent(event teststudio.BuiltinEvent) {
	if event.At.IsZero() {
		event.At = time.Now()
	}
	s := &a.studio
	if event.DeviceID != "" {
		s.liveDeviceID = event.DeviceID
	}
	if event.CaseID != "" {
		s.liveCaseID, s.liveCaseName = event.CaseID, event.CaseName
	}
	if event.Platform != "" {
		s.livePlatform = event.Platform
	}
	s.liveSince = event.At
	s.liveResult, s.liveSummary = event.Result, event.Summary
	s.liveShot, s.liveSource = event.Screenshot, event.PageSource
	if event.Kind == "case_started" {
		s.liveResult, s.liveSummary = "执行中", "正在执行当前用例"
	}
}

func (a *app) exportTestStudioReport(format string) {
	if len(a.studio.project.Cases) == 0 {
		a.studio.status = locales.TestStudioNoCases()
		return
	}
	if a.studio.lastRun == nil {
		a.studio.status = locales.TestStudioNoRun()
	}
	defaultName := "superman-test-report.html"
	filter := mygo.FileFilter{Name: "HTML report", Extensions: []string{"html"}}
	buttonLabel := locales.TestStudioExportHTML()
	if format == "xlsx" {
		defaultName = "superman-test-report.xlsx"
		filter = mygo.FileFilter{Name: "Excel workbook", Extensions: []string{"xlsx"}}
		buttonLabel = locales.TestStudioExportExcel()
	}
	project := a.studio.project
	var manifest *teststudio.RunManifest
	if a.studio.lastRun != nil {
		copy := *a.studio.lastRun
		manifest = &copy
	}
	go func() {
		target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title: locales.TestStudioTitle(), DefaultPath: defaultName,
			ButtonLabel: buttonLabel, Filters: []mygo.FileFilter{filter},
		})
		if err != nil || strings.TrimSpace(target) == "" {
			return
		}
		if format == "xlsx" {
			err = teststudio.ExportExcel(project, manifest, target)
		} else {
			err = teststudio.ExportHTMLWithChecks(project, manifest, target, a.testStudioReportChecks())
		}
		a.post(func() {
			if err != nil {
				a.studio.status = locales.TestStudioFailed(err.Error())
				return
			}
			a.studio.status = locales.TestStudioExported(filepath.Base(target))
		})
	}()
}

func (a *app) exportTestStudioValidationReport() {
	if len(a.studio.compareRows) == 0 {
		a.studio.status = "请先执行数据校验"
		return
	}
	checks := a.testStudioReportChecks()
	projectName := a.studio.project.Name
	go func() {
		target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title: "生成校验报告", DefaultPath: "superman-data-validation.html",
			ButtonLabel: "保存校验报告", Filters: []mygo.FileFilter{{Name: "HTML report", Extensions: []string{"html"}}},
		})
		if err == nil && strings.TrimSpace(target) != "" {
			err = teststudio.ExportValidationHTML(projectName, checks, target)
		}
		if err != nil {
			a.post(func() { a.studio.status = "生成校验报告失败：" + err.Error() })
			return
		}
		a.post(func() { a.studio.status = "校验报告已生成：" + filepath.Base(target) })
	}()
}

func (a *app) testStudioReportChecks() []teststudio.ReportCheck {
	var checks []teststudio.ReportCheck
	if result := a.studio.apiResult; result != nil {
		status := "失败"
		if result.Passed {
			status = "通过"
		}
		checks = append(checks, teststudio.ReportCheck{Kind: "接口", Name: a.studio.apiMethod + " " + a.studio.apiURL,
			Status: status, Expected: fmt.Sprintf("HTTP %d", result.Status), Actual: result.StatusText, Detail: result.Error})
	}
	for _, row := range a.studio.compareRows {
		checks = append(checks, teststudio.ReportCheck{Kind: "数据比对", Name: row.CaseID + " · " + row.Rule,
			Status: row.Result, Expected: row.APIValue, Actual: row.UIValue, Detail: row.Detail})
	}
	return checks
}

// These tiny wrappers keep file-system details out of the UI's event code.
var jsonMarshal = func(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

func writePrivateFile(path string, data []byte) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("run path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o600)
}
