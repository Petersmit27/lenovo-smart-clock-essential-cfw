package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"smart-clock-cfw/internal/brightness"
	"smart-clock-cfw/internal/display"
)

var fourDigits = regexp.MustCompile(`^[0-9]{4}$`)

func newTestLogin(t *testing.T) (*login, string) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	return loadLogin(path), path
}

func shownCode(t *testing.T, l *login, now time.Time) string {
	t.Helper()
	code, ok := l.showing(now, false, false)
	if !ok || !fourDigits.MatchString(code) {
		t.Fatalf("no code showing: %q %t", code, ok)
	}
	return code
}

func TestLoginCode(t *testing.T) {
	l, _ := newTestLogin(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if code, ok := l.showing(now, false, false); ok {
		t.Errorf("a code %q shows before anyone asked", code)
	}
	if reason := l.show(now, false, false); reason != "" {
		t.Fatal(reason)
	}
	code := shownCode(t, l, now)
	l.show(now.Add(80*time.Second), false, false)
	if again := shownCode(t, l, now.Add(80*time.Second)); again != code {
		t.Errorf("a second request made a new code %q instead of reusing %q", again, code)
	}
	if _, ok := l.showing(now, true, false); ok {
		t.Error("the code shows while the clock is busy")
	}
	if reason := l.show(now, true, false); reason != busyText {
		t.Errorf("busy: %q", reason)
	}
	if shownCode(t, l, now) != code {
		t.Error("the busy clock lost the code")
	}
	if _, ok := l.showing(now.Add(codeLife), false, false); ok {
		t.Error("the code shows after codeLife")
	}
	if _, message := l.guess(code, now.Add(codeLife), false, false, "test"); message != "The code expired, a new code is shown." {
		t.Errorf("expired guess: %q", message)
	}
	if l.wrongCount() != 0 {
		t.Error("a guess on an expired code counted as wrong")
	}
}

func TestLoginGuessesAndLock(t *testing.T) {
	l, path := newTestLogin(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l.show(now, false, false)
	code := shownCode(t, l, now)
	wrong := "0000"
	if wrong == code {
		wrong = "0001"
	}
	for i, want := range []string{"Wrong code, 2 guesses left.", "Wrong code, 1 guess left.", "Wrong code three times, a new code is shown."} {
		if session, message := l.guess(wrong, now, false, false, "test"); session != "" || message != want {
			t.Errorf("guess %d: %q %q", i+1, session, message)
		}
	}
	if l.wrongCount() != 3 || loadLogin(path).wrongCount() != 3 {
		t.Errorf("wrong guesses %d in memory, %d in the file", l.wrongCount(), loadLogin(path).wrongCount())
	}
	code = shownCode(t, l, now)
	if wrong = "0000"; wrong == code {
		wrong = "0001"
	}
	if _, message := l.guess(wrong, now, false, false, "test"); message != "Wrong code, 2 guesses left." {
		t.Errorf("guess 4: %q", message)
	}
	if _, message := l.guess(wrong, now, false, false, "test"); message != "Wrong code." {
		t.Errorf("guess 5: %q", message)
	}
	if _, ok := l.showing(now, false, false); ok || l.show(now, false, false) != lockedText || loadLogin(path).show(now, false, false) != lockedText {
		t.Error("not locked after 5 wrong guesses, or the lock was not saved")
	}
	if session, message := l.guess(code, now, false, false, "test"); session != "" || message != "" {
		t.Errorf("a guess while locked: %q %q", session, message)
	}
	if _, ok := l.showing(now, false, true); ok {
		t.Error("the setup hotspot shows a code while locked")
	}

	l.unlock(now)
	if l.wrongCount() != 0 || loadLogin(path).wrongCount() != 0 {
		t.Error("the play button did not clear the wrong guesses")
	}
	code = shownCode(t, l, now)
	session, message := l.guess(code, now, false, false, "test")
	if len(session) != 32 || strings.Trim(session, "0123456789abcdef") != "" || message != "" {
		t.Errorf("login: %q %q", session, message)
	}
	if _, ok := l.showing(now, false, false); ok {
		t.Error("the code is still showing after it was used")
	}
	if ok, _ := l.valid(session, now.Add(time.Minute)); !ok {
		t.Error("the new session is not valid")
	}
}

func TestLoginBudget(t *testing.T) {
	l, _ := newTestLogin(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	step := codeLife + time.Second
	for i := range codesPerHour {
		at := now.Add(time.Duration(i) * step)
		if reason := l.show(at, false, false); reason != "" {
			t.Fatalf("code %d: %s", i+1, reason)
		}
	}
	later := now.Add(time.Duration(codesPerHour) * step)
	if reason := l.show(later, false, false); reason != tooManyText {
		t.Errorf("code %d: %q", codesPerHour+1, reason)
	}
	if reason := l.show(later, false, true); reason != "" {
		t.Errorf("the setup hotspot is held to the budget: %q", reason)
	}
	if _, ok := l.showing(later.Add(2*time.Minute), false, true); !ok {
		t.Error("the setup hotspot does not keep a code live")
	}
	if reason := l.show(now.Add(time.Hour+step), false, false); reason != "" {
		t.Errorf("an hour after the first code: %q", reason)
	}
	l.unlock(now.Add(2 * time.Hour))
	if reason := l.show(now.Add(2*time.Hour+2*time.Minute), false, false); reason != "" {
		t.Errorf("after the play button: %q", reason)
	}
}

func TestLoginSessions(t *testing.T) {
	l, path := newTestLogin(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l.show(now, false, false)
	session, _ := l.guess(shownCode(t, l, now), now, false, false, "test")
	if ok, _ := l.valid("", now); ok {
		t.Error("an empty session is valid")
	}
	if ok, refreshed := l.valid(session, now.Add(30*time.Minute)); !ok || refreshed {
		t.Errorf("after 30 min: %t %t", ok, refreshed)
	}
	if ok, refreshed := l.valid(session, now.Add(2*time.Hour)); !ok || !refreshed {
		t.Errorf("after 2 h: %t %t", ok, refreshed)
	}
	l = loadLogin(path)
	if ok, refreshed := l.valid(session, now.Add(2*time.Hour+30*time.Minute)); !ok || refreshed {
		t.Errorf("after a restart: %t %t; the session or its last use was not saved", ok, refreshed)
	}
	if ok, _ := l.valid(session, now.Add(2*time.Hour+sessionLife)); ok {
		t.Error("the session is valid 7 days after its last use")
	}
	if ok, _ := loadLogin(path).valid(session, now); ok {
		t.Error("the expired session is still in the file")
	}

	l.show(now, false, false)
	session, _ = l.guess(shownCode(t, l, now), now, false, false, "test")
	l.logout(session, "test")
	if ok, _ := loadLogin(path).valid(session, now); ok {
		t.Error("the session is valid after logout")
	}

	l.show(now, false, false)
	session, _ = l.guess(shownCode(t, l, now), now, false, false, "test")
	l.reset()
	if _, err := os.Stat(path); err == nil {
		t.Error("the sessions file is still there after a reset")
	}
	if ok, _ := l.valid(session, now); ok || l.wrongCount() != 0 {
		t.Error("the reset kept the session or the counter")
	}
	if _, ok := l.showing(now, false, false); ok {
		t.Error("the reset kept the code")
	}
}

func TestCodeFrame(t *testing.T) {
	f := clockFrame(" 705", 7, true)
	f.SetIcon("wednesday", true)
	f.SetIcon("alarm", true)
	level := codeFrame(&f, "4071")
	var want display.Frame
	want.SetTime("4071")
	if f != want {
		t.Errorf("% x, want % x", f, want)
	}
	if level != brightness.Curve[len(brightness.Curve)-1].Brightness {
		t.Errorf("the code shows at %s", level)
	}
}

func TestLoginFileWithoutSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	os.WriteFile(path, []byte("{}\n"), 0o644)
	l := loadLogin(path)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l.show(now, false, false)
	if session, _ := l.guess(shownCode(t, l, now), now, false, false, "test"); session == "" {
		t.Error("no session from a file without sessions")
	}
}

func TestLoginShowWindow(t *testing.T) {
	l, _ := newTestLogin(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	l.show(now, false, false)
	if _, ok := l.showing(now.Add(59*time.Second), false, false); !ok {
		t.Error("not shown within a minute of the load")
	}
	if _, ok := l.showing(now.Add(61*time.Second), false, false); ok {
		t.Error("still shown a minute after the load without a page")
	}
	l.ping(now.Add(59 * time.Second))
	if _, ok := l.showing(now.Add(61*time.Second), false, false); !ok {
		t.Error("the page's ping did not keep the code shown")
	}
	if _, ok := l.showing(now.Add(63*time.Second), false, false); ok {
		t.Error("shown 4 s after the last ping")
	}
	if _, ok := l.showing(now.Add(63*time.Second), false, true); !ok {
		t.Error("not shown on the hotspot")
	}
	l.ping(now.Add(70 * time.Second))
	if _, ok := l.showing(now.Add(74*time.Second), false, false); ok {
		t.Error("shown 4 s after the page went away")
	}
	l.dismiss()
	if _, ok := l.showing(now, false, false); ok || l.live(now) {
		t.Error("the tap did not dismiss the code")
	}
	l.ping(now)
	if l.live(now) {
		t.Error("a ping made a code")
	}
}
