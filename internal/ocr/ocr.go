// Package ocr reads text from pictures of a phone's screen, for screens
// whose element tree misses it: web views and canvases on Android, and
// iPhones read without frames. It uses the computer's own recognizer,
// called without cgo: Vision on macOS and Windows.Media.Ocr on Windows.
// Other systems have none, which Supported reports.
package ocr

import (
	_ "embed"
	"image"
	"math"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/saturn-ai-666/saturn-superman/internal/screen"
)

// Line is one line of text OCR found, with a box normalized to 0..1 from
// the image's top-left corner.
type Line struct {
	Text       string
	Confidence float32
	X, Y, W, H float64
}

// Options tune a recognition.
type Options struct {
	Fast      bool     // the fast recognizer: lower accuracy, no language correction
	Languages []string // in priority order, e.g. "zh-Hans", "en-US"
	// AutoLanguage lets Vision detect the language. It can load extra
	// models on the fly, which has taken over ten seconds.
	AutoLanguage bool
}

// Languages are the languages Superman reads, in priority order.
var Languages = []string{"zh-Hans", "zh-Hant", "en-US"}

// MinConfidence is the confidence below which a line is left out of the
// screen.
const MinConfidence = 0.3

// Supported reports whether this computer can read text from pictures:
// nil, or why not, wrapping driver.ErrUnsupported. It is cheap: the
// recognizer's models load at the first recognition.
func Supported() error { return supported() }

// Recognize reads the text in an encoded image (PNG or JPEG).
func Recognize(img []byte, opt Options) ([]Line, error) { return recognize(img, opt) }

// RecognizeImage reads the text in a decoded image, such as a frame of the
// live video.
func RecognizeImage(img image.Image, opt Options) ([]Line, error) {
	return recognizeImage(img, opt)
}

// warmPicture is a small picture of "Superman 拼读 42": English, Chinese and
// digits, so that a recognition of it loads every model a screen needs.
//
//go:embed warm.png
var warmPicture []byte

var warmOnce sync.Once

// Warm loads the recognizer's models in the background, once per process,
// so that the first screen read with OCR need not wait for them. Vision
// takes 0.1 to 0.2 s for that while macOS keeps the models it compiled,
// and 13 to 15 s when it has dropped them (seen after builds and on a Mac
// that had not run OCR for a while).
func Warm() {
	if Supported() != nil {
		return
	}
	warmOnce.Do(func() {
		go func() { _, _ = Recognize(warmPicture, Options{Languages: Languages}) }()
	})
}

// Rect is a line's box in a w x h screen.
func Rect(l Line, w, h int) screen.Rect {
	return screen.Rect{
		X: int(l.X * float64(w)), Y: int(l.Y * float64(h)),
		W: int(l.W * float64(w)), H: int(l.H * float64(h)),
	}
}

// Extras returns the lines no element already shows, as OCR elements of a
// w x h screen: a line counts as shown when its center lies in an element
// that says it (says). Empty lines and lines below MinConfidence are left
// out.
func Extras(els []screen.Element, lines []Line, w, h int) []screen.Element {
	var out []screen.Element
	for _, l := range lines {
		text := strings.TrimSpace(l.Text)
		if text == "" || l.Confidence < MinConfidence {
			continue
		}
		r := Rect(l, w, h)
		c := r.Center()
		nt := norm(text)
		shown := false
		for _, e := range els {
			if e.Bounds.Contains(c) && says(e, nt, r) {
				shown = true
				break
			}
		}
		if !shown {
			out = append(out, screen.Element{Role: screen.RoleText, Label: text, Source: screen.SourceOCR, Bounds: r})
		}
	}
	return out
}

// says reports whether an element says the text t (folded by norm) of a
// line in it, at r: its label holds t, or t as OCR misread it (nearly), or
// t is one character, no digit, that fills a good part of a control with a
// label (a quarter of its width and of its height at least), which is the
// control's icon. On the iPhone 17e Simulator (iOS 27.0, 2026-12-04),
// with Chinese first among Languages, Vision read English with slips at
// confidence 0.5, "Sharea" on a tab "Shared", "no file selectea" on a
// button "Choose File, no file selected", "Q Search" on a search field's
// magnifying glass and placeholder, and icons as "口" (Safari's Tabs
// button) and "十" (a plus): lines repeating what the elements say.
func says(e screen.Element, t string, r screen.Rect) bool {
	label := norm(e.Label)
	if strings.Contains(label, t) {
		return true
	}
	if label == "" {
		return false
	}
	if c := []rune(t); len(c) == 1 {
		return !unicode.IsDigit(c[0]) && control(e.Role) && e.Bounds.W <= 4*r.W && e.Bounds.H <= 4*r.H
	}
	return nearly(label, t)
}

// control reports whether elements of a role are controls, or images.
func control(role string) bool {
	switch role {
	case screen.RoleButton, screen.RoleTab, screen.RoleLink, screen.RoleInput,
		screen.RoleSwitch, screen.RoleCheckbox, screen.RoleImage:
		return true
	}
	return false
}

// nearly reports whether s holds t but for OCR's slips in at most one
// letter in five of t: a letter added, left out or read as another. Digits
// must be as they are, so "26 min" is not "25 min". Both are folded by
// norm. It is Sellers' algorithm: the edit distance from t to the closest
// part of s.
func nearly(s, t string) bool {
	tr, sr := []rune(t), []rune(s)
	most := len(tr) / 5
	if most == 0 {
		return false
	}
	const never = math.MaxInt32
	// prev[j], then cur[j]: the fewest slips that read t's first runes as
	// a part of s ending before s's rune j. Any part: prev starts at 0.
	prev, cur := make([]int, len(sr)+1), make([]int, len(sr)+1)
	for _, a := range tr {
		letter := unicode.IsLetter(a)
		cur[0] = never
		if letter && prev[0] < never {
			cur[0] = prev[0] + 1
		}
		least := cur[0]
		for j, b := range sr {
			d := never
			switch {
			case a == b:
				d = prev[j]
			case letter && unicode.IsLetter(b) && prev[j] < never:
				d = prev[j] + 1 // read as another letter
			}
			if letter && prev[j+1] < never {
				d = min(d, prev[j+1]+1) // a letter OCR added
			}
			if unicode.IsLetter(b) && cur[j] < never {
				d = min(d, cur[j]+1) // a letter OCR left out
			}
			cur[j+1] = d
			least = min(least, d)
		}
		if least > most {
			return false
		}
		prev, cur = cur, prev
	}
	return slices.Min(prev) <= most
}

// KeyboardTop finds an on-screen keyboard in OCR lines: at least five
// single letters in the lower half of the screen, spread across most of
// its width (a list's section index is a column of single letters too).
// It returns the keyboard's top edge, normalized.
func KeyboardTop(lines []Line) (float64, bool) {
	top, n := 1.0, 0
	left, right := 1.0, 0.0
	for _, l := range lines {
		t := []rune(strings.TrimSpace(l.Text))
		if l.Y < 0.5 || len(t) != 1 || !unicode.IsLetter(t[0]) {
			continue
		}
		n++
		top = min(top, l.Y)
		left = min(left, l.X)
		right = max(right, l.X+l.W)
	}
	if n < 5 || right-left < 0.5 {
		return 0, false
	}
	return top - 0.02, true
}

// norm folds a string for matching: lower case, letters and digits only.
func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
