package ui

import (
	"fmt"
	"net/netip"
	"strings"
	"time"

	mg "github.com/egoist/mygo/ui"

	"github.com/saturn-ai-666/saturn-superman/cmd/superman/locales"
	"github.com/saturn-ai-666/saturn-superman/internal/gateway"
	"github.com/saturn-ai-666/saturn-superman/internal/traffic"
)

// rightPanel is the column of Needs you and Tasks.
func (a *app) rightPanel(c *mg.Context) {
	p := pal(c)
	mg.Scroll(c).Width(float32(a.contentRightPanelWidth())).Shrink(0).BorderWidth(0, 0, 0, 1).BorderColor(p.line).Background(p.wing).
		Padding(sp5, sp4).Gap(sp6).Label(locales.NeedsAndTasksLabel()).Children(func() {
		if len(a.needs) > 0 {
			// The first request brings Needs you in with it, and the last
			// takes it away; the cards between come and go on their own.
			mg.Column(c.Key("needs")).Label(locales.NeedsSection()).Transition(cardIn()).Children(func() {
				sectionLabel(c, locales.NeedsSection())
				mg.Column(c).Gap(sp3).Children(func() {
					for _, n := range a.needs {
						a.needCard(c.Key("need-"+n.ID), n, false)
					}
				})
			})
		}
		if d := a.device(a.sel); d != nil && a.isLocked(*d) && len(a.needsOf(d.Info.ID)) == 0 {
			a.lockCard(c, *d)
		}
		if d := a.device(a.sel); d != nil && d.Features.Companion {
			a.companionCard(c, *d)
		}
		if d := a.device(a.sel); d != nil {
			a.phoneTasksCard(c, *d)
			a.phoneTrafficPanel(c, *d)
		}
		// Tasks slides down as a request arrives over it in Needs you, and
		// back up as the request goes.
		mg.Column(c.Key("tasks")).Label(locales.TasksSection()).Transition(slide()).Children(func() {
			sectionLabel(c, locales.TasksSection())
			mg.Column(c).Gap(8).Children(func() {
				a.askBox(c)
				a.taskList(c)
			})
		})
		a.scheduledSection(c)
	})
}

func (a *app) taskList(c *mg.Context) {
	shown := 0
	// The selected phone's task first, expanded, then the others' running
	// tasks, one row each.
	if a.sel != allPhones {
		if t := a.taskOf(a.sel); t != nil {
			a.taskCard(c.Key("task-"+t.ID), *t)
			shown++
		}
	}
	for _, d := range a.devices {
		if d.Info.ID == a.sel {
			continue
		}
		t := a.taskOf(d.Info.ID)
		if t == nil || (!running(t.State) && a.sel != allPhones) {
			continue
		}
		a.taskRow(c.Key("row-"+t.ID), *t, d)
		shown++
	}
	if shown == 0 {
		noAgent := a.opt.AgentSetup != nil && a.setup.loaded && !a.agentsConnected()
		ic, text := icInbox, locales.TasksNone()
		if noAgent {
			ic, text = icPlug, locales.TasksNoAgent()
		}
		emptyWell(c, ic, text, func() {
			if noAgent && linkButton(c, locales.ConnectTitle()).Clicked() {
				a.page, a.set.sec = pageSettings, secAgents
			}
		})
	}
}

// emptyWell is what a list says when it has nothing to list: a soft well
// on the wings' gray with an icon in a ring, a line or two of words kept
// narrow enough to break evenly, and what extra shows, such as a link to
// do something about it.
func emptyWell(c *mg.Context, ic *mg.SVG, text string, extra func()) {
	p := pal(c)
	mg.Column(c).Padding(sp6, sp5).Gap(sp3).Radius(rCard).Background(p.ink.Alpha(0.035)).AlignItems(mg.Center).Children(func() {
		mg.Box(c).Size(40, 40).Radius(20).Background(p.card).Border(1, p.line).Justify(mg.Center).AlignItems(mg.Center).Children(func() {
			mg.Icon(c, ic).FontSize(iconLarge).TextColor(p.ink3)
		})
		mg.Text(c, text).FontSize(fsSmall).LineHeight(1.5).TextColor(p.ink2).TextAlign(mg.Center).MaxWidth(220)
		if extra != nil {
			extra()
		}
	})
}

// needCard is the prototype's .ncard, for an approval, a handoff or an
// unlock. In the floating panel (floating true) it has no outer card.
func (a *app) needCard(c *mg.Context, n gateway.NeedView, floating bool) {
	p := pal(c)
	card := mg.Column(c).Padding(14).Radius(rCard).Background(p.amberTint).Border(1, p.amberLine).Gap(2)
	card = raised(c, card)
	if !floating {
		// In Needs you a request arrives and leaves; the floating panel
		// is a window of its own, which shows at once.
		card.Transition(cardIn())
	}
	card.Children(func() {
		needEyebrow(c, n)
		mg.Text(c, needTitle(n)).FontSize(fsHeadline).FontWeight(fwSemibold).LineHeight(1.35).Margin(6, 0, 0, 0)
		detail := needDetail(n)
		if newAgentNeed(n) {
			_, picker := a.api.(agentScoper)
			detail = agentRequestDetail(n, picker)
		}
		if detail != "" {
			mg.Text(c, detail).FontSize(fsSmall).LineHeight(1.4).TextColor(p.ink2)
		}
		switch {
		case n.Kind == gateway.NeedUnlock:
			a.unlockControls(c, n)
		case n.Kind == gateway.NeedHandoff:
			a.handoffControls(c, n)
		case n.Kind == gateway.NeedSetup:
			// Done on the phone, or for a phone the device service lost
			// with the restart, unless the page beside shows that phone
			// with its own; the card goes once the phone is ready.
			if d := a.device(n.DeviceID); lostSetup(n) && d != nil && lostOnWiFi(*d) && a.sel != n.DeviceID {
				mg.Box(c).Height(8)
				a.restartButton(c, *d)
				a.restartDialog(c, *d)
			}
		case newAgentNeed(n):
			a.agentRequestControls(c, n)
		case n.Unblock:
			a.unblockControls(c, n)
		default:
			if a.cardShot(n) {
				b := n.Screenshot.Bounds()
				_, zoom := marksOf(n).focus(b.Dx(), b.Dy())
				h := figureHeight(cardFigureW, cardFigure, cardWide, cardLens, b.Dx(), b.Dy(), zoom)
				a.approvalFigure(c, n, func() { a.shotOpen = n.ID }).Height(h).Margin(12, 0, 0, 0)
			}
			a.approvalControls(c, n)
		}
	})
}

// cardShot reports whether a Needs you card shows its approval's
// screenshot: where the middle of the window does not show that phone's
// screen with the target marked, as for another phone, All phones, or a
// locked phone or one without video.
func (a *app) cardShot(n gateway.NeedView) bool {
	if n.Screenshot == nil || n.Kind != gateway.NeedApproval || newAgentNeed(n) || a.noting[n.ID] {
		return false
	}
	if a.sel != n.DeviceID {
		return true
	}
	if d := a.device(n.DeviceID); d != nil && a.isLocked(*d) {
		return true
	}
	m := a.mirrors[n.DeviceID]
	return m != nil && m.state == "failed"
}

func needEyebrow(c *mg.Context, n gateway.NeedView) {
	p := pal(c)
	text := n.DeviceName
	if n.App != "" {
		text += " · " + n.App
	}
	if text == "" {
		text = locales.NeedsFirstConnection() // a New agent request is about no phone
	}
	mg.Row(c).Gap(7).AlignItems(mg.Center).Children(func() {
		dot(c, p.amberDot, false)
		mg.Text(c, text).FontSize(fsCaption).FontWeight(fwSemibold).TextColor(p.amber).SingleLine()
	})
}

// handoffControls answer a handoff: the agent asked the person to do
// something on the phone and waits. Done hands the phone back with the
// note, Take over gives the person the mirror, Decline tells the agent no.
// On a locked phone, unlocking from the computer is the first step.
func (a *app) handoffControls(c *mg.Context, n gateway.NeedView) {
	p := pal(c)
	agent := agentOf(n)
	locked := a.unlocks[n.DeviceID]
	// The person took over and the agent waits for them to hand back.
	holding := false
	for _, t := range a.tasks {
		holding = holding || (t.ID == n.TaskID && t.State == gateway.TaskPaused)
	}
	// The phone waits for the step the agent asks for: nothing to take
	// over, and the gateway ends the handoff once the phone is ready.
	d := a.device(n.DeviceID)
	setup := d != nil && d.Status == gateway.DeviceNeedsSetup
	switch {
	case setup:
		mg.Text(c, locales.NeedsHandoffSetup(agent)).FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
	case holding && !locked:
		mg.Text(c, locales.NeedsHandoffInControl(agent)).FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
	case locked && a.canUnlockHere(n.DeviceID):
		a.unlockButton(c, n.DeviceID).Margin(12, 0, 0, 0).FillWidth()
		// Unlocking hands the phone back only when unlocking is all the
		// agent asked for.
		how := locales.NeedsHandoffLockedHereThenDone(agent)
		if n.EndsOnUnlock {
			how = locales.NeedsHandoffLockedHere(agent)
		}
		mg.Text(c, how).FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
	case locked:
		mg.Text(c, locales.NeedsHandoffLocked(a.unlockElsewhere(n.DeviceID, locales.NeedsThenClickDone()))).
			FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
		if a.canRetryUnlock(n.DeviceID) {
			a.retryButton(c, n.DeviceID).Margin(8, 0, 0, 0).FillWidth()
		}
		if d := a.device(n.DeviceID); d != nil && a.pinMissing(*d) {
			mg.Column(c).Margin(8, 0, 0, 0).Gap(8).Children(func() { a.pinForm(c, *d, "card") })
		}
	default:
		mg.Text(c, locales.NeedsHandoffHowTo()).FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
	}
	noting := a.noting[n.ID]
	if noting {
		mg.Text(c, locales.NeedsNoteFor(agent)).FontSize(fsSmall).FontWeight(fwSemibold).Margin(10, 0, 0, 0)
		note := a.notes[n.ID]
		mg.TextArea(c.Key("hnote-"+n.ID), &note).Label(locales.NeedsNoteFor(agent)).Placeholder(locales.NeedsHandoffNotePlaceholder()).
			Lines(2, 4).Margin(6, 0, 0, 0).AutoFocus()
		a.notes[n.ID] = note
	}
	note := strings.TrimSpace(a.notes[n.ID])
	declineButton := locked || holding || setup
	mg.Grid(c).Columns(2).Gap(8).Margin(12, 0, 0, 0).Children(func() {
		if declineButton {
			if button(c, locales.NeedsDecline(), btnOpt{}).Tooltip(locales.NeedsDeclineTooltip(agent)).Clicked() {
				a.decide(n, gateway.Deny, note)
			}
		} else if button(c, locales.PhoneTakeOver(), btnOpt{}).Tooltip(locales.NeedsTakeOverTooltip()).Clicked() {
			a.decide(n, gateway.TakeOver, "")
		}
		done := btnOpt{kind: btnPrimary}
		if locked {
			done = btnOpt{}
		}
		if button(c, locales.NeedsDone(), done).Tooltip(locales.NeedsDoneTooltip(agent)).Clicked() {
			a.decide(n, gateway.AllowOnce, note)
		}
	})
	mg.Row(c).Gap(16).Margin(10, 0, 0, 0).Children(func() {
		if !noting && linkButton(c, locales.NeedsAddNote()).Clicked() {
			a.noting[n.ID] = true
		}
		if !declineButton && linkButton(c, locales.NeedsDecline()).Tooltip(locales.NeedsDeclineTooltip(agent)).Clicked() {
			a.decide(n, gateway.Deny, note)
		}
	})
}

// agentRequestControls answer an agent's first connection: what it may do,
// then Deny or Approve. An agent that asked to only browse and read is
// offered that first.
func (a *app) agentRequestControls(c *mg.Context, n gateway.NeedView) {
	p := pal(c)
	scope := gateway.Scope{Mode: gateway.ScopeEverything}
	if n.ReadOnly {
		scope.Mode = gateway.ScopeReadOnly
	}
	if _, ok := a.api.(agentScoper); ok {
		if n.ReadOnly {
			mg.Text(c, locales.NeedsAgentAskedReadOnly(agentOf(n))).FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
		}
		mg.Text(c, locales.NeedsLetAgent(agentOf(n))).FontSize(fsSmall).FontWeight(fwSemibold).Margin(12, 0, 6, 0)
		// Whichever choice the card opens with, the apps the agent named
		// for its task are ticked already under "Only the apps I choose".
		opens := scope
		opens.Apps = n.Apps
		a.agents.askedFor(n.ID, n.Apps)
		scope = a.scopePicker(c, n.ID, locales.NeedsLetAgent(agentOf(n)), opens)
	}
	noApps := scope.Mode == gateway.ScopeApps && len(scope.Apps) == 0
	mg.Grid(c).Columns(2).Gap(8).Margin(12, 0, 0, 0).Children(func() {
		if button(c, locales.NeedsDeny(), btnOpt{}).Clicked() {
			a.decide(n, gateway.Deny, "")
		}
		ok := button(c, locales.NeedsApprove(), btnOpt{kind: btnPrimary}).Disabled(noApps)
		if noApps {
			ok.Tooltip(locales.NeedsApproveNoApps())
		}
		if ok.Clicked() {
			a.approveAgent(n, scope)
		}
	})
	_ = p
}

// unblockControls answer an agent's wish to open a blocked app: what
// allowing it does, then Deny or Allow for this task. Any Allow counts for
// the task (NeedView.Unblock).
func (a *app) unblockControls(c *mg.Context, n gateway.NeedView) {
	p := pal(c)
	mg.Text(c, locales.NeedsUnblockHow(nonEmpty(n.App, locales.PanelThisApp()), ruleName(n.Rule), agentOf(n))).
		FontSize(fsSmall).TextColor(p.ink2).Margin(8, 0, 0, 0)
	mg.Grid(c).Columns(2).Gap(8).Margin(12, 0, 0, 0).Children(func() {
		if button(c, locales.NeedsDeny(), btnOpt{}).Clicked() {
			a.decide(n, gateway.Deny, "")
		}
		if button(c, locales.NeedsAllowTask(), btnOpt{kind: btnPrimary}).Clicked() {
			a.decide(n, gateway.AllowTask, "")
		}
	})
}

// approvalControls are Deny, Allow and More options, or the note editor
// of Deny with a note.
func (a *app) approvalControls(c *mg.Context, n gateway.NeedView) {
	p := pal(c)
	noting := a.noting[n.ID]
	if noting {
		mg.Text(c, locales.NeedsNoteFor(agentOf(n))).FontSize(fsSmall).FontWeight(fwSemibold).Margin(10, 0, 0, 0)
		note, ok := a.notes[n.ID]
		if !ok {
			note = ""
		}
		mg.TextArea(c.Key("note-"+n.ID), &note).Label(locales.NeedsNoteFor(agentOf(n))).Placeholder(locales.NeedsDenyNotePlaceholder()).
			Lines(2, 4).Margin(6, 0, 0, 0).AutoFocus()
		a.notes[n.ID] = note
	}
	mg.Grid(c).Columns(2).Gap(8).Margin(12, 0, 0, 0).Children(func() {
		if button(c, locales.NeedsDeny(), btnOpt{}).Clicked() {
			a.decide(n, gateway.Deny, strings.TrimSpace(a.notes[n.ID]))
		}
		if button(c, locales.NeedsAllow(), btnOpt{kind: btnPrimary}).Clicked() {
			a.decide(n, gateway.AllowOnce, "")
		}
	})
	if noting {
		return
	}
	more := linkButton(c, locales.NeedsMoreOptions()).Margin(10, 0, 0, 0).AlignSelf(mg.Start)
	more.PopoverMenuButton(func(m *mg.Menu) {
		// Only where the rest of the task skips the question: not the
		// agent's own questions, where a yes answers that question only.
		if n.AllowTask && m.Item(locales.NeedsAllowTask()).Chosen() {
			a.decide(n, gateway.AllowTask, "")
		}
		// Only where the gateway can keep it: not the agent's own questions,
		// files, opening apps or links, or while every action asks.
		if n.AlwaysAllow && m.Item(alwaysAllowLabel(n)).Chosen() {
			a.decide(n, gateway.AllowAlways, "")
		}
		// Not where nothing on the phone waits on the answer.
		if n.Rule != "Recordings" && m.Item(locales.PhoneTakeOver()).Chosen() {
			a.decide(n, gateway.TakeOver, "")
		}
		if m.Item(locales.NeedsDenyWithNote()).Chosen() {
			a.noting[n.ID] = true
		}
	})
	_ = p
}

func agentOf(n gateway.NeedView) string {
	if n.Agent != "" {
		return n.Agent
	}
	return locales.AgentGeneric()
}

// readOnlyNotes say, under a running task's card line, why the agent types
// only into search fields and where that changes: the access the person
// gave the agent (Settings › Agents), the agent's own request for a
// read-only task, or Read-only mode (Settings › Safety), which mode says
// is on. Approving a request from the agent changes none of them (GitHub
// issue #156).
func readOnlyNotes(t gateway.TaskView, mode bool) []string {
	agent := t.Agent
	if agent == "" {
		agent = locales.AgentGeneric()
	}
	var out []string
	switch {
	case t.AgentReadOnly:
		out = append(out, locales.TasksReadOnlyAgent(agent))
	case t.ReadOnly:
		out = append(out, locales.TasksReadOnlyTask(agent))
	}
	if mode {
		out = append(out, locales.TasksReadOnlyMode())
	}
	return out
}

// taskStatus words a task's state for its card.
func (a *app) taskStatus(c *mg.Context, t gateway.TaskView) (string, mg.Color, bool) {
	p := pal(c)
	d := a.device(t.DeviceID)
	switch t.State {
	case gateway.TaskWorking:
		if d != nil && a.isLocked(*d) {
			return locales.TasksStatusLocked(), p.amberDot, false
		}
		if d != nil && d.Status == gateway.DeviceNeedsSetup {
			// Connected while the phone waited for a step, or it needs one
			// again: the agent waits for the person (device_needs_setup).
			return locales.TasksStatusNeedsSetup(), p.amberDot, false
		}
		return locales.TasksStatusWorking(), p.green, true
	case gateway.TaskWaiting:
		if d != nil && a.isLocked(*d) {
			return locales.TasksStatusLocked(), p.amberDot, false
		}
		return locales.TasksStatusWaiting(), p.amberDot, false
	case gateway.TaskPaused:
		return locales.TasksStatusPaused(), p.ink3, false
	case gateway.TaskDone:
		if denied(t) {
			return locales.TasksStatusEnded(), p.ink3, false
		}
		return locales.TasksStatusDone(), p.green, false
	case gateway.TaskStopped:
		return locales.TasksStatusStopped(), p.ink3, false
	case gateway.TaskFailed:
		return locales.TasksStatusFailed(), p.red, false
	}
	return string(t.State), p.ink3, false
}

// stepWord is the short state at the end of a collapsed task row.
func (a *app) stepWord(t gateway.TaskView, d gateway.DeviceView) string {
	switch {
	case t.State == gateway.TaskPaused:
		return locales.TasksRowPaused()
	case t.State == gateway.TaskDone && denied(t):
		return locales.TasksRowEnded()
	case t.State == gateway.TaskDone:
		return locales.TasksRowDone()
	case t.State == gateway.TaskStopped:
		return locales.TasksRowStopped()
	case t.State == gateway.TaskFailed:
		return locales.TasksRowFailed()
	case a.isLocked(d):
		return locales.TasksRowLocked()
	case t.State == gateway.TaskWaiting:
		return locales.TasksRowWaiting()
	case d.Status == gateway.DeviceNeedsSetup:
		return locales.TasksRowNeedsSetup()
	}
	return locales.TasksRowStep(len(t.Steps))
}

// taskCard is the prototype's expanded .tcard.
func (a *app) taskCard(c *mg.Context, t gateway.TaskView) {
	p := pal(c)
	d := a.device(t.DeviceID)
	status, col, live := a.taskStatus(c, t)
	run := running(t.State)
	card(c, mg.Column(c).Padding(14)).Children(func() {
		mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
			mg.Row(c).Grow(1).MinWidth(0).Gap(sp2).AlignItems(mg.Center).Children(func() {
				dot(c, col, live)
				mg.Text(c, status).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2).SingleLine()
			})
			// Not while the phone is not open: offline, or waiting for a step.
			canTake := run && t.State != gateway.TaskPaused && d != nil && !a.isLocked(*d) && d.Status != gateway.DeviceInControl &&
				d.Status != gateway.DeviceNeedsSetup && d.Status != gateway.DeviceOffline && d.Status != gateway.DeviceConnecting
			if canTake && button(c, locales.PhoneTakeOver(), btnOpt{small: true}).Clicked() {
				a.takeOver(t.DeviceID)
			}
			if run && button(c, locales.TasksStop(), btnOpt{small: true, kind: btnRed}).Clicked() {
				a.stop(t.DeviceID)
			}
		})
		mg.Text(c, t.Title).FontSize(fsHeadline).FontWeight(fwSemibold).LineHeight(1.35).Margin(10, 0, 2, 0)
		meta := []string{}
		if t.Agent != "" {
			meta = append(meta, t.Agent)
		}
		if t.ReadOnly || t.AgentReadOnly {
			meta = append(meta, locales.TasksReadOnly())
		}
		meta = append(meta, t.DeviceName, elapsed(taskDuration(t, c.Now())))
		mg.Text(c, strings.Join(meta, " · ")).FontSize(fsCaption).TextColor(p.ink2).FontFeatures("tnum")
		if run {
			for _, note := range readOnlyNotes(t, a.settings.ReadOnly) {
				mg.Text(c, note).FontSize(fsCaption).LineHeight(1.4).TextColor(p.ink2).Margin(4, 0, 0, 0)
			}
		}
		if run {
			c.After(time.Second) // the elapsed time ticks
		}
		tech := a.settings.DeveloperMode && a.details[t.ID]
		if tech {
			techList(c, t)
		} else {
			a.stepList(c, t, 8)
		}
		if a.settings.DeveloperMode {
			mg.Row(c).Margin(12, 0, 0, 0).Padding(10, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.line).
				Gap(10).AlignItems(mg.Center).Children(func() {
				mg.Column(c).Grow(1).Children(func() {
					mg.Text(c, locales.TasksDetails()).FontWeight(fwMedium)
					mg.Text(c, locales.TasksDeveloperModeOn()).FontSize(fsCaption).TextColor(p.ink2)
				})
				on := a.details[t.ID]
				if toggle(c.Key("details-"+t.ID), &on, locales.TasksShowTechnicalDetails()).Changed() {
					a.details[t.ID] = on
				}
			})
		}
	})
}

// phoneTrafficPanel is the optional local HTTP inspector beside the selected
// phone. It can be opened without a task, keeps updating while the person
// operates the phone manually, and can take over the window width while it
// is open.
func (a *app) phoneTrafficPanel(c *mg.Context, d gateway.DeviceView) {
	reader, ok := a.api.(testStudioTrafficReader)
	if !ok || d.Info.ID == "" {
		return
	}
	p := pal(c)
	a.traffic.init()
	id := d.Info.ID
	open := a.trafficPanelOpen[id]

	mg.Column(c.Key("traffic-"+id)).Margin(14, 0, 0, 0).Padding(sp3, 0, 0, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(p.line).Gap(sp2).Children(func() {
		mg.Row(c).AlignItems(mg.Center).Gap(sp2).Children(func() {
			mg.Text(c, "接口监控").FontWeight(fwMedium)
			mg.Spacer(c)
			label := "打开 HTTP 面板"
			if open {
				label = "关闭 HTTP 面板"
			}
			if button(c.Key("traffic-toggle-"+id), label, btnOpt{small: true}).Clicked() {
				a.trafficPanelOpen[id] = !open
				a.trafficFocus = !open
			}
		})
		if !open {
			mg.Text(c, "打开后显示手动操作产生的 HTTP/HTTPS 请求、响应和正文。").
				FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.25)
			mg.Row(c).AlignItems(mg.Center).Gap(8).Children(func() {
				if a.traffic.on[id] {
					mg.Text(c, "自动抓包已开启").FontSize(fsCaption).TextColor(p.green)
				} else {
					mg.Text(c, "尚未开启自动抓包").FontSize(fsCaption).TextColor(p.ink2)
					if button(c, "开启自动抓包", btnOpt{small: true, kind: btnPrimary, icon: icPlay}).Clicked() {
						a.setTraffic(d, true)
					}
				}
			})
			a.controlTreePanel(c, d, p)
			a.fieldMappingPanel(c, d, nil, p)
			return
		}
		c.After(testStudioLiveRefresh)
		if a.traffic.on[id] {
			a.ensureTrafficMonitor(id)
		}
		if !a.traffic.on[id] {
			mg.Row(c).AlignItems(mg.Center).Gap(8).Children(func() {
				mg.Text(c, "接口监听未开启，操作手机不会出现在此面板").FontSize(fsCaption).TextColor(p.amber)
				if button(c, "开启自动抓包", btnOpt{small: true, kind: btnPrimary, icon: icPlay}).Clicked() {
					a.setTraffic(d, true)
				}
			})
		}
		rawReader, rawCapable := a.api.(testStudioTrafficDisplayReader)
		raw := rawCapable && a.trafficRaw[id]
		filter := a.trafficFilter[id]
		mg.Column(c).Gap(6).Children(func() {
			mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
				mg.TextInput(c.Key("traffic-filter-"+id), &filter).
					Placeholder("筛选接口名称、URL、Host").FillWidth().Label("筛选接口名称或请求地址")
				if strings.TrimSpace(filter) != "" {
					if button(c.Key("traffic-filter-clear-"+id), "清除", btnOpt{small: true}).Clicked() {
						filter = ""
					}
				}
			})
			mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
				a.trafficFilter[id] = filter
				if rawCapable {
					label := "显示原始数据"
					if raw {
						label = "已显示原始数据"
					}
					if button(c.Key("traffic-raw-"+id), label, btnOpt{small: true}).Clicked() {
						a.trafficRaw[id] = !raw
					}
				}
				if _, exportable := a.api.(testStudioTrafficExporter); exportable {
					if button(c.Key("traffic-export-har-"+id), "导出 HAR", btnOpt{small: true, icon: icExport}).Clicked() {
						a.exportTrafficCapture(id, "har", !raw)
					}
					if button(c.Key("traffic-export-json-"+id), "导出 JSON", btnOpt{small: true, icon: icExport}).Clicked() {
						a.exportTrafficCapture(id, "json", !raw)
					}
				}
				if _, exportable := a.api.(testStudioStreamExporter); exportable {
					if button(c.Key("traffic-export-streams-"+id), "导出流 JSON", btnOpt{small: true, icon: icExport}).Clicked() {
						a.exportStreamCapture(id, !raw)
					}
				}
				if _, importable := a.api.(testStudioTrafficImporter); importable {
					if button(c.Key("traffic-import-json-"+id), "导入 JSON", btnOpt{small: true, icon: icExport}).Clicked() {
						a.importTrafficCapture()
					}
				}
			})
		})
		if tls, ok := a.api.(trafficTLSSetter); ok && a.traffic.on[id] {
			allow := tls.TrafficAllowInvalidTLS(id)
			label := "允许证书不匹配"
			if allow {
				label = "已允许证书不匹配"
			}
			if button(c.Key("traffic-tls-"+id), label, btnOpt{small: true}).Clicked() {
				a.setTrafficAllowInvalidTLS(d, !allow)
			}
			mg.Text(c, "上游证书校验失败时可临时启用，仅用于内部测试。").
				FontSize(fsCaption).TextColor(p.amber).LineHeight(1.2)
		}
		loadBodies := filterNeedsBody(filter)
		rows := reader.TestStudioTrafficSnapshot(id, time.Time{}, loadBodies)
		if raw {
			rows = rawReader.TestStudioTrafficSnapshotForDisplay(id, time.Time{}, loadBodies, false)
		}
		rows = filterTrafficRows(rows, filter)
		rows = a.enrichTrafficRows(id, rows, raw)
		var streams []gateway.TestStudioTrafficStream
		if streamReader, streamOK := a.api.(testStudioTrafficStreamReader); streamOK {
			streams = filterTrafficStreams(streamReader.TestStudioTrafficStreamsSnapshot(id), filter)
		}
		a.trafficStreamPanel(c, id, streams, p)
		mg.Row(c).AlignItems(mg.Center).Gap(6).Children(func() {
			mg.Text(c, fmt.Sprintf("实时 HTTP / HTTPS · %d 个请求", len(rows))).FontSize(fsCaption).TextColor(p.ink3)
			mg.Spacer(c)
			mode := a.trafficMode[id]
			seg := mg.Segmented(c.Key("traffic-mode-"+id), &mode, "全部请求", "按操作步骤")
			if seg.Changed() {
				a.trafficMode[id] = mode
			}
		})
		if len(rows) == 0 {
			if !a.traffic.on[id] {
				mg.Text(c, "请在设置中开启“读取网络流量”后开始监听。").FontSize(fsCaption).TextColor(p.ink2)
			} else if strings.TrimSpace(filter) != "" {
				mg.Text(c, fmt.Sprintf("没有匹配“%s”的请求，请检查接口路径或清除筛选。", filter)).FontSize(fsCaption).TextColor(p.ink2)
			} else {
				mg.Text(c, "等待你操作手机并产生 HTTP/HTTPS 请求，或没有匹配筛选条件的请求。").FontSize(fsCaption).TextColor(p.ink2)
			}
			mg.Text(c, "需要完成手机代理配置和 CA 证书信任，面板才会收到可解密请求。").
				FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.25)
			return
		}
		if a.trafficMode[id] == 1 {
			a.trafficRowsByStep(c, id, rows, p)
		} else {
			a.trafficRowsList(c, id, rows, p)
		}
		if raw {
			mg.Text(c, "当前为本机原始数据模式，仅供内部测试；MCP 返回仍保持脱敏。").
				FontSize(fsCaption).TextColor(p.amber).LineHeight(1.2)
		} else {
			mg.Text(c, "请求和响应正文默认脱敏；点击“显示原始数据”可在本机测试工作台查看原文。").
				FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.2)
		}
		a.fieldMappingPanel(c, d, rows, p)
	})
}

func (a *app) enrichTrafficRows(id string, rows []gateway.TestStudioTraffic, raw bool) []gateway.TestStudioTraffic {
	detailReader, ok := a.api.(testStudioTrafficDetailReader)
	if !ok {
		return rows
	}
	for i, row := range rows {
		if !a.trafficDetails[id+"/"+row.ID] {
			continue
		}
		if detail, found := detailReader.TestStudioTrafficDetailForDisplay(id, row.ID, true, !raw); found {
			rows[i] = detail
		}
	}
	return rows
}

func filterTrafficRows(rows []gateway.TestStudioTraffic, filter string) []gateway.TestStudioTraffic {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return rows
	}
	if strings.Contains(filter, "~") || strings.ContainsAny(filter, "!&|()") {
		if compiled, err := traffic.ParseFilter(filter); err == nil {
			out := make([]gateway.TestStudioTraffic, 0, len(rows))
			for _, row := range rows {
				if compiled(trafficRequestForFilter(row)) {
					out = append(out, row)
				}
			}
			return out
		}
	}
	out := make([]gateway.TestStudioTraffic, 0, len(rows))
	for _, row := range rows {
		text := strings.ToLower(strings.Join([]string{row.Method, row.URL, row.Host, row.StepText, row.Note, row.RequestBody, row.ResponseBody}, "\n"))
		if strings.Contains(text, filter) {
			out = append(out, row)
		}
	}
	return out
}

func filterNeedsBody(filter string) bool {
	filter = strings.TrimSpace(strings.ToLower(filter))
	if filter == "" {
		return false
	}
	if strings.Contains(filter, "~b") {
		return true
	}
	// Plain text search also covers JSON field names and values, so the
	// bounded bodies must be loaded before applying it.
	return !strings.Contains(filter, "~") && !strings.ContainsAny(filter, "!&|()")
}

func filterTrafficStreams(rows []gateway.TestStudioTrafficStream, filter string) []gateway.TestStudioTrafficStream {
	filter = strings.ToLower(strings.TrimSpace(filter))
	if filter == "" {
		return rows
	}
	if strings.Contains(filter, "~") || strings.ContainsAny(filter, "!&|()") {
		if compiled, err := traffic.ParseStreamFilter(filter); err == nil {
			out := make([]gateway.TestStudioTrafficStream, 0, len(rows))
			for _, row := range rows {
				if compiled(streamForFilter(row)) {
					out = append(out, row)
				}
			}
			return out
		}
	}
	out := make([]gateway.TestStudioTrafficStream, 0, len(rows))
	for _, row := range rows {
		text := strings.ToLower(strings.Join([]string{row.ID, row.Network, row.Client, row.Destination, row.Note}, "\n"))
		if strings.Contains(text, filter) {
			out = append(out, row)
		}
	}
	return out
}

func streamForFilter(row gateway.TestStudioTrafficStream) traffic.StreamFlow {
	flow := traffic.StreamFlow{
		ID: row.ID, Start: row.Start, End: row.End, Network: row.Network,
		Destination: row.Destination, Sent: row.Sent, Received: row.Received,
		Failed: row.Failed, Note: row.Note,
	}
	if addr := strings.TrimSpace(row.Client); addr != "" {
		if parsed, err := netip.ParseAddr(addr); err == nil {
			flow.Client = parsed
		}
	}
	return flow
}

func trafficRequestForFilter(row gateway.TestStudioTraffic) traffic.Request {
	request := traffic.Request{
		Method: row.Method, Protocol: row.Protocol, URL: row.URL, Host: row.Host, Status: row.Status,
		Failed: row.Failed, Note: row.Note, RequestType: row.RequestType, ResponseType: row.ResponseType, TLS: row.TLS,
		WebSocket:       row.WebSocket,
		Headers:         trafficHeadersForFilter(row.RequestHeaders),
		ResponseHeaders: trafficHeadersForFilter(row.ResponseHeaders),
	}
	return traffic.WithFilterBodies(request, []byte(row.RequestBody), []byte(row.ResponseBody))
}

func trafficHeadersForFilter(lines []string) []traffic.Header {
	out := make([]traffic.Header, 0, len(lines))
	for _, line := range lines {
		name, value, ok := strings.Cut(line, ":")
		if ok {
			out = append(out, traffic.Header{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value)})
		}
	}
	return out
}

func (a *app) trafficStreamPanel(c *mg.Context, id string, rows []gateway.TestStudioTrafficStream, p *palette) {
	if len(rows) == 0 {
		return
	}
	m := mg.Column(c.Key("traffic-streams-" + id)).Gap(6).Children(func() {
		mg.Row(c).AlignItems(mg.Center).Children(func() {
			mg.Text(c, fmt.Sprintf("实时 TCP / UDP · %d 个会话", len(rows))).FontSize(fsCaption).TextColor(p.ink3)
			mg.Spacer(c)
			mg.Text(c, "透明代理流量").FontSize(fsCaption).TextColor(p.ink3)
		})
		mg.Scroll(c.Key("traffic-stream-list-" + id)).MaxHeight(360).Gap(6).Children(func() {
			start := maxInt(0, len(rows)-30)
			for i := len(rows) - 1; i >= start; i-- {
				a.trafficStreamRow(c, id, rows[i], p)
			}
		})
	})
	m.Margin(4, 0, 0, 0)
}

func (a *app) trafficStreamRow(c *mg.Context, id string, row gateway.TestStudioTrafficStream, p *palette) {
	key := id + "/stream/" + row.ID
	open := a.trafficDetails[key]
	card := mg.Column(c.Key("traffic-stream-row-"+key)).Padding(10).Radius(rControl).Border(1, p.line).Background(p.card)
	if open {
		card.Background(p.bg3)
	}
	card.Children(func() {
		toggle := mg.ButtonBase(c.Key("traffic-stream-open-" + key)).Grow(1).MinWidth(0).Padding(0).AlignItems(mg.Stretch).
			Justify(mg.Start).Label("查看流会话 " + row.ID)
		if toggle.Clicked() {
			a.trafficDetails[key] = !open
		}
		toggle.Children(func() {
			mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
				mg.Text(c, strings.ToUpper(firstNonEmptyText(row.Network, "stream"))).Font("monospace").FontSize(11.5).FontWeight(fwSemibold)
				status := "进行中"
				if !row.End.IsZero() {
					status = "已结束"
				}
				if row.Failed {
					status = "失败"
				}
				mg.Text(c, status).FontSize(11.5).TextColor(trafficStatusColor(p, 200, row.Failed))
				mg.Text(c, fmt.Sprintf("↑ %d B · ↓ %d B", row.Sent, row.Received)).Font("monospace").FontSize(10.5).TextColor(p.ink3)
				mg.Spacer(c)
				label := "展开分片"
				if open {
					label = "收起分片"
				}
				mg.Text(c, label).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.green)
			})
			mg.Text(c, firstNonEmptyText(row.Destination, row.Client)).Font("monospace").FontSize(11.5).TextColor(p.ink2).Selectable().LineHeight(1.2)
			if row.Note != "" {
				mg.Text(c, row.Note).FontSize(fsCaption).TextColor(p.amber).Selectable()
			}
		})
		if iconButton(c, icCopy, "复制流会话 "+row.ID, "复制流会话", false).Clicked() {
			c.WriteClipboard(trafficStreamCopyText(row))
			c.Toast("已复制流会话")
		}
		if open {
			trafficStreamDetail(c, row, p)
		}
	})
}

func trafficStreamDetail(c *mg.Context, row gateway.TestStudioTrafficStream, p *palette) {
	mg.Column(c).Margin(6, 0, 0, 0).Padding(8, 0, 0, 0).BorderWidth(1, 0, 0, 0).
		BorderColor(p.line).Gap(4).Children(func() {
		mg.Row(c).AlignItems(mg.Center).Children(func() {
			mg.Text(c, "流会话详情").FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2).Grow(1)
			if button(c, "复制流会话", btnOpt{small: true, icon: icCopy}).Clicked() {
				c.WriteClipboard(trafficStreamCopyText(row))
				c.Toast("已复制流会话")
			}
		})
		mg.Text(c, fmt.Sprintf("客户端: %s\n目标: %s\n发送: %d B · 接收: %d B", row.Client, row.Destination, row.Sent, row.Received)).
			Font("monospace").FontSize(10.5).TextColor(p.ink3).Selectable().LineHeight(1.25)
		mg.Scroll(c).MaxHeight(240).Padding(6).Radius(rSmall).Background(p.bg2).Border(1, p.line).Children(func() {
			for _, chunk := range row.Chunks {
				direction := "←"
				if chunk.FromClient {
					direction = "→"
				}
				label := direction
				if chunk.Binary {
					label += " binary"
				} else {
					label += " text"
				}
				if chunk.Cut {
					label += " · 已截断"
				}
				mg.Text(c, label).Font("monospace").FontSize(10).TextColor(p.ink3)
				mg.Text(c, clipTrafficText(chunk.Payload, 4096)).Font("monospace").FontSize(10.5).TextColor(p.ink2).Selectable().LineHeight(1.25).Margin(0, 0, 5, 0)
			}
			if len(row.Chunks) == 0 {
				mg.Text(c, "该会话尚无可展示分片。").FontSize(fsCaption).TextColor(p.ink3)
			}
		})
	})
}

func trafficStreamCopyText(row gateway.TestStudioTrafficStream) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n客户端: %s\n目标: %s\n发送: %d B\n接收: %d B\n", strings.ToUpper(row.Network), row.ID, row.Client, row.Destination, row.Sent, row.Received)
	if row.Note != "" {
		b.WriteString("备注: " + row.Note + "\n")
	}
	for _, chunk := range row.Chunks {
		direction := "←"
		if chunk.FromClient {
			direction = "→"
		}
		fmt.Fprintf(&b, "\n%s\n%s\n", direction, chunk.Payload)
	}
	return b.String()
}

func (a *app) trafficRowsList(c *mg.Context, id string, rows []gateway.TestStudioTraffic, p *palette) {
	start := maxInt(0, len(rows)-30)
	mg.Scroll(c.Key("traffic-list-" + id)).MaxHeight(520).Gap(6).Children(func() {
		for i := len(rows) - 1; i >= start; i-- {
			a.trafficRequestRow(c, id, rows[i], p)
		}
	})
}

func (a *app) trafficRowsByStep(c *mg.Context, id string, rows []gateway.TestStudioTraffic, p *palette) {
	groups := map[int][]gateway.TestStudioTraffic{}
	var order []int
	for i := len(rows) - 1; i >= 0; i-- {
		step := rows[i].StepIndex
		if _, ok := groups[step]; !ok {
			order = append(order, step)
		}
		groups[step] = append(groups[step], rows[i])
	}
	mg.Scroll(c.Key("traffic-step-list-" + id)).MaxHeight(520).Gap(8).Children(func() {
		for _, step := range order {
			label := "未关联操作"
			if step > 0 {
				label = fmt.Sprintf("步骤 %d", step)
				if groups[step][0].StepText != "" {
					label += " · " + groups[step][0].StepText
				}
			}
			mg.Text(c, label).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2)
			for _, row := range groups[step] {
				a.trafficRequestRow(c, id, row, p)
			}
		}
	})
}

func (a *app) trafficRequestRow(c *mg.Context, id string, row gateway.TestStudioTraffic, p *palette) {
	key := id + "/" + row.ID
	open := a.trafficDetails[key]
	card := mg.Column(c.Key("traffic-row-"+key)).Padding(10).Radius(rControl).Border(1, p.line).Background(p.card)
	if open {
		card.Background(p.bg3)
	}
	card.Children(func() {
		toggle := mg.ButtonBase(c.Key("traffic-open-" + key)).Grow(1).MinWidth(0).Padding(0).AlignItems(mg.Stretch).
			Justify(mg.Start).Label("查看网络请求 " + row.ID)
		if toggle.Hovered() {
			toggle.Background(p.bg3)
		}
		if toggle.Clicked() {
			a.trafficDetails[key] = !open
		}
		toggle.Children(func() {
			mg.Row(c).Gap(6).AlignItems(mg.Center).Children(func() {
				method := firstNonEmptyText(row.Method, "网络")
				if row.WebSocket {
					method = "WS"
				}
				mg.Text(c, method).Font("monospace").FontSize(11.5).FontWeight(fwSemibold)
				status := "…"
				if row.Status > 0 {
					status = fmt.Sprintf("%d", row.Status)
				}
				mg.Text(c, status).Font("monospace").FontSize(11.5).TextColor(trafficStatusColor(p, row.Status, row.Failed))
				mg.Text(c, "#"+row.ID).Font("monospace").FontSize(11.5).TextColor(p.ink3)
				mg.Spacer(c)
				action := "展开正文"
				if open {
					action = "收起正文"
				}
				mg.Text(c, action).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.green)
			})
			mg.Text(c, firstNonEmptyText(row.URL, row.Host)).Font("monospace").FontSize(11.5).
				TextColor(p.ink2).Selectable().LineHeight(1.2).Tooltip(row.URL)
			if row.StepIndex > 0 {
				step := fmt.Sprintf("步骤 %d", row.StepIndex)
				if row.StepText != "" {
					step += " · " + row.StepText
				}
				mg.Text(c, step).FontSize(fsCaption).TextColor(p.ink3).LineHeight(1.2)
			}
			if row.Note != "" {
				mg.Text(c, row.Note).FontSize(fsCaption).TextColor(p.amber).LineHeight(1.2).Selectable()
			}
		})
		if iconButton(c, icCopy, "复制完整请求 "+row.ID, "复制完整请求", false).Clicked() {
			c.WriteClipboard(trafficCopyText(row))
			c.Toast("已复制接口请求")
		}
		if button(c, "绑定字段", btnOpt{small: true, icon: icLayer}).Clicked() {
			a.selectMappingRequest(id, row)
			c.Toast("已选择接口请求，请在下方选择 UI 控件和 JSONPath")
		}
		if open {
			taskTrafficDetail(c, row, p)
		}
	})
}

func taskTrafficDetail(c *mg.Context, row gateway.TestStudioTraffic, p *palette) {
	mg.Column(c).Margin(6, 0, 0, 0).Padding(8, 0, 0, 0).BorderWidth(1, 0, 0, 0).
		BorderColor(p.line).Gap(4).Children(func() {
		mg.Row(c).AlignItems(mg.Center).Children(func() {
			mg.Text(c, "完整地址").FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2).Grow(1)
			if button(c, "复制完整请求", btnOpt{small: true, icon: icCopy}).Clicked() {
				c.WriteClipboard(trafficCopyText(row))
				c.Toast("已复制接口请求")
			}
		})
		mg.Text(c, firstNonEmptyText(row.URL, row.Host)).Font("monospace").FontSize(10.5).TextColor(p.ink3).Selectable().LineHeight(1.2)
		if row.Protocol != "" {
			mg.Text(c, "协议："+row.Protocol).FontSize(fsCaption).TextColor(p.ink3)
		}
		trafficHeaderBlock(c, "请求头", row.RequestHeaders, p)
		trafficHeaderBlock(c, "响应头", row.ResponseHeaders, p)
		trafficHeaderBlock(c, "请求 Trailer", row.RequestTrailers, p)
		trafficHeaderBlock(c, "响应 Trailer", row.ResponseTrailers, p)
		if row.RequestBody != "" {
			trafficBodyBlock(c, "请求数据", row.RequestBody, row.RequestType, row.RequestCut, p)
		}
		if row.ResponseBody != "" {
			trafficBodyBlock(c, "响应数据", row.ResponseBody, row.ResponseType, row.ResponseCut, p)
		}
		if row.WebSocket {
			trafficWebSocketBlock(c, row, p)
		}
		if row.RequestBody == "" && row.ResponseBody == "" && len(row.RequestHeaders) == 0 && len(row.ResponseHeaders) == 0 && len(row.Frames) == 0 {
			mg.Text(c, "该请求没有可展示的正文或请求头。").FontSize(fsCaption).TextColor(p.ink3)
		}
	})
}

func trafficWebSocketBlock(c *mg.Context, row gateway.TestStudioTraffic, p *palette) {
	mg.Text(c, fmt.Sprintf("WebSocket 消息 · %d 条 · 原始帧 %d 条", len(row.Messages), len(row.Frames))).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2)
	mg.Scroll(c).MaxHeight(260).Padding(6).Radius(rSmall).Background(p.bg2).Border(1, p.line).Children(func() {
		for _, message := range row.Messages {
			direction := "←"
			if message.FromClient {
				direction = "→"
			}
			label := direction + " " + websocketOpcodeName(message.Opcode)
			if message.FrameCount > 1 {
				label += fmt.Sprintf(" · %d 帧", message.FrameCount)
			}
			if message.Compressed {
				label += " · deflate"
			}
			if message.Cut {
				label += " · 已截断"
			}
			mg.Text(c, label).Font("monospace").FontSize(10.5).TextColor(p.ink3)
			mg.Text(c, clipTrafficText(message.Payload, 4096)).Font("monospace").FontSize(10.5).
				TextColor(p.ink2).Selectable().LineHeight(1.25).Margin(0, 0, 5, 0)
		}
		if len(row.Messages) == 0 {
			mg.Text(c, "尚未形成完整消息；可查看下面的原始帧。").FontSize(fsCaption).TextColor(p.ink3)
		}
		for _, frame := range row.Frames {
			direction := "←"
			if frame.FromClient {
				direction = "→"
			}
			label := direction + " " + websocketOpcodeName(frame.Opcode) + " · 原始帧"
			if frame.Cut {
				label += " · 已截断"
			}
			mg.Text(c, label).Font("monospace").FontSize(10).TextColor(p.ink3)
		}
	})
}

func websocketOpcodeName(opcode byte) string {
	switch opcode {
	case 0:
		return "continuation"
	case 1:
		return "text"
	case 2:
		return "binary"
	case 8:
		return "close"
	case 9:
		return "ping"
	case 10:
		return "pong"
	default:
		return fmt.Sprintf("opcode %d", opcode)
	}
}

func trafficCopyText(row gateway.TestStudioTraffic) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n状态: %d\n解密: %t\n", firstNonEmptyText(row.Method, "网络"), firstNonEmptyText(row.URL, row.Host), row.Status, row.Decrypted)
	if row.Protocol != "" {
		b.WriteString("协议: " + row.Protocol + "\n")
	}
	if row.Note != "" {
		b.WriteString("备注: " + row.Note + "\n")
	}
	if len(row.RequestHeaders) > 0 {
		b.WriteString("\n请求头:\n" + strings.Join(row.RequestHeaders, "\n") + "\n")
	}
	if len(row.ResponseHeaders) > 0 {
		b.WriteString("\n响应头:\n" + strings.Join(row.ResponseHeaders, "\n") + "\n")
	}
	if len(row.RequestTrailers) > 0 {
		b.WriteString("\n请求 Trailer:\n" + strings.Join(row.RequestTrailers, "\n") + "\n")
	}
	if len(row.ResponseTrailers) > 0 {
		b.WriteString("\n响应 Trailer:\n" + strings.Join(row.ResponseTrailers, "\n") + "\n")
	}
	if row.RequestBody != "" {
		b.WriteString("\n请求正文:\n" + row.RequestBody + "\n")
	}
	if row.ResponseBody != "" {
		b.WriteString("\n响应正文:\n" + row.ResponseBody + "\n")
	}
	if row.WebSocket {
		b.WriteString("\nWebSocket 消息:\n")
		for _, message := range row.Messages {
			direction := "←"
			if message.FromClient {
				direction = "→"
			}
			fmt.Fprintf(&b, "%s %s\n%s\n", direction, websocketOpcodeName(message.Opcode), message.Payload)
		}
		b.WriteString("原始帧数量: " + fmt.Sprint(len(row.Frames)) + "\n")
	}
	return b.String()
}

func trafficHeaderBlock(c *mg.Context, title string, headers []string, p *palette) {
	if len(headers) == 0 {
		return
	}
	mg.Text(c, title).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2)
	mg.Text(c, strings.Join(headers, "\n")).Font("monospace").FontSize(10.5).TextColor(p.ink3).Selectable().LineHeight(1.2)
}

func trafficBodyBlock(c *mg.Context, title, body, contentType string, cut bool, p *palette) {
	label := title
	if contentType != "" {
		label += " · " + contentType
	}
	if cut {
		label += " · 已截断"
	}
	mg.Text(c, label).FontSize(fsCaption).FontWeight(fwMedium).TextColor(p.ink2)
	mg.Scroll(c).MaxHeight(150).Padding(6).Radius(rSmall).Background(p.bg2).Border(1, p.line).Children(func() {
		mg.Text(c, clipTrafficText(body, 4096)).Font("monospace").FontSize(10.5).TextColor(p.ink2).Selectable().LineHeight(1.25)
	})
}

func clipTrafficText(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

func trafficStatusColor(p *palette, status int, failed bool) mg.Color {
	if failed || status >= 500 {
		return p.red
	}
	if status >= 400 {
		return p.amber
	}
	if status >= 200 && status < 400 {
		return p.green
	}
	return p.ink3
}

// stepList lists a task's last steps with their marks. A step with a
// screenshot opens it under the step on a click.
func (a *app) stepList(c *mg.Context, t gateway.TaskView, last int) {
	p := pal(c)
	from := max(0, len(t.Steps)-last)
	mg.Column(c).Gap(sp2).Margin(14, 0, 0, 0).Padding(sp3, 0, 0, 0).BorderWidth(1, 0, 0, 0).BorderColor(p.line).Role(mg.RoleList).Children(func() {
		if from > 0 {
			mg.Text(c, locales.TasksEarlierSteps(from)).FontSize(fsCaption).TextColor(p.ink3).Padding(0, 0, 0, 28)
		}
		for i := from; i < len(t.Steps); i++ {
			s := t.Steps[i]
			text, sub, kind := stepDisplay(t, i)
			key := fmt.Sprintf("%s/%d", t.ID, s.Index)
			shot := a.hasShot(s)
			open := shot && a.previews[key]
			mg.Column(c.Key(i)).Gap(8).Role(mg.RoleListItem).Transition(rowIn()).Children(func() {
				var row mg.Element
				if shot {
					row = mg.ButtonBase(c).Radius(rSmall).Gap(10).AlignItems(mg.Start).Justify(mg.Start).
						Label(locales.TasksStepWithShot(text)).Expanded(open)
					if row.Hovered() || open {
						row.Background(p.bg3)
					}
					if row.Clicked() {
						a.previews[key] = !open
					}
				} else {
					row = mg.Row(c).Gap(10).AlignItems(mg.Start)
				}
				row.Children(func() {
					mg.Box(c).Size(18, 19).Shrink(0).Center().Children(func() {
						switch kind {
						case stepWait:
							dot(c, p.amberDot, false)
						case stepNow:
							dot(c, p.green, true)
						case stepYou:
							mg.Icon(c, icPerson).FontSize(iconBody).TextColor(p.ink2)
						default:
							mg.Icon(c, icCheck).FontSize(iconBody).TextColor(p.ink3)
						}
					})
					mg.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
						// The passages of Superman's reply the person's message
						// quoted, above it.
						for _, q := range s.Quotes {
							quoteText(c, q, fsCaption, 3).Margin(0, 0, 2, 0)
						}
						tx := mg.Text(c, text).FontSize(fsSmall).LineHeight(1.45)
						switch kind {
						case stepWait:
							tx.TextColor(p.amber).FontWeight(fwSemibold)
						case stepNow:
							tx.FontWeight(fwSemibold)
						case stepYou:
							if i == len(t.Steps)-1 && running(t.State) {
								tx.FontWeight(fwSemibold)
							}
						}
						if sub != "" {
							mg.Text(c, sub).FontSize(fsCaption).TextColor(p.ink2)
						}
					})
					if shot {
						// Hidden until the row is pointed at or focused: most
						// steps have one, and a camera on each is noise.
						cam := mg.Icon(c, icCamera).FontSize(iconSmall).TextColor(p.ink3).Margin(3, 2, 0, 0).Shrink(0)
						if !row.Hovered() && !row.Focused() && !open {
							cam.Opacity(0)
						}
					}
				})
				if open {
					a.shotView(c, t, s, 300).Margin(0, 0, 4, 28)
				}
			})
		}
	})
}

// techList shows the tool calls behind the steps, in Developer mode.
func techList(c *mg.Context, t gateway.TaskView) {
	p := pal(c)
	mg.Column(c).Gap(8).Margin(12, 0, 0, 0).Children(func() {
		n := 0
		for i, s := range t.Steps {
			if s.Tool == "" {
				continue
			}
			n++
			call := s.Tool
			if s.Args != "" && s.Args != "{}" {
				call += " " + s.Args
			}
			result := s.Status
			if result == "" {
				result = "running"
			}
			if s.Elapsed > 0 {
				result += fmt.Sprintf(" · %.1f"+nbsp+"s", s.Elapsed.Seconds())
			}
			if !s.Target.Empty() {
				result += fmt.Sprintf(" · target %d,%d %dx%d", s.Target.X, s.Target.Y, s.Target.W, s.Target.H)
			}
			mg.Column(c.Key(i)).Padding(0, 0, 8, 0).BorderWidth(0, 0, 1, 0).BorderColor(p.line).Children(func() {
				mg.Text(c, call).Font("monospace").FontSize(11.5).Selectable()
				mg.Text(c, result).Font("monospace").FontSize(11.5).TextColor(p.ink2).Selectable()
			})
		}
		if n == 0 {
			mg.Text(c, locales.TasksNoToolCalls()).FontSize(fsSmall).TextColor(p.ink2)
		}
	})
}

// taskRow is a collapsed task, the prototype's .trow.
func (a *app) taskRow(c *mg.Context, t gateway.TaskView, d gateway.DeviceView) {
	p := pal(c)
	row := mg.ButtonBase(c).MinHeight(40).Padding(sp2, sp3).Radius(rControl).Border(1, p.line).Background(p.card).Gap(10).AlignItems(mg.Center).Justify(mg.Start).
		Label(locales.PhoneShow(d.Info.Name))
	row = raised(c, row)
	if row.Hovered() {
		row.Background(p.bg3)
	}
	if row.Clicked() {
		a.selectPhone(d.Info.ID)
	}
	row.Children(func() {
		statusDot(c, d)
		mg.RichText(c,
			mg.Span{Text: d.Info.Name, Weight: fwSemibold, Size: fsSmall},
			mg.Span{Text: " · " + t.Title, Size: fsSmall},
		).Grow(1).MinWidth(0).SingleLine()
		mg.Text(c, a.stepWord(t, d)).FontSize(fsCaption).TextColor(p.ink3).Shrink(0)
	})
}
