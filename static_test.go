package azugo

import (
	"embed"
	"strings"
	"testing"

	"azugo.io/core/http"
	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

//go:embed testdata/*
var testdata embed.FS

//go:embed all:testdata/.output/public
var testdataDotfiles embed.FS

func TestRouterStatic(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	// Test other method than GET (want 308 instead of 301)
	err := a.StaticEmbedded("/", &testdata, StaticDirTrimPrefix("testdata/"), StaticContentReplacer(func(ctx *Context) (string, *strings.Replacer) {
		return "cached-", strings.NewReplacer("{{BASE_URL}}", ctx.BaseURL(), "{{BASE_PATH}}", ctx.BasePath())
	}))
	qt.Assert(t, qt.IsNil(err))

	resp, err := a.TestClient().Call(http.MethodGet, "/index.html", nil)
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusOK))
	qt.Check(t, qt.Equals(string(resp.Header.ContentType()), "text/html; charset=utf-8"))
	qt.Check(t, qt.StringContains(string(resp.Body()), `var baseURL = "http://test";`))
	qt.Check(t, qt.StringContains(string(resp.Body()), `var basePath = "";`))
}

func TestRouterStaticSPARouter(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	// Test other method than GET (want 308 instead of 301)
	err := a.StaticEmbedded("/", &testdata, StaticDirTrimPrefix("testdata/"), StaticSPARouterPath("index.html"), StaticContentReplacer(func(ctx *Context) (string, *strings.Replacer) {
		return "cached-", strings.NewReplacer("{{BASE_URL}}", ctx.BaseURL(), "{{BASE_PATH}}", ctx.BasePath())
	}))
	qt.Assert(t, qt.IsNil(err))

	resp, err := a.TestClient().Call(http.MethodGet, "/", nil)
	defer fasthttp.ReleaseResponse(resp)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusOK))
	qt.Check(t, qt.Equals(string(resp.Header.ContentType()), "text/html; charset=utf-8"))
	qt.Check(t, qt.StringContains(string(resp.Body()), `var baseURL = "http://test";`))
	qt.Check(t, qt.StringContains(string(resp.Body()), `var basePath = "";`))
}

func TestRouterStaticSPARouterInvalidPath(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	// Test other method than GET (want 308 instead of 301)
	err := a.StaticEmbedded("/", &testdata, StaticDirTrimPrefix("testdata/"), StaticSPARouterPath("index.htm"))
	qt.Assert(t, qt.ErrorMatches(err, "static SPA route handler file not found: .*"))
}

func TestRouterStaticDotfiles(t *testing.T) {
	files := map[string]string{
		"/index.html":               "<p>app</p>\n",
		"/assets/app.css":           "body{}\n",
		"/.well-known/security.txt": "Contact: mailto:security@example.com\n",
		"/.gitkeep":                 "",
		"/.env":                     "",
		"/.hidden/file.txt":         "",
	}

	for name, opts := range map[string][]StaticOption{
		"files": {StaticDirTrimPrefix("testdata/.output/public/")},
		"spa":   {StaticDirTrimPrefix("testdata/.output/public/"), StaticSPARouterPath("index.html"), StaticGzipContent()},
	} {
		t.Run(name, func(t *testing.T) {
			a := NewTestApp()
			a.Start(t)
			defer a.Stop()

			qt.Assert(t, qt.IsNil(a.StaticEmbedded("/", &testdataDotfiles, opts...)))

			for path, want := range files {
				resp, err := a.TestClient().Get(path)
				qt.Assert(t, qt.IsNil(err))

				switch {
				case want != "":
					qt.Check(t, qt.Equals(string(resp.Body()), want), qt.Commentf("%s", path))
				case name == "spa":
					// Like any unknown path, left to the SPA.
					qt.Check(t, qt.Equals(string(resp.Body()), files["/index.html"]), qt.Commentf("%s", path))
				default:
					qt.Check(t, qt.Equals(resp.StatusCode(), http.StatusNotFound), qt.Commentf("%s", path))
				}

				fasthttp.ReleaseResponse(resp)
			}
		})
	}
}
