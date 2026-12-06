package teststudio

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// SpecXAdapter is the bridge from Superman's test studio to the user's
// installed sepcx-mobile-auto-test skill. The skill remains the authority for
// queue state, leases, evidence delivery and finalization; Superman supplies
// platform-specific device executors.
type SpecXAdapter struct {
	SkillRoot     string
	WorkspaceRoot string
	DeliveryRoot  string
	Python        []string
	CodexCommand  string
	ADBCommand    string
	AppiumURL     string
	WDAURL        string
	IOSUDID       string
	IOSBundleID   string
}

type SpecXPlatformRun struct {
	RunID     string
	Platform  Platform
	RunRoot   string
	Config    string
	WorkerID  string
	ProcessID int
}

type SpecXRun struct {
	RunID     string
	Platform  Platform
	RunRoot   string
	Config    string
	WorkerID  string
	ProcessID int
	Runs      []SpecXPlatformRun
}

//go:embed specx-ios-foreground-queue-runner.py
var specxIOSQueueRunner []byte

//go:embed specx-ios-case-executor.py
var specxIOSCaseExecutor []byte

//go:embed specx-ios-wda-runner.py
var specxIOSWDARunner []byte

const windowsFcntlShim = `"""Small Windows compatibility subset for the skill's advisory file locks."""
import os
import msvcrt

LOCK_EX = 2
LOCK_NB = 4
LOCK_UN = 8

def flock(file_or_fd, operation):
    fd = file_or_fd if isinstance(file_or_fd, int) else file_or_fd.fileno()
    if operation & LOCK_UN:
        os.lseek(fd, 0, os.SEEK_SET)
        try:
            msvcrt.locking(fd, msvcrt.LK_UNLCK, 1)
        finally:
            os.lseek(fd, 0, os.SEEK_END)
        return
    if os.fstat(fd).st_size == 0:
        position = os.lseek(fd, 0, os.SEEK_CUR)
        os.lseek(fd, 0, os.SEEK_END)
        os.write(fd, b"\0")
        os.lseek(fd, position, os.SEEK_SET)
    position = os.lseek(fd, 0, os.SEEK_CUR)
    os.lseek(fd, 0, os.SEEK_SET)
    try:
        mode = msvcrt.LK_NBLCK if operation & LOCK_NB else msvcrt.LK_LOCK
        msvcrt.locking(fd, mode, 1)
    finally:
        os.lseek(fd, position, os.SEEK_SET)
`

func DiscoverSpecXAdapter() (SpecXAdapter, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return SpecXAdapter{}, err
	}
	root := strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_SKILL_ROOT"))
	if root == "" {
		root = filepath.Join(home, ".codex", "skills", "sepcx-mobile-auto-test")
	}
	if _, err := os.Stat(filepath.Join(root, "scripts", "foreground-queue-runner.py")); err != nil {
		return SpecXAdapter{}, fmt.Errorf("SpecX Skill 不可用：%s: %w", root, err)
	}
	python := strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_PYTHON"))
	if python == "" {
		python = "python"
	}
	pythonPath, err := exec.LookPath(python)
	if err != nil {
		return SpecXAdapter{}, fmt.Errorf("找不到 Python：%w", err)
	}
	adb := strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_ADB"))
	if adb == "" {
		adb = "adb"
	}
	appium := strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_APPIUM_URL"))
	if appium == "" {
		appium = "http://127.0.0.1:4723"
	}
	wda := strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_WDA_URL"))
	if wda == "" {
		wda = "http://127.0.0.1:8100"
	}
	codex := strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_CODEX_COMMAND"))
	if codex == "" {
		codex = "codex"
	}
	return SpecXAdapter{SkillRoot: root, Python: []string{pythonPath}, CodexCommand: codex,
		ADBCommand: adb, AppiumURL: appium, WDAURL: wda,
		IOSUDID:     strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_IOS_UDID")),
		IOSBundleID: strings.TrimSpace(os.Getenv("SUPERMAN_SPECX_IOS_BUNDLE_ID"))}, nil
}

// Start prepares one formal foreground queue for each supplied platform. The
// Android queue uses the Skill's runner; the iOS queue uses Superman's WDA
// adapter while sharing the Skill's run-state, lease and delivery protocol.
func (a SpecXAdapter) Start(ctx context.Context, project Project, manifest RunManifest, casesPath string) (SpecXRun, error) {
	if runtime.GOOS == "windows" && len(a.Python) == 0 {
		return SpecXRun{}, errors.New("SpecX Python command is empty")
	}
	if len(project.Cases) == 0 {
		return SpecXRun{}, errors.New("没有可执行的测试用例")
	}
	if strings.TrimSpace(casesPath) == "" {
		return SpecXRun{}, errors.New("没有找到用例来源文件")
	}
	sessionID := firstEnv("SUPERMAN_SPECX_SESSION_ID", "SPECX_MOBILE_SESSION_ID", "CODEX_THREAD_ID", "CLAUDE_SESSION_ID")
	if sessionID == "" {
		return SpecXRun{}, errors.New("缺少真实 SpecX 会话 ID；请设置 SUPERMAN_SPECX_SESSION_ID 或 SPECX_MOBILE_SESSION_ID，不能伪造")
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
	iosScripts, err := writeIOSScripts(filepath.Join(base, "scripts"))
	if err != nil {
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

	androidSource := sourceForPlatform(project.SourcePaths, Android)
	iosSource := sourceForPlatform(project.SourcePaths, IOS)
	if androidSource == "" && iosSource == "" {
		return SpecXRun{}, errors.New("没有可执行的 Android 或 iOS 源码/构建资料")
	}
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
	backfillArgs, err := a.prepareBackfillConfig(base, casesPath, project)
	if err != nil {
		return SpecXRun{}, fmt.Errorf("准备测试用例回填配置失败：%w", err)
	}

	result := SpecXRun{RunID: manifest.RunID}
	for _, platform := range []Platform{Android, IOS} {
		source := map[Platform]string{Android: androidSource, IOS: iosSource}[platform]
		if source == "" {
			continue
		}
		run, err := a.startPlatform(ctx, sessionID, base, project, manifest, casesPath, platform, source,
			backfillArgs, iosScripts)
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

func (a SpecXAdapter) startPlatform(ctx context.Context, sessionID, base string, project Project, manifest RunManifest,
	casesPath string, platform Platform, source string, backfillArgs []string, iosScripts iosScriptPaths) (SpecXPlatformRun, error) {
	platformCases := filepath.Join(base, "platform-scope", string(platform)+"-cases.json")
	runRoot := filepath.Join(base, string(platform))
	workerID := "superman-" + manifest.RunID + "-" + string(platform)
	initArgs := []string{script(a.SkillRoot, "run-state.py"), "init", "--run-root", runRoot,
		"--platform", string(platform), "--case-source", casesPath, "--case-name", project.Name,
		"--cases-file", platformCases, "--run-id", manifest.RunID + "-" + string(platform),
		"--delivery-root", a.DeliveryRoot, "--execution-mode", "foreground"}
	initArgs = append(initArgs, backfillArgs...)
	if _, err := a.run(ctx, initArgs, base); err != nil {
		return SpecXPlatformRun{}, fmt.Errorf("初始化 %s 队列失败：%w", platform, err)
	}
	registerArgs := []string{script(a.SkillRoot, "active-run.py"), "register", "--workspace-root", a.WorkspaceRoot,
		"--platform", string(platform), "--case-source", casesPath, "--run-root", runRoot}
	if _, err := a.run(ctx, registerArgs, base); err != nil {
		return SpecXPlatformRun{}, fmt.Errorf("登记 %s 活动批次失败：%w", platform, err)
	}
	if err := os.MkdirAll(runRoot, 0o700); err != nil {
		return SpecXPlatformRun{}, err
	}
	configPath := filepath.Join(runRoot, "superman-runner.json")
	var executor []string
	var queue []string
	config := map[string]any{
		"run_root": runRoot, "workspace_root": a.WorkspaceRoot, "worker_id": workerID,
		"poll_seconds": 1, "stale_seconds": 900, "executor_timeout_seconds": 600,
		"device_wait_timeout_seconds": 300, "max_attempts": 3,
	}
	if platform == Android {
		executor = append(append([]string{}, a.Python...), script(a.SkillRoot, "codex-case-executor.py"),
			"--workspace-root", a.WorkspaceRoot, "--case-source", casesPath, "--app-source", source,
			"--cases-file", platformCases, "--appium-url", a.AppiumURL, "--codex-command", a.CodexCommand,
			"--adb-command", a.ADBCommand)
		queue = append(append([]string{}, a.Python...), script(a.SkillRoot, "foreground-queue-runner.py"))
		config["adb_command"] = []string{a.ADBCommand}
	} else {
		executor = append(append([]string{}, a.Python...), iosScripts.caseExecutor,
			"--python-command", a.Python[0], "--ios-runner", iosScripts.wdaRunner,
			"--workspace-root", a.WorkspaceRoot, "--case-source", casesPath, "--app-source", source,
			"--cases-file", platformCases, "--wda-url", a.WDAURL, "--codex-command", a.CodexCommand)
		if a.IOSUDID != "" {
			executor = append(executor, "--device-udid", a.IOSUDID)
		}
		if a.IOSBundleID != "" {
			executor = append(executor, "--bundle-id", a.IOSBundleID)
		}
		queue = append(append([]string{}, a.Python...), iosScripts.queueRunner)
		// The shipped config loader requires an executable adb_command even
		// though the iOS wrapper replaces all ADB calls with WDA readiness.
		config["adb_command"] = []string{a.Python[0]}
		config["wda_url"] = a.WDAURL
	}
	config["executor_command"] = executor
	configData, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return SpecXPlatformRun{}, err
	}
	if err := os.WriteFile(configPath, append(configData, '\n'), 0o600); err != nil {
		return SpecXPlatformRun{}, err
	}
	logFile, err := os.OpenFile(filepath.Join(runRoot, "superman-runner.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return SpecXPlatformRun{}, err
	}
	cmd := exec.CommandContext(ctx, queue[0], append(queue[1:], "--config", configPath, "--session-id", sessionID)...)
	cmd.Env = append(os.Environ(), "PYTHONPATH="+pythonPath(a.SkillRoot, filepath.Join(base, "python")))
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return SpecXPlatformRun{}, fmt.Errorf("启动 %s 前台执行器失败：%w", platform, err)
	}
	_ = logFile.Close()
	return SpecXPlatformRun{RunID: manifest.RunID + "-" + string(platform), Platform: platform,
		RunRoot: runRoot, Config: configPath, WorkerID: workerID, ProcessID: cmd.Process.Pid}, nil
}

type iosScriptPaths struct {
	queueRunner, caseExecutor, wdaRunner string
}

func writeIOSScripts(dir string) (iosScriptPaths, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return iosScriptPaths{}, err
	}
	paths := iosScriptPaths{
		queueRunner:  filepath.Join(dir, "specx-ios-foreground-queue-runner.py"),
		caseExecutor: filepath.Join(dir, "specx-ios-case-executor.py"),
		wdaRunner:    filepath.Join(dir, "specx-ios-wda-runner.py"),
	}
	for path, content := range map[string][]byte{
		paths.queueRunner: specxIOSQueueRunner, paths.caseExecutor: specxIOSCaseExecutor, paths.wdaRunner: specxIOSWDARunner,
	} {
		if err := os.WriteFile(path, content, 0o700); err != nil {
			return iosScriptPaths{}, err
		}
	}
	return paths, nil
}

func (a SpecXAdapter) run(ctx context.Context, args []string, workdir string) ([]byte, error) {
	return a.runWithSession(ctx, args, workdir, "")
}

// runWithSession gives the Skill's foreground protocol a host session when
// Superman runs the queue internally. The session is Superman's own run ID;
// it is not a Codex/Claude CLI session and does not start an external agent.
func (a SpecXAdapter) runWithSession(ctx context.Context, args []string, workdir, sessionID string) ([]byte, error) {
	if len(a.Python) == 0 {
		return nil, errors.New("Python command is empty")
	}
	cmd := exec.CommandContext(ctx, a.Python[0], append(a.Python[1:], args...)...)
	cmd.Dir = workdir
	cmd.Env = append(os.Environ(), "PYTHONPATH="+pythonPath(a.SkillRoot, filepath.Join(workdir, "python")))
	if strings.TrimSpace(sessionID) != "" {
		cmd.Env = append(cmd.Env,
			"SPECX_MOBILE_SESSION_ID="+sessionID,
			"SPECX_MOBILE_WORKSPACE_ROOT="+a.WorkspaceRoot,
		)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func pythonPath(skillRoot, local string) string {
	return strings.Join([]string{local, filepath.Join(skillRoot, "scripts")}, string(os.PathListSeparator))
}

func script(root, name string) string { return filepath.Join(root, "scripts", name) }

func sourceForPlatform(paths []SourcePath, platform Platform) string {
	for _, p := range paths {
		if (platform == Android && p.AndroidFiles > 0) || (platform == IOS && p.IOSFiles > 0) {
			return p.Path
		}
	}
	return ""
}

// prepareBackfill emits the two files required by the Skill's formal source
// workbook backfill protocol. Non-XLSX sources do not have a writable row
// target, so they intentionally use evidence delivery without workbook
// backfill.
func (a SpecXAdapter) prepareBackfillConfig(base, casesPath string, project Project) ([]string, error) {
	if !strings.EqualFold(filepath.Ext(casesPath), ".xlsx") {
		return nil, nil
	}
	absolute, err := filepath.Abs(casesPath)
	if err != nil {
		return nil, err
	}
	entries := make([]map[string]any, 0, len(project.Cases))
	for _, c := range project.Cases {
		sheet := strings.TrimSpace(c.RequirementSources.GeneratedSheet.SheetName)
		if sheet == "" {
			sheet = strings.TrimSpace(c.SheetName)
		}
		row := c.RequirementSources.GeneratedSheet.Row
		if sheet == "" || row < 2 {
			return nil, fmt.Errorf("用例 %s 缺少 Excel sheet_name 或 sheet_row", c.CaseID)
		}
		entries = append(entries, map[string]any{
			"case_id": c.CaseID, "sheet_name": sheet, "sheet_row": row,
		})
	}
	manifestPath := filepath.Join(base, "backfill-manifest.json")
	manifestData, err := json.MarshalIndent(map[string]any{"cases": entries}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(manifestPath, append(manifestData, '\n'), 0o600); err != nil {
		return nil, err
	}
	sourceIndexPath := filepath.Join(base, "source-index.json")
	sourceIndexData, err := json.MarshalIndent(map[string]any{
		"output_file": map[string]any{
			"local_excel": absolute,
			"title":       filepath.Base(absolute),
		},
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(sourceIndexPath, append(sourceIndexData, '\n'), 0o600); err != nil {
		return nil, err
	}
	return []string{"--backfill-source-index", sourceIndexPath, "--backfill-manifest", manifestPath}, nil
}

func firstEnv(names ...string) string {
	for _, name := range names {
		if value := strings.TrimSpace(os.Getenv(name)); value != "" {
			return value
		}
	}
	return ""
}

func writeWindowsFcntlShim(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return nil
	}
	return os.WriteFile(filepath.Join(dir, "fcntl.py"), []byte(windowsFcntlShim), 0o600)
}
