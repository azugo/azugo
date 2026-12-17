package middleware

import (
	"fmt"
	"net"
	"testing"

	"azugo.io/azugo"

	"azugo.io/core/http"
	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

func TestRealIPMiddleware(t *testing.T) {
	for _, test := range []struct {
		name        string
		limit       int
		trusted     []string
		headerName  string
		headerValue string
		expectedIP  string
	}{
		{
			limit:       1,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       1,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1, 1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       1,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1,1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderRealIP, http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1,1.1.1.1",
			expectedIP:  "1.0.0.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderRealIP, http.HeaderXForwardedFor},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1",
			expectedIP:  "1.0.0.1",
		},
		{
			limit:       2,
			trusted:     []string{"CF-Connecting-IP"},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1",
			expectedIP:  "<nil>",
		},
		{
			limit:       2,
			trusted:     []string{"CF-Connecting-IP"},
			headerName:  "CF-Connecting-IP",
			headerValue: "1.0.0.1",
			expectedIP:  "1.0.0.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderRealIP},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1, 1.1.1.1",
			expectedIP:  "<nil>",
		},
		{
			limit:       0,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1, 1.1.1.1",
			expectedIP:  "<nil>",
		},
		{
			limit:       0,
			trusted:     []string{http.HeaderRealIP, http.HeaderXForwardedFor},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1",
			expectedIP:  "1.0.0.1",
		},
	} {
		t.Run(fmt.Sprintf("%s: %s limit=%d", test.headerName, test.headerValue, test.limit), func(t *testing.T) {
			a := azugo.NewTestApp()
			defer a.Stop()

			a.RouterOptions().Proxy.Clear()
			a.RouterOptions().Proxy.Add("*")
			a.RouterOptions().Proxy.TrustedHeaders = test.trusted
			a.RouterOptions().Proxy.ForwardLimit = test.limit
			a.Use(RealIP)

			a.Get("/", func(ctx *azugo.Context) {
				qt.Check(t, qt.Equals(ctx.IP().String(), test.expectedIP))
			})

			a.Start(t)
			defer a.Stop()

			c := a.TestClient()
			resp, err := c.Get("/", c.WithHeader(test.headerName, test.headerValue))
			qt.Assert(t, qt.IsNil(err))
			defer fasthttp.ReleaseResponse(resp)
		})
	}
}

// TestRealIPMiddlewareMultipleHeaderLines covers X-Forwarded-For sent as
// multiple separate header lines (as opposed to one comma-separated value),
// which forwardedFor must join before applying the forward limit.
func TestRealIPMiddlewareMultipleHeaderLines(t *testing.T) {
	a := azugo.NewTestApp()
	defer a.Stop()

	a.RouterOptions().Proxy.Clear()
	a.RouterOptions().Proxy.Add("*")
	a.RouterOptions().Proxy.TrustedHeaders = []string{http.HeaderXForwardedFor}
	a.RouterOptions().Proxy.ForwardLimit = 1
	a.Use(RealIP)

	a.Get("/", func(ctx *azugo.Context) {
		qt.Check(t, qt.Equals(ctx.IP().String(), "1.1.1.1"))
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/",
		c.WithHeader(http.HeaderXForwardedFor, "1.0.0.1"),
		c.WithHeader(http.HeaderXForwardedFor, "1.1.1.1"),
	)
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)
}

// A proxy trusted by address stays trusted after RealIP replaces the remote address with the
// client's, so its forwarded headers are still read.
func TestRealIPKeepsProxyTrust(t *testing.T) {
	a := azugo.NewTestApp()
	a.Start(t)
	t.Cleanup(a.Stop)

	a.UsePriority(RealIP)
	a.Use(CrossOriginProtection())

	opts := a.RouterOptions()
	opts.Proxy.TrustAll = false
	opts.Proxy.TrustedIPs = []net.IP{net.IPv4(127, 0, 0, 1)}
	opts.Proxy.TrustedHeaders = []string{http.HeaderRealIP, http.HeaderXForwardedFor}
	opts.Proxy.ForwardLimit = 1

	var trusted bool

	var tls bool

	var host string

	var ip string

	probe := func(ctx *azugo.Context) {
		trusted = ctx.IsTrustedProxy()
		tls = ctx.IsTLS()
		host = ctx.Host()
		ip = ctx.IP().String()

		ctx.StatusCode(fasthttp.StatusNoContent)
	}
	a.Post("/probe", probe)

	for _, test := range []struct {
		name    string
		peer    net.IP
		trusted bool
		tls     bool
		host    string
		ip      string
	}{
		{name: "trusted proxy", peer: net.IPv4(127, 0, 0, 1), trusted: true, tls: true, host: "app.example", ip: "198.51.100.7"},
		{name: "untrusted peer", peer: net.IPv4(192, 0, 2, 1), host: "edge.internal:8080", ip: "192.0.2.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := new(fasthttp.RequestCtx)
			ctx.Request.Header.SetMethod(fasthttp.MethodPost)
			ctx.Request.SetRequestURI("/probe")
			ctx.Request.Header.SetHost("edge.internal:8080")
			ctx.Request.Header.Set(http.HeaderXForwardedProto, "https")
			ctx.Request.Header.Set(http.HeaderXForwardedHost, "app.example")
			ctx.Request.Header.Set(http.HeaderXForwardedFor, "198.51.100.7")
			ctx.Request.Header.Set(http.HeaderSecFetchSite, "same-origin")
			ctx.SetRemoteAddr(&net.TCPAddr{IP: test.peer})

			a.App.Handler(ctx)

			qt.Assert(t, qt.Equals(ctx.Response.StatusCode(), fasthttp.StatusNoContent))
			qt.Check(t, qt.Equals(trusted, test.trusted))
			qt.Check(t, qt.Equals(tls, test.tls))
			qt.Check(t, qt.Equals(host, test.host))
			qt.Check(t, qt.Equals(ip, test.ip))
		})
	}
}

// CrossOriginProtection accepts a same-origin write from a browser that sends Origin without
// Sec-Fetch-Site through a proxy trusted by address.
func TestRealIPCrossOriginBehindProxy(t *testing.T) {
	a := azugo.NewTestApp()
	a.Start(t)
	t.Cleanup(a.Stop)

	a.UsePriority(RealIP)
	a.Use(CrossOriginProtection())

	opts := a.RouterOptions()
	opts.Proxy.TrustAll = false
	opts.Proxy.TrustedIPs = []net.IP{net.IPv4(127, 0, 0, 1)}
	opts.Proxy.TrustedHeaders = []string{http.HeaderXForwardedFor}
	opts.Proxy.ForwardLimit = 1

	a.Post("/probe", func(ctx *azugo.Context) {
		ctx.StatusCode(fasthttp.StatusNoContent)
	})

	ctx := new(fasthttp.RequestCtx)
	ctx.Request.Header.SetMethod(fasthttp.MethodPost)
	ctx.Request.SetRequestURI("/probe")
	ctx.Request.Header.SetHost("edge.internal:8080")
	ctx.Request.Header.Set(http.HeaderXForwardedProto, "https")
	ctx.Request.Header.Set(http.HeaderXForwardedHost, "app.example")
	ctx.Request.Header.Set(http.HeaderXForwardedFor, "198.51.100.7")
	ctx.Request.Header.Set(http.HeaderOrigin, "https://app.example")
	ctx.SetRemoteAddr(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})

	a.App.Handler(ctx)

	qt.Check(t, qt.Equals(ctx.Response.StatusCode(), fasthttp.StatusNoContent))
}
