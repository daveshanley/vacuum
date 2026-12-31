// Copyright 2023-2025 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package fetch

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// DefaultTimeout is the default timeout for fetch requests
	DefaultTimeout = 30 * time.Second

	// DefaultMaxResponseSize is the default maximum response body size (10MB)
	DefaultMaxResponseSize = 10 * 1024 * 1024

	// DefaultUserAgent is the default User-Agent header
	DefaultUserAgent = "vacuum/1.0"

	// Transport configuration defaults
	defaultDialTimeout         = 30 * time.Second
	defaultKeepAlive           = 30 * time.Second
	defaultMaxIdleConns        = 100
	defaultIdleConnTimeout     = 90 * time.Second
	defaultTLSHandshakeTimeout = 10 * time.Second
	defaultExpectContinue      = 1 * time.Second
)

// FetchConfig contains configuration options for the fetch module.
// By default, fetch is restrictive: HTTPS-only and no private networks.
type FetchConfig struct {
	// HTTPClient is the underlying HTTP client to use. If nil, a default client is created.
	HTTPClient *http.Client

	// DefaultTimeout is the timeout for fetch requests. Defaults to 30 seconds.
	DefaultTimeout time.Duration

	// MaxResponseSize is the maximum allowed response body size in bytes.
	// Defaults to 10MB. Set to 0 for unlimited (not recommended).
	MaxResponseSize int64

	// AllowedHosts is a list of hosts that are allowed to be fetched.
	// If nil or empty, all hosts are allowed (subject to BlockedHosts).
	// If set, only these hosts can be fetched.
	AllowedHosts []string

	// BlockedHosts is a list of hosts that are blocked from being fetched.
	// This is checked after AllowedHosts.
	BlockedHosts []string

	// AllowInsecure allows HTTP (non-HTTPS) requests.
	// Default is false (HTTPS only).
	AllowInsecure bool

	// AllowPrivateNetworks allows requests to private, local and reserved network
	// addresses (localhost, 127.0.0.1, 10.x.x.x, 192.168.x.x, 172.16-31.x.x, etc.)
	// Default is false.
	AllowPrivateNetworks bool

	// UserAgent is the User-Agent header to send with requests.
	// Defaults to "vacuum-fetch/1.0".
	UserAgent string

	// checked is the transport that this config made refuse private network
	// addresses, so that it is not wrapped again for each module created from it.
	checked struct {
		config    *FetchConfig // a copy of the config does not inherit the check
		transport *http.Transport
	}
}

// DefaultFetchConfig returns a FetchConfig with secure defaults.
// - HTTPS only (AllowInsecure = false)
// - No private networks (AllowPrivateNetworks = false)
// - 30 second timeout
// - 10MB max response size
func DefaultFetchConfig() *FetchConfig {
	config := &FetchConfig{
		DefaultTimeout:       DefaultTimeout,
		MaxResponseSize:      DefaultMaxResponseSize,
		AllowInsecure:        false,
		AllowPrivateNetworks: false,
		UserAgent:            DefaultUserAgent,
	}
	// Create HTTP client with secure transport that validates resolved IPs
	config.HTTPClient = &http.Client{
		Transport: config.createSecureTransport(),
	}
	return config
}

// ensureSecureClient ensures the HTTPClient has DNS rebinding protection when
// AllowPrivateNetworks is false. This handles these cases:
// 1. HTTPClient is nil - creates a new client with secure transport
// 2. HTTPClient has nil Transport - sets secure transport
// 3. HTTPClient has *http.Transport - wraps its DialContext with security check
// 4. HTTPClient has custom RoundTripper - replaces with secure transport (custom transport incompatible with private network blocking)
func (c *FetchConfig) ensureSecureClient() *http.Client {
	if c.HTTPClient == nil {
		return &http.Client{
			Transport: c.createSecureTransport(),
		}
	}

	// If private networks are allowed, no need to modify the client
	if c.AllowPrivateNetworks {
		return c.HTTPClient
	}

	// Need to ensure dial-time IP validation
	if c.HTTPClient.Transport == nil {
		c.HTTPClient.Transport = c.createSecureTransport()
		return c.HTTPClient
	}

	// Try to wrap existing transport's DialContext
	if transport, ok := c.HTTPClient.Transport.(*http.Transport); ok {
		if !c.isChecked(transport) {
			c.setCheckedDial(transport)
		}
		return c.HTTPClient
	}

	// Custom RoundTripper provided but AllowPrivateNetworks=false
	// We cannot intercept dial-time IP resolution for custom RoundTrippers,
	// so we must replace with secure transport to enforce private network blocking.
	// Callers who need custom RoundTrippers must set AllowPrivateNetworks=true.
	c.HTTPClient.Transport = c.createSecureTransport()
	return c.HTTPClient
}

type dialFunc = func(ctx context.Context, network, addr string) (net.Conn, error)

// isChecked reports whether transport still dials through the function that
// setCheckedDial gave it. A caller can replace DialContext at any time.
func (c *FetchConfig) isChecked(transport *http.Transport) bool {
	return c.checked.config == c && c.checked.transport == transport && transport.DialContext != nil &&
		reflect.ValueOf(transport.DialContext).Pointer() == checkedDialCode
}

func (c *FetchConfig) setCheckedDial(transport *http.Transport) {
	transport.DialContext = c.checkedDial(transport.DialContext)
	c.checked.config, c.checked.transport = c, transport
}

// checkedDialCode identifies the functions that checkedDial returns, whatever they hold.
var checkedDialCode = reflect.ValueOf(new(FetchConfig).checkedDial(nil)).Pointer()

// checkedDial returns a dial function that refuses private network addresses. A
// caller's own function is kept, and is given the address that was checked instead
// of the host name, so it cannot look the name up again.
//
//go:noinline
func (c *FetchConfig) checkedDial(dial dialFunc) dialFunc {
	dialer := c.newCheckedDialer()
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dial == nil {
			return dialer.DialContext(ctx, network, addr)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("DNS resolution failed: %w", err)
		}
		var dialErr error
		for _, address := range addresses {
			if isPrivateNetworkIP(address) {
				continue
			}
			conn, err := dial(ctx, network, net.JoinHostPort(address.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			if dialErr == nil {
				dialErr = err
			}
			if ctx.Err() != nil {
				break
			}
		}
		if dialErr == nil {
			return nil, ErrPrivateNetworkNotAllowed
		}
		return nil, dialErr
	}
}

// newDialer creates a net.Dialer with configured timeouts.
// Uses config's DefaultTimeout for dial timeout if set, otherwise uses the default.
func (c *FetchConfig) newDialer() *net.Dialer {
	dialTimeout := defaultDialTimeout
	if c.DefaultTimeout > 0 {
		dialTimeout = c.DefaultTimeout
	}
	return &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: defaultKeepAlive,
	}
}

// newCheckedDialer returns a dialer that refuses private network addresses while
// AllowPrivateNetworks is false. The check runs on each address after the name has
// been resolved and immediately before connecting to it, so the address that is
// checked is always the address that is used, whatever DNS answers next.
func (c *FetchConfig) newCheckedDialer() *net.Dialer {
	dialer := c.newDialer()
	dialer.Control = func(_, address string, _ syscall.RawConn) error {
		if c.AllowPrivateNetworks {
			return nil
		}
		resolved, err := netip.ParseAddrPort(address)
		if err != nil || isPrivateNetworkIP(resolved.Addr()) {
			return ErrPrivateNetworkNotAllowed
		}
		return nil
	}
	return dialer
}

// createSecureTransport creates an http.Transport that checks each resolved address
// against the private network restrictions as it connects. This prevents DNS
// rebinding attacks where a hostname resolves to a private IP.
func (c *FetchConfig) createSecureTransport() *http.Transport {
	transport := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          defaultMaxIdleConns,
		IdleConnTimeout:       defaultIdleConnTimeout,
		TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
		ExpectContinueTimeout: defaultExpectContinue,
	}
	c.setCheckedDial(transport)
	return transport
}

// ValidateURL checks if a URL is allowed based on the configuration.
// Returns nil if allowed, or an appropriate error if not.
func (c *FetchConfig) ValidateURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ErrInvalidURL
	}

	// Only allow http and https schemes
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return ErrInvalidURL
	}

	// Check scheme (HTTPS only by default)
	if !c.AllowInsecure && parsed.Scheme != "https" {
		return ErrInsecureNotAllowed
	}

	host := parsed.Hostname()

	// Check private networks
	if !c.AllowPrivateNetworks && isPrivateNetwork(host) {
		return ErrPrivateNetworkNotAllowed
	}

	// Check allowed hosts
	if len(c.AllowedHosts) > 0 && !isHostInList(host, c.AllowedHosts) {
		return ErrHostNotAllowed
	}

	// Check blocked hosts
	if isHostInList(host, c.BlockedHosts) {
		return ErrHostBlocked
	}

	return nil
}

// isPrivateNetwork checks if a host string is a known private/local network address.
// This handles "localhost" and literal IP addresses. Hostnames that might resolve
// to private IPs are checked at dial time by createSecureTransport.
func isPrivateNetwork(host string) bool {
	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || lowerHost == "localhost." {
		return true
	}

	ip, err := netip.ParseAddr(host)
	if err != nil {
		// Hostname - will be checked at dial time when resolved
		return false
	}

	return isPrivateNetworkIP(ip)
}

// reservedNetworks are the IPv4 blocks, and the blocks inside IPv6 global unicast,
// that are not addresses on the public internet.
// https://www.iana.org/assignments/iana-ipv4-special-registry
// https://www.iana.org/assignments/iana-ipv6-special-registry
var reservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // this host; connects to the local machine
	netip.MustParsePrefix("10.0.0.0/8"),      // private
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local, including cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // private
	netip.MustParsePrefix("192.0.0.0/24"),    // protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // former 6to4 relays
	netip.MustParsePrefix("192.168.0.0/16"),  // private
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and broadcast
	netip.MustParsePrefix("2001::/23"),       // protocol assignments, including Teredo
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4, which embeds an IPv4 address
	netip.MustParsePrefix("3fff::/20"),       // documentation
}

var (
	globalUnicastIPv6 = netip.MustParsePrefix("2000::/3")
	nat64Prefix       = netip.MustParsePrefix("64:ff9b::/96")
)

// isPrivateNetworkIP reports whether an address is anything but a public one:
// private, local, or reserved.
func isPrivateNetworkIP(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("") // a prefix never contains an address that has a zone
	if nat64Prefix.Contains(ip) {
		// An IPv6-only network reaches public IPv4 hosts through this prefix, so
		// judge the IPv4 address in the last four bytes.
		bytes := ip.As16()
		ip = netip.AddrFrom4([4]byte(bytes[12:]))
	}
	if ip.Is6() && !globalUnicastIPv6.Contains(ip) {
		return true
	}
	return slices.ContainsFunc(reservedNetworks, func(network netip.Prefix) bool { return network.Contains(ip) })
}

// isHostInList checks if a host matches any entry in the list.
// Supports exact match and wildcard prefix (*.pb33f.io)
func isHostInList(host string, list []string) bool {
	lowerHost := strings.ToLower(host)
	for _, entry := range list {
		lowerEntry := strings.ToLower(entry)

		// Exact match
		if lowerHost == lowerEntry {
			return true
		}

		// Wildcard match (*.pb33f.io)
		if strings.HasPrefix(lowerEntry, "*.") {
			suffix := lowerEntry[1:] // Remove the *
			if strings.HasSuffix(lowerHost, suffix) {
				return true
			}
		}
	}
	return false
}
