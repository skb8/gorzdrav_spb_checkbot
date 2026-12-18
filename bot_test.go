package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testBot(t *testing.T, handler http.HandlerFunc) *bot {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	return &bot{
		users:   make(map[int64]profile),
		allowed: map[int64]bool{42: true, 43: true},
		menus:   make(map[int64]*menu),
		tg:      telegram{s.URL + "/", s.Client()},
		api:     &service{base: s.URL, client: s.Client()},
		file:    filepath.Join(t.TempDir(), "state.json"),
	}
}

func TestConfig(t *testing.T) {
	for _, ids := range [][]int64{nil, {}, {0}, {-1}, {1, 0}, {42}, {42, 43}} {
		c := config{Allowed: ids, Seconds: 60, State: "state.json"}
		want := len(ids) > 0 && ids[0] == 42
		if (c.validate() == nil) != want {
			t.Errorf("unexpected validation for %v", ids)
		}
	}
}

func TestAccess(t *testing.T) {
	b := testBot(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s", r.URL.Path)
	})
	for _, tc := range []struct {
		from, chat int64
		kind       string
	}{{99, 99, "private"}, {42, -1, "group"}, {42, 43, "private"}, {99, 42, "private"}} {
		m := &message{From: person{tc.from}, Text: "/start"}
		m.Chat.ID, m.Chat.Type = tc.chat, tc.kind
		b.handle(update{Message: m})
		m.From.ID = 42
		b.handle(update{Callback: &callback{From: person{tc.from}, Message: m}})
	}
	b.handle(update{Callback: &callback{From: person{42}}})
	if len(b.users) != 0 || b.send(99, "private", nil) {
		t.Fatal("access denied incorrectly")
	}
}

func TestSelection(t *testing.T) {
	b := testBot(t, func(w http.ResponseWriter, r *http.Request) {
		var result string
		switch r.URL.Path {
		case "/shared/districts":
			w.Header().Set("token", "session")
			result = `[{"id":"7","name":"Район"}]`
		case "/shared/district/7/lpus":
			if r.Header.Get("token") != "session" {
				t.Error("session token missing")
			}
			result = `[{"id":30,"lpuFullName":"Поликлиника"}]`
		case "/schedule/lpu/30/specialties":
			result = `[{"id":"990","name":"Терапевт"}]`
		case "/schedule/lpu/30/speciality/990/doctors":
			result = `[{"id":"548","name":"Доктор","freeParticipantCount":0}]`
		case "/sendMessage", "/answerCallbackQuery":
			fmt.Fprint(w, `{"ok":true}`)
			return
		default:
			t.Errorf("unexpected URL %s", r.URL.Path)
			return
		}
		fmt.Fprintf(w, `{"success":true,"result":%s}`, result)
	})
	m := &message{From: person{42}, Text: "/set_doctor"}
	m.Chat.ID, m.Chat.Type = 42, "private"
	b.handle(update{Message: m})
	for i := 0; i < 4; i++ {
		menu := b.menus[42]
		if menu == nil || menu.level != i {
			t.Fatalf("menu step %d", i)
		}
		cb := &callback{From: person{42}, Message: m, Data: menu.nonce + "0"}
		b.handle(update{Callback: cb})
		b.handle(update{Callback: cb}) // Stale double click.
	}
	for _, cmd := range []string{"/7", "/on"} {
		m.Text = cmd
		b.handle(update{Message: m})
	}
	data, err := os.ReadFile(b.file)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[int64]profile
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	p := saved[42]
	if !p.On || p.Days != 7 || p.Target.Clinic.ID != "30" || p.Target.Doctor.ID != "548" || !strings.Contains(p.Target.link(), "548") {
		t.Fatalf("incorrect selection %+v", p)
	}
}

func TestMonitor(t *testing.T) {
	b := testBot(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/schedule/lpu/30/doctor/548/appointments":
			fmt.Fprint(w, `{"success":true,"result":[
				{"id":"1|548","visitStart":"2026-09-02T00:00:00"},
				{"id":"a","visitStart":"2026-09-01T20:59:00Z"},
				{"id":"b","visitStart":"2026-09-01T15:00:00"}]}`)
		case "/sendMessage":
			var msg struct {
				ID   int64 `json:"chat_id"`
				Text string
			}
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
				t.Error(err)
			}
			if strings.Contains(msg.Text, "00:00") || strings.Contains(msg.Text, "15:00") || !strings.Contains(msg.Text, "23:59") {
				t.Error("wrong time window", msg.Text)
			}
			fmt.Fprintf(w, `{"ok":%t}`, msg.ID == 42)
		default:
			t.Errorf("unexpected URL %s", r.URL.Path)
		}
	})
	now := time.Date(2026, 9, 1, 20, 0, 0, 0, time.UTC)
	for _, id := range []int64{42, 43, 99} {
		b.users[id] = profile{target{Clinic: item{ID: "30"}, Doctor: item{ID: "548"}}, true, 1, now}
	}
	b.check(now)
	if b.users[42].On || !b.users[43].On || !b.users[99].On {
		t.Fatal("only a successful notification should switch monitoring off")
	}
}

func TestAPIError(t *testing.T) {
	for _, code := range []int{39, 602} {
		b := testBot(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"success":false,"errorCode":%d}`, code)
		})
		slots, err := b.api.slots(target{})
		if len(slots) != 0 || (err != nil) != (code == 602) {
			t.Errorf("error code %d, got %v", code, err)
		}
	}
}
