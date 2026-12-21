package podcast

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

var cgnatCIDR = mustParseCIDR("100.64.0.0/10")

func mustParseCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

func isPrivateOrReservedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	if ip4 := ip.To4(); ip4 != nil {
		if cgnatCIDR.Contains(ip4) {
			return true
		}
		// 0.0.0.0/8, 169.254.0.0/16, 255.255.255.255
		if ip4[0] == 0 || (ip4[0] == 169 && ip4[1] == 254) || (ip4[0] == 255 && ip4[1] == 255 && ip4[2] == 255 && ip4[3] == 255) {
			return true
		}
	}
	return false
}

// ValidateExternalURL ensures a URL uses http(s) and, unless allowPrivate is true,
// does not resolve to loopback, private, link-local, or reserved IP ranges.
func ValidateExternalURL(ctx context.Context, rawURL string, allowPrivate bool) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("%w: empty URL", ErrUnsafeURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsafeURL, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrUnsafeURL, u.Scheme)
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrUnsafeURL)
	}
	if allowPrivate {
		return u, nil
	}

	lowerHost := strings.ToLower(strings.TrimSuffix(host, "."))
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return nil, fmt.Errorf("%w: forbidden host %q", ErrUnsafeURL, host)
	}

	if ip := net.ParseIP(host); ip != nil {
		if isPrivateOrReservedIP(ip) {
			return nil, fmt.Errorf("%w: private or reserved IP %s", ErrUnsafeURL, ip.String())
		}
		return u, nil
	}

	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		// If local DNS cannot resolve (e.g. overseas host only reachable through an outbound proxy),
		// allow non-IP public-looking hostnames when a proxy may resolve them remotely,
		// as long as the hostname has a dot and isn't a local suffix.
		if strings.Contains(lowerHost, ".") {
			return u, nil
		}
		return nil, fmt.Errorf("%w: unable to resolve host %q", ErrUnsafeURL, host)
	}
	for _, ipAddr := range ips {
		if isPrivateOrReservedIP(ipAddr.IP) {
			return nil, fmt.Errorf("%w: host %q resolves to private IP %s", ErrUnsafeURL, host, ipAddr.IP.String())
		}
	}
	return u, nil
}

func wrapClientWithSSRFCheck(base *http.Client, allowPrivate bool) *http.Client {
	if base == nil {
		base = &http.Client{}
	}
	cp := *base
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 {
			return fmt.Errorf("too many redirects")
		}
		if _, err := ValidateExternalURL(req.Context(), req.URL.String(), allowPrivate); err != nil {
			return err
		}
		return nil
	}
	return &cp
}
