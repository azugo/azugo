package proxy

import (
	"bytes"

	"azugo.io/core/http"
	"github.com/valyala/bytebufferpool"
	"github.com/valyala/fasthttp"
)

var (
	contentEncodingGzip    = []byte("gzip")
	contentEncodingXGzip   = []byte("x-gzip")
	contentEncodingDeflate = []byte("deflate")
	contentEncodingBr      = []byte("br")
	contentEncodingZstd    = []byte("zstd")
	contentEncodingIdent   = []byte("identity")
)

var (
	contentTypePlain  = []byte(http.ContentTypeTextPlain)
	contentTypeHTML   = []byte(http.ContentTypeTextHTML)
	contentTypeCSS    = []byte("text/css")
	contentTypeJS     = []byte("text/javascript")
	contentTypeJSAlt  = []byte("application/javascript")
	contentTypeJSXAlt = []byte("application/x-javascript")
	contentTypeJSON   = []byte(http.ContentTypeJSON)
	contentTypeXML    = []byte(http.ContentTypeXML)
	contentTypeXHTML  = []byte("application/xhtml")
)

type replacePair struct {
	from, to []byte
}

// BodyRewriter rewrites response bodies for proxied requests.
type BodyRewriter struct {
	contentTypes [][]byte
	replaceRules []*replacePair

	BasePath       string
	RewriteBaseURL bool
	// MaxBodySize is the largest decoded body that is rewritten; 0 means no limit.
	MaxBodySize int
}

// NewBodyRewriter creates a new BodyRewriter.
func NewBodyRewriter() *BodyRewriter {
	return &BodyRewriter{
		contentTypes: [][]byte{
			contentTypePlain,
			contentTypeHTML,
			contentTypeCSS,
			contentTypeJS,
			contentTypeJSAlt,
			contentTypeJSXAlt,
			contentTypeJSON,
			contentTypeXML,
			contentTypeXHTML,
		},
		RewriteBaseURL: true,
		MaxBodySize:    32 * 1024 * 1024, // 32 MiB
		replaceRules:   make([]*replacePair, 0),
	}
}

var responseBodyPool bytebufferpool.Pool

// AddReplace adds a replacement in response body from upstream.
func (r *BodyRewriter) AddReplace(from, to []byte) {
	if r.replaceRules == nil {
		r.replaceRules = make([]*replacePair, 0, 1)
	}

	r.replaceRules = append(r.replaceRules, &replacePair{from, to})
}

func setEncodedBody(resp *fasthttp.Response, body []byte) {
	if len(body) == 0 {
		resp.ResetBody()

		return
	}

	w := responseBodyPool.Get()
	defer responseBodyPool.Put(w)

	enc := resp.Header.ContentEncoding()

	switch {
	case bytes.EqualFold(enc, contentEncodingGzip), bytes.EqualFold(enc, contentEncodingXGzip):
		w.B = fasthttp.AppendGzipBytes(w.B[:0], body)
	case bytes.EqualFold(enc, contentEncodingDeflate):
		w.B = fasthttp.AppendDeflateBytes(w.B[:0], body)
	case bytes.EqualFold(enc, contentEncodingBr):
		w.B = fasthttp.AppendBrotliBytes(w.B[:0], body)
	case bytes.EqualFold(enc, contentEncodingZstd):
		w.B = fasthttp.AppendZstdBytes(w.B[:0], body)
	default:
		resp.SetBody(body)

		return
	}

	resp.SetBody(w.B)
}

func trimScheme(url []byte) []byte {
	i := bytes.IndexByte(url, ':')
	if i == -1 {
		return url
	}

	return url[i+1:]
}

// Enabled checks if the rewriter is enabled.
func (r *BodyRewriter) Enabled() bool {
	return len(r.replaceRules) > 0 || r.RewriteBaseURL
}

// Passthrough checks if a response with the given header is left as it is.
func (r *BodyRewriter) Passthrough(header *fasthttp.ResponseHeader) bool {
	if !r.Enabled() {
		return true
	}

	ct := header.ContentType()

	for _, ctb := range r.contentTypes {
		if len(ct) >= len(ctb) && bytes.EqualFold(ct[:len(ctb)], ctb) {
			return false
		}
	}

	return true
}

// RewriteResponse rewrites response body.
func (r *BodyRewriter) RewriteResponse(baseURL, upstream []byte, resp *fasthttp.Response) {
	if resp.IsBodyStream() || r.Passthrough(&resp.Header) {
		return
	}

	var body []byte

	if enc := resp.Header.ContentEncoding(); len(enc) == 0 || bytes.EqualFold(enc, contentEncodingIdent) {
		body = resp.Body()
		if r.MaxBodySize > 0 && len(body) > r.MaxBodySize {
			return
		}
	} else {
		var err error

		body, err = resp.BodyUncompressedWithLimit(r.MaxBodySize)
		if err != nil {
			return
		}
	}

	if len(body) == 0 {
		return
	}

	for _, v := range r.replaceRules {
		body = bytes.ReplaceAll(body, v.from, v.to)
	}

	if r.RewriteBaseURL {
		baseURL = bytes.TrimRight(baseURL, "/")
		upstream = bytes.TrimRight(upstream, "/")
		body = bytes.ReplaceAll(body, upstream, baseURL)
		body = bytes.ReplaceAll(body, trimScheme(upstream), trimScheme(baseURL))
	}

	setEncodedBody(resp, body)
}
