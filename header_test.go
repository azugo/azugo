package azugo

import (
	"testing"

	"azugo.io/core/http"
	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

func TestHeaders(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	want := "gopher"

	a.Get("/user", func(ctx *Context) {
		param := ctx.Header.Get("X-USER")
		qt.Check(t, qt.Equals(param, want), qt.Commentf("wrong request header value"))

		ctx.Header.Set("X-Real-User", param)
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithHeader("X-User", want))
	defer fasthttp.ReleaseResponse(resp)

	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.DeepEquals(resp.Header.Peek("X-Real-User"), []byte(want)), qt.Commentf("wrong response header value"))
}

func TestHeaderSetAlwaysSurvivesError(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/fail", func(ctx *Context) {
		ctx.Header.Set("X-Normal", "dropped")
		ctx.Header.SetAlways("X-Always", "kept")

		ctx.Error(BadRequestError{Description: "nope"})
	})

	c := a.TestClient()
	resp, err := c.Get("/fail")
	defer fasthttp.ReleaseResponse(resp)

	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusBadRequest))
	// The normal header is wiped when the response is reset to render the error.
	qt.Check(t, qt.HasLen(string(resp.Header.Peek("X-Normal")), 0))
	// The SetAlways header is preserved across the reset.
	qt.Check(t, qt.Equals(string(resp.Header.Peek("X-Always")), "kept"))
}

func TestHeaderDel(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		param := ctx.Header.Get("X-USER")
		qt.Check(t, qt.Not(qt.HasLen(param, 0)), qt.Commentf("request header value should not be empty"))

		ctx.Header.Del("X-user")

		param = ctx.Header.Get("X-USER")
		qt.Check(t, qt.HasLen(param, 0), qt.Commentf("request header value should be empty"))
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithHeader("X-User", "gopher"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
}

func TestHeaderValues(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		param := ctx.Header.Values("X-Users")

		qt.Check(t, qt.ContentEquals(param, []string{"gopher", "user", "test"}), qt.Commentf("wrong request header values"))

		param = ctx.Header.Values("X-User")

		qt.Check(t, qt.ContentEquals(param, []string{"gopher"}), qt.Commentf("wrong request header values"))
	})

	c := a.TestClient()
	resp, err := c.Get("/user", c.WithHeader("X-Users", "gopher,user"), c.WithHeader("X-Users", "test"), c.WithHeader("X-User", "gopher"))
	defer fasthttp.ReleaseResponse(resp)

	qt.Assert(t, qt.IsNil(err))
}

func TestHeaderAll(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		all := make(map[string]string)
		for key, value := range ctx.Header.All() {
			all[key] = value
		}

		qt.Check(t, qt.Equals(all["X-User"], "gopher"), qt.Commentf("wrong header value in All"))
		qt.Check(t, qt.Equals(all["X-Role"], "admin"), qt.Commentf("wrong header value in All"))

		ordered := make([]string, 0, 2)
		for key, value := range ctx.Header.AllInOrder() {
			if key == "X-User" || key == "X-Role" {
				ordered = append(ordered, key+"="+value)
			}
		}

		qt.Check(t, qt.DeepEquals(ordered, []string{"X-User=gopher", "X-Role=admin"}), qt.Commentf("wrong header order in AllInOrder"))
	})

	c := a.TestClient()
	resp, err := c.Get("/user",
		c.WithHeader("X-User", "gopher"),
		c.WithHeader("X-Role", "admin"))
	defer fasthttp.ReleaseResponse(resp)

	qt.Assert(t, qt.IsNil(err))
}

func TestHeaderAdd(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Header.Set("X-User", "gopher")
		ctx.Header.Add("X-User", "test")
	})

	resp, err := a.TestClient().Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	values := make([]string, 0)
	for key, value := range resp.Header.All() {
		if string(key) == "X-User" {
			values = append(values, string(value))
		}
	}

	qt.Assert(t, qt.ContentEquals(values, []string{"gopher", "test"}), qt.Commentf("wrong response header values"))
}

func TestHeaderAddVaryMergesAllFields(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/test", func(ctx *Context) {
		ctx.Header.Set(http.HeaderVary, "Accept-Encoding")
		ctx.Header.Add(http.HeaderVary, "Accept-Language")
		ctx.Header.AddVary("accept-language")
		ctx.Header.AddVary(http.HeaderOrigin)
		ctx.Text("ok")
	})

	resp, err := a.TestClient().Get("/test")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.DeepEquals(resp.Header.PeekAll(http.HeaderVary), [][]byte{[]byte("Accept-Encoding, Accept-Language, Origin")}))
}

func TestHeaderAddVaryKeepsAllFieldsOnError(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/test", func(ctx *Context) {
		ctx.Header.AddVary(http.HeaderOrigin)
		ctx.Header.Add(http.HeaderVary, "Accept-Language")
		ctx.Error(BadRequestError{Description: "bad"})
	})

	resp, err := a.TestClient().Get("/test")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusBadRequest))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderVary)), "Origin, Accept-Language"))
}
