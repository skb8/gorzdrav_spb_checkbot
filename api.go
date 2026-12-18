package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"time"
)

var moscow = time.FixedZone("MSK", 3*3600)

type item struct {
	ID    string
	Label string
}

type service struct {
	base, token string
	client      *http.Client
}

// The portal returns both integer and string IDs. Preserve their exact text.
type identifier string

func (id *identifier) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(id))
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*id = identifier(n.String())
	return nil
}

type record struct {
	ID          identifier
	Name        string
	LpuFullName string
	Address     string
	VisitStart  string
}

func (s *service) get(path string) ([]record, error) {
	req, err := http.NewRequest("GET", s.base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "gorzdrav-spb-bot")
	if s.token != "" {
		req.Header.Set("token", s.token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, networkError("Gorzdrav", err)
	}
	defer resp.Body.Close()
	if v := resp.Header.Get("token"); v != "" {
		s.token = v
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var reply struct {
		Success   bool
		ErrorCode int
		Result    json.RawMessage
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&reply); err != nil {
		return nil, err
	}
	if !reply.Success {
		switch reply.ErrorCode {
		case 37, 38, 39:
			return nil, nil
		}
		return nil, fmt.Errorf("gorzdrav %d", reply.ErrorCode)
	}
	var rows []record
	err = json.Unmarshal(reply.Result, &rows)
	return rows, err
}

type target struct {
	District, Clinic, Specialty, Doctor item
}

func (t target) link() string {
	data, _ := json.Marshal([]map[string]string{
		{"district": t.District.ID}, {"lpu": t.Clinic.ID},
		{"speciality": t.Specialty.ID}, {"schedule": t.Doctor.ID}, {"doctor": t.Doctor.ID},
	})
	return "https://gorzdrav.spb.ru/service-free-schedule#" + url.PathEscape(string(data))
}

func (s *service) options(t target, level int) ([]item, error) {
	path := []string{
		"/shared/districts",
		"/shared/district/" + url.PathEscape(t.District.ID) + "/lpus",
		"/schedule/lpu/" + url.PathEscape(t.Clinic.ID) + "/specialties",
		"/schedule/lpu/" + url.PathEscape(t.Clinic.ID) + "/speciality/" + url.PathEscape(t.Specialty.ID) + "/doctors",
	}[level]
	rows, err := s.get(path)
	if err != nil {
		return nil, err
	}
	var out []item
	for _, r := range rows {
		label := r.Name
		if level == 1 && r.LpuFullName != "" {
			label = r.LpuFullName
		}
		if level == 1 && r.Address != "" {
			label += " · " + r.Address
		}
		if label != "" && r.ID != "" {
			out = append(out, item{string(r.ID), label})
		}
	}
	return out, nil
}

func (s *service) slots(t target) ([]time.Time, error) {
	rows, err := s.get("/schedule/lpu/" + url.PathEscape(t.Clinic.ID) + "/doctor/" + url.PathEscape(t.Doctor.ID) + "/appointments")
	if err != nil {
		return nil, err
	}
	var out []time.Time
	for _, r := range rows {
		v, err := time.Parse(time.RFC3339, r.VisitStart)
		if err != nil {
			v, err = time.ParseInLocation("2006-01-02T15:04:05", r.VisitStart, moscow)
		}
		if err != nil {
			return nil, errors.New("invalid visitStart")
		}
		out = append(out, v.In(moscow))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out, nil
}

func available(slots []time.Time, now time.Time, days int) []time.Time {
	y, m, d := now.In(moscow).Date()
	end := time.Date(y, m, d+days, 0, 0, 0, 0, moscow)
	var out []time.Time
	for _, v := range slots {
		if v.After(now) && (days == 0 || v.Before(end)) {
			out = append(out, v)
		}
	}
	return out
}

type telegram struct {
	base   string
	client *http.Client
}

func (tg telegram) call(method string, payload any, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp, err := tg.client.Post(tg.base+method, "application/json", bytes.NewReader(body))
	if err != nil {
		// Network errors can include the bot token in the URL.
		return networkError("Telegram", err)
	}
	defer resp.Body.Close()
	var reply struct {
		OK     bool
		Result json.RawMessage
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&reply) != nil || !reply.OK || resp.StatusCode != 200 {
		return fmt.Errorf("Telegram %s failed (HTTP %d)", method, resp.StatusCode)
	}
	if result != nil {
		return json.Unmarshal(reply.Result, result)
	}
	return nil
}
