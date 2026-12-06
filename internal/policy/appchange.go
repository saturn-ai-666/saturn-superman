package policy

import (
	"fmt"
	"strings"

	"github.com/saturn-ai-666/saturn-superman/internal/screen"
)

// Operations on whole apps (phone_app). The app acted on is Input.Launch:
// for an install, the app the package holds. docs/notes/apps.md explains
// the answers.
const (
	OpInstall   Op = "install"
	OpUninstall Op = "uninstall"
	OpStop      Op = "stop"
)

// Built-in rules about whole apps.
const (
	// RuleInstall asks before an install or update from the computer,
	// unless the person always allows the agent to install builds of the
	// app by the same signer on the phone (Engine.Standing).
	RuleInstall = "Installing from the computer"
	// RuleUninstall asks before every uninstall.
	RuleUninstall = "Uninstalling apps"
	// RuleSupermanApps refuses to touch Superman on the phone and the iPhone's
	// helper (an XCTest runner, see IsSupermanApp), which give Superman its access
	// to the phone.
	RuleSupermanApps = "Superman's own apps"
	// RuleSystemApps refuses to touch apps the phone ships with.
	RuleSystemApps = "System apps"
	// RuleFinance and RulePasswords name the bundled rules that block
	// finance apps and password managers; installs, uninstalls and stops
	// are refused for them even when the rules file no longer blocks them.
	RuleFinance   = "Finance apps"
	RulePasswords = "Password managers"
)

// AppChange reports whether the op installs, uninstalls or stops an app.
func (op Op) AppChange() bool {
	return op == OpInstall || op == OpUninstall || op == OpStop
}

// supermanScreens are the packages of Superman's Android app (android/companion,
// docs/notes/android-app.md), the released app and the development build.
// Besides serving Superman on a computer it runs tasks on the phone itself,
// and its screens and controls hold the person's approvals, Stop and rules.
// They are blocked outright (Blocked, Evaluate) for every agent, on the
// phone or from a computer, and no task can lift that, so an agent can
// never press them.
// The Android companion keeps the legacy package ids so existing installations
// and signed updates remain usable after the desktop product was renamed.
var supermanScreens = []string{"app.superman.companion", "app.superman.companion.dev"}

// IPhoneApp begins the bundle ids of Superman's iPhone app (ios/), whose
// screen holds the person's approvals and Stop as the Android app's do and
// is blocked the same way (IsSupermanScreen). Its extensions' ids begin with it
// too, and so do the ids SideStore and AltStore give it (<id>.<their team>).
const IPhoneApp = "cc.diygod.superman"

// iPhoneTeamApp reports whether a bundle id, in lower case, has the shape
// desktop Superman gives the apps it builds with the person's own team, since
// a team cannot sign another team's ids: "superman.", the team id (ten letters
// and digits), then the end or a dot and more. helperBundleID in
// internal/driver/ios names Superman Helper so, and the iPhone app is to
// follow it once desktop Superman builds it. Other ids that merely begin with
// "superman.", Android packages among them, are not Superman's.
func iPhoneTeamApp(id string) bool {
	rest, ok := strings.CutPrefix(id, "superman.")
	if !ok || len(rest) < 10 || len(rest) > 10 && rest[10] != '.' {
		return false
	}
	for _, c := range rest[:10] {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// IsSupermanScreen reports whether the app is Superman's own, whose screens no
// agent may open or act on: Superman's Android app, or Superman's iPhone app under
// the ids it gets (IPhoneApp and the ids under it, iPhoneTeamApp). XCTest
// runners are not, whatever their ids: Superman Helper built with the person's
// team is superman.<team id>.WebDriverAgentRunner.xctrunner, the shape
// iPhoneTeamApp matches, but its screen holds no approvals or Stop, so agents
// may act while it is in front; IsSupermanApp still counts it.
func IsSupermanScreen(app screen.App) bool {
	id := clonePackage(app.ID)
	for _, p := range supermanScreens {
		if strings.EqualFold(id, p) {
			return true
		}
	}
	id = strings.ToLower(id)
	if strings.HasSuffix(id, ".xctrunner") {
		return false
	}
	return id == IPhoneApp || strings.HasPrefix(id, IPhoneApp+".") || iPhoneTeamApp(id)
}

// IsSupermanApp reports whether the app is part of Superman on the phone: Superman's
// Android or iPhone app (IsSupermanScreen), or the iPhone's helper. The helper
// is WebDriverAgent's XCTest runner, and every runner counts, whatever its
// bundle id: Superman Helper keeps the id it was first installed with, which may
// be anything ending in .xctrunner (iPhone Use's
// cc.diygod.iphoneuse.wda.xctrunner, a --bundle-id of `superman helper install`,
// Xcode's <prefix>.WebDriverAgentRunner.xctrunner), and a phone only runs
// XCTest runners for development. The cost is that agents cannot uninstall or
// stop a developer's own UI test runner, which the person still can.
func IsSupermanApp(app screen.App) bool {
	id := strings.ToLower(clonePackage(app.ID))
	return strings.HasSuffix(id, ".xctrunner") || IsSupermanScreen(app)
}

// appChangeLocked decides an install, uninstall or stop. Unlike the screen
// steps, the agent cannot be watched doing them: the apps that hold money,
// passwords or Superman itself are refused outright, a task's unblock lifts
// nothing, read-only refuses installs, uninstalls and stops of anything but
// a development build (Input.DevBuild), and an install or uninstall always
// asks.
func (e *Engine) appChangeLocked(in Input) Verdict {
	app := in.Launch
	cats := e.apps.Categories(app)
	verb := map[Op]string{OpInstall: "install over", OpUninstall: "uninstall", OpStop: "stop"}[in.Op]
	deny := func(rule, why string) Verdict {
		return Verdict{Decision: Deny, Rule: rule, Reason: fmt.Sprintf("Agents cannot %s %s: %s", verb, appName(app), why)}
	}
	switch {
	case IsSupermanApp(app):
		return deny(RuleSupermanApps, "it gives Superman its access to the phone.")
	case contains(cats, CatSystem):
		return deny(RuleSystemApps, "it is part of the phone's system.")
	case contains(cats, CatPasswords):
		return deny(RulePasswords, "it is a password manager.")
	case contains(cats, CatFinance):
		return deny(RuleFinance, "it is a finance app.")
	case contains(cats, CatBlocked):
		return deny(RuleBlocked, "you blocked it for agents.")
	case scoped(in) && !appIn(app, in.ScopeApps):
		return Verdict{Decision: Deny, Rule: RuleAgentScope, Scope: true,
			Reason: fmt.Sprintf("%s is outside this agent's scope.", appName(app))}
	case len(in.TaskApps) > 0 && !appIn(app, in.TaskApps):
		return Verdict{Decision: Deny, Rule: RuleTaskApps, Scope: true,
			Reason: fmt.Sprintf("%s is not in this task's app list (%s).", appName(app), strings.Join(in.TaskApps, ", "))}
	}
	var asks []string
	switch in.Op {
	case OpInstall:
		asks = append(asks, RuleInstall)
	case OpUninstall:
		asks = append(asks, RuleUninstall)
	}
	// The person's own rules about the app apply as to any action: a deny
	// refuses, an ask asks too.
	for _, r := range e.rulesLocked() {
		if !r.matches(app, cats, nil, in) {
			continue
		}
		switch r.Decision {
		case Deny:
			return Verdict{Decision: Deny, Rule: r.Name, Reason: fmt.Sprintf("%s is blocked by the rule %q.", appName(app), r.Name)}
		case Ask:
			if !contains(asks, r.Name) {
				asks = append(asks, r.Name)
			}
		}
	}
	if global := e.readOnlyLocked(in.Device); in.ReadOnly || global {
		why, fix := readOnlyWhy(in, global)
		switch {
		case in.Op == OpStop && !in.DevBuild:
			return Verdict{Decision: Deny, Rule: RuleReadOnly,
				Reason: fmt.Sprintf("%s: agents can stop only development builds of apps, and %s is not one. %s", why, appName(app), fix)}
		case in.Op != OpStop:
			return Verdict{Decision: Deny, Rule: RuleReadOnly,
				Reason: why + ": agents cannot install or uninstall apps. " + fix}
		case len(asks) > 0 && !onlyEvery(asks):
			// A development build's stop runs as a step on the screen
			// would: what the person's own rules ask about is refused,
			// and "Every action" keeps asking.
			return Verdict{Decision: Deny, Rule: RuleReadOnly,
				Reason: fmt.Sprintf("%s, and this would need approval (%s). %s", why, asks[0], fix)}
		}
	}
	if len(asks) == 0 {
		return Verdict{Decision: Allow}
	}
	v := Verdict{Decision: Ask, Rule: asks[0], Asks: asks}
	switch v.Rule {
	case RuleInstall:
		v.Reason = "Installing or updating an app from the computer needs the person's approval."
	case RuleUninstall:
		v.Reason = "Uninstalling an app deletes its data on the phone and always needs the person's approval."
	default:
		v.Reason = reason(v, app)
	}
	// Always allow answers lift the person's own asks, never the two above:
	// the gateway keeps an install's Always allow per agent, phone and
	// signer (standing.go), and an uninstall asks every time.
	return e.liftLocked(v, app)
}
