package main

// "I want more levels" wishes, for Kesem Pocket (/kp/wish) and Form & Tempo (/ft/wish): one counter per app, each
// with its own games, counts file and daily Telegram message (same bot and chat).
//
// The Android app (fyi.benlevin.kesemfizz) posts {"game":"dinoko","version":"1.7.0","lang":"he"} to /kp/wish when a
// child who finished every level of a game taps the heart. Nothing else is sent and nothing about the sender is kept:
// no IP (nginx does not log this path), no device id. The counts live in one JSON file; once a day, at 20:00 Israel
// time, the day's wishes go to Ben as one Telegram message (nothing on a day with no wishes).
//
// Settings (environment, from /opt/benlevin.fyi/kp.env, never in the repo):
//   KP_TELEGRAM_TOKEN  the bot's token from BotFather
//   KP_TELEGRAM_CHAT   Ben's chat id with the bot
//   KP_DATA            the counts file (default /opt/benlevin.fyi/data/kp-wishes.json)
//   FT_DATA            Form & Tempo's counts file (default /opt/benlevin.fyi/data/ft-wishes.json)

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // Asia/Jerusalem even on a server without zone files
)

// The games of the app, with the names used in the message.
var kpGames = map[string]string{
	"lassoodle": "Lassoodle", "halt": "Halt, Pumpkin!", "hatapult": "Hatapult!", "kesem-fizz": "Kesem Fizz!",
	"tuck": "Tuck the Giant", "burrow": "Dizzy Burrow", "drizzle": "Drizzle Up", "hoot": "Peekaflock",
	"jelly": "Jelly Choir", "puffs": "Puff Parade", "dinoko": "Dinoko", "rollo": "Rollo!", "snail": "Snail Zoom",
	"cars": "Car Race", "soup": "Ladleroo", "yeti": "Yetiffure", "rope": "Boingarope",
	"cater": "Caterpatter", "sprout": "Bunny Beds", "pond": "Pondtwins", "nooks": "Feathernooks",
}

// Form & Tempo (fyi.benlevin.quietcraft) games.
var ftGames = map[string]string{
	"wend": "Wendway", "atlas": "Stone Atlas", "grain": "Dual Grain", "amber": "Amber Grounds", "press": "Pressgrid",
	"glaze": "Glazefit", "layer": "Layer & Order", "ivory": "Ivory Echoes", "slide": "Slidewright", "vector": "Vector Harbor",
	"cadence": "Cadence Span", "kiln": "Arc & Shard", "rebound": "Rebound Atelier", "spindle": "Spindle & Pin", "silk": "Silkward Cut",
}

const kpDailyCap = 500 // more wishes than this in one day are not counted (someone is hammering the address)

type kpDay struct {
	Games map[string]int `json:"games"`
	Langs map[string]int `json:"langs"`
	Total int            `json:"total"`
}

type kpStore struct {
	Days map[string]*kpDay `json:"days"` // "2026-11-26" (Israel date) -> that day's wishes
	Sent string            `json:"sent"` // the last day already sent to Telegram
}

type wishes struct {
	mu    sync.Mutex
	app   string            // the name in the message and the logs
	games map[string]string // id -> name; any other id is refused
	path  string
	zone  *time.Location
	token string
	chat  string
	api   string // https://api.telegram.org (tests point it elsewhere)
	now   func() time.Time
	data  kpStore
}

func newWishes() *wishes {
	return newAppWishes("Kesem Pocket", kpGames, os.Getenv("KP_DATA"), "/opt/benlevin.fyi/data/kp-wishes.json")
}

func newFTWishes() *wishes {
	return newAppWishes("Form & Tempo", ftGames, os.Getenv("FT_DATA"), "/opt/benlevin.fyi/data/ft-wishes.json")
}

func newAppWishes(app string, games map[string]string, path, def string) *wishes {
	zone, err := time.LoadLocation("Asia/Jerusalem")
	if err != nil {
		zone = time.FixedZone("IST", 2*3600)
	}
	w := &wishes{
		app:   app,
		games: games,
		path:  path,
		zone:  zone,
		token: os.Getenv("KP_TELEGRAM_TOKEN"),
		chat:  os.Getenv("KP_TELEGRAM_CHAT"),
		api:   "https://api.telegram.org",
		now:   time.Now,
		data:  kpStore{Days: map[string]*kpDay{}},
	}
	if w.path == "" {
		w.path = def
	}
	if b, err := os.ReadFile(w.path); err == nil {
		if err := json.Unmarshal(b, &w.data); err != nil {
			log.Printf("%s wishes: unreadable %s: %v", w.app, w.path, err)
		}
	}
	if w.data.Days == nil {
		w.data.Days = map[string]*kpDay{}
	}
	return w
}

func (w *wishes) today() string { return w.now().In(w.zone).Format("2006-01-02") }

func (w *wishes) saveLocked() {
	b, _ := json.MarshalIndent(w.data, "", " ")
	if err := os.MkdirAll(filepath.Dir(w.path), 0o755); err != nil {
		log.Printf("%s wishes: %v", w.app, err)
		return
	}
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err == nil {
		err = os.Rename(tmp, w.path)
		if err != nil {
			log.Printf("%s wishes: %v", w.app, err)
		}
	} else {
		log.Printf("%s wishes: %v", w.app, err)
	}
}

// ServeHTTP takes one wish: POST, a small JSON body, a known game.
func (w *wishes) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	rw.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", "POST")
		http.Error(rw, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Game    string `json:"game"`
		Version string `json:"version"`
		Lang    string `json:"lang"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512)).Decode(&in); err != nil {
		http.Error(rw, "bad request", http.StatusBadRequest)
		return
	}
	if _, ok := w.games[in.Game]; !ok {
		http.Error(rw, "unknown game", http.StatusBadRequest)
		return
	}
	lang := strings.ToLower(in.Lang)
	if len(lang) > 6 || strings.Trim(lang, "abcdefghijklmnopqrstuvwxyz-") != "" || lang == "" {
		lang = "?"
	}
	w.mu.Lock()
	day := w.today()
	d := w.data.Days[day]
	if d == nil {
		d = &kpDay{Games: map[string]int{}, Langs: map[string]int{}}
		w.data.Days[day] = d
	}
	if d.Total < kpDailyCap {
		d.Total++
		d.Games[in.Game]++
		d.Langs[lang]++
		w.saveLocked()
	}
	w.mu.Unlock()
	rw.Header().Set("Content-Type", "application/json")
	rw.Write([]byte(`{"ok":true}`))
}

type kpCount struct {
	key string
	n   int
}

func sorted(m map[string]int) []kpCount {
	out := make([]kpCount, 0, len(m))
	for k, n := range m {
		out = append(out, kpCount{k, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].n != out[j].n {
			return out[i].n > out[j].n
		}
		return out[i].key < out[j].key
	})
	return out
}

// message is the text for one day, or "" when that day had no wishes.
func (w *wishes) message(day string) string {
	d := w.data.Days[day]
	if d == nil || d.Total == 0 {
		return ""
	}
	all := map[string]int{}
	for _, x := range w.data.Days {
		for g, n := range x.Games {
			all[g] += n
		}
	}
	name := func(c []kpCount, names map[string]string, sep string) string {
		parts := []string{}
		for _, x := range c {
			n := x.key
			if names != nil {
				n = names[x.key]
			}
			parts = append(parts, fmt.Sprintf("%s %d", n, x.n))
		}
		return strings.Join(parts, sep)
	}
	t, _ := time.Parse("2006-01-02", day)
	word := "wishes"
	if d.Total == 1 {
		word = "wish"
	}
	return fmt.Sprintf("🎮 %s: %d %s for more levels (%s)\n%s\nLanguages: %s\nSince launch: %s",
		w.app, d.Total, word, t.Format("2 Jan"), name(sorted(d.Games), w.games, " · "), name(sorted(d.Langs), nil, ", "),
		name(sorted(all), w.games, " · "))
}

func (w *wishes) send(text string) error {
	if w.token == "" || w.chat == "" {
		return fmt.Errorf("KP_TELEGRAM_TOKEN or KP_TELEGRAM_CHAT not set")
	}
	c := &http.Client{Timeout: 20 * time.Second}
	resp, err := c.PostForm(w.api+"/bot"+w.token+"/sendMessage", url.Values{"chat_id": {w.chat}, "text": {text}})
	if err != nil {
		return fmt.Errorf("telegram: %v", strings.ReplaceAll(err.Error(), w.token, "<token>"))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("telegram: %s %s", resp.Status, b)
	}
	return nil
}

// tick sends every finished-or-due day not sent yet: today once it is 20:00 in Israel, and any earlier day the
// server missed (it was down at 20:00). A failed send is tried again on the next tick.
func (w *wishes) tick() {
	w.mu.Lock()
	now := w.now().In(w.zone)
	today := now.Format("2006-01-02")
	days := []string{}
	for d := range w.data.Days {
		if d > w.data.Sent && (d < today || (d == today && now.Hour() >= 20)) {
			days = append(days, d)
		}
	}
	sort.Strings(days)
	texts := make([]string, len(days))
	for i, d := range days {
		texts[i] = w.message(d)
	}
	w.mu.Unlock()
	for i, d := range days {
		if texts[i] != "" {
			if err := w.send(texts[i]); err != nil {
				log.Printf("%s wishes: %v", w.app, err)
				return
			}
		}
		w.mu.Lock()
		if d > w.data.Sent {
			w.data.Sent = d
			w.saveLocked()
		}
		w.mu.Unlock()
	}
}

func (w *wishes) run() {
	if w.token == "" || w.chat == "" {
		log.Printf("%s wishes: no Telegram settings; wishes are counted, not sent", w.app)
	}
	for {
		w.tick()
		time.Sleep(time.Minute)
	}
}
