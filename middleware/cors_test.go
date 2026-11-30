package middleware

import (
	"testing"

	"azugo.io/azugo"

	"azugo.io/core/http"
	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

func TestCORSHandlerOptions(t *testing.T) {
	a := azugo.NewTestApp()

	a.Use(CORS(a.RouterOptions().CORS.
		SetMethods("GET", "POST").
		SetOrigins("http://1.0.1.0").
		SetHeaders("X-Test-Header")),
	)

	a.Get("/test", func(ctx *azugo.Context) {
		ctx.ContentType(http.ContentTypeJSON)
		ctx.StatusCode(http.StatusOK)
		ctx.Text("Hello, world!")
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/test", c.WithHeader(http.HeaderOrigin, "http://1.0.1.0"))
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)

	methodsHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowMethods))
	qt.Check(t, qt.Equals(methodsHeader, "GET, POST"))

	originHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowOrigin))
	qt.Check(t, qt.Equals(originHeader, "http://1.0.1.0"))

	headersHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowHeaders))
	qt.Check(t, qt.Equals(headersHeader, "X-Test-Header"))
}

func TestCORSHandlerNotAllowed(t *testing.T) {
	a := azugo.NewTestApp()

	a.Use(CORS(&a.RouterOptions().CORS))

	a.Get("/test", func(ctx *azugo.Context) {
		ctx.ContentType(http.ContentTypeJSON)
		ctx.StatusCode(http.StatusOK)
		ctx.Text("Hello, world!")
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/test", c.WithHeader(http.HeaderOrigin, "http://1.0.1.0"))
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)

	methodsHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowMethods))
	qt.Check(t, qt.Equals(methodsHeader, ""))

	originHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowOrigin))
	qt.Check(t, qt.Equals(originHeader, ""))

	headersHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowHeaders))
	qt.Check(t, qt.Equals(headersHeader, ""))
}

func TestCORSHandlerAllowedOriginsAll(t *testing.T) {
	a := azugo.NewTestApp()

	a.Use(CORS(a.RouterOptions().CORS.SetOrigins("*")))

	a.Get("/test", func(ctx *azugo.Context) {
		ctx.ContentType(http.ContentTypeJSON)
		ctx.StatusCode(http.StatusOK)
		ctx.Text("Hello, world!")
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/test", c.WithHeader(http.HeaderOrigin, "http://1.0.1.0"))
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)

	originHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowOrigin))
	qt.Check(t, qt.Equals(originHeader, "http://1.0.1.0"))
}

func TestCORSHandlerOriginDisallowed(t *testing.T) {
	a := azugo.NewTestApp()

	a.Use(CORS(a.RouterOptions().CORS.SetOrigins("http://1.1.1.1")))

	a.Get("/test", func(ctx *azugo.Context) {
		ctx.ContentType(http.ContentTypeJSON)
		ctx.StatusCode(http.StatusOK)
		ctx.Text("Hello, world!")
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/test")
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)

	originHeader := string(resp.Header.Peek(http.HeaderAccessControlAllowOrigin))
	qt.Check(t, qt.Equals(originHeader, ""))
}

func TestCORSHandlerVariesOnOrigin(t *testing.T) {
	a := azugo.NewTestApp()

	a.Use(CORS(a.RouterOptions().CORS.SetOrigins("http://1.1.1.1")))

	a.Get("/test", func(ctx *azugo.Context) {
		ctx.Header.AddVary(http.HeaderAcceptEncoding)
		ctx.Header.AddVary("origin")
		ctx.Text("Hello, world!")
	})
	a.Get("/error", func(ctx *azugo.Context) {
		ctx.Error(azugo.BadRequestError{Description: "bad"})
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()

	for path, origin := range map[string]string{"/test": "", "/error": "http://1.1.1.1"} {
		resp, err := c.Get(path, c.WithHeader(http.HeaderOrigin, origin))
		qt.Assert(t, qt.IsNil(err))

		want := "Origin, Accept-Encoding"
		if path == "/error" {
			want = "Origin"
		}

		qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderVary)), want), qt.Commentf("%s", path))
		fasthttp.ReleaseResponse(resp)
	}
}

func TestCORSHandlerNoOriginsNoVary(t *testing.T) {
	a := azugo.NewTestApp()

	a.Use(CORS(&azugo.CORSOptions{}))

	a.Get("/test", func(ctx *azugo.Context) {
		ctx.Text("Hello, world!")
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/test", c.WithHeader(http.HeaderOrigin, "http://1.1.1.1"))
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderVary)), ""))
}
