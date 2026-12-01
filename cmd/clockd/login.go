package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/big"
	"os"
	"sync"
	"time"

	"smart-clock-cfw/internal/brightness"
	"smart-clock-cfw/internal/display"
	"smart-clock-cfw/internal/settings"
)

const (
	sessionsPath  = "/data/cfw/sessions.json"
	sessionCookie = "session"
	codeLife      = 5 * time.Minute
	codeGuesses   = 3
	lockAfter     = 5
	codesPerHour  = 10
	sessionLife   = 7 * 24 * time.Hour
	sessionSave   = time.Hour
	showAfterLoad = time.Minute
	showAfterPing = 3 * time.Second

	busyText    = "The clock is busy: its buttons are in use. Try again when they are not."
	lockedText  = "Locked after 5 wrong codes. Hold play on the clock for 2 seconds to unlock it."
	tooManyText = "Too many codes were shown in the last hour. Wait, or hold play on the clock for 2 seconds."
)

// login proves that the person at the browser can see the clock: a code on
// the display, sent back by the browser. The web handlers and the main loop
// share it under its mutex.
type login struct {
	mu        sync.Mutex
	path      string
	code      string
	codeUntil time.Time
	showUntil time.Time
	codeWrong int
	made      []time.Time
	wrong     int
	sessions  map[string]time.Time
}

type sessionFile struct {
	Wrong    int                  `json:"wrong_guesses"`
	Sessions map[string]time.Time `json:"sessions"`
}

func loadLogin(path string) *login {
	l := &login{path: path, sessions: map[string]time.Time{}}
	data, err := os.ReadFile(path)
	if err == nil {
		var f sessionFile
		if err = json.Unmarshal(data, &f); err == nil {
			l.wrong = f.Wrong
			if f.Sessions != nil {
				l.sessions = f.Sessions
			}
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("login: %s: %v; starting without sessions", path, err)
	}
	l.prune(time.Now())
	return l
}

func (l *login) save() {
	data, _ := json.MarshalIndent(sessionFile{l.wrong, l.sessions}, "", "  ")
	if err := settings.WriteFile(l.path, append(data, '\n')); err != nil {
		log.Printf("login: %v", err)
	}
}

func (l *login) prune(now time.Time) {
	for id, last := range l.sessions {
		if now.Sub(last) >= sessionLife {
			delete(l.sessions, id)
		}
	}
}

func (l *login) locked() bool { return l.wrong >= lockAfter }

func (l *login) live(now time.Time) bool { return l.code != "" && now.Before(l.codeUntil) }

// newCode makes a code when the hourly budget allows it; free skips the budget.
func (l *login) newCode(now time.Time, free bool) bool {
	kept := l.made[:0]
	for _, t := range l.made {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	l.made = kept
	if !free && len(l.made) >= codesPerHour {
		return false
	}
	if !free {
		l.made = append(l.made, now)
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(10000))
	l.code, l.codeUntil, l.codeWrong = fmt.Sprintf("%04d", n), now.Add(codeLife), 0
	log.Printf("login: new code on the display")
	return true
}

// ensureCode makes sure a code is on the display and returns why not when it is
// not: in plain words for the page.
func (l *login) ensureCode(now time.Time, busy, hotspot bool) string {
	switch {
	case l.locked():
		return lockedText
	case busy:
		return busyText
	case l.live(now):
	case !l.newCode(now, hotspot):
		return tooManyText
	}
	l.showUntil = now.Add(showAfterLoad)
	return ""
}

func (l *login) show(now time.Time, busy, hotspot bool) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ensureCode(now, busy, hotspot)
}

// showing is the code the main loop puts on the display, if any: while the
// page is open, or for a minute after it was loaded. During the setup
// hotspot it keeps a code live and shown, without the hourly budget.
func (l *login) showing(now time.Time, busy, hotspot bool) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if hotspot {
		l.ensureCode(now, busy, true)
	}
	if busy || !l.live(now) || !hotspot && !now.Before(l.showUntil) {
		return "", false
	}
	return l.code, true
}

// ping is the open page reporting in, every second: the code then shows only
// while the page is open, instead of a minute after the load.
func (l *login) ping(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.live(now) {
		l.showUntil = now.Add(showAfterPing)
	}
}

// dismiss is a tap on the clock while the code shows: the code dies.
func (l *login) dismiss() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.code != "" {
		l.code = ""
		log.Printf("login: code dismissed with a tap")
	}
}

// guess checks a code from the client at from. It returns the new session
// when the code is right, and otherwise what to tell the client.
func (l *login) guess(code string, now time.Time, busy, hotspot bool, from string) (session, message string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.locked():
		return "", ""
	case !l.live(now):
		return "", "The code expired" + l.renewed(now, busy, hotspot)
	case code == l.code:
		l.code, l.wrong = "", 0
		l.prune(now)
		var b [16]byte
		rand.Read(b[:])
		session = hex.EncodeToString(b[:])
		l.sessions[session] = now.UTC()
		l.save()
		log.Printf("login: %s logged in", from)
		return session, ""
	}
	l.wrong++
	l.codeWrong++
	log.Printf("login: wrong code from %s, %d since the last login", from, l.wrong)
	l.save()
	switch {
	case l.locked():
		l.code = ""
		log.Printf("login: locked after %d wrong codes; hold play for 2 s to unlock", l.wrong)
		return "", "Wrong code."
	case l.codeWrong >= codeGuesses:
		l.code = ""
		return "", "Wrong code three times" + l.renewed(now, busy, hotspot)
	case codeGuesses-l.codeWrong == 1:
		return "", "Wrong code, 1 guess left."
	}
	return "", fmt.Sprintf("Wrong code, %d guesses left.", codeGuesses-l.codeWrong)
}

func (l *login) renewed(now time.Time, busy, hotspot bool) string {
	if l.ensureCode(now, busy, hotspot) == "" {
		return ", a new code is shown."
	}
	return "."
}

// unlock is the play button held for 2 s: it lifts the lock, clears the
// counters and shows a fresh code.
func (l *login) unlock(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.wrong, l.made = 0, nil
	l.newCode(now, false)
	l.showUntil = now.Add(showAfterLoad)
	l.save()
	log.Printf("login: play held for 2 s: unlocked, wrong codes and code budget cleared")
}

// reset logs every browser out and clears the counters.
func (l *login) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.code, l.made, l.wrong, l.sessions = "", nil, 0, map[string]time.Time{}
	if err := os.Remove(l.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("login: %v", err)
	}
	log.Printf("login: sessions and wrong codes cleared")
}

// valid reports whether the session is live, and whether its last use was
// just saved, so the caller sends the cookie again for another 7 days.
func (l *login) valid(id string, now time.Time) (ok, refreshed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	last, ok := l.sessions[id]
	switch {
	case !ok:
		return false, false
	case now.Sub(last) >= sessionLife:
		delete(l.sessions, id)
		l.save()
		return false, false
	case now.Sub(last) >= sessionSave:
		l.sessions[id] = now.UTC()
		l.save()
		return true, true
	}
	return true, false
}

func (l *login) logout(id, from string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.sessions[id]; !ok {
		return
	}
	delete(l.sessions, id)
	l.save()
	log.Printf("login: %s logged out", from)
}

func (l *login) wrongCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.wrong
}

// codeFrame shows the code alone, at full brightness, so that it stands out.
func codeFrame(f *display.Frame, code string) display.Brightness {
	*f = display.Frame{}
	f.SetTime(code)
	return brightness.Curve[len(brightness.Curve)-1].Brightness
}
