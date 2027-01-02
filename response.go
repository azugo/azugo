package azugo

import (
	"io"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"

	"azugo.io/core/http"
	"azugo.io/core/paginator"
	"github.com/goccy/go-json"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

// Response return the *fasthttp.Response object
// This allows you to use all fasthttp response methods
// https://godoc.org/github.com/valyala/fasthttp#Response
func (c *Context) Response() *fasthttp.Response {
	return &c.context.Response
}

// StatusCode sets the HTTP status code for the response.
// This method is chainable.
func (c *Context) StatusCode(status int) {
	c.context.Response.SetStatusCode(status)
}

// ContentType sets the Content-Type header for the response with optionally setting charset if provided.
// This method is chainable.
func (c *Context) ContentType(contentType string, charset ...string) {
	if len(charset) > 0 {
		c.Response().Header.SetContentType(contentType + "; charset=" + charset[0])
	} else {
		c.Response().Header.SetContentType(contentType)
	}
}

// Redirect the request to target: either a bare path, prefixed with BasePath() or an absolute
// URL matching the current app base URL. Unless a redirect status was already set, GET and
// HEAD requests answer 302 (Found) and every other method 303 (See Other), so a form POST
// is always followed by a GET.
func (c *Context) Redirect(target string) {
	c.RedirectUnsafe(c.sanitizeRedirect(target))
}

// RedirectUnsafe redirects the request to a given URL, choosing the status like Redirect.
func (c *Context) RedirectUnsafe(url string) {
	if !http.StatusCodeIsRedirect(c.Response().StatusCode()) {
		status := http.StatusFound
		if c.method != http.MethodGet && c.method != http.MethodHead {
			status = http.StatusSeeOther
		}

		c.StatusCode(status)
	}

	c.Header.Set(http.HeaderLocation, url)
}

// sanitizeRedirect resolves target to a same-origin URL/path safe for Redirect to use.
func (c *Context) sanitizeRedirect(target string) string {
	fallback := c.BasePath() + "/"

	if target == "" || strings.ContainsRune(target, '\\') {
		return fallback
	}

	u, err := url.Parse(target)
	if err != nil {
		return fallback
	}

	if u.Path == "" {
		u.Path = "/"
	} else {
		u.Path = path.Clean(u.Path)
	}

	switch {
	case u.Scheme == "" && u.Host == "" && strings.HasPrefix(target, "/") && !strings.HasPrefix(target, "//"):
		return c.BasePath() + u.String()
	case u.Scheme != "" && u.Host != "" && c.isCurrentOrigin(u):
		return u.String()
	default:
		return fallback
	}
}

// isCurrentOrigin reports whether u's scheme and host match the current request's, as
// reflected by BaseURL().
func (c *Context) isCurrentOrigin(u *url.URL) bool {
	base, err := url.Parse(c.BaseURL())

	return err == nil && strings.EqualFold(u.Scheme, base.Scheme) && strings.EqualFold(u.Host, base.Host)
}

// jsonBodyMaxPooled is the largest JSON body buffer returned to the pool.
const jsonBodyMaxPooled = 64 << 10

// jsonBody is a pooled JSON response body, released once the response is written.
type jsonBody struct {
	buf     []byte
	enc     *json.Encoder
	release func()
}

func (b *jsonBody) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)

	return len(p), nil
}

var jsonBodyPool sync.Pool

// JSON serializes the given struct as JSON and sets it as the response body, which is pooled and
// must not be kept after the response is written.
func (c *Context) JSON(obj any) {
	c.Response().Header.SetContentTypeBytes(contentTypeJSON)

	b, ok := jsonBodyPool.Get().(*jsonBody)
	if !ok {
		b = &jsonBody{}
		b.enc = json.NewEncoder(b)
		b.release = func() {
			if cap(b.buf) <= jsonBodyMaxPooled {
				b.buf = b.buf[:0]
				jsonBodyPool.Put(b)
			}
		}
	}

	if err := b.enc.Encode(obj); err != nil {
		b.release()
		c.Error(err)

		return
	}

	// Encode ends the value with a newline
	c.Response().SetBodyRaw(b.buf[:len(b.buf)-1])
	c.Response().SetCompletionCallback(b.release)
}

// Text sets the response body to the given text.
func (c *Context) Text(text string) {
	c.Response().Header.SetContentTypeBytes(contentTypeText)
	c.Response().SetBodyString(text)
}

// Stream sets the response body to the given stream.
//
// Close() is called after finishing reading all body data if it implements io.Closer.
func (c *Context) Stream(r io.Reader) {
	c.Response().SetBodyStream(r, -1)
}

// Raw sets response body, but without copying it.
//
// WARNING: From this point onward the body argument must not be changed.
func (c *Context) Raw(data []byte) {
	c.Response().SetBodyRaw(data)
}

// Error return the error response. Calls either custom ErrorHandler or default if not specified.
func (c *Context) Error(err error) {
	c.mux.HandleError(c, err, false)
}

// NotFound returns an not found response. Calls either custom NotFound or default if not specified.
func (c *Context) NotFound() {
	c.Response().Reset()
	c.mux.HandleNotFound(c)
}

// maxLinkHeader is the length above which the Link header is left out, as proxies and clients commonly
// limit all response headers to 4 KB.
const maxLinkHeader = 2048

// SetPaging sets pagination headers and metadata on the response. The Link header is left out when the
// request query makes it too long.
func (c *Context) SetPaging(values map[string]string, paginator *paginator.Paginator) {
	c.Header.Set(http.HeaderTotalCount, strconv.Itoa(paginator.Total()))
	c.Header.AppendAccessControlExposeHeaders(http.HeaderTotalCount)

	route := c.RouterPath()
	if len(route) == 0 {
		return
	}

	for k, v := range values {
		route = strings.Replace(route, "{"+k+"}", url.PathEscape(v), 1)
	}

	curl, err := url.Parse(c.BaseURL() + route)
	if err != nil {
		c.Log().Error("Failed to prepare paging header", zap.Error(err))

		return
	}

	// The links keep the request's filters; the page parameters are replaced.
	query := make(url.Values)
	for k, v := range c.Request().URI().QueryArgs().All() {
		query.Add(string(k), string(v))
	}

	curl.RawQuery = query.Encode()

	paginator.SetURL(curl)

	links := strings.Join(paginator.Links(), ",")
	if links != "" && len(links) <= maxLinkHeader {
		c.Header.Set(http.HeaderLink, links)
		c.Header.AppendAccessControlExposeHeaders(http.HeaderLink)
	}
}
