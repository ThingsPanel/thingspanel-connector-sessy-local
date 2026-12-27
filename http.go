package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const maxBody = 1 << 20

type pollError struct {
	reason     string
	retryAfter time.Duration
}

func (e *pollError) Error() string { return e.reason }
func blockedAddress(ip net.IP) bool {
	return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}
func parseAllowCIDRs(raw string) ([]*net.IPNet, error) {
	var networks []*net.IPNet
	for _, v := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
		_, n, err := net.ParseCIDR(v)
		if err != nil {
			return nil, errors.New("SESSY_ALLOWED_CIDRS contains invalid CIDR")
		}
		bits, _ := n.Mask.Size()
		if bits == 0 {
			return nil, errors.New("SESSY_ALLOWED_CIDRS may not include universal /0")
		}
		networks = append(networks, n)
	}
	return networks, nil
}
func destinationAllowed(ip net.IP, networks []*net.IPNet) bool {
	if blockedAddress(ip) {
		return false
	}
	if len(networks) == 0 {
		return true
	} // local standalone mock mode only
	for _, n := range networks {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
func makeHTTPClient(c sessyConfig, networks ...*net.IPNet) *http.Client {
	dialer := &net.Dialer{Timeout: time.Duration(c.TimeoutSeconds) * time.Second}
	return &http.Client{
		Timeout: time.Duration(c.TimeoutSeconds) * time.Second,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, errors.New("invalid endpoint address")
				}
				ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, errors.New("endpoint DNS failed")
				}
				for _, ip := range ips {
					if !destinationAllowed(ip.IP, networks) {
						return nil, errors.New("forbidden destination address")
					}
				}
				for _, ip := range ips {
					conn, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
					if e == nil {
						return conn, nil
					}
				}
				return nil, errors.New("endpoint connection failed")
			},
			MaxIdleConns: 4, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second,
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}
func fetch(ctx context.Context, client *http.Client, c sessyConfig, u *url.URL, now time.Time) (any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("invalid HTTP request")
	}
	req.Header.Set("Accept", "application/json")
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("HTTP poll failed (network/timeout/TLS)")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e := &pollError{reason: fmt.Sprintf("HTTP status %d", resp.StatusCode)}
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			retry := strings.TrimSpace(resp.Header.Get("Retry-After"))
			if n, err := strconv.Atoi(retry); err == nil && n > 0 && n <= 86400 {
				e.retryAfter = time.Duration(n) * time.Second
			} else if t, err := http.ParseTime(retry); err == nil && t.After(now) {
				e.retryAfter = t.Sub(now)
			}
		}
		return nil, e
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return nil, errors.New("response read/size limit")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, errors.New("invalid JSON response")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("trailing JSON response data")
	}
	return doc, nil
}
