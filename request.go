package azugo

import (
	"bytes"
	"context"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"azugo.io/azugo/internal/utils"
	"azugo.io/azugo/user"

	"azugo.io/core"
	"azugo.io/core/http"
	"azugo.io/core/paginator"
	"github.com/oklog/ulid/v2"
	"github.com/valyala/bytebufferpool"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

var (
	protocolHTTP      = []byte("http")
	protocolHTTPS     = []byte("https")
	protocolSeparator = []byte("://")

	nilArgsValuer formKeyValuer = &nilArgs{}
	nilRequestID                = ulid.ULID{}
)

// Context holds the state and helpers for a single HTTP request; it and contexts derived from it
// must not be used after the handler returns, except to wait on Done and read Err. Use Unpooled
// for code that may keep its context longer.
type Context struct {
	noCopy noCopy

	// Base fastHTTP request context
	context *fasthttp.RequestCtx
	// base mirrors context for Value and Deadline, which may run on other goroutines.
	base atomic.Pointer[fasthttp.RequestCtx]
	// peerAddr is the connection's remote address kept by SetRemoteAddr.
	peerAddr net.Addr
	// reqCtx is the effective request context installed via SetContext.
	reqCtx atomic.Pointer[context.Context]
	// reqCtxStop detaches the cancellation bridge installed by SetContext.
	reqCtxStop func() bool

	// bodyLimit overrides the maximum request body size when positive.
	bodyLimit int
	// formFieldLimit overrides the maximum number of URL-encoded form fields when positive.
	formFieldLimit int
	bodyReader     *limitedBody

	// Request lifecycle state, canceled by releaseCtx so that everything
	// derived from this Context ends with the request
	cancelMu   sync.Mutex
	cancelIdle *sync.Cond
	doneCh     atomic.Pointer[chan struct{}]
	ctxErr     error
	afterFuncs map[*func()]struct{}
	// unpooled is the context handed out by Unpooled, detached at release
	unpooled       *unpooledContext
	gen            uint64
	pendingCancels int
	live           bool
	// doneHeld counts Done calls not followed by an AfterFunc registration
	doneHeld atomic.Int64
	// ended marks a finished lifecycle, set before the done channel closes
	ended atomic.Bool
	// touched marks that the lifecycle state above is in use
	touched atomic.Bool

	method       http.Method // HTTP method
	path         string      // HTTP path with the modifications by the configuration -> string copy from pathBuffer
	routerPath   string      // HTTP path as registered in the router
	requestID    ulid.ULID   // Request ID
	requestIDStr string      // Cached string form of the request ID
	traceID      string      // Trace ID of the request's span, set by tracing middleware
	spanID       string      // Span ID of the request's span, set by tracing middleware

	// Core data
	app  *App
	mux  *mux
	user User

	// Logger
	loggerCore   *zap.Logger
	loggerFields []zap.Field
	// logger is materialized lazily from loggerCore and loggerFields on first use.
	logger *zap.Logger

	// alwaysHeaders are response headers re-applied after the response is reset
	// to render an error (registered via Header.SetAlways).
	alwaysHeaders []headerEntry

	// Header access methods
	Header HeaderCtx
	// Cookie access methods
	Cookie CookieCtx
	// Flash carries one-shot state to the next request after redirect.
	Flash FlashCtx
	// Query access methods
	Query QueryCtx
	// Body access methods
	Body BodyCtx
	// Form access methods
	Form FormCtx
	// Route parameters access methods
	Params ParamsCtx
}

func (a *App) acquireCtx(m *mux, path string, c *fasthttp.RequestCtx) *Context {
	var ctx *Context

	v := a.ctxPool.Get()
	if v != nil {
		p, ok := v.(*Context)
		if ok {
			ctx = p
		} else {
			a.ctxPool.Put(v)
		}
	}

	// Heal lifecycle state left behind by a late Done or AfterFunc call that
	// raced the previous release
	if ctx != nil && ctx.touched.Load() && !a.endCtxLifecycle(ctx) {
		ctx = nil
	}

	if ctx == nil {
		ctx = new(Context)
		ctx.app = a
		ctx.loggerFields = make([]zap.Field, 0, 8)
		ctx.Header.ctx = ctx
		ctx.Cookie.ctx = ctx
		ctx.Flash.ctx = ctx
		ctx.Query.ctx = ctx
		ctx.Body.ctx = ctx
		ctx.Form.ctx = ctx
		ctx.Form.form = nilArgsValuer
		ctx.Params.ctx = ctx
	}

	// Set method
	if c != nil {
		ctx.method = http.Method(utils.B2S(c.Request.Header.Method()))
		if u := c.Request.URI(); u != nil {
			ctx.path = utils.B2S(u.Path())
		}
	}

	ctx.routerPath = path

	// Generate request ID in place to avoid ULID escaping to the heap; ignore errors
	ms := ulid.Timestamp(time.Now().UTC())
	_ = ctx.requestID.SetTime(ms)
	_ = a.entropy.MonotonicRead(ms, ctx.requestID[6:])

	// Attach base fastHTTP request context
	ctx.context = c
	ctx.base.Store(c)

	// Attach mux to request context
	ctx.mux = m

	// Set default user as anonymous
	ctx.user = user.Anonymous{}

	// Attach logger to request context
	_ = ctx.ReplaceLogger(a.Log())

	return ctx
}

func (a *App) releaseCtx(ctx *Context) {
	// Untouched requests skip the lifecycle entirely, healed by the next acquireCtx
	reusable := !ctx.touched.Load() || a.endCtxLifecycle(ctx)

	ctx.reset()

	if reusable {
		a.ctxPool.Put(ctx)
	}
}

// endCtxLifecycle cancels everything derived from the Context and restarts its lifecycle state
// for the next occupant, or reports false when a done channel may still be held, as its holder
// must keep seeing Err return non-nil.
func (a *App) endCtxLifecycle(ctx *Context) bool {
	ctx.cancelMu.Lock()

	// Touches after this point belong to the next occupant or to healing
	ctx.touched.Store(false)

	// Bump the generation
	ctx.gen++

	live := ctx.live
	ctx.live = false

	funcs := ctx.afterFuncs
	ctx.afterFuncs = nil

	unpooled := ctx.unpooled
	ctx.unpooled = nil

	ctx.ended.Store(true)

	if ctx.ctxErr == nil {
		if d := ctx.doneCh.Load(); d != nil {
			close(*d)
		}

		ctx.ctxErr = context.Canceled
	}

	ctx.cancelMu.Unlock()

	if live {
		a.ctxLiveMu.Lock()
		delete(a.ctxLive, ctx)
		a.ctxLiveMu.Unlock()
	}

	for f := range funcs {
		(*f)()
	}

	if unpooled != nil {
		unpooled.mu.Lock()
		unpooled.c = nil
		unpooled.mu.Unlock()

		unpooled.cancel(context.Canceled)
	}

	// Wait out concurrently canceling goroutines
	ctx.cancelMu.Lock()

	for ctx.pendingCancels > 0 {
		if ctx.cancelIdle == nil {
			ctx.cancelIdle = sync.NewCond(&ctx.cancelMu)
		}

		ctx.cancelIdle.Wait()
	}

	// Cleared before the check, so a racing Done either is counted or takes the locked path
	ctx.doneCh.Store(nil)

	if ctx.doneHeld.Load() > 0 {
		ctx.cancelMu.Unlock()

		return false
	}

	ctx.ctxErr = nil
	ctx.ended.Store(false)
	ctx.cancelMu.Unlock()

	return true
}

// RequestHandler must process incoming requests.
//
// RequestHandler must call ctx.TimeoutError() before returning
// if it keeps references to ctx and/or its' members after the return.
// Consider wrapping RequestHandler into TimeoutHandler if response time
// must be limited.
type RequestHandler func(ctx *Context)

// Handler is an adapter to process incoming requests using object method.
type Handler interface {
	Handler(ctx *Context)
}

// Handle allows to use object method that implements Handler interface to
// handle incoming requests.
func Handle(h Handler) RequestHandler {
	return h.Handler
}

func (c *Context) reset() {
	if c.reqCtxStop != nil {
		c.reqCtxStop()
		c.reqCtxStop = nil
	}

	c.Form.form.Reset(c)
	c.Form.form = nilArgsValuer
	c.Form.once = sync.Once{}
	c.Form.err = nil
	c.bodyLimit = 0
	c.formFieldLimit = 0
	c.bodyReader = nil
	c.Flash.reset()
	c.user = nil
	c.context = nil
	c.base.Store(nil)
	c.peerAddr = nil

	if c.reqCtx.Load() != nil {
		c.reqCtx.Store(nil)
	}

	c.mux = nil
	c.loggerFields = c.loggerFields[:0]
	c.loggerCore = nil
	c.logger = nil
	c.requestID = nilRequestID
	c.requestIDStr = ""
	c.traceID = ""
	c.spanID = ""
	c.alwaysHeaders = c.alwaysHeaders[:0]
}

// App returns the application.
func (c *Context) App() *App {
	return c.app
}

// Env returns the application environment.
func (c *Context) Env() core.Environment {
	return c.app.Env()
}

// RouterOptions returns the router options.
func (c *Context) RouterOptions() *RouterOptions {
	return c.mux.RouterOptions
}

// Context returns *fasthttp.RequestCtx that carries a deadline
// a cancellation signal, and other values across API boundaries.
func (c *Context) Context() *fasthttp.RequestCtx {
	return c.context
}

// SetReadDeadline sets when reading the rest of the request body times out, replacing the server
// ReadTimeout for this request.
func (c *Context) SetReadDeadline(deadline time.Time) error {
	return c.context.SetReadDeadline(deadline)
}

// SetWriteDeadline sets when writing the response times out, replacing the server WriteTimeout
// for this request.
func (c *Context) SetWriteDeadline(deadline time.Time) error {
	return c.context.SetWriteDeadline(deadline)
}

// Request return the *fasthttp.Request object
// This allows you to use all fasthttp request methods
// https://godoc.org/github.com/valyala/fasthttp#Request
func (c *Context) Request() *fasthttp.Request {
	return &c.context.Request
}

// ID returns the unique request identifier.
func (c *Context) ID() string {
	if c.requestIDStr == "" {
		c.requestIDStr = c.requestID.String()
	}

	return c.requestIDStr
}

// SetTraceContext records the trace and span IDs of the request's span, for tracing middleware.
func (c *Context) SetTraceContext(traceID, spanID string) {
	c.traceID = traceID
	c.spanID = spanID
}

// TraceID returns the trace ID of the request's span.
func (c *Context) TraceID() string {
	return c.traceID
}

// SpanID returns the span ID of the request's span.
func (c *Context) SpanID() string {
	return c.spanID
}

// SetRemoteAddr replaces the request's remote address while IsTrustedProxy keeps judging the
// connection's peer.
func (c *Context) SetRemoteAddr(addr net.Addr) {
	if c.peerAddr == nil {
		c.peerAddr = c.context.RemoteAddr()
	}

	c.context.SetRemoteAddr(addr)
}

// IP returns the client's network IP address.
func (c *Context) IP() net.IP {
	t, ok := c.context.RemoteAddr().(*net.TCPAddr)
	if !ok || t.IP == nil {
		return nil
	}

	return t.IP
}

// Method returns the request method.
func (c *Context) Method() http.Method {
	return c.method
}

// IsTLS returns true if the underlying connection is TLS.
//
// If the request comes from trusted proxy it will use X-Forwarded-Proto header.
func (c *Context) IsTLS() bool {
	if c.IsTrustedProxy() {
		proto := c.forwardedValue(http.HeaderXForwardedProto)
		if bytes.EqualFold(proto, protocolHTTPS) {
			return true
		} else if bytes.EqualFold(proto, protocolHTTP) {
			return false
		}
	}

	return c.context.IsTLS()
}

// origin reports whether a page of this origin sent the request, and whether the browser said at
// all, by Fetch Metadata or, failing that, the Origin header against IsTLS and Host.
func (c *Context) origin() (bool, bool) {
	switch c.Header.Get(http.HeaderSecFetchSite) {
	case "":
	case "same-origin", "none":
		return true, true
	default:
		return false, true
	}

	origin := c.Header.Get(http.HeaderOrigin)
	if origin == "" {
		return false, false
	}

	scheme := "http://"
	if c.IsTLS() {
		scheme = "https://"
	}

	host, ok := strings.CutPrefix(origin, scheme)

	return ok && strings.EqualFold(host, c.Host()), true
}

// IsSameOrigin reports whether the browser vouches that a page of this origin sent the request.
func (c *Context) IsSameOrigin() bool {
	same, known := c.origin()

	return known && same
}

// IsCrossOrigin reports whether the browser marks the request as sent by a page of another origin
// or site.
func (c *Context) IsCrossOrigin() bool {
	same, known := c.origin()

	return known && !same
}

// Host returns requested host.
//
// If the request comes from trusted proxy it will use X-Forwarded-Host header.
func (c *Context) Host() string {
	// Check if custom host is set
	if host := c.mux.Host(); len(host) > 0 {
		return host
	}

	// Use proxy set header
	if c.IsTrustedProxy() {
		if host := c.forwardedValue(http.HeaderXForwardedHost); len(host) > 0 {
			return utils.B2S(host)
		}
	}
	// Detect from request
	return utils.B2S(c.context.Host())
}

// forwardedSkip returns how many leading header values come from untrusted proxies.
func (c *Context) forwardedSkip(values [][]byte) int {
	limit := c.RouterOptions().Proxy.ForwardLimit
	n := 0

	for _, value := range values {
		for elem := range bytes.SplitSeq(value, []byte{','}) {
			if len(bytes.TrimSpace(elem)) > 0 {
				n++
			}
		}
	}

	return max(n-limit, 0)
}

// forwardedValue returns the trusted value of the name request header.
func (c *Context) forwardedValue(name string) []byte {
	if c.RouterOptions().Proxy.ForwardLimit <= 0 {
		return nil
	}

	values := c.context.Request.Header.PeekAll(name)
	skip := c.forwardedSkip(values)

	for _, value := range values {
		for elem := range bytes.SplitSeq(value, []byte{','}) {
			elem = bytes.TrimSpace(elem)
			if len(elem) == 0 {
				continue
			}

			if skip == 0 {
				return elem
			}

			skip--
		}
	}

	return nil
}

// ForwardedPrefix returns the path prefix.
func (c *Context) ForwardedPrefix() string {
	var buf [64]byte

	return string(c.appendForwardedPrefix(buf[:0]))
}

// appendForwardedPrefix appends ForwardedPrefix to dst.
func (c *Context) appendForwardedPrefix(dst []byte) []byte {
	if !c.IsTrustedProxy() || c.RouterOptions().Proxy.ForwardLimit <= 0 {
		return dst
	}

	values := c.context.Request.Header.PeekAll(http.HeaderXForwardedPrefix)
	if len(values) == 0 {
		return dst
	}

	start := len(dst)
	skip := c.forwardedSkip(values)

	for _, value := range values {
		for elem := range bytes.SplitSeq(value, []byte{','}) {
			elem = bytes.TrimSpace(elem)
			if len(elem) == 0 {
				continue
			}

			if skip > 0 {
				skip--

				continue
			}

			elem = bytes.TrimRight(elem, "/")
			if len(elem) == 0 {
				continue
			}

			if elem[0] != '/' {
				return dst[:start]
			}

			for seg := range bytes.SplitSeq(elem[1:], []byte{'/'}) {
				dots := 0
				other := false

				for _, ch := range seg {
					switch {
					case ch == '.':
						dots++
					case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9':
						other = true
					case ch == '-', ch == '_', ch == '~', ch == '!', ch == '$', ch == '&', ch == '\'', ch == '(', ch == ')', ch == '*', ch == '+', ch == '=', ch == ':', ch == '@':
						other = true
					default:
						return dst[:start]
					}
				}

				// Rejects empty and dot segments.
				if !other && dots <= 2 {
					return dst[:start]
				}
			}

			dst = append(dst, elem...)
		}
	}

	return dst
}

// BasePath returns the public base path.
func (c *Context) BasePath() string {
	var buf [128]byte

	b := c.appendForwardedPrefix(buf[:0])
	if len(b) == 0 {
		return c.mux.BasePath()
	}

	return string(append(b, c.mux.BasePath()...))
}

// BaseURL returns the base URL for the request.
func (c *Context) BaseURL() string {
	url := bytebufferpool.Get()
	defer bytebufferpool.Put(url)

	if c.IsTLS() {
		_, _ = url.Write(protocolHTTPS)
	} else {
		_, _ = url.Write(protocolHTTP)
	}

	_, _ = url.Write(protocolSeparator)
	_, _ = url.WriteString(c.Host())
	url.B = c.appendForwardedPrefix(url.B)
	_, _ = url.WriteString(c.mux.BasePath())

	return url.String()
}

// RouterPath returns the registered router path.
func (c *Context) RouterPath() string {
	return c.routerPath
}

// Path returns the path part of the request URL.
func (c *Context) Path() string {
	return c.path
}

// UserAgent returns the client's User-Agent, if sent in the request.
func (c *Context) UserAgent() string {
	return utils.B2S(c.context.Request.Header.UserAgent())
}

// Referer returns the client's Referer, if sent in the request.
func (c *Context) Referer() string {
	return utils.B2S(c.context.Request.Header.Referer())
}

// Protocol returns the HTTP protocol version of the request.
func (c *Context) Protocol() string {
	return utils.B2S(c.context.Request.Header.Protocol())
}

// ContentLength returns the request Content-Length header value.
//
// It may be negative if the request body size is unknown.
func (c *Context) ContentLength() int {
	return c.context.Request.Header.ContentLength()
}

// Time when the request was received by the server.
func (c *Context) Time() time.Time {
	return c.context.Time()
}

// SetUserValue stores the given value (arbitrary object)
// under the given key in context.
//
// The value stored in contex may be obtained by UserValue.
//
// This functionality may be useful for passing arbitrary values between
// functions involved in request processing.
//
// All the values are removed from context after returning from the top
// RequestHandler. Additionally, Close method is called on each value
// implementing io.Closer before removing the value from context.
func (c *Context) SetUserValue(name string, value any) {
	c.context.SetUserValue(name, value)
}

// UserValue returns the value stored via SetUserValue under the given key.
func (c *Context) UserValue(name string) any {
	return c.context.UserValue(name)
}

// MaxPageSize returns the maximum page size.
func (c *Context) MaxPageSize() int {
	if maxPageSize, ok := c.UserValue("__max_page_size").(int); ok {
		return maxPageSize
	}

	return c.App().Config().Paging.MaxPageSize
}

// SetMaxPageSize sets the maximum page size for current context.
// Set to 0 to use the default value from the configuration.
func (c *Context) SetMaxPageSize(maxPageSize int) {
	if maxPageSize <= 0 {
		maxPageSize = c.App().Config().Paging.MaxPageSize
	}

	c.SetUserValue("__max_page_size", maxPageSize)
}

// Paging returns a Paginator with page size from query parameters.
func (c *Context) Paging() *paginator.Paginator {
	page, err := c.Query.Int(paginator.QueryParameterPage)
	if err != nil || page <= 0 {
		page = 1
	}

	pageSize, err := c.Query.Int(paginator.QueryParameterPerPage)
	if err != nil || pageSize <= 0 {
		pageSize = c.App().Config().Paging.DefaultPageSize
	}

	if pageSize > c.MaxPageSize() {
		pageSize = c.MaxPageSize()
	}

	// Cap page so page*pageSize can't overflow (pageSize >= 1 via config validation).
	page = min(page, math.MaxInt/pageSize)

	return paginator.New(page*pageSize, pageSize, page)
}

// IsContentType reports whether the request body is of the media type contentType, ignoring parameters.
func (c *Context) IsContentType(contentType string) bool {
	ct, _, _ := strings.Cut(utils.B2S(c.Request().Header.ContentType()), ";")

	return strings.EqualFold(strings.TrimSpace(ct), contentType)
}

// Accepts checks if provided content type is acceptable for client.
func (c *Context) Accepts(contentType string) bool {
	h := c.Header.Get(http.HeaderAccept)
	if len(h) == 0 {
		return true
	}

	return acceptQuality(h, contentType, true) > 0
}

// AcceptsExplicit checks if provided content type is explicitly acceptable for client.
func (c *Context) AcceptsExplicit(contentType string) bool {
	h := c.Header.Get(http.HeaderAccept)
	if len(h) == 0 {
		return false
	}

	return acceptQuality(h, contentType, false) > 0
}

// acceptQuality returns the q-value of the most specific Accept media range matching contentType,
// or -1 when none matches; */* counts only when anyType is set.
func acceptQuality(accept, contentType string, anyType bool) float64 {
	ctGroup, _, _ := strings.Cut(contentType, "/")

	specificity := 0
	quality := -1.0

	for part := range strings.SplitSeq(accept, ",") {
		mediaRange, params, _ := strings.Cut(part, ";")
		mediaRange = strings.TrimSpace(mediaRange)

		var s int

		switch {
		case strings.EqualFold(mediaRange, contentType):
			s = 3
		case len(mediaRange) == len(ctGroup)+2 && strings.EqualFold(mediaRange[:len(ctGroup)], ctGroup) &&
			strings.HasSuffix(mediaRange, "/*"):
			s = 2
		case anyType && mediaRange == "*/*":
			s = 1
		default:
			continue
		}

		if s <= specificity {
			continue
		}

		specificity = s
		quality = 1

		for param := range strings.SplitSeq(params, ";") {
			param = strings.TrimSpace(param)
			if len(param) < 2 || param[0]|0x20 != 'q' || param[1] != '=' {
				continue
			}

			// An invalid weight is ignored, as fasthttp does for Accept-Encoding
			if q, err := fasthttp.ParseQvalue([]byte(param[2:])); err == nil {
				quality = q
			}

			break
		}
	}

	return quality
}

// SetMaxBodySize overrides the maximum request body size for the current request.
//
// Use Body.Reader, Body.WriteTo or Body.MultipartReader for large uploads
// to avoid buffering the whole body in memory.
func (c *Context) SetMaxBodySize(n int) {
	c.bodyLimit = n
}

// SetMaxFormFields overrides the maximum number of URL-encoded form fields for the current request.
func (c *Context) SetMaxFormFields(n int) {
	c.formFieldLimit = n
}

// maxBodySize returns the effective maximum request body size.
func (c *Context) maxBodySize() int {
	if c.bodyLimit > 0 {
		return c.bodyLimit
	}

	if conf := c.app.Config(); conf != nil && conf.Server != nil && conf.Server.MaxRequestBodySize > 0 {
		return conf.Server.MaxRequestBodySize
	}

	return fasthttp.DefaultMaxRequestBodySize
}

// readBody returns the request body enforcing the body size limit.
func (c *Context) readBody() ([]byte, error) {
	req := c.Request()
	if c.bodyReader != nil && c.bodyReader.read < 0 {
		return nil, RequestEntityTooLargeError{}
	}

	if !req.IsBodyStream() {
		if buf := req.Body(); len(buf) <= c.maxBodySize() {
			return buf, nil
		}

		return nil, RequestEntityTooLargeError{}
	}

	r, err := c.limitedBodyStream()
	if err != nil {
		return nil, err
	}

	buf, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	req.SetBodyRaw(buf)

	return buf, nil
}

// limitedBodyStream returns the streamed request body limited by the body size limit.
func (c *Context) limitedBodyStream() (io.Reader, error) {
	limit := c.maxBodySize()
	if c.Request().Header.ContentLength() > limit || (c.bodyReader != nil && c.bodyReader.read < 0) {
		return nil, RequestEntityTooLargeError{}
	}

	if c.bodyReader == nil {
		c.bodyReader = &limitedBody{r: c.Request().BodyStream()}
	}

	c.bodyReader.limit = int64(limit)

	return c.bodyReader, nil
}

// limitedBody fails with RequestEntityTooLargeError when read past the limit.
type limitedBody struct {
	r     io.Reader
	limit int64
	read  int64 // Negative after the limit is exceeded.
}

func (l *limitedBody) Read(p []byte) (int, error) {
	if l.read < 0 || l.read > l.limit {
		l.read = -1

		return 0, RequestEntityTooLargeError{}
	}

	left := l.limit - l.read
	if int64(len(p)) > left {
		p = p[:left+1]
	}

	n, err := l.r.Read(p)
	if int64(n) > left {
		l.read = -1

		return int(left), RequestEntityTooLargeError{}
	}

	l.read += int64(n)

	if err != nil && err != io.EOF {
		return n, BadRequestError{"unable to read request body", err}
	}

	return n, err
}
