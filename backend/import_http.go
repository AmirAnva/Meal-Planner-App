package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

var blockedImportNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicIPv6 = netip.MustParsePrefix("2000::/3")

func publicImportIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !publicIPv6.Contains(ip) {
		return false
	}
	for _, network := range blockedImportNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

func importURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" ||
		u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("enter a public HTTP or HTTPS URL")
	}
	if port := u.Port(); port != "" && (u.Scheme == "https" && port != "443" || u.Scheme == "http" && port != "80") {
		return nil, errors.New("URL must use the standard HTTP or HTTPS port")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.Contains(host, "%") {
		return nil, errors.New("URL must point to a public host")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !publicImportIP(ip) {
		return nil, errors.New("URL must point to a public host")
	}
	return u, nil
}

func dialPublicImportHost(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !publicImportIP(ip) {
			return nil, errors.New("host resolves to a non-public address")
		}
	}
	// Dial the addresses already checked so a DNS change cannot redirect the request.
	dialer := net.Dialer{}
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("could not connect to public host")
}

func importHTTPClient(timeout time.Duration, followRedirects bool) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:            dialPublicImportHost,
			TLSHandshakeTimeout:    5 * time.Second,
			IdleConnTimeout:        30 * time.Second,
			MaxIdleConns:           16,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if !followRedirects || len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			_, err := importURL(req.URL.String())
			return err
		},
	}
}

func readImportBody(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response is too large")
	}
	return data, nil
}

// The administrator may opt in to one HTTP endpoint on the loopback interface.
func localAIProviderURL(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || !loopbackHost(u.Hostname()) {
		return nil
	}
	return trimProviderURL(u)
}

func trimProviderURL(u *url.URL) *url.URL {
	if escaped := u.EscapedPath(); strings.HasSuffix(escaped, "/") {
		u.RawPath = strings.TrimRight(escaped, "/")
		u.Path, _ = url.PathUnescape(u.RawPath)
	}
	return u
}

func (api *API) providerEndpoint(raw string) (*url.URL, *http.Client, error) {
	if api.localProviderURL != "" {
		if local := localAIProviderURL(raw); local != nil && local.String() == api.localProviderURL {
			return local, api.localProviderClient, nil
		}
	}
	u, err := importURL(raw)
	if err != nil || u.Scheme != "https" || u.RawQuery != "" || u.ForceQuery {
		return nil, nil, errors.New("provider URL is invalid")
	}
	return trimProviderURL(u), api.providerClient, nil
}

func localAIProviderClient(endpoint *url.URL) *http.Client {
	client := importHTTPClient(30*time.Second, false)
	transport := client.Transport.(*http.Transport)
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		port := endpoint.Port()
		if port == "" {
			port = "80"
		}
		dialer := net.Dialer{Timeout: 5 * time.Second}
		if strings.EqualFold(endpoint.Hostname(), "localhost") {
			if conn, err := dialer.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port)); err == nil {
				return conn, nil
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort("::1", port))
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(endpoint.Hostname(), port))
	}
	return client
}
