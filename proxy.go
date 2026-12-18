package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func clients(raw string) (*http.Client, *http.Client, error) {
	// Neither client inherits proxy variables from the host.
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	portal := direct.Clone()
	if raw != "" {
		u, err := url.Parse(raw)
		invalid := errors.New("invalid gorzdrav_proxy: expected http(s) or socks5(h) URL with host and port")
		if err != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" ||
			(u.Path != "" && u.Path != "/") {
			return nil, nil, invalid
		}
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, nil, invalid
		}
		switch u.Scheme {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, nil, invalid
		}
		if u.User != nil {
			password, ok := u.User.Password()
			if !ok || password == "" || u.User.Username() == "" {
				return nil, nil, invalid
			}
		}
		portal.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: direct, Timeout: 40 * time.Second},
		&http.Client{Transport: portal, Timeout: 12 * time.Second}, nil
}

// Raw network errors can contain the bot token or proxy credentials.
func networkError(service string, err error) error {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var op *net.OpError
	var timeout net.Error
	reason := "connection failed"
	switch {
	case errors.As(err, &dns):
		reason = "DNS lookup failed"
	case errors.As(err, &cert):
		reason = "TLS certificate verification failed"
	case errors.As(err, &timeout) && timeout.Timeout():
		reason = "timeout"
	case errors.As(err, &op) && op.Op == "proxyconnect":
		reason = "proxy connection failed"
	}
	return fmt.Errorf("%s unavailable: %s", service, reason)
}
