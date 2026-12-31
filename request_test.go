package azugo

import (
	"fmt"
	"math"
	"net"
	"net/netip"
	"testing"
	"time"

	"azugo.io/core"
	"azugo.io/core/http"
	"azugo.io/core/paginator"
	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

func TestRequestBasic(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		qt.Check(t, qt.IsNotNil(ctx.App()))
		qt.Check(t, qt.Equals(ctx.Env(), core.EnvironmentProduction))
		qt.Check(t, qt.Equals(ctx.Method(), http.MethodGet))
		qt.Check(t, qt.Equals(ctx.Path(), "/user"))
		qt.Check(t, qt.Equals(ctx.UserAgent(), "test/1.0"))
		qt.Check(t, qt.IsNil(ctx.IP()))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithHeader(http.HeaderUserAgent, "test/1.0"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestTraceContext(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/traced", func(ctx *Context) {
		qt.Check(t, qt.Equals(ctx.TraceID(), ""))
		qt.Check(t, qt.Equals(ctx.SpanID(), ""))

		ctx.SetTraceContext("4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7")

		qt.Check(t, qt.Equals(ctx.TraceID(), "4bf92f3577b34da6a3ce929d0e0e4736"))
		qt.Check(t, qt.Equals(ctx.SpanID(), "00f067aa0ba902b7"))

		ctx.StatusCode(http.StatusOK)
	})

	a.Get("/untraced", func(ctx *Context) {
		// A reused Context does not keep the previous request's trace.
		qt.Check(t, qt.Equals(ctx.TraceID(), ""))
		qt.Check(t, qt.Equals(ctx.SpanID(), ""))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()

	for _, path := range []string{"/traced", "/untraced", "/traced", "/untraced"} {
		resp, err := c.Get(path)
		qt.Assert(t, qt.IsNil(err))
		qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusOK))
		fasthttp.ReleaseResponse(resp)
	}
}

func TestRequestInfo(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	start := time.Now()

	a.Post("/user", func(ctx *Context) {
		qt.Check(t, qt.Equals(ctx.Referer(), "http://test/prev"))
		qt.Check(t, qt.Equals(ctx.Protocol(), "HTTP/1.1"))
		qt.Check(t, qt.Equals(ctx.ContentLength(), 4))
		qt.Check(t, qt.Equals(ctx.Query.Raw(), "filter=all&page=2"))
		qt.Check(t, qt.IsFalse(ctx.Time().Before(start)), qt.Commentf("start time should not be before test start"))
		qt.Check(t, qt.IsTrue(ctx.Header.AcceptsEncoding("gzip")))
		qt.Check(t, qt.IsFalse(ctx.Header.AcceptsEncoding("br")))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Post("/user?filter=all&page=2", []byte("test"),
		c.WithHeader(http.HeaderReferer, "http://test/prev"),
		c.WithHeader(http.HeaderAcceptEncoding, "gzip, deflate"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestBaseURLRoot(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		qt.Check(t, qt.Equals(ctx.BaseURL(), "http://test"))

		ctx.StatusCode(http.StatusOK)
	})

	resp, err := a.TestClient().Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestBaseURLWithBasePath(t *testing.T) {
	a := NewTestApp()
	a.Config().Server.Path = "/test"
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		qt.Check(t, qt.Equals(ctx.BaseURL(), "http://test/test"))

		ctx.StatusCode(http.StatusOK)
	})

	resp, err := a.TestClient().Get("/test/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestTLSBaseURL(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		qt.Check(t, qt.Equals(ctx.BaseURL(), "https://test.local"))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user",
		c.WithHeader(http.HeaderXForwardedProto, "https"),
		c.WithHeader(http.HeaderXForwardedHost, "test.local"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestForwardedPrefix(t *testing.T) {
	a := NewTestApp()
	a.Config().Server.Path = "/app"
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Text(ctx.BaseURL())
	})

	c := a.TestClient()

	for name, tc := range map[string]struct {
		values []string
		want   string
	}{
		"none":              {nil, "http://test/app"},
		"single":            {[]string{"/api/v1"}, "http://test/api/v1/app"},
		"trailing slash":    {[]string{"/api/"}, "http://test/api/app"},
		"root":              {[]string{"/"}, "http://test/app"},
		"list":              {[]string{"/portal, /finance"}, "http://test/finance/app"},
		"repeated":          {[]string{"/portal", "/finance"}, "http://test/finance/app"},
		"client value":      {[]string{"/../attacker", "/gw"}, "http://test/gw/app"},
		"encoded":           {[]string{"/caf%C3%A9"}, "http://test/app"},
		"semicolon":         {[]string{"/a;b"}, "http://test/app"},
		"triple dot":        {[]string{"/..."}, "http://test/.../app"},
		"relative":          {[]string{"api"}, "http://test/app"},
		"protocol relative": {[]string{"//evil.example"}, "http://test/app"},
		"empty segment":     {[]string{"/a//b"}, "http://test/app"},
		"dot dot":           {[]string{"/api/../admin"}, "http://test/app"},
		"encoded dot":       {[]string{"/api/%2e%2E"}, "http://test/app"},
		"bad escape":        {[]string{"/api%2"}, "http://test/app"},
		"encoded slash":     {[]string{"/x%2F..%2fother"}, "http://test/app"},
		"encoded backslash": {[]string{"/x%5c..%5Cother"}, "http://test/app"},
		"query":             {[]string{"/api?x=1"}, "http://test/app"},
		"one invalid":       {[]string{"/portal", "/../x"}, "http://test/app"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := make([]TestClientOption, 0, len(tc.values))
			for _, v := range tc.values {
				opts = append(opts, c.WithHeader(http.HeaderXForwardedPrefix, v))
			}

			resp, err := c.Get("/app/user", opts...)
			defer fasthttp.ReleaseResponse(resp)
			qt.Assert(t, qt.IsNil(err))
			qt.Check(t, qt.Equals(string(resp.Body()), tc.want))
		})
	}
}

func TestRequestForwardedHeadersLimit(t *testing.T) {
	for limit, want := range map[int]string{
		0: "http://test/app",
		1: "http://third.example/c/app",
		2: "https://second.example/b/c/app",
		5: "https://first.example/a/b/c/app",
	} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			a := NewTestApp()
			a.Config().Server.Path = "/app"
			a.RouterOptions().Proxy.ForwardLimit = limit
			a.Start(t)
			defer a.Stop()

			a.Get("/user", func(ctx *Context) {
				ctx.Text(ctx.BaseURL())
			})

			c := a.TestClient()
			resp, err := c.Get("/app/user",
				c.WithHeader(http.HeaderXForwardedProto, "https, HTTPS"),
				c.WithHeader(http.HeaderXForwardedProto, "http"),
				c.WithHeader(http.HeaderXForwardedHost, "first.example, second.example"),
				c.WithHeader(http.HeaderXForwardedHost, "third.example"),
				c.WithHeader(http.HeaderXForwardedPrefix, "/a, /b"),
				c.WithHeader(http.HeaderXForwardedPrefix, "/c"))
			defer fasthttp.ReleaseResponse(resp)
			qt.Assert(t, qt.IsNil(err))
			qt.Check(t, qt.Equals(string(resp.Body()), want))
		})
	}
}

func TestRequestForwardedPrefixUntrustedProxy(t *testing.T) {
	a := NewTestApp()
	a.RouterOptions().Proxy.Clear()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Text(ctx.BaseURL())
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithHeader(http.HeaderXForwardedPrefix, "/api"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(resp.Body()), "http://test"))
}

func TestRequestCustomHost(t *testing.T) {
	a := NewTestApp()
	a.RouterOptions().Host = "test.local"
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		qt.Check(t, qt.Equals(ctx.BaseURL(), "http://test.local"))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithHeader(http.HeaderXForwardedProto, "http"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestIP(t *testing.T) {
	a := NewTestApp()
	a.Use(func(next RequestHandler) RequestHandler {
		return func(ctx *Context) {
			ctx.Context().SetRemoteAddr(net.TCPAddrFromAddrPort(netip.MustParseAddrPort("1.1.1.1:30003")))
			next(ctx)
		}
	})
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		if qt.Check(t, qt.IsNotNil(ctx.IP())) {
			qt.Check(t, qt.Equals(ctx.IP().String(), "1.1.1.1"))
		}

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestPaging(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		p := ctx.Paging()
		qt.Check(t, qt.Equals(p.Current(), 2))
		qt.Check(t, qt.Equals(p.PageSize(), 10))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithQuery(map[string]any{
		paginator.QueryParameterPage:    2,
		paginator.QueryParameterPerPage: 10,
	}))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestDefaultPaging(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		p := ctx.Paging()
		qt.Check(t, qt.Equals(p.Current(), 1))
		qt.Check(t, qt.Equals(p.PageSize(), 20))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestPagingDefaultMaxPageSize(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		p := ctx.Paging()
		qt.Check(t, qt.Equals(p.Current(), 2))
		qt.Check(t, qt.Equals(p.PageSize(), 100))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithQuery(map[string]any{
		paginator.QueryParameterPage:    2,
		paginator.QueryParameterPerPage: 10000,
	}))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestPagingCustomMaxPageSize(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Use(func(next RequestHandler) RequestHandler {
		return func(ctx *Context) {
			ctx.SetMaxPageSize(1000)
			next(ctx)
		}
	})

	a.Get("/user", func(ctx *Context) {
		p := ctx.Paging()
		qt.Check(t, qt.Equals(p.Current(), 2))
		qt.Check(t, qt.Equals(p.PageSize(), 1000))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithQuery(map[string]any{
		paginator.QueryParameterPage:    2,
		paginator.QueryParameterPerPage: 10000,
	}))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestPagingPageOverflow(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		p := ctx.Paging()
		qt.Check(t, qt.Equals(p.Current(), math.MaxInt/20))
		qt.Check(t, qt.Equals(p.PageSize(), 20))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithQuery(map[string]any{
		paginator.QueryParameterPage:    math.MaxInt,
		paginator.QueryParameterPerPage: 20,
	}))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestIsContentType(t *testing.T) {
	for header, want := range map[string]bool{
		"application/json":                  true,
		"application/json; charset=utf-8":   true,
		"Application/JSON ;charset=utf-8":   true,
		"application/json-seq":              false,
		"application/x-www-form-urlencoded": false,
		"":                                  false,
	} {
		t.Run(header, func(t *testing.T) {
			a := NewTestApp()
			a.Post("/", func(ctx *Context) {
				qt.Check(t, qt.Equals(ctx.IsContentType(http.ContentTypeJSON), want))
			})
			a.Start(t)
			defer a.Stop()

			c := a.TestClient()

			resp, err := c.Post("/", []byte("{}"), c.WithHeader("Content-Type", header))
			defer fasthttp.ReleaseResponse(resp)
			qt.Assert(t, qt.IsNil(err))
			qt.Check(t, qt.Equals(resp.StatusCode(), 200))
		})
	}
}

func TestRequestAccepts(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/test", func(ctx *Context) {
		qt.Check(t, qt.IsTrue(ctx.Accepts(http.ContentTypeJSON)))
		qt.Check(t, qt.IsTrue(ctx.Accepts(http.ContentTypeTextHTML)))
		qt.Check(t, qt.IsTrue(ctx.Accepts(http.ContentTypeXML)))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/test", c.WithHeader(http.HeaderAccept, "application/json, text/*; q=0.5, */*; q=0.1"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestRequestAcceptsExplicit(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/test", func(ctx *Context) {
		qt.Check(t, qt.IsTrue(ctx.AcceptsExplicit(http.ContentTypeJSON)))
		qt.Check(t, qt.IsTrue(ctx.AcceptsExplicit(http.ContentTypeTextHTML)))
		qt.Check(t, qt.IsFalse(ctx.AcceptsExplicit(http.ContentTypeXML)))

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/test", c.WithHeader(http.HeaderAccept, "application/json, text/*; q=0.5, */*; q=0.1"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestAcceptQuality(t *testing.T) {
	for _, test := range []struct {
		accept   string
		any      bool
		accepted bool
	}{
		{accept: "application/json", any: true, accepted: true},
		{accept: "Application/JSON", any: false, accepted: true},
		{accept: "application/json;q=0", any: true, accepted: false},
		{accept: "application/json; Q=0.000", any: true, accepted: false},
		{accept: "application/json;q=0, */*", any: true, accepted: false},
		{accept: "*/*;q=0, application/json", any: true, accepted: true},
		{accept: "application/*;q=0, */*", any: true, accepted: false},
		{accept: "application/*;q=0.5", any: false, accepted: true},
		{accept: "*/*", any: false, accepted: false},
		{accept: "*/*;q=0.1", any: true, accepted: true},
		{accept: "application/json;q=00", any: true, accepted: true},
		{accept: "text/html, application/xml", any: true, accepted: false},
	} {
		t.Run(test.accept, func(t *testing.T) {
			qt.Check(t, qt.Equals(acceptQuality(test.accept, http.ContentTypeJSON, test.any) > 0, test.accepted))
		})
	}
}

func TestRequestSameAndCrossOrigin(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Post("/form", func(ctx *Context) {
		switch {
		case ctx.IsSameOrigin():
			ctx.Text("same")
		case ctx.IsCrossOrigin():
			ctx.Text("cross")
		default:
			ctx.Text("unknown")
		}
	})

	c := a.TestClient()

	for name, tc := range map[string]struct {
		headers map[string]string
		want    string
	}{
		"no headers":                  {nil, "unknown"},
		"fetch same-origin":           {map[string]string{http.HeaderSecFetchSite: "same-origin"}, "same"},
		"fetch none":                  {map[string]string{http.HeaderSecFetchSite: "none"}, "same"},
		"fetch same-site":             {map[string]string{http.HeaderSecFetchSite: "same-site"}, "cross"},
		"fetch cross-site":            {map[string]string{http.HeaderSecFetchSite: "cross-site"}, "cross"},
		"fetch wins over origin":      {map[string]string{http.HeaderSecFetchSite: "same-origin", http.HeaderOrigin: "http://evil.example"}, "same"},
		"origin matches":              {map[string]string{http.HeaderOrigin: "http://test"}, "same"},
		"origin host case":            {map[string]string{http.HeaderOrigin: "http://TEST"}, "same"},
		"origin other scheme":         {map[string]string{http.HeaderOrigin: "https://test"}, "cross"},
		"origin other host":           {map[string]string{http.HeaderOrigin: "http://evil.example"}, "cross"},
		"origin host prefix":          {map[string]string{http.HeaderOrigin: "http://test.evil.example"}, "cross"},
		"origin null":                 {map[string]string{http.HeaderOrigin: "null"}, "cross"},
		"origin behind trusted proxy": {map[string]string{http.HeaderXForwardedProto: "https", http.HeaderXForwardedHost: "test.local", http.HeaderOrigin: "https://test.local"}, "same"},
		"origin skips proxy scheme":   {map[string]string{http.HeaderXForwardedProto: "https", http.HeaderXForwardedHost: "test.local", http.HeaderOrigin: "http://test.local"}, "cross"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := make([]TestClientOption, 0, len(tc.headers))
			for k, v := range tc.headers {
				opts = append(opts, c.WithHeader(k, v))
			}

			resp, err := c.Post("/form", nil, opts...)
			defer fasthttp.ReleaseResponse(resp)
			qt.Assert(t, qt.IsNil(err))
			qt.Check(t, qt.Equals(string(resp.Body()), tc.want))
		})
	}
}
