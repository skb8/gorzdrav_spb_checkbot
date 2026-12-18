package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestProxyRouting(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://bad.invalid:1234")
	t.Setenv("NO_PROXY", "*")
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "portal.invalid" || r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwQHNz" {
			t.Error("unexpected proxy destination or Basic credentials")
		}
		fmt.Fprint(w, `{"success":true,"result":[]}`)
	}))
	defer proxy.Close()
	direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credentials leaked to Telegram")
		}
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer direct.Close()
	var c config
	if err := json.Unmarshal([]byte(`{"gorzdrav_proxy":"`+strings.Replace(proxy.URL, "://", "://user:p%40ss@", 1)+`"}`), &c); err != nil {
		t.Fatal(err)
	}
	tg, api, err := clients(c.Proxy, false)
	if err != nil {
		t.Fatal(err)
	}
	if tg.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("Telegram must always be direct")
	}
	if err := (telegram{direct.URL + "/", tg}).call("getMe", nil, nil); err != nil {
		t.Fatal(err)
	}
	s := service{base: "http://portal.invalid", client: api}
	if _, err := s.get("/shared/districts"); err != nil {
		t.Fatal(err)
	}
}

func TestSOCKSAuthentication(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, api, err := clients("socks5://user:p%40ss@" + ln.Addr().String(), false)
	if err != nil {
		t.Fatal(err)
	}
	api.Timeout = 3 * time.Second
	done := make(chan error, 1)
	go func() {
		resp, err := api.Get("https://portal.invalid/")
		if resp != nil {
			resp.Body.Close()
		}
		done <- err
	}()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	read := func(n int) string {
		buf := make([]byte, n)
		if _, err := io.ReadFull(conn, buf); err != nil {
			t.Fatal(err)
		}
		return string(buf)
	}
	header := read(2)
	if header[0] != 5 || !strings.Contains(read(int(header[1])), "\x02") {
		t.Fatal("SOCKS5 password method missing")
	}
	conn.Write([]byte{5, 2})
	if read(11) != "\x01\x04user\x04p@ss" {
		t.Fatal("wrong SOCKS5 credentials")
	}
	conn.Write([]byte{1, 1}) // Simulate rejected credentials.
	if <-done == nil {
		t.Fatal("expected failure after SOCKS authentication rejection")
	}
}

func TestProxyConfig(t *testing.T) {
	_, api, err := clients("", false)
	if err != nil || api.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("empty config must be direct")
	}
	for _, raw := range []string{"ftp://host:80", "http://:80", "socks5://host:99999", "http://user:secret%zz@host:80"} {
		if _, _, err := clients(raw, false); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid proxy or unsafe error")
		}
	}
	err = networkError("Telegram", &url.Error{URL: "secret", Err: &net.DNSError{Err: "secret"}})
	if strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "DNS") {
		t.Fatal("unsafe or uninformative network error")
	}
}

func TestLaunchOptions(t *testing.T) {
	const flag = "--gorzdrav-insecure-skip-verify"
	for _, tc := range []struct {
		args []string
		path string
		skip bool
	}{
		{nil, "config.json", false},
		{[]string{"custom.json"}, "custom.json", false},
		{[]string{flag}, "config.json", true},
		{[]string{flag, "custom.json"}, "custom.json", true},
		{[]string{"custom.json", flag}, "custom.json", true},
	} {
		path, skip, err := parseArgs(tc.args)
		if err != nil || path != tc.path || skip != tc.skip {
			t.Fatalf("unexpected result for %v", tc.args)
		}
	}
	if _, _, err := parseArgs([]string{"--unknown"}); err == nil {
		t.Fatal("unknown flag accepted")
	}
}

func TestPortalTLSOnly(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	for _, insecure := range []bool{false, true} {
		tg, api, err := clients("", insecure)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			client *http.Client
			host   string
			ok     bool
		}{
			{api, "gorzdrav.spb.ru", insecure},
			{tg, "api.telegram.org", false},
			{api, "other.invalid", false},
		} {
			client := *tc.client
			tr := tc.client.Transport.(*http.Transport).Clone()
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
			}
			client.Transport = tr
			resp, err := client.Get("https://" + tc.host + "/")
			if resp != nil {
				resp.Body.Close()
			}
			client.CloseIdleConnections()
			if (err == nil) != tc.ok {
				t.Fatalf("skip=%v host=%s err=%v", insecure, tc.host, err)
			}
		}
	}
}
