package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWishes(t *testing.T) {
	var got []string
	tg := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botTOKEN/sendMessage" || r.FormValue("chat_id") != "42" {
			http.Error(rw, "bad", 400)
			return
		}
		got = append(got, r.FormValue("text"))
		rw.Write([]byte(`{"ok":true}`))
	}))
	defer tg.Close()

	t.Setenv("KP_DATA", filepath.Join(t.TempDir(), "kp.json"))
	t.Setenv("KP_TELEGRAM_TOKEN", "TOKEN")
	t.Setenv("KP_TELEGRAM_CHAT", "42")
	w := newWishes()
	w.api = tg.URL
	clock := time.Date(2026, 11, 26, 10, 0, 0, 0, w.zone)
	w.now = func() time.Time { return clock }

	post := func(method, body string) int {
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, httptest.NewRequest(method, "/kp/wish", strings.NewReader(body)))
		return rec.Code
	}
	for _, b := range []string{`{"game":"dinoko","version":"1.7.0","lang":"he"}`, `{"game":"dinoko","lang":"he"}`, `{"game":"puffs","lang":"en"}`} {
		if c := post("POST", b); c != 200 {
			t.Fatalf("wish %s: %d", b, c)
		}
	}
	if c := post("POST", `{"game":"tetris"}`); c != 400 {
		t.Fatalf("unknown game: %d", c)
	}
	if c := post("GET", ""); c != 405 {
		t.Fatalf("GET: %d", c)
	}
	if c := post("POST", `{"game":"puffs","lang":"<script>"}`); c != 200 {
		t.Fatalf("odd language: %d", c)
	}

	w.tick() // 10:00: nothing yet
	if len(got) != 0 {
		t.Fatalf("sent before 20:00: %q", got)
	}
	clock = clock.Add(10 * time.Hour) // 20:00
	w.tick()
	w.tick()
	if len(got) != 1 {
		t.Fatalf("want one message, got %d: %q", len(got), got)
	}
	want := "🎮 Kesem Pocket: 4 wishes for more levels (26 Nov)\nDinoko 2 · Puff Parade 2\nLanguages: he 2, ? 1, en 1\nSince launch: Dinoko 2 · Puff Parade 2"
	if got[0] != want {
		t.Fatalf("message:\n%s\nwant:\n%s", got[0], want)
	}

	// the server was down at 20:00 the next day: that day goes out the day after, and a quiet day sends nothing
	clock = time.Date(2026, 11, 27, 9, 0, 0, 0, w.zone)
	post("POST", `{"game":"rope","lang":"ru"}`)
	clock = time.Date(2026, 11, 28, 8, 0, 0, 0, w.zone)
	w.tick()
	if len(got) != 2 || !strings.Contains(got[1], "1 wish for more levels (27 Nov)") || !strings.Contains(got[1], "Boingarope 1") {
		t.Fatalf("missed day: %q", got)
	}
	clock = time.Date(2026, 11, 28, 21, 0, 0, 0, w.zone)
	w.tick()
	if len(got) != 2 {
		t.Fatalf("quiet day sent something: %q", got)
	}

	// the counts survive a restart
	w2 := newWishes()
	if w2.data.Days["2026-11-26"].Total != 4 || w2.data.Sent != "2026-11-27" {
		t.Fatalf("not saved: %+v sent=%s", w2.data.Days["2026-11-26"], w2.data.Sent)
	}

	// Form & Tempo: its own games and file, its own name in the message
	t.Setenv("FT_DATA", filepath.Join(t.TempDir(), "ft.json"))
	f := newFTWishes()
	f.api = tg.URL
	f.now = func() time.Time { return time.Date(2026, 11, 29, 20, 30, 0, 0, f.zone) }
	for body, code := range map[string]int{`{"game":"spindle","version":"1.1.0","lang":"ru"}`: 200, `{"game":"dinoko","lang":"he"}`: 400} {
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, httptest.NewRequest("POST", "/ft/wish", strings.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("ft %s: %d", body, rec.Code)
		}
	}
	f.tick()
	if len(got) != 3 || got[2] != "🎮 Form & Tempo: 1 wish for more levels (29 Nov)\nSpindle & Pin 1\nLanguages: ru 1\nSince launch: Spindle & Pin 1" {
		t.Fatalf("ft message: %q", got)
	}
}
