package onphone

import (
	"context"
	"errors"
	"image"
	"testing"
	"time"

	"github.com/saturn-ai-666/saturn-superman/internal/driver"
	"github.com/saturn-ai-666/saturn-superman/internal/policy"
	"github.com/saturn-ai-666/saturn-superman/internal/screen"
)

// Input is refused while Superman's app is in front, as an action that was
// not done.
func TestGateRefusesWhileSupermanIsInFront(t *testing.T) {
	g := newGate(policy.IPhoneApp)
	if err := g.check(); err != nil {
		t.Fatal(err)
	}
	g.setUI(true)
	err := g.check()
	if !errors.Is(err, ErrOwnUI) || !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("check = %v", err)
	}
	g.setUI(false)
	if err := g.check(); err != nil {
		t.Fatal(err)
	}
}

// A read learns the app the task works in, never Superman's or the home
// screen; it names Superman's app where the driver could not; and another app
// read well after Superman's app said it came to the front means it left.
func TestGateLearnsFromReads(t *testing.T) {
	g := newGate("com.example.superman")
	read := func(id string, start time.Time) screen.App {
		s := &screen.Screen{App: screen.App{ID: id}}
		g.saw(s, start)
		return s.App
	}
	read("com.apple.calculator", time.Now())
	read(springboard, time.Now())
	for _, self := range []string{"com.example.superman", "com.example.superman.tunnel", "cc.diygod.superman.standalone",
		"superman.abcde12345"} {
		if app := read(self, time.Now()); app.ID != policy.IPhoneApp {
			t.Errorf("%s read as %+v", self, app)
		}
	}
	read("com.example.supermanfan", time.Now())
	read("", time.Now())
	if got := g.lastApp(); got != "com.example.supermanfan" {
		t.Fatalf("last app = %q", got)
	}
	if !policy.IsSupermanScreen(screen.App{ID: policy.IPhoneApp}) {
		t.Fatal("the policy does not hide Superman's app")
	}

	g.setUI(true)
	if app := read("", time.Now()); app.ID != policy.IPhoneApp {
		t.Fatalf("Superman's screen unnamed: %+v", app)
	}
	// Started before Superman's app came to the front: the app it found is
	// old news.
	read("com.apple.Preferences", time.Now().Add(-time.Second))
	if !g.uiActive() {
		t.Fatal("an old read cleared Superman's app")
	}
	read("com.apple.Preferences", time.Now().Add(staleUI+time.Second))
	if g.uiActive() {
		t.Fatal("a later read of another app kept Superman's app in front")
	}
	if got := g.lastApp(); got != "com.apple.Preferences" {
		t.Fatalf("last app = %q", got)
	}
}

func TestGateWaitUI(t *testing.T) {
	g := newGate(policy.IPhoneApp)
	g.setUI(true)
	if g.waitUI(context.Background(), false, 20*time.Millisecond) {
		t.Fatal("waitUI reported a change that did not happen")
	}
	time.AfterFunc(10*time.Millisecond, func() { g.setUI(false) })
	if !g.waitUI(context.Background(), false, time.Second) {
		t.Fatal("waitUI missed the change")
	}
}

// The phone's reads take no pictures, and screenshots are refused as
// unsupported, which the gateway reports to the agent as such.
func TestGuardTakesNoPictures(t *testing.T) {
	opt := treeOnly(driver.ObserveOptions{OCR: true, OCRAll: true,
		Frame:      func(context.Context) (image.Image, error) { return nil, nil },
		MayCapture: func(*screen.Screen) bool { return true }})
	if opt.OCR || opt.OCRAll || opt.Frame != nil {
		t.Fatalf("treeOnly kept OCR or the frame: OCR %v, OCRAll %v, Frame %v", opt.OCR, opt.OCRAll, opt.Frame != nil)
	}
	// nil would let the driver take its picture at once.
	if opt.MayCapture == nil || opt.MayCapture(&screen.Screen{App: screen.App{ID: "com.apple.calculator"}}) {
		t.Fatal("treeOnly allows a picture")
	}
	d := &Guard{g: newGate("cc.example.superman")}
	if _, err := d.Screenshot(context.Background()); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("Screenshot: %v, want ErrUnsupported", err)
	}
	if _, err := d.ScreenshotPNG(context.Background()); !errors.Is(err, driver.ErrUnsupported) {
		t.Fatalf("ScreenshotPNG: %v, want ErrUnsupported", err)
	}
	var fs driver.FrameShooter = d
	if img, ok := fs.ScreenshotFromFrame(context.Background(), nil); ok || img != nil {
		t.Fatal("ScreenshotFromFrame gave a picture")
	}
}
