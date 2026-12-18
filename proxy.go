package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func clients(raw string, insecure bool) (*http.Client, *http.Client, error) {
	// Neither client inherits proxy variables from the host.
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy = nil
	portal := direct.Clone()
	var proxyHost string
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
		if u.Scheme == "https" {
			proxyHost = u.Hostname()
		}
	}
	if insecure {
		// The same transport performs TLS to an HTTPS proxy and to the
		// origin. Keep certificate checks for every peer except the portal.
		portal.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true,
			VerifyConnection: func(cs tls.ConnectionState) error {
				host := cs.ServerName
				if host == "gorzdrav.spb.ru" {
					return nil
				}
				// TLS omits SNI for IP addresses.
				if host == "" && net.ParseIP(proxyHost) != nil {
					host = proxyHost
				}
				if host == "" || len(cs.PeerCertificates) == 0 {
					return errors.New("unverified TLS peer")
				}
				opts := x509.VerifyOptions{DNSName: host, Intermediates: x509.NewCertPool()}
				for _, cert := range cs.PeerCertificates[1:] {
					opts.Intermediates.AddCert(cert)
				}
				_, err := cs.PeerCertificates[0].Verify(opts)
				if err != nil {
					return &tls.CertificateVerificationError{UnverifiedCertificates: cs.PeerCertificates, Err: err}
				}
				return nil
			},
		}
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
