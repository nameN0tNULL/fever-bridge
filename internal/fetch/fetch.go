package fetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	http    *http.Client
	maxBody int64
	slots chan struct{}
}

func New() *Client {
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           safeDialer,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxConnsPerHost:4,
		MaxIdleConns:16,
		MaxIdleConnsPerHost:2,
	}
	c := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if err := validateURL(req.URL); err != nil {
			return err
		}
		return nil
	}
	return &Client{http: c, maxBody: 4 << 20,slots:make(chan struct{},4)}
}

func (c *Client) Get(ctx context.Context, rawURL string) ([]byte, string, error) {
	if c.slots!=nil{select{case c.slots<-struct{}{}:defer func(){<-c.slots}();case <-ctx.Done():return nil,"",ctx.Err()}}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", err
	}
	if err := validateURL(u); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "FeverBridge/0.1 (+https://github.com/nameN0tNULL/fever-bridge)")
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml, text/html;q=0.9, */*;q=0.1")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("upstream status %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > c.maxBody {
		return nil, "", errors.New("upstream body too large")
	}
	return data, resp.Request.URL.String(), nil
}

func validateURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("only http/https URLs are allowed")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("missing host")
	}
	lower := strings.ToLower(host)
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return errors.New("local hosts are blocked")
	}
	return nil
}

func safeDialer(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	var chosen net.IP
	for _, candidate := range ips {
		if !isPrivate(candidate.IP) {
			chosen = candidate.IP
			break
		}
	}
	if chosen == nil {
		return nil, errors.New("destination resolves only to private/reserved IPs")
	}
	d := net.Dialer{Timeout: 8 * time.Second, KeepAlive: 20 * time.Second}
	return d.DialContext(ctx, network, net.JoinHostPort(chosen.String(), port))
}

func isPrivate(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 || v4[0] == 127 {
			return true
		}
		if v4[0] == 169 && v4[1] == 254 {
			return true
		}
		if v4[0] >= 224 {
			return true
		}
	}
	return false
}
