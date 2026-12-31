// Copyright 2026 Princess Beef Heavy Industries / Dave Shanley
// SPDX-License-Identifier: MIT

package fetch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/dop251/goja"
	"github.com/pb33f/testify/assert"
	"github.com/pb33f/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestReservedAddressesArePrivate(t *testing.T) {
	for host, private := range map[string]bool{
		"0.0.0.0":              true,
		"0.1.2.3":              true,
		"::":                   true,
		"100.64.0.1":           true,
		"100.127.255.255":      true,
		"192.0.0.8":            true,
		"192.0.2.1":            true,
		"198.18.0.1":           true,
		"198.51.100.1":         true,
		"203.0.113.1":          true,
		"224.0.0.1":            true,
		"240.0.0.1":            true,
		"255.255.255.255":      true,
		"::ffff:127.0.0.1":     true,
		"::ffff:0.0.0.0":       true,
		"::ffff:10.0.0.1":      true,
		"::127.0.0.1":          true,
		"64:ff9b::7f00:1":      true, // 127.0.0.1 through NAT64
		"64:ff9b:1::1":         true,
		"fc00::1":              true,
		"fd12:3456::1":         true,
		"fe80::1":              true,
		"fe80::1%en0":          true,
		"fec0::1":              true,
		"ff02::1":              true,
		"100::1":               true,
		"2001::1":              true,
		"2001:db8::1":          true,
		"2002:7f00:1::":        true, // 127.0.0.1 through 6to4
		"3fff::1":              true,
		"100.63.255.255":       false,
		"100.128.0.1":          false,
		"172.15.0.1":           false,
		"172.32.0.1":           false,
		"198.20.0.1":           false,
		"::ffff:8.8.8.8":       false,
		"64:ff9b::808:808":     false, // 8.8.8.8 through NAT64
		"2606:4700:4700::1111": false,
		"2a00:1450:4009::200e": false,
	} {
		assert.Equal(t, private, isPrivateNetwork(host), host)
	}
}

// fetchError runs fetch(target) in a script and returns the message it rejects with.
func fetchError(t *testing.T, config *FetchConfig, target string) string {
	t.Helper()
	loop := newMockEventLoop()
	NewFetchModule(loop, config).Register()
	require.NoError(t, loop.vm.Set("target", target))
	result, err := loop.vm.RunString(`fetch(target).then(function () { return "" }, function (e) { return e.message })`)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, loop.runUntilDone(ctx))
	promise := result.Export().(*goja.Promise)
	require.Equal(t, goja.PromiseStateFulfilled, promise.State())
	return promise.Result().String()
}

// countingServer is a local server that a script must not be able to reach.
func countingServer(t *testing.T) (port string, hits *atomic.Int32) {
	t.Helper()
	hits = &atomic.Int32{}
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(server.Close)
	parsed, err := url.Parse(server.URL)
	require.NoError(t, err)
	return parsed.Port(), hits
}

func TestFetchDoesNotReachLocalMachineThroughUnspecifiedAddress(t *testing.T) {
	port, hits := countingServer(t)
	for _, host := range []string{"0.0.0.0", "[::]", "[::ffff:0.0.0.0]"} {
		message := fetchError(t, &FetchConfig{AllowInsecure: true, DefaultTimeout: 2 * time.Second}, "http://"+host+":"+port)
		assert.Equal(t, ErrPrivateNetworkNotAllowed.Error(), message, host)
	}
	assert.Zero(t, hits.Load())
}

// answerDNS replaces the default resolver for one test. answer receives how many
// lookups came before for the same record type.
func answerDNS(t *testing.T, answer func(earlier int, kind dnsmessage.Type) []netip.Addr) {
	t.Helper()
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		asked := make(map[dnsmessage.Type]int)
		buffer := make([]byte, 1500)
		for {
			n, from, err := conn.ReadFrom(buffer)
			if err != nil {
				return
			}
			var message dnsmessage.Message
			if message.Unpack(buffer[:n]) != nil || len(message.Questions) != 1 {
				continue
			}
			question := message.Questions[0]
			reply := dnsmessage.Message{
				Header:    dnsmessage.Header{ID: message.ID, Response: true, Authoritative: true, RecursionAvailable: true},
				Questions: message.Questions,
			}
			for _, address := range answer(asked[question.Type], question.Type) {
				var body dnsmessage.ResourceBody
				if address.Is4() {
					body = &dnsmessage.AResource{A: address.As4()}
				} else {
					body = &dnsmessage.AAAAResource{AAAA: address.As16()}
				}
				reply.Answers = append(reply.Answers, dnsmessage.Resource{
					Header: dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET},
					Body:   body,
				})
			}
			asked[question.Type]++
			if packed, err := reply.Pack(); err == nil {
				_, _ = conn.WriteTo(packed, from)
			}
		}
	}()
	previous := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "udp", conn.LocalAddr().String())
	}}
	t.Cleanup(func() { net.DefaultResolver = previous })
}

// rebind answers the first lookup with a public address and every later one with
// the local machine. Nothing is assigned at the public address.
func rebind(earlier int, kind dnsmessage.Type) []netip.Addr {
	switch {
	case earlier == 0 && kind == dnsmessage.TypeAAAA:
		return []netip.Addr{netip.MustParseAddr("2000::1")}
	case earlier > 0 && kind == dnsmessage.TypeA:
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	}
	return nil
}

func TestFetchConnectsOnlyToCheckedAddress(t *testing.T) {
	for name, client := range map[string]*http.Client{
		"default client":   nil,
		"custom transport": {Transport: &http.Transport{}},
	} {
		t.Run(name, func(t *testing.T) {
			port, hits := countingServer(t)
			answerDNS(t, rebind)
			message := fetchError(t, &FetchConfig{HTTPClient: client, AllowInsecure: true, DefaultTimeout: 500 * time.Millisecond}, "http://rebind.test:"+port)
			assert.NotEmpty(t, message)
			assert.Zero(t, hits.Load(), "the second DNS answer was used")
		})
	}
}

func TestCustomDialContextReceivesCheckedAddress(t *testing.T) {
	answerDNS(t, func(_ int, kind dnsmessage.Type) []netip.Addr {
		if kind != dnsmessage.TypeA {
			return nil
		}
		return []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("8.8.8.8")}
	})
	var dialed []string
	transport := &http.Transport{DialContext: func(_ context.Context, _, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return nil, errors.New("not connecting in a test")
	}}
	config := &FetchConfig{HTTPClient: &http.Client{Transport: transport}, AllowInsecure: true, DefaultTimeout: 2 * time.Second}
	assert.Contains(t, fetchError(t, config, "http://mixed.test"), "not connecting in a test")
	assert.Equal(t, []string{"8.8.8.8:80"}, dialed)
}

func TestReplacedDialerIsChecked(t *testing.T) {
	answerDNS(t, func(_ int, kind dnsmessage.Type) []netip.Addr {
		if kind != dnsmessage.TypeA {
			return nil
		}
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}
	})
	config := DefaultFetchConfig()
	config.AllowInsecure, config.DefaultTimeout = true, 2*time.Second
	transport := config.HTTPClient.Transport.(*http.Transport)
	for _, dial := range []dialFunc{
		func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("connected") },
		(&net.Dialer{}).DialContext,
		nil,
	} {
		transport.DialContext = dial
		assert.Equal(t, ErrPrivateNetworkNotAllowed.Error(), fetchError(t, config, "http://internal.test"))
	}
}

func TestSharedTransportIsCheckedForEachConfig(t *testing.T) {
	port, hits := countingServer(t)
	open := DefaultFetchConfig()
	open.AllowInsecure, open.AllowPrivateNetworks = true, true
	copied := *open
	copied.AllowPrivateNetworks = false
	for _, config := range []*FetchConfig{&copied, {HTTPClient: open.HTTPClient, AllowInsecure: true}} {
		answerDNS(t, func(_ int, kind dnsmessage.Type) []netip.Addr {
			if kind != dnsmessage.TypeA {
				return nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		})
		assert.Equal(t, ErrPrivateNetworkNotAllowed.Error(), fetchError(t, config, "http://internal.test:"+port))
	}
	assert.Zero(t, hits.Load())
}

// A config can be used for any number of modules.
func TestCheckedTransportIsWrappedOnce(t *testing.T) {
	calls := 0
	custom := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		calls++
		return nil, errors.New("not connecting in a test")
	}}
	for name, config := range map[string]*FetchConfig{"default": DefaultFetchConfig(), "custom": {HTTPClient: &http.Client{Transport: custom}}} {
		transport := config.ensureSecureClient().Transport.(*http.Transport)
		require.True(t, config.isChecked(transport), name)
		before := *(*unsafe.Pointer)(unsafe.Pointer(&transport.DialContext))
		config.ensureSecureClient()
		assert.Equal(t, before, *(*unsafe.Pointer)(unsafe.Pointer(&transport.DialContext)), name)
	}
	_, err := custom.DialContext(context.Background(), "tcp", "8.8.8.8:80")
	assert.ErrorContains(t, err, "not connecting in a test")
	assert.Equal(t, 1, calls)
}

func TestRefusedAddressIsNotNamed(t *testing.T) {
	const private = "10.20.30.40"
	answerDNS(t, func(_ int, kind dnsmessage.Type) []netip.Addr {
		if kind != dnsmessage.TypeA {
			return nil
		}
		return []netip.Addr{netip.MustParseAddr(private)}
	})
	custom := &http.Transport{DialContext: (&net.Dialer{}).DialContext}
	for name, client := range map[string]*http.Client{"default client": nil, "custom dialer": {Transport: custom}} {
		config := &FetchConfig{HTTPClient: client, AllowInsecure: true, DefaultTimeout: 2 * time.Second}
		assert.Equal(t, ErrPrivateNetworkNotAllowed.Error(), fetchError(t, config, "http://internal.test"), name)
	}

	// The target of a redirect is chosen by the server, so the script has not seen it.
	redirecting := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_, _ = server.Read(make([]byte, 4096))
			_, _ = fmt.Fprintf(server, "HTTP/1.1 302 Found\r\nLocation: http://%s/secret\r\nContent-Length: 0\r\n\r\n", private)
		}()
		return client, nil
	}}
	config := &FetchConfig{HTTPClient: &http.Client{Transport: redirecting}, AllowInsecure: true, DefaultTimeout: 2 * time.Second}
	message := fetchError(t, config, "http://8.8.8.8")
	assert.True(t, strings.HasPrefix(message, ErrRedirectNotAllowed.Error()), message)
	assert.NotContains(t, message, private)
}
