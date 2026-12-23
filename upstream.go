package azugo

import (
	"bytes"
	"crypto/tls"
	"errors"
	"io"
	"net/url"
	"strings"

	"azugo.io/azugo/internal/proxy"

	"azugo.io/core/http"
	"github.com/valyala/bytebufferpool"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
)

type proxyUpstream struct {
	Scheme  []byte
	Host    []byte
	Path    []byte
	BaseURL []byte
}

// Proxy is the proxy handler.
type Proxy struct {
	client  *fasthttp.Client
	options *proxyOptions
	// streamBodyIf streams the upstream responses that are not rewritten.
	streamBodyIf  func(header *fasthttp.ResponseHeader) bool
	upstreamIndex uint
}

// ProxyOption is a proxy option.
type ProxyOption interface {
	apply(opts *proxyOptions)
}

type proxyOptions struct {
	BasePath           string
	InsecureSkipVerify bool
	BodyRewriter       *proxy.BodyRewriter
	Upstream           []*proxyUpstream
}

// ProxyUpstreamInsecureSkipVerify skips TLS certificate verification for upstream request.
type ProxyUpstreamInsecureSkipVerify bool

func (o ProxyUpstreamInsecureSkipVerify) apply(opts *proxyOptions) {
	opts.InsecureSkipVerify = bool(o)
}

type bodyRewriterRule struct {
	from, to string
}

func (o *bodyRewriterRule) apply(opts *proxyOptions) {
	opts.BodyRewriter.AddReplace([]byte(o.from), []byte(o.to))
}

// ProxyUpstreamBodyReplaceText replaces text in the response body.
func ProxyUpstreamBodyReplaceText(from, to string) ProxyOption {
	return &bodyRewriterRule{from, to}
}

// ProxyUpstreamBodyReplaceURL replaces URL in the response body.
type ProxyUpstreamBodyReplaceURL bool

func (o ProxyUpstreamBodyReplaceURL) apply(opts *proxyOptions) {
	opts.BodyRewriter.RewriteBaseURL = bool(o)
}

// ProxyUpstreamBodyRewriteLimit is the largest decoded body the proxy rewrites, 32 MiB by default;
// 0 means no limit.
type ProxyUpstreamBodyRewriteLimit int

func (o ProxyUpstreamBodyRewriteLimit) apply(opts *proxyOptions) {
	opts.BodyRewriter.MaxBodySize = int(o)
}

type proxyUpstreams []*proxyUpstream

func (o proxyUpstreams) apply(opts *proxyOptions) {
	opts.Upstream = append(opts.Upstream, o...)
}

// ProxyUpstream adds one or more upstream URLs.
// Request paths retain their original escaping and are not normalized.
func ProxyUpstream(upstream ...*url.URL) ProxyOption {
	upstr := make(proxyUpstreams, len(upstream))
	for i, v := range upstream {
		upstr[i] = &proxyUpstream{
			Scheme:  []byte(v.Scheme),
			Host:    []byte(v.Host),
			Path:    []byte(strings.TrimRight(v.EscapedPath(), "/")),
			BaseURL: []byte(strings.TrimRight(v.String(), "/")),
		}
	}

	return upstr
}

// newUpstreamProxy creates a new proxy handler.
func (m *mux) newUpstreamProxy(basePath string, options ...ProxyOption) *Proxy {
	opt := &proxyOptions{
		BasePath:           strings.TrimRight(basePath, "/"),
		InsecureSkipVerify: true,
		BodyRewriter:       proxy.NewBodyRewriter(),
	}

	for _, option := range options {
		option.apply(opt)
	}

	return &Proxy{
		client: &fasthttp.Client{
			NoDefaultUserAgentHeader: true,
			StreamResponseBody:       true,
			DisablePathNormalizing:   true,
			TLSConfig: &tls.Config{
				//nolint:gosec
				InsecureSkipVerify: opt.InsecureSkipVerify,
			},
			ReadBufferSize:  m.app.ServerOptions.ResponseWriteBufferSize,
			WriteBufferSize: m.app.ServerOptions.RequestReadBufferSize,
		},
		options:      opt,
		streamBodyIf: opt.BodyRewriter.Passthrough,
	}
}

// Handler implements azugo.Handler to handle incoming request.
func (p *Proxy) Handler(ctx *Context) {
	if len(p.options.Upstream) == 0 {
		ctx.StatusCode(http.StatusBadGateway)
		ctx.Text(http.StatusMessage(http.StatusBadGateway))

		return
	}

	// This is not thread safe but we don't care if multiple requests goes to the same upstream.
	p.upstreamIndex = (p.upstreamIndex + 1) % uint(len(p.options.Upstream))
	upstream := p.options.Upstream[p.upstreamIndex]

	// Copy request from original
	req := fasthttp.AcquireRequest()
	defer fasthttp.ReleaseRequest(req)

	ctx.Request().CopyTo(req)

	if ctx.Request().IsBodyStream() {
		if ctx.bodyReader != nil && ctx.bodyReader.read > 0 {
			ctx.Error(BadRequestError{Description: "request body already consumed"})

			return
		}

		body, err := ctx.Body.Reader()
		if err != nil {
			ctx.Error(err)

			return
		}

		length := ctx.Request().Header.ContentLength()
		req.SetBodyStream(&proxyBodyReader{reader: body, remaining: int64(length)}, length)
	}

	resp := ctx.Response()

	uri := bytebufferpool.Get()
	defer bytebufferpool.Put(uri)

	path := string(ctx.Request().URI().PathOriginal())

	basePath := ctx.mux.BasePath()
	if len(basePath) > 0 && len(path) >= len(basePath) && strings.EqualFold(path[:len(basePath)], basePath) {
		path = path[len(basePath):]
		if len(path) == 0 || path[0] != '/' {
			path = "/" + path
		}
	}

	_, _ = uri.Write(upstream.Path)
	_, _ = uri.WriteString(strings.TrimPrefix(path, p.options.BasePath))

	req.URI().SetPathBytes(uri.Bytes())
	req.URI().SetQueryStringBytes(ctx.Request().URI().QueryString())
	req.URI().SetSchemeBytes(upstream.Scheme)
	req.SetHostBytes(upstream.Host)

	// Downgrade HTTP/2 to HTTP/1.1
	if ctx.IsTLS() && bytes.Equal(req.Header.Protocol(), []byte("HTTP/2")) {
		req.Header.SetProtocolBytes([]byte("HTTP/1.1"))
	}

	proxy.StripHeaders(&req.Header)

	resp.StreamBodyIf = p.streamBodyIf

	ctx.captureAlwaysHeaders()

	err := p.client.Do(req, resp)

	ctx.applyAlwaysHeaders()

	if err != nil {
		var badRequest BadRequestError
		if errors.As(err, &badRequest) || errors.Is(err, RequestEntityTooLargeError{}) {
			ctx.Error(err)

			return
		}

		ctx.Log().With(zap.Error(err)).Warn("proxy upstream failed")
		ctx.StatusCode(http.StatusBadGateway)
		ctx.Text(http.StatusMessage(http.StatusBadGateway))

		return
	}

	proxy.StripHeaders(&resp.Header)
	proxy.RewriteCookies(ctx.IsTLS(), ctx.Host(), resp)

	if p.options.BodyRewriter != nil && p.options.BodyRewriter.Enabled() {
		p.options.BodyRewriter.RewriteResponse(append([]byte(ctx.BaseURL()), []byte(p.options.BasePath)...), upstream.BaseURL, resp)
	}
}

// proxyBodyReader preserves errors returned with data for fasthttp's chunked writer.
type proxyBodyReader struct {
	reader    io.Reader
	remaining int64
	err       error
}

func (r *proxyBodyReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}

	n, err := r.reader.Read(p)
	if r.remaining >= 0 {
		r.remaining -= int64(n)
		if err == io.EOF && r.remaining > 0 {
			err = BadRequestError{"unable to read request body", io.ErrUnexpectedEOF}
		}
	}

	if n > 0 && err != nil {
		r.err = err

		return n, nil //nolint:nilerr // Deliver the error on the next read, after the data.
	}

	return n, err
}
