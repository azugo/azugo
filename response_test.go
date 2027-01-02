package azugo

import (
	"fmt"
	"strings"
	"testing"

	"azugo.io/core/http"
	"azugo.io/core/paginator"
	"github.com/go-quicktest/qt"
	"github.com/goccy/go-json"
	"github.com/valyala/fasthttp"
)

func TestResponseJSON(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		user := &testBodyUser{
			Name: "test",
		}
		ctx.JSON(user)
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	var user testBodyUser
	err = json.Unmarshal(resp.Body(), &user)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(resp.Header.ContentType()), http.ContentTypeJSON))
	qt.Check(t, qt.Equals(user.Name, "test"))
}

// JSON writes the same bytes as json.Marshal, and a pooled body is not shared between responses.
func TestResponseJSONPooledBody(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	value := func(i int) map[string]any {
		return map[string]any{"id": i, "html": "<a href=\"x\">&</a>", "text": strings.Repeat(fmt.Sprint(i), i)}
	}

	a.Get("/json/{id}", func(ctx *Context) {
		i, _ := ctx.Params.Int("id")
		ctx.JSON(value(i))
	})

	c := a.TestClient()
	for i := range 50 {
		resp, err := c.Get(fmt.Sprintf("/json/%d", i))
		qt.Assert(t, qt.IsNil(err))

		want, err := json.Marshal(value(i))
		qt.Assert(t, qt.IsNil(err))
		qt.Check(t, qt.Equals(string(resp.Body()), string(want)))

		fasthttp.ReleaseResponse(resp)
	}
}

// A value JSON cannot encode is an error and leaves no partial body.
func TestResponseJSONEncodeError(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/json", func(ctx *Context) {
		ctx.JSON(map[string]any{"ch": make(chan int)})
	})

	resp, err := a.TestClient().Get("/json")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusInternalServerError))
	qt.Check(t, qt.IsFalse(strings.Contains(string(resp.Body()), `"ch"`)))
}

func TestResponseContentType(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.ContentType(http.ContentTypeXML, "UTF-8")
		ctx.Raw([]byte("<test></test>"))
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.ContentType()), "application/xml; charset=UTF-8"))
	qt.Check(t, qt.Equals(string(resp.Body()), "<test></test>"))
}

func TestResponsePaging(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user/{name}", func(ctx *Context) {
		p := ctx.Paging()
		name := ctx.UserValue("name").(string)

		p = paginator.New(100, p.PageSize(), p.Current())

		ctx.SetPaging(map[string]string{
			"name": name,
		}, p)

		ctx.StatusCode(http.StatusOK)
	})

	c := a.TestClient()
	resp, err := c.Get("/user/test")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderTotalCount)), "100"))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLink)), `<http://test/user/test?page=2&per_page=20>; rel="next",<http://test/user/test?page=5&per_page=20>; rel="last"`))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderAccessControlExposeHeaders)), "X-Total-Count, Link"))

	filtered, err := c.Get("/user/test?page=5&active=true&q=a%0D%0Ab")
	defer fasthttp.ReleaseResponse(filtered)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(filtered.Header.Peek(http.HeaderLink)), `<http://test/user/test?active=true&page=1&per_page=20&q=a%0D%0Ab>; rel="first",<http://test/user/test?active=true&page=4&per_page=20&q=a%0D%0Ab>; rel="prev"`))

	// A query Go cannot parse is kept as the handler read it.
	odd, err := c.Get("/user/test?page=5&q=a;b&r=100%")
	defer fasthttp.ReleaseResponse(odd)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.StringContains(string(odd.Header.Peek(http.HeaderLink)), "q=a%3Bb&r=100%25>; rel=\"prev\""))

	// Links too long for a response header are left out.
	long, err := c.Get("/user/test?page=3&ids=" + strings.Repeat("1,", 500))
	defer fasthttp.ReleaseResponse(long)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(long.Header.Peek(http.HeaderTotalCount)), "100"))
	qt.Check(t, qt.HasLen(long.Header.Peek(http.HeaderLink), 0))
}

func TestResponseRedirect(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect("/next")
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusFound))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/next"))
}

func TestResponseRedirectStatusCode(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.StatusCode(http.StatusPermanentRedirect)
		ctx.Redirect("/next")
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusPermanentRedirect))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/next"))
}

func TestResponseRedirectRejectsOffOriginTargets(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/absolute", func(ctx *Context) { ctx.Redirect("http://evil.example/x") })
	a.Get("/protocol-relative", func(ctx *Context) { ctx.Redirect("//evil.example/x") })
	a.Get("/backslash", func(ctx *Context) { ctx.Redirect(`/\evil.example`) })

	c := a.TestClient()

	for _, path := range []string{"/absolute", "/protocol-relative", "/backslash"} {
		resp, err := c.Get(path)
		qt.Assert(t, qt.IsNil(err))
		qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/"), qt.Commentf("path=%s", path))
		fasthttp.ReleaseResponse(resp)
	}
}

func TestResponseRedirectPrefixesBasePath(t *testing.T) {
	t.Setenv("BASE_PATH", "/app")

	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect("/dashboard")
	})

	c := a.TestClient()
	resp, err := c.Get("/app/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/app/dashboard"))
}

func TestResponseRedirectClampsPathTraversal(t *testing.T) {
	t.Setenv("BASE_PATH", "/app")

	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect("/../../../otherbasepath")
	})

	c := a.TestClient()
	resp, err := c.Get("/app/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/app/otherbasepath"))
}

func TestResponseRedirectPreservesQueryAndFragment(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect("/dashboard?tab=1#section")
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/dashboard?tab=1#section"))
}

func TestResponseRedirectAllowsSameOriginAbsoluteURL(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect(ctx.BaseURL() + "/next")
	})

	tc := a.TestClient()
	resp, err := tc.Get("/user", tc.WithHost("test"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "http://test/next"))
}

func TestResponseRedirectAllowsSameOriginAbsoluteURLWithBasePath(t *testing.T) {
	t.Setenv("BASE_PATH", "/app")

	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect(ctx.BaseURL() + "/next")
	})

	tc := a.TestClient()
	resp, err := tc.Get("/app/user", tc.WithHost("test"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "http://test/app/next"))
}

func TestResponseRedirectRejectsCrossOriginAbsoluteURLWithMatchingPath(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.Redirect("http://evil.example" + ctx.BasePath() + "/next")
	})

	resp, err := a.TestClient().Get("/user", a.TestClient().WithHost("test"))
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/"))
}

func TestResponseRedirectUnsafeAllowsAnyTarget(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/user", func(ctx *Context) {
		ctx.RedirectUnsafe("http://test/")
	})

	c := a.TestClient()
	resp, err := c.Get("/user")
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))

	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusFound))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "http://test/"))
}

func TestRedirectUsesSeeOtherAfterNonGET(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Post("/form", func(ctx *Context) {
		ctx.Redirect("/next")
	})
	a.Post("/explicit", func(ctx *Context) {
		ctx.StatusCode(http.StatusTemporaryRedirect)
		ctx.Redirect("/next")
	})
	a.Head("/probe", func(ctx *Context) {
		ctx.Redirect("/next")
	})

	tc := a.TestClient()

	resp, err := tc.PostForm("/form", nil)
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusSeeOther))
	qt.Check(t, qt.Equals(string(resp.Header.Peek(http.HeaderLocation)), "/next"))

	// A status set beforehand is kept.
	resp2, err := tc.PostForm("/explicit", nil)
	defer fasthttp.ReleaseResponse(resp2)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp2.StatusCode(), http.StatusTemporaryRedirect))

	// HEAD behaves like GET.
	resp3, err := tc.Head("/probe")
	defer fasthttp.ReleaseResponse(resp3)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp3.StatusCode(), http.StatusFound))
}
