package main

import (
	"crypto/rand"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

type person struct {
	ID int64
}

type message struct {
	From person
	Chat struct {
		ID   int64
		Type string
	}
	Text string
}

type callback struct {
	ID      string
	From    person
	Message *message
	Data    string
}

type update struct {
	ID       int64 `json:"update_id"`
	Message  *message
	Callback *callback `json:"callback_query"`
}

func (tg telegram) poll(out chan<- update) {
	var offset int64
	for {
		var batch []update
		err := tg.call("getUpdates", map[string]any{
			"offset": offset, "timeout": 25, "allowed_updates": []string{"message", "callback_query"},
		}, &batch)
		if err != nil {
			log.Print(err)
			time.Sleep(5 * time.Second)
			continue
		}
		for _, u := range batch {
			out <- u
			offset = u.ID + 1
		}
	}
}

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

type keyboard [][]button

func (b *bot) send(id int64, text string, keys keyboard) bool {
	if !b.allowed[id] {
		return false
	}
	payload := map[string]any{"chat_id": id, "text": text, "link_preview_options": map[string]bool{"is_disabled": true}}
	if len(keys) > 0 {
		payload["reply_markup"] = map[string]keyboard{"inline_keyboard": keys}
	}
	if err := b.tg.call("sendMessage", payload, nil); err != nil {
		log.Print(err)
		return false
	}
	return true
}

const help = `/set_doctor — выбрать поликлинику и врача
/on — включить до первого уведомления
/off — выключить
/status — проверить свободные талоны
/7 — искать на 7 дней, включая сегодня (1–99)
/0 — убрать ограничение
/id — мой Telegram ID
/delete — удалить профиль
/help — команды`

func (b *bot) handle(u update) {
	m := u.Message
	var id int64
	if u.Callback != nil {
		m = u.Callback.Message
		id = u.Callback.From.ID
	} else if m != nil {
		id = m.From.ID
	}
	if m == nil || !b.allowed[id] || m.Chat.Type != "private" || m.Chat.ID != id {
		return
	}
	if u.Callback != nil {
		if err := b.tg.call("answerCallbackQuery", map[string]string{"callback_query_id": u.Callback.ID}, nil); err != nil {
			log.Print(err)
		}
		b.choose(id, u.Callback.Data)
		return
	}
	p := b.users[id]
	cmd, _, _ := strings.Cut(strings.TrimSpace(m.Text), "@")
	text := help
	switch cmd {
	case "/delete":
		delete(b.users, id)
		delete(b.menus, id)
		b.persist()
		b.send(id, "Профиль удалён.", nil)
		return
	case "/id":
		text = strconv.FormatInt(id, 10)
	case "/set_doctor":
		b.show(id, menu{})
		return
	case "/on", "/status":
		if p.Target.Doctor.ID == "" {
			text = "Сначала выберите врача через /set_doctor"
		} else if cmd == "/on" {
			p.On = true
			text = "Отслеживание включено. " + p.Target.Doctor.Label
		} else {
			status := "выключено"
			if p.On {
				status = "включено"
			}
			text = fmt.Sprintf("Отслеживание %s. Лимит дней (0 — без лимита) — %d\n", status, p.Days)
			slots, err := b.api.slots(p.Target)
			if err != nil {
				log.Print(err)
				text += p.Target.Doctor.Label + "\nНе удалось получить расписание."
			} else {
				text += describe(p.Target, available(slots, time.Now(), p.Days))
			}
		}
	case "/off":
		p.On = false
		text = "Отслеживание выключено."
	default:
		if strings.HasPrefix(cmd, "/") && len(cmd) <= 3 {
			if n, err := strconv.Atoi(cmd[1:]); err == nil && n >= 0 {
				p.Days = n
				text = fmt.Sprintf("Лимит дней — %d (0 — без лимита).", n)
			}
		}
	}
	p.Seen = time.Now()
	b.users[id] = p
	b.persist()
	b.send(id, text, nil)
}

func (b *bot) persist() {
	if err := b.save(); err != nil {
		log.Fatal(err)
	}
}

type menu struct {
	t      target
	level  int
	page   int
	nonce  string
	values []item
}

const pageSize = 8

func (b *bot) show(id int64, m menu) {
	if m.values == nil {
		var err error
		m.values, err = b.api.options(m.t, m.level)
		if err != nil {
			log.Print(err)
			b.send(id, "Горздрав не ответил. Повторите выбор позже.", nil)
			return
		}
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		log.Fatal(err)
	}
	m.nonce = fmt.Sprintf("%x/", nonce)
	var keys keyboard
	start := m.page * pageSize
	for i := start; i < min(start+pageSize, len(m.values)); i++ {
		keys = append(keys, []button{{m.values[i].Label, m.nonce + strconv.Itoa(i)}})
	}
	var nav []button
	if m.page > 0 {
		nav = append(nav, button{"←", m.nonce + "prev"})
	}
	if start+pageSize < len(m.values) {
		nav = append(nav, button{"→", m.nonce + "next"})
	}
	if m.level > 0 {
		nav = append(nav, button{"Назад", m.nonce + "back"})
	}
	if len(nav) > 0 {
		keys = append(keys, nav)
	}
	title := []string{"Выберите район", "Выберите поликлинику", "Выберите специальность", "Выберите врача"}[m.level]
	if len(m.values) == 0 {
		title = "Список пуст. Попробуйте позже или выберите другой вариант."
	}
	if b.send(id, title, keys) {
		b.menus[id] = &m
	}
}

func (b *bot) choose(id int64, data string) {
	old := b.menus[id]
	if old == nil || !strings.HasPrefix(data, old.nonce) {
		b.send(id, "Меню устарело. Используйте /set_doctor", nil)
		return
	}
	m := *old
	key := strings.TrimPrefix(data, m.nonce)
	switch {
	case key == "prev" && m.page > 0:
		m.page--
	case key == "next" && (m.page+1)*pageSize < len(m.values):
		m.page++
	case key == "back" && m.level > 0:
		m.level--
		m.page, m.values = 0, nil
	default:
		i, err := strconv.Atoi(key)
		if err != nil || i < 0 || i >= len(m.values) || i/pageSize != m.page {
			return
		}
		fields := []*item{&m.t.District, &m.t.Clinic, &m.t.Specialty, &m.t.Doctor}
		*fields[m.level] = m.values[i]
		if m.level == 3 {
			p := b.users[id]
			p.Target, p.On, p.Seen = m.t, false, time.Now()
			b.users[id] = p
			delete(b.menus, id)
			b.persist()
			b.send(id, m.t.Clinic.Label+"\n"+m.t.Doctor.Label+"\n/on — включить отслеживание", nil)
			return
		}
		m.level++
		m.page, m.values = 0, nil
	}
	b.show(id, m)
}

func describe(t target, slots []time.Time) string {
	text := t.Clinic.Label + "\n" + t.Doctor.Label + "\n"
	if len(slots) == 0 {
		text += "Подходящих талонов нет."
	} else {
		text += fmt.Sprintf("Свободных талонов — %d. Ближайшие по Москве", len(slots))
		for _, slot := range slots[:min(len(slots), 10)] {
			text += "\n" + slot.In(moscow).Format("02.01.2006 15:04")
		}
	}
	return text + "\n" + t.link()
}

func (b *bot) check(now time.Time) {
	cache := make(map[[2]string][]time.Time)
	for id, p := range b.users {
		if !p.On || !b.allowed[id] {
			continue
		}
		if p.Seen.AddDate(0, 2, 0).Before(now) {
			p.On = false
			b.users[id] = p
			b.persist()
			continue
		}
		key := [2]string{p.Target.Clinic.ID, p.Target.Doctor.ID}
		slots, ok := cache[key]
		if !ok {
			var err error
			slots, err = b.api.slots(p.Target)
			if err != nil {
				log.Print(err)
				cache[key] = nil
				continue
			}
			cache[key] = slots
		}
		match := available(slots, now, p.Days)
		if len(match) > 0 && b.send(id, describe(p.Target, match)+"\nДля повторного поиска — /on", nil) {
			p.On = false
			b.users[id] = p
			b.persist()
		}
	}
}
