package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mg "github.com/egoist/mygo/ui"

	"github.com/saturn-ai-666/saturn-superman/cmd/superman/locales"
	"github.com/saturn-ai-666/saturn-superman/internal/teststudio"
)

// testStudioState is deliberately local to the desktop client. The gateway
// remains responsible for phone transport; the SpecX adapter owns the formal
// queue, lease, evidence and finalization protocol.
type testStudioState struct {
	path       string
	project    teststudio.Project
	loaded     bool
	picking    bool
	running    bool
	status     string
	lastImport *teststudio.ImportResult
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
		})

		if s.status != "" {
			mg.Text(c, s.status).FontSize(fsSmall).TextColor(p.ink2).Role(mg.RoleStatus)
		}

		mg.Row(c).Gap(sp5).AlignItems(mg.Stretch).Children(func() {
			studioCard(c, locales.TestStudioSources(), func() {
				if len(s.project.SourcePaths) == 0 {
					mg.Text(c, "—").FontSize(fsSmall).TextColor(p.ink3)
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
			mg.Text(c, "正式执行协议：Android 通过 SpecX queue runner 执行；证据、租约、回填和结算由 Skill 管理。当前 Skill 执行器暂不提供 iOS 连续执行器。").FontSize(fsSmall).TextColor(p.amber)
		})

		if s.lastImport != nil && len(s.lastImport.Warnings) > 0 {
			mg.Column(c).Padding(sp4).Gap(sp2).Radius(rCard).Background(p.redTint).Border(1, p.redLine).Children(func() {
				mg.Text(c, strings.Join(s.lastImport.Warnings, "\n")).FontSize(fsSmall).TextColor(p.red).LineHeight(1.35)
			})
		}
	})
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
	go func() {
		adapter, startErr := teststudio.DiscoverSpecXAdapter()
		var run teststudio.SpecXRun
		if startErr == nil {
			run, startErr = adapter.Start(context.Background(), project, manifest, casesPath)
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
			manifest.RunRoots = map[string]string{string(run.Platform): run.RunRoot}
			manifest.WorkerIDs = map[string]string{string(run.Platform): run.WorkerID}
			if encoded, saveErr := jsonMarshal(manifest); saveErr == nil {
				_ = writePrivateFile(path, encoded)
			}
			a.studio.status = fmt.Sprintf("SpecX Android 队列已启动：%s（PID %d）", run.RunID, run.ProcessID)
		})
	}()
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
