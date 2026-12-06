package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/saturn-ai-666/saturn-superman/internal/pilot"
	"github.com/saturn-ai-666/saturn-superman/internal/teststudio"
)

type builtinTestPhone struct {
	id       string
	name     string
	platform string
}

// builtinPilotAgent bridges Test Studio to Superman's existing in-process
// Agent. It intentionally does not start Codex, Claude CLI or another child
// process: pilot.Runner calls the configured model API and Superman MCP tools.
type builtinPilotAgent struct {
	pilot  Pilot
	cfg    pilot.Config
	phones []builtinTestPhone
	post   func(func())
	event  func(teststudio.BuiltinEvent)
}

func (a *builtinPilotAgent) RunCase(ctx context.Context, req teststudio.BuiltinCaseRequest) (teststudio.BuiltinCaseResult, error) {
	phone, ok := a.phoneFor(req.Platform)
	if !ok {
		return teststudio.BuiltinCaseResult{}, fmt.Errorf("没有在线的 %s 真机", req.Platform)
	}
	if a.event != nil {
		a.event(teststudio.BuiltinEvent{Kind: "device_selected", At: time.Now(), Platform: req.Platform,
			CaseID: req.Case.CaseID, CaseName: req.Case.CaseName, DeviceID: phone.id})
	}
	screenshot := filepath.Join(req.EvidenceDir, "screenshot.png")
	pageSource := filepath.Join(req.EvidenceDir, "page-source.xml")
	_ = os.MkdirAll(req.EvidenceDir, 0o700)
	caseJSON, _ := json.MarshalIndent(req.Case, "", "  ")
	prompt := fmt.Sprintf(`你是 Superman 内置 Agent 的移动端自动化测试执行器。

只执行当前这一条真实 %s 用例，不要执行其他用例，不要结束整个测试批次。
设备：%s（%s）
用例来源：%s
App 源码或构建资料：%s
当前用例 JSON：
%s

严格要求：
1. 使用 Superman 提供的真实手机工具操作设备，不能编造点击、页面、接口数据或测试结论。
2. 先观察一次当前页面；操作结果已经包含操作后的页面。只有页面跳转、弹窗/列表变化、滚动、等待网络加载或需要新鲜断言时才再次调用 phone_observe，同一稳定页面的连续操作不要重复观察。
3. 同一稳定页面上可以连续执行的动作优先合并到一次 phone_batch；控件定位优先使用当前观察返回的 ref 和用例 JSON 中的 LocatorCandidates，不能为了省时间猜坐标。
4. 证据按检查点采集：只有用例步骤的 Evidence.Screenshot 为 true、发生页面跳转或测试失败时保存 step-<步骤序号>.png 到证据目录：%s；测试结束前必须调用 phone_observe，并使用 save 参数保存最终真实页面截图到：%s
5. 页面树只在检查点或最终结果需要时保存到：%s；不要为同一稳定页面的每个动作重复导出截图和页面树。失败时尽量补保存当前页面证据。
6. 观察到接口数据时，调用 phone_traffic 读取已授权的 HTTP/HTTPS 请求和响应正文；在最终说明中列出接口字段与页面字段的实际值，无法取得时明确说明原因。
7. 只能根据真实设备证据判定业务结果。执行失败、设备问题、定位问题、权限问题不能判定为业务通过。
8. 最终回复必须包含且只包含一个结果标记：SPECX_RESULT: 通过、SPECX_RESULT: 条件不满足、SPECX_RESULT: 条件满足有bug 或 SPECX_RESULT: 执行失败；标记后写明实际结果和判断依据。
`, req.Platform, phone.name, phone.id, req.CaseSource, req.AppSource, string(caseJSON), req.EvidenceDir, screenshot, pageSource)

	if err := a.pilot.StartWith(a.cfg, phone.id, prompt, pilot.Extra{}); err != nil {
		return teststudio.BuiltinCaseResult{}, err
	}
	if a.post != nil {
		a.post(func() {})
	}
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			a.pilot.Stop(phone.id)
			return teststudio.BuiltinCaseResult{}, ctx.Err()
		case <-ticker.C:
			status, exists := a.pilot.Status(phone.id)
			if !exists || status.Running() {
				continue
			}
			result := teststudio.BuiltinCaseResult{
				Summary:    status.Summary,
				Actual:     status.Summary,
				Expected:   expectedForBuiltin(req.Case),
				Basis:      "Superman 内置 Agent 的真实设备操作、截图和控件证据",
				Screenshot: screenshot,
				PageSource: pageSource,
			}
			result.Result = builtinResult(status.Summary)
			if status.End != pilot.Done {
				result.Result = "执行失败"
				result.Blocker = fmt.Sprintf("内置 Agent 结束状态：%s；%s", status.End, status.Summary)
			}
			if result.Result == "" {
				result.Result = "执行失败"
				result.Blocker = "内置 Agent 没有返回 SPECX_RESULT 结构化结论"
			}
			return result, nil
		}
	}
}

func (a *builtinPilotAgent) Platforms() []teststudio.Platform {
	seen := map[teststudio.Platform]bool{}
	platforms := make([]teststudio.Platform, 0, len(a.phones))
	for _, phone := range a.phones {
		platform := teststudio.Platform(strings.ToLower(phone.platform))
		if (platform == teststudio.Android || platform == teststudio.IOS) && !seen[platform] {
			seen[platform] = true
			platforms = append(platforms, platform)
		}
	}
	return platforms
}

func (a *builtinPilotAgent) phoneFor(platform teststudio.Platform) (builtinTestPhone, bool) {
	for _, phone := range a.phones {
		if strings.EqualFold(phone.platform, string(platform)) {
			return phone, true
		}
	}
	return builtinTestPhone{}, false
}

func builtinResult(summary string) string {
	for _, result := range []string{"通过", "条件不满足", "条件满足有bug", "执行失败"} {
		if strings.Contains(summary, "SPECX_RESULT: "+result) {
			return result
		}
	}
	return ""
}

func expectedForBuiltin(c teststudio.Case) string {
	if c.ExpectedResult.SourceText != "" {
		return c.ExpectedResult.SourceText
	}
	if len(c.ExpectedResult.Assertions) > 0 {
		return strings.Join(c.ExpectedResult.Assertions, "；")
	}
	return "按测试用例预期结果验证"
}
