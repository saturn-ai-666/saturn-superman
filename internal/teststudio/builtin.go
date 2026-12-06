package teststudio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BuiltinCaseRequest is one case handed to Superman's own Agent. The Agent
// owns model reasoning and phone tools; the adapter remains responsible for
// Skill queue state and formal delivery.
type BuiltinCaseRequest struct {
	Platform    Platform
	Case        Case
	DeviceID    string
	DeviceName  string
	CaseSource  string
	AppSource   string
	RunRoot     string
	EvidenceDir string
	WorkerID    string
	LeaseID     string
	Event       func(BuiltinEvent)
}

// BuiltinCaseResult is the bounded business conclusion returned by the
// in-process Agent after it has operated the real device.
type BuiltinCaseResult struct {
	Result     string
	Summary    string
	Actual     string
	Expected   string
	Basis      string
	Blocker    string
	Screenshot string
	PageSource string
}

type BuiltinEvent struct {
	Kind       string
	At         time.Time
	Platform   Platform
	CaseID     string
	CaseName   string
	DeviceID   string
	Summary    string
	Result     string
	Screenshot string
	PageSource string
}

// BuiltinAgent runs one case with Superman's internal model and phone tools.
// It deliberately has no CLI or Codex-specific methods.
type BuiltinAgent interface {
	RunCase(context.Context, BuiltinCaseRequest) (BuiltinCaseResult, error)
}

// BuiltinPlatformProvider lets the desktop bridge limit a source-less run to
// the idle real phones currently available in Superman.
type BuiltinPlatformProvider interface {
	Platforms() []Platform
}

// StartBuiltin runs the formal SpecX queue with Superman's own Agent as the
// case executor. Python is retained only for the Skill's durable queue and
// delivery scripts; no external model CLI is started.
func (a SpecXAdapter) StartBuiltin(ctx context.Context, project Project, manifest RunManifest, casesPath string, agent BuiltinAgent) (SpecXRun, error) {
	if agent == nil {
		return SpecXRun{}, errors.New("Superman 内置 Agent 未配置")
	}
	if len(a.Python) == 0 {
		return SpecXRun{}, errors.New("SpecX Python command is empty")
	}
	if len(project.Cases) == 0 {
		return SpecXRun{}, errors.New("没有可执行的测试用例")
	}
	if strings.TrimSpace(casesPath) == "" {
		return SpecXRun{}, errors.New("没有找到用例来源文件")
	}
	if a.WorkspaceRoot == "" {
		a.WorkspaceRoot = filepath.Dir(casesPath)
	}
	if a.DeliveryRoot == "" {
		a.DeliveryRoot = filepath.Join(filepath.Dir(casesPath), "superman-test-reports")
	}
	base := filepath.Join(filepath.Dir(casesPath), ".superman-specx", manifest.RunID)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return SpecXRun{}, err
	}
	if err := writeWindowsFcntlShim(filepath.Join(base, "python")); err != nil {
		return SpecXRun{}, err
	}
	materialized := filepath.Join(base, "cases.json")
	data, err := json.MarshalIndent(struct {
		Cases []Case `json:"cases"`
	}{project.Cases}, "", "  ")
	if err != nil {
		return SpecXRun{}, err
	}
	if err := os.WriteFile(materialized, append(data, '\n'), 0o600); err != nil {
		return SpecXRun{}, err
	}
	sessionID := "superman-builtin-" + manifest.RunID

	androidSource := sourceForPlatform(project.SourcePaths, Android)
	iosSource := sourceForPlatform(project.SourcePaths, IOS)
	platforms := make([]Platform, 0, 2)
	if androidSource != "" {
		platforms = append(platforms, Android)
	}
	if iosSource != "" {
		platforms = append(platforms, IOS)
	}
	if len(platforms) == 0 {
		platforms = builtinPlatforms(agent)
		if len(platforms) == 0 {
			return SpecXRun{}, errors.New("没有可执行的测试平台：请连接空闲真机，或绑定 Android/iOS 源码")
		}
		if err := writeBlackBoxPlatformScope(filepath.Join(base, "platform-scope"), project, casesPath, platforms); err != nil {
			return SpecXRun{}, fmt.Errorf("准备无源码黑盒用例范围失败：%w", err)
		}
	} else {
		prepareArgs := []string{script(a.SkillRoot, "prepare-platform-cases.py"), "--cases-file", materialized,
			"--output-dir", filepath.Join(base, "platform-scope")}
		if androidSource != "" {
			prepareArgs = append(prepareArgs, "--android-source", androidSource)
		}
		if iosSource != "" {
			prepareArgs = append(prepareArgs, "--ios-source", iosSource)
		}
		if _, err := a.run(ctx, prepareArgs, base); err != nil {
			return SpecXRun{}, fmt.Errorf("平台用例准备失败：%w", err)
		}
	}
	backfillArgs, err := a.prepareBackfillConfig(base, casesPath, project)
	if err != nil {
		return SpecXRun{}, fmt.Errorf("准备测试用例回填配置失败：%w", err)
	}

	result := SpecXRun{RunID: manifest.RunID}
	for _, platform := range platforms {
		source := map[Platform]string{Android: androidSource, IOS: iosSource}[platform]
		run, err := a.startBuiltinPlatform(ctx, base, project, manifest, casesPath, platform, source, backfillArgs, sessionID, agent)
		if err != nil {
			return SpecXRun{}, err
		}
		result.Runs = append(result.Runs, run)
	}
	if len(result.Runs) == 0 {
		return SpecXRun{}, errors.New("平台用例范围为空")
	}
	first := result.Runs[0]
	result.Platform, result.RunRoot, result.Config, result.WorkerID, result.ProcessID = first.Platform, first.RunRoot, first.Config, first.WorkerID, first.ProcessID
	return result, nil
}

func builtinPlatforms(agent BuiltinAgent) []Platform {
	platforms := []Platform{Android, IOS}
	if provider, ok := agent.(BuiltinPlatformProvider); ok {
		platforms = provider.Platforms()
	}
	seen := make(map[Platform]bool, len(platforms))
	out := make([]Platform, 0, len(platforms))
	for _, platform := range platforms {
		if (platform == Android || platform == IOS) && !seen[platform] {
			seen[platform] = true
			out = append(out, platform)
		}
	}
	return out
}

func writeBlackBoxPlatformScope(dir string, project Project, casesPath string, platforms []Platform) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	queues := make(map[string]any, len(platforms))
	for _, platform := range platforms {
		selected := make([]Case, 0, len(project.Cases))
		for _, c := range project.Cases {
			if len(c.Platforms) == 0 || containsPlatform(c.Platforms, platform) {
				selected = append(selected, c)
			}
		}
		path := filepath.Join(dir, string(platform)+"-cases.json")
		data, err := json.MarshalIndent(selected, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
			return err
		}
		ids := make([]string, 0, len(selected))
		for _, c := range selected {
			ids = append(ids, c.CaseID)
		}
		queues[string(platform)] = map[string]any{
			"cases_file": path, "case_ids": ids, "excluded_case_ids": []string{},
			"initialize_queue": len(selected) > 0,
			"exclusion_reason": "用例不适用于当前执行平台；不领取、不回填、不判定业务结果",
		}
	}
	payload := map[string]any{
		"execution_platforms": platforms, "requires_confirmation": false,
		"cases_source": casesPath, "source_mode": "black_box", "queues": queues,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "platform-scope.json"), append(data, '\n'), 0o600)
}

func containsPlatform(platforms []Platform, wanted Platform) bool {
	for _, platform := range platforms {
		if platform == wanted {
			return true
		}
	}
	return false
}

func (a SpecXAdapter) startBuiltinPlatform(ctx context.Context, base string, project Project, manifest RunManifest,
	casesPath string, platform Platform, source string, backfillArgs []string, sessionID string, agent BuiltinAgent) (SpecXPlatformRun, error) {
	platformCases := filepath.Join(base, "platform-scope", string(platform)+"-cases.json")
	runRoot := filepath.Join(base, string(platform))
	workerID := "superman-builtin-" + manifest.RunID + "-" + string(platform)
	initArgs := []string{script(a.SkillRoot, "run-state.py"), "init", "--run-root", runRoot,
		"--platform", string(platform), "--case-source", casesPath, "--case-name", project.Name,
		"--cases-file", platformCases, "--run-id", manifest.RunID + "-" + string(platform),
		"--delivery-root", a.DeliveryRoot, "--execution-mode", "foreground"}
	initArgs = append(initArgs, backfillArgs...)
	if _, err := a.runWithSession(ctx, initArgs, base, sessionID); err != nil {
		return SpecXPlatformRun{}, fmt.Errorf("初始化 %s 内置 Agent 队列失败：%w", platform, err)
	}
	registerArgs := []string{script(a.SkillRoot, "active-run.py"), "register", "--workspace-root", a.WorkspaceRoot,
		"--platform", string(platform), "--case-source", casesPath, "--run-root", runRoot}
	if _, err := a.runWithSession(ctx, registerArgs, base, sessionID); err != nil {
		return SpecXPlatformRun{}, fmt.Errorf("登记 %s 活动批次失败：%w", platform, err)
	}
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return SpecXPlatformRun{}, err
	}
	configPath := filepath.Join(runRoot, "superman-builtin-runner.json")
	config := map[string]any{
		"run_root": runRoot, "workspace_root": a.WorkspaceRoot, "worker_id": workerID,
		"executor": "superman_builtin_agent", "platform": string(platform),
		"case_source": casesPath, "app_source": source,
	}
	configData, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return SpecXPlatformRun{}, err
	}
	if err := os.WriteFile(configPath, append(configData, '\n'), 0o600); err != nil {
		return SpecXPlatformRun{}, err
	}
	go a.runBuiltinQueue(ctx, base, runRoot, project, casesPath, source, platform, workerID, sessionID, agent)
	return SpecXPlatformRun{RunID: manifest.RunID + "-" + string(platform), Platform: platform,
		RunRoot: runRoot, Config: configPath, WorkerID: workerID, ProcessID: 0}, nil
}

func (a SpecXAdapter) runBuiltinQueue(ctx context.Context, base, runRoot string, project Project, casesPath, source string,
	platform Platform, workerID, sessionID string, agent BuiltinAgent) {
	caseByID := make(map[string]Case, len(project.Cases))
	for _, c := range project.Cases {
		caseByID[c.CaseID] = c
	}
	var claimed map[string]any
	for ctx.Err() == nil {
		if claimed == nil {
			out, err := a.runWithSession(ctx, []string{script(a.SkillRoot, "run-state.py"), "claim-next", "--run-root", runRoot,
				"--worker-id", workerID, "--require-lease"}, base, sessionID)
			if err != nil {
				return
			}
			claimed = map[string]any{}
			if json.Unmarshal(out, &claimed) != nil {
				return
			}
		}
		caseID, _ := claimed["case_id"].(string)
		if strings.TrimSpace(caseID) == "" {
			_, _ = a.runWithSession(ctx, []string{script(a.SkillRoot, "run-state.py"), "finalize-run", "--run-root", runRoot}, base, sessionID)
			return
		}
		c, ok := caseByID[caseID]
		if !ok {
			return
		}
		leaseID, _ := claimed["lease_id"].(string)
		workDir := filepath.Join(runRoot, "work", caseID)
		_ = os.MkdirAll(workDir, 0o700)
		req := BuiltinCaseRequest{Platform: platform, Case: c, CaseSource: casesPath, AppSource: source,
			RunRoot: runRoot, EvidenceDir: workDir, WorkerID: workerID, LeaseID: leaseID}
		emitBuiltinEvent(req, BuiltinEvent{Kind: "case_started", At: time.Now(), Platform: platform,
			CaseID: c.CaseID, CaseName: c.CaseName})
		result, runErr := a.runBuiltinCaseWithHeartbeat(ctx, base, runRoot, workerID, sessionID, claimed, agent, req)
		if runErr != nil {
			result.Result = "执行失败"
			result.Blocker = runErr.Error()
			result.Actual = runErr.Error()
			result.Expected = expectedText(c)
			result.Basis = "Superman 内置 Agent 未能完成真实设备执行"
		}
		if result.Result == "通过" && !fileExists(result.Screenshot) && !fileExists(result.PageSource) {
			result.Result = "执行失败"
			result.Blocker = "内置 Agent 未保存真实截图或页面树，不能判定通过"
		}
		emitBuiltinEvent(req, BuiltinEvent{Kind: "case_finished", At: time.Now(), Platform: platform,
			CaseID: c.CaseID, CaseName: c.CaseName, Summary: result.Summary, Result: result.Result,
			Screenshot: result.Screenshot, PageSource: result.PageSource})
		delivery, err := a.writeBuiltinDelivery(ctx, base, runRoot, c, platform, sessionID, result)
		if err != nil {
			return
		}
		backfill := ""
		if required, _ := a.runStateBackfillRequired(ctx, base, runRoot, sessionID); required {
			out, backfillErr := a.runWithSession(ctx, []string{script(a.SkillRoot, "backfill-case-result.py"), "--run-root", runRoot,
				"--case-id", caseID, "--status", result.Result, "--executor", "Superman 内置 Agent",
				"--evidence-dir", delivery["evidence_dir"]}, base, sessionID)
			if backfillErr != nil {
				return
			}
			var receipt map[string]any
			if json.Unmarshal(out, &receipt) == nil {
				backfill, _ = receipt["receipt_path"].(string)
			}
		}
		completeArgs := []string{script(a.SkillRoot, "run-state.py"), "complete-case", "--run-root", runRoot,
			"--case-id", caseID, "--result", result.Result, "--evidence-dir", delivery["evidence_dir"],
			"--markdown", delivery["markdown"], "--excel", delivery["excel"], "--backfill-receipt", backfill,
			"--claim-next", "--worker-id", workerID, "--lease-id", leaseID}
		out, err := a.runWithSession(ctx, completeArgs, base, sessionID)
		if err != nil {
			return
		}
		var completed map[string]any
		if json.Unmarshal(out, &completed) != nil {
			return
		}
		claimed, _ = completed["claimed_next_case"].(map[string]any)
	}
}

func emitBuiltinEvent(req BuiltinCaseRequest, event BuiltinEvent) {
	if req.Event == nil {
		return
	}
	event.DeviceID = req.DeviceID
	req.Event(event)
}

func (a SpecXAdapter) runBuiltinCaseWithHeartbeat(ctx context.Context, base, runRoot, workerID, sessionID string, claimed map[string]any,
	agent BuiltinAgent, req BuiltinCaseRequest) (BuiltinCaseResult, error) {
	caseID := req.Case.CaseID
	leaseID := req.LeaseID
	heartbeatCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatCtx.Done():
				return
			case <-ticker.C:
				_, _ = a.runWithSession(heartbeatCtx, []string{script(a.SkillRoot, "run-state.py"), "heartbeat", "--run-root", runRoot,
					"--case-id", caseID, "--lease-id", leaseID}, base, sessionID)
			}
		}
	}()
	return agent.RunCase(ctx, req)
}

func (a SpecXAdapter) writeBuiltinDelivery(ctx context.Context, base, runRoot string, c Case, platform Platform, sessionID string, result BuiltinCaseResult) (map[string]string, error) {
	status := result.Result
	if status == "" {
		status = "执行失败"
	}
	args := []string{script(a.SkillRoot, "write-case-delivery.py"), "--run-root", runRoot, "--case-id", c.CaseID,
		"--status", status, "--title", c.CaseName, "--module", nonEmpty(c.Module, c.Feature), "--platform", string(platform),
		"--executor", "Superman 内置 Agent", "--actual", nonEmpty(result.Actual, result.Summary),
		"--expected", expectedText(c), "--basis", nonEmpty(result.Basis, "Superman 内置 Agent 的真实设备截图、控件和步骤结果"), "--overwrite"}
	if result.Blocker != "" {
		args = append(args, "--blocker", result.Blocker)
	}
	if status == "条件满足有bug" {
		args = append(args, "--target-state-evidence")
	}
	if fileExists(result.Screenshot) {
		args = append(args, "--screenshot", result.Screenshot)
	}
	if fileExists(result.PageSource) {
		args = append(args, "--page-source", result.PageSource)
	}
	out, err := a.runWithSession(ctx, args, base, sessionID)
	if err != nil {
		return nil, err
	}
	var delivery map[string]string
	if err := json.Unmarshal(out, &delivery); err != nil {
		return nil, fmt.Errorf("解析内置 Agent 交付结果失败：%w", err)
	}
	return delivery, nil
}

func (a SpecXAdapter) runStateBackfillRequired(ctx context.Context, base, runRoot, sessionID string) (bool, error) {
	out, err := a.runWithSession(ctx, []string{script(a.SkillRoot, "run-state.py"), "status", "--run-root", runRoot}, base, sessionID)
	if err != nil {
		return false, err
	}
	var state map[string]any
	if err := json.Unmarshal(out, &state); err != nil {
		return false, err
	}
	backfill, _ := state["backfill"].(map[string]any)
	required, _ := backfill["required"].(bool)
	return required, nil
}

func expectedText(c Case) string {
	return nonEmpty(c.ExpectedResult.SourceText, strings.Join(c.ExpectedResult.Assertions, "；"), c.Remarks, "按测试用例预期结果验证")
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
