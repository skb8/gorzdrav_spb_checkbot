package main

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type config struct {
	Allowed []int64 `json:"allowed_telegram_ids"`
	Seconds int     `json:"check_interval_seconds"`
	State   string  `json:"state_file"`
	Proxy   string  `json:"gorzdrav_proxy"`
}

func (c config) validate() error {
	if len(c.Allowed) == 0 || c.Seconds < 10 || c.Seconds > 86400 || c.State == "" {
		return errors.New("check allowed_telegram_ids, check_interval_seconds (10..86400) and state_file")
	}
	for _, id := range c.Allowed {
		if id <= 0 {
			return errors.New("Telegram user IDs must be positive")
		}
	}
	return nil
}

type profile struct {
	Target target
	On     bool
	Days   int
	Seen   time.Time
}

type bot struct {
	users   map[int64]profile
	allowed map[int64]bool
	menus   map[int64]*menu
	tg      telegram
	api     *service
	file    string
}

func (b *bot) save() error {
	data, err := json.Marshal(b.users)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.file), ".checkbot-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), b.file)
}

func parseArgs(args []string) (string, bool, error) {
	var path string
	var insecure bool
	for _, arg := range args {
		switch {
		case arg == "--gorzdrav-insecure-skip-verify":
			insecure = true
		case arg == "" || strings.HasPrefix(arg, "-") || path != "":
			return "", false, errors.New("usage: checkbot [--gorzdrav-insecure-skip-verify] [config.json]")
		default:
			path = arg
		}
	}
	if path == "" {
		path = "config.json"
	}
	return path, insecure, nil
}

func main() {
	path, insecure, err := parseArgs(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	var c config
	if err := json.Unmarshal(data, &c); err != nil {
		log.Fatal(err)
	}
	if err := c.validate(); err != nil {
		log.Fatal(err)
	}
	if filepath.Clean(c.State) == filepath.Clean(path) {
		log.Fatal("state_file must differ from config")
	}
	token := os.Getenv("BOT_TOKEN")
	if token == "" {
		log.Fatal("BOT_TOKEN required")
	}
	tgClient, apiClient, err := clients(c.Proxy, insecure)
	if err != nil {
		log.Fatal(err)
	}
	if insecure {
		log.Print("WARNING: TLS certificate verification disabled for gorzdrav.spb.ru")
	}
	b := bot{
		users:   make(map[int64]profile),
		allowed: make(map[int64]bool),
		menus:   make(map[int64]*menu),
		tg:      telegram{"https://api.telegram.org/bot" + token + "/", tgClient},
		api:     &service{base: "https://gorzdrav.spb.ru/_api/api/v2", client: apiClient},
		file:    c.State,
	}
	for _, id := range c.Allowed {
		b.allowed[id] = true
	}
	data, err = os.ReadFile(b.file)
	if err == nil {
		if err := json.Unmarshal(data, &b.users); err != nil || b.users == nil {
			log.Fatal("invalid state file")
		}
	} else if !os.IsNotExist(err) {
		log.Fatal(err)
	}
	for id := range b.users {
		if !b.allowed[id] {
			delete(b.users, id)
		}
	}
	if err := b.save(); err != nil {
		log.Fatal(err)
	}
	updates := make(chan update)
	go b.tg.poll(updates)
	ticker := time.NewTicker(time.Duration(c.Seconds) * time.Second)
	defer ticker.Stop()
	b.check(time.Now())
	for {
		select {
		case u := <-updates:
			b.handle(u)
		case <-ticker.C:
			b.check(time.Now())
		}
	}
}
