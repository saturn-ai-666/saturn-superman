package policy

import (
	"testing"

	"github.com/saturn-ai-666/saturn-superman/internal/screen"
)

// The screens of Superman's Android app hold the person's approvals, Stop and
// rules: they are blocked, no task can lift that, and the agent can neither
// open them nor act on them, nor stop or uninstall the app. Pressing home
// still works, so the agent can leave. Other apps are not blocked by it.
func TestSupermanScreenBlocked(t *testing.T) {
	e := Default()
	for _, pkg := range []string{"app.superman.companion", "app.superman.companion.dev"} {
		superman := screen.App{ID: pkg, Name: "Superman"}
		if rule, blocked := e.Blocked(superman); !blocked || rule != RuleSupermanApps {
			t.Fatalf("Blocked(%s) = %q, %v", pkg, rule, blocked)
		}
		if rule, blocked := e.Blocked(screen.App{ID: pkg + "@10"}); !blocked || rule != RuleSupermanApps {
			t.Fatalf("Blocked(%s in a work profile) = %q, %v", pkg, rule, blocked)
		}

		for _, in := range []Input{
			{Op: OpLaunch, Launch: superman},
			{Op: OpLaunch, Launch: superman, AllowBlocked: true},
			{Op: OpTap, App: superman, Target: &screen.Element{Role: screen.RoleButton, Label: "Allow once"}},
			{Op: OpTap, App: superman, AllowBlocked: true},
			{Op: OpKey, Key: "back", App: superman},
			{Op: OpStop, Launch: superman},
			{Op: OpUninstall, Launch: superman},
		} {
			if v := e.Evaluate(in); v.Decision != Deny || v.Rule != RuleSupermanApps {
				t.Errorf("%s %s: %+v", pkg, in.Op, v)
			}
		}
		if v := e.Evaluate(Input{Op: OpKey, Key: "home", App: superman}); v.Decision == Deny {
			t.Errorf("home on %s: %+v", pkg, v)
		}
	}
	for _, other := range []string{"app.superman.companionx", "app.superman.standalone", "com.android.settings"} {
		if _, blocked := e.Blocked(screen.App{ID: other}); blocked {
			t.Errorf("%s is blocked", other)
		}
	}
}

// Superman's iPhone app is blocked the same way, under each id it gets: its
// own builds, desktop Superman's builds with the person's team, and SideStore's.
// Other apps whose ids merely start alike are not, nor are ids under
// "superman." without a team id after it.
func TestIPhoneAppBlocked(t *testing.T) {
	e := Default()
	for _, id := range []string{"cc.diygod.superman", "cc.diygod.superman.standalone", "cc.diygod.superman.standalone.tunnel",
		"cc.diygod.superman.ABCDE12345", "superman.abcde12345", "superman.abcde12345.activity", "SUPERMAN.ABCDE12345.Tunnel",
		"CC.DIYGOD.SUPERMAN.APP"} {
		app := screen.App{ID: id, Name: "Superman"}
		if !IsSupermanScreen(app) || !IsSupermanApp(app) {
			t.Errorf("%s: IsSupermanScreen %v, IsSupermanApp %v", id, IsSupermanScreen(app), IsSupermanApp(app))
		}
		if rule, blocked := e.Blocked(app); !blocked || rule != RuleSupermanApps {
			t.Errorf("Blocked(%s) = %q, %v", id, rule, blocked)
		}
		for _, in := range []Input{
			{Op: OpLaunch, Launch: app, AllowBlocked: true},
			{Op: OpTap, App: app, AllowBlocked: true},
			{Op: OpUninstall, Launch: app},
		} {
			if v := e.Evaluate(in); v.Decision != Deny || v.Rule != RuleSupermanApps {
				t.Errorf("%s %s: %+v", id, in.Op, v)
			}
		}
	}
	for _, id := range []string{"cc.diygod.supermanclone", "com.example.superman", "superman.notes", "superman.app.reader",
		"superman.abcde1234", "superman.abcde123456", "superman.abcde-1234.app"} {
		if _, blocked := e.Blocked(screen.App{ID: id}); blocked {
			t.Errorf("%s is blocked", id)
		}
	}
}

// XCTest runners are Superman's apps, which agents cannot uninstall or stop,
// but their screens are not blocked, even under ids that would otherwise
// read as Superman's iPhone app: Superman Helper built with the person's team is
// superman.<team id>.WebDriverAgentRunner.xctrunner.
func TestXCTestRunnerNotBlocked(t *testing.T) {
	e := Default()
	for _, id := range []string{"superman.abcde12345.WebDriverAgentRunner.xctrunner", "cc.diygod.superman.helper.xctrunner",
		"com.example.WebDriverAgentRunner.xctrunner"} {
		app := screen.App{ID: id, Name: "Superman Helper"}
		if IsSupermanScreen(app) {
			t.Errorf("IsSupermanScreen(%s)", id)
		}
		if !IsSupermanApp(app) {
			t.Errorf("IsSupermanApp(%s) = false", id)
		}
		if rule, blocked := e.Blocked(app); blocked {
			t.Errorf("Blocked(%s) = %q", id, rule)
		}
		if v := e.Evaluate(Input{Op: OpTap, App: app}); v.Rule == RuleSupermanApps {
			t.Errorf("tap on %s: %+v", id, v)
		}
		for _, op := range []Op{OpUninstall, OpStop} {
			if v := e.Evaluate(Input{Op: op, Launch: app}); v.Decision != Deny || v.Rule != RuleSupermanApps {
				t.Errorf("%s %s: %+v", op, id, v)
			}
		}
	}
}
