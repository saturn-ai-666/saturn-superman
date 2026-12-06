package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mg "github.com/egoist/mygo/ui"

	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
	"github.com/saturn-ai-666/saturn-superman/internal/pilot"
	"github.com/saturn-ai-666/saturn-superman/internal/teststudio"
)

const testStudioLiveRefresh = time.Second

type testStudioTrafficReader interface {
	TestStudioTrafficSnapshot(deviceID string, since time.Time, bodies bool) []gateway.TestStudioTraffic
}

type testStudioTrafficDisplayReader interface {
	TestStudioTrafficSnapshotForDisplay(deviceID string, since time.Time, bodies, redact bool) []gateway.TestStudioTraffic
}

type testStudioTrafficDetailReader interface {
	TestStudioTrafficDetailForDisplay(deviceID, requestID string, bodies, redact bool) (gateway.TestStudioTraffic, bool)
}

type testStudioTrafficStreamReader interface {
	TestStudioTrafficStreamsSnapshot(deviceID string) []gateway.TestStudioTrafficStream
}

type testStudioTrafficExporter interface {
	TestStudioExportTraffic(deviceID, format string, bodies, redact bool) ([]byte, error)
}

type testStudioStreamExporter interface {
	TestStudioExportStreams(deviceID string, redact bool) ([]byte, error)
}

type testStudioTrafficImporter interface {
	TestStudioImportTraffic(data []byte) ([]string, error)
	TestStudioImportStreams(data []byte) ([]string, error)
}

func (a *app) exportTrafficCapture(deviceID, format string, redact bool) {
	exporter, ok := a.api.(testStudioTrafficExporter)
	if !ok || deviceID == "" {
		return
	}
	defaultName := "superman-traffic.har"
	filter := mygo.FileFilter{Name: "HTTP Archive", Extensions: []string{"har"}}
	if format != "har" {
		defaultName = "superman-traffic.flow.json"
		filter = mygo.FileFilter{Name: "Superman flow JSON", Extensions: []string{"json"}}
	}
	go func() {
		var target string
		target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Title: "导出接口流量", DefaultPath: defaultName, ButtonLabel: "保存", Filters: []mygo.FileFilter{filter}})
		if err == nil && strings.TrimSpace(target) != "" {
			var data []byte
			data, err = exporter.TestStudioExportTraffic(deviceID, format, true, redact)
			if err == nil {
				err = os.WriteFile(target, data, 0o600)
			}
		}
		a.post(func() {
			if err != nil {
				a.toasts = append(a.toasts, "接口流量导出失败："+err.Error())
			} else if strings.TrimSpace(target) != "" {
				a.toasts = append(a.toasts, "已导出接口流量："+filepath.Base(target))
			}
		})
	}()
}

func (a *app) exportStreamCapture(deviceID string, redact bool) {
	exporter, ok := a.api.(testStudioStreamExporter)
	if !ok || deviceID == "" {
		return
	}
	go func() {
		target, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Title:       "导出 TCP/UDP 流会话",
			DefaultPath: "superman-streams.json",
			ButtonLabel: "保存",
			Filters:     []mygo.FileFilter{{Name: "Superman stream JSON", Extensions: []string{"json"}}},
		})
		if err == nil && strings.TrimSpace(target) != "" {
			var data []byte
			data, err = exporter.TestStudioExportStreams(deviceID, redact)
			if err == nil {
				err = os.WriteFile(target, data, 0o600)
			}
		}
		a.post(func() {
			if err != nil {
				a.toasts = append(a.toasts, "流会话导出失败："+err.Error())
			} else if strings.TrimSpace(target) != "" {
				a.toasts = append(a.toasts, "已导出流会话："+filepath.Base(target))
			}
		})
	}()
}

func (a *app) importTrafficCapture() {
	importer, ok := a.api.(testStudioTrafficImporter)
	if !ok {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Title:    "导入 Superman 流量 JSON",
			Multiple: false,
			Filters:  []mygo.FileFilter{{Name: "Superman traffic JSON", Extensions: []string{"json"}}},
		})
		if err == nil && len(paths) > 0 {
			data, readErr := os.ReadFile(paths[0])
			if readErr != nil {
				err = readErr
			} else if ids, importErr := importer.TestStudioImportTraffic(data); importErr == nil {
				a.post(func() { a.toasts = append(a.toasts, fmt.Sprintf("已导入 %d 个 HTTP flow", len(ids))) })
				return
			} else if ids, importErr := importer.TestStudioImportStreams(data); importErr == nil {
				a.post(func() { a.toasts = append(a.toasts, fmt.Sprintf("已导入 %d 个 TCP/UDP 流会话", len(ids))) })
				return
			} else {
				err = importErr
			}
		}
		a.post(func() {
			if err != nil {
				a.toasts = append(a.toasts, "流量导入失败："+err.Error())
			}
		})
	}()
}

func (a *app) testStudioLivePanel(c *mg.Context) {
	s := &a.studio
	if s.liveDeviceID == "" && !s.running {
		return
	}
	c.After(testStudioLiveRefresh)
	p := pal(c)
	m := mg.Column(c).Padding(sp4).Gap(sp3).Radius(rCard).Background(p.card).Border(1, p.line)
	m.Children(func() {
		mg.Row(c).AlignItems(mg.Baseline).Gap(sp2).Children(func() {
			mg.Text(c, "实时测试过程").FontSize(fsHeadline).FontWeight(fwSemibold)
			mg.Text(c, "画面、步骤和网络证据每秒刷新").FontSize(fsCaption).TextColor(p.ink3)
		})
		mg.Row(c).Gap(sp3).AlignItems(mg.Stretch).Children(func() {
			testStudioLivePhone(c, a, p)
			testStudioLiveSteps(c, a, p)
			testStudioLiveTraffic(c, a, p)
		})
	})
}

func testStudioLivePhone(c *mg.Context, a *app, p *palette) {
	studioCard(c, "实时手机画面", func() {
		d := a.device(a.studio.liveDeviceID)
		if d == nil {
			mg.Text(c, "等待测试队列选择真机…").FontSize(fsSmall).TextColor(p.ink2)
			return
		}
		t := a.taskOf(d.Info.ID)
		m, _ := a.screenFor(*d, t, false)
		mg.Box(c).Size(230, 390).Radius(18).Background(hex("#000000")).Children(func() {
			a.mirrorView(c, m, *d, t, 16, onPage)
		})
		mg.Text(c, fmt.Sprintf("%s · %s", d.Info.Name, d.StatusLine)).FontSize(fsCaption).TextColor(p.ink2)
	})
}

func testStudioLiveSteps(c *mg.Context, a *app, p *palette) {
	studioCard(c, "当前用例与步骤", func() {
		s := &a.studio
		mg.Text(c, firstNonEmptyText(s.liveCaseName, s.liveCaseID, "等待用例开始")).FontSize(fsBody).FontWeight(fwSemibold)
		if s.livePlatform != "" {
			mg.Text(c, fmt.Sprintf("平台：%s · 状态：%s", s.livePlatform, firstNonEmptyText(s.liveResult, "执行中"))).FontSize(fsCaption).TextColor(p.ink2)
		}
		if s.liveSummary != "" {
			mg.Text(c, s.liveSummary).FontSize(fsSmall).LineHeight(1.35).TextColor(p.ink2)
		}
		if d := a.device(s.liveDeviceID); d != nil && a.opt.Pilot != nil {
			if status, ok := a.opt.Pilot.Status(d.Info.ID); ok {
				testStudioPilotSteps(c, status, p)
			}
		}
		if s.liveShot != "" || s.liveSource != "" {
			mg.Text(c, "证据已保存").FontSize(fsSmall).FontWeight(fwMedium).TextColor(p.ink2)
			if s.liveShot != "" {
				mg.Text(c, "截图："+s.liveShot).FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.2)
			}
			if s.liveSource != "" {
				mg.Text(c, "控件树："+s.liveSource).FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.2)
			}
		}
	})
}

func testStudioPilotSteps(c *mg.Context, status pilot.Status, p *palette) {
	if len(status.Log) == 0 {
		mg.Text(c, "Agent 尚未产生工具步骤…").FontSize(fsSmall).TextColor(p.ink3)
		return
	}
	mg.Text(c, "最近步骤").FontSize(fsSmall).FontWeight(fwMedium).TextColor(p.ink2)
	start := maxInt(0, len(status.Log)-8)
	for _, step := range status.Log[start:] {
		line := firstNonEmptyText(step.Tool, "Agent")
		if step.Note != "" {
			line += " · " + strings.TrimSpace(step.Note)
		}
		mg.Text(c, line).FontSize(fsCaption).LineHeight(1.25).TextColor(p.ink2)
	}
}

func testStudioLiveTraffic(c *mg.Context, a *app, p *palette) {
	studioCard(c, "HTTP / WebSocket", func() {
		reader, ok := a.api.(testStudioTrafficReader)
		if !ok || a.studio.liveDeviceID == "" {
			mg.Text(c, "当前网关没有提供实时抓包快照").FontSize(fsSmall).TextColor(p.ink2)
			return
		}
		rawReader, rawCapable := a.api.(testStudioTrafficDisplayReader)
		raw := rawCapable && a.trafficRaw[a.studio.liveDeviceID]
		mg.Row(c).AlignItems(mg.Center).Gap(sp2).Children(func() {
			mg.Text(c, "请求数据").FontSize(fsCaption).TextColor(p.ink2)
			mg.Spacer(c)
			if rawCapable {
				label := "显示原始数据"
				if raw {
					label = "已显示原始数据"
				}
				if button(c, label, btnOpt{small: true}).Clicked() {
					a.trafficRaw[a.studio.liveDeviceID] = !raw
				}
			}
		})
		rows := reader.TestStudioTrafficSnapshot(a.studio.liveDeviceID, a.studio.liveSince, true)
		if raw {
			rows = rawReader.TestStudioTrafficSnapshotForDisplay(a.studio.liveDeviceID, a.studio.liveSince, true, false)
		}
		if len(rows) == 0 {
			mg.Text(c, "等待 HTTP/HTTPS 请求…").FontSize(fsSmall).TextColor(p.ink2)
		} else {
			start := maxInt(0, len(rows)-8)
			for _, row := range rows[start:] {
				line := fmt.Sprintf("%s %s · %d", row.Method, firstNonEmptyText(row.Host, row.URL), row.Status)
				if row.WebSocket {
					line = fmt.Sprintf("WS %s · %d 帧", firstNonEmptyText(row.Host, row.URL), len(row.Frames))
				}
				mg.Text(c, line).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2)
				if row.ResponseBody != "" {
					mg.Text(c, "响应："+row.ResponseBody).FontSize(fsCaption).LineHeight(1.2).TextColor(p.ink3)
				}
				if row.Note != "" {
					mg.Text(c, "状态："+row.Note).FontSize(fsCaption).LineHeight(1.2).TextColor(p.amber)
				}
			}
		}
		if raw {
			mg.Text(c, "当前为本机原始数据模式，仅供内部测试；MCP 返回仍保持脱敏。").FontSize(fsCaption).LineHeight(1.2).TextColor(p.amber)
		} else {
			mg.Text(c, "请求和响应正文默认脱敏；点击“显示原始数据”可在本机测试工作台查看原文。").FontSize(fsCaption).LineHeight(1.2).TextColor(p.ink3)
		}
		mg.Text(c, "WebSocket：已支持握手、双向转发和限量帧显示").FontSize(fsCaption).LineHeight(1.2).TextColor(p.ink3)
		mg.Text(c, "接口/页面字段映射：需用例配置断言，并等待页面控件值证据接入").FontSize(fsCaption).LineHeight(1.2).TextColor(p.ink3)
	})
}

func firstNonEmptyText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var _ teststudio.BuiltinAgent = (*builtinPilotAgent)(nil)
