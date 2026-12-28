package proxy

import (
	"bytes"
	"testing"

	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

func TestRewriteResponseDecodesEveryCoding(t *testing.T) {
	plain := []byte(`{"url":"http://upstream/a"}`)

	for enc, compress := range map[string]func([]byte, []byte) []byte{
		"":         func(dst, src []byte) []byte { return append(dst, src...) },
		"Identity": func(dst, src []byte) []byte { return append(dst, src...) },
		"gzip":     fasthttp.AppendGzipBytes,
		"GZIP":     fasthttp.AppendGzipBytes,
		"x-gzip":   fasthttp.AppendGzipBytes,
		"deflate":  fasthttp.AppendDeflateBytes,
		"br":       fasthttp.AppendBrotliBytes,
		"zstd":     fasthttp.AppendZstdBytes,
	} {
		resp := fasthttp.AcquireResponse()
		resp.Header.SetContentType("Application/JSON")
		resp.Header.SetContentEncoding(enc)
		resp.SetBody(compress(nil, plain))

		NewBodyRewriter().RewriteResponse([]byte("https://public/x"), []byte("http://upstream"), resp)

		body := resp.Body()
		if enc != "Identity" {
			var err error

			body, err = resp.BodyUncompressed()
			qt.Assert(t, qt.IsNil(err), qt.Commentf("%q", enc))
		}

		qt.Check(t, qt.Equals(string(body), `{"url":"https://public/x/a"}`), qt.Commentf("%q", enc))
		fasthttp.ReleaseResponse(resp)
	}
}

func TestRewriteResponseSkipsBodyOverLimit(t *testing.T) {
	compressed := fasthttp.AppendGzipBytes(nil, bytes.Repeat([]byte("http://upstream "), 1<<16))

	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseResponse(resp)
	resp.Header.SetContentType("text/plain")
	resp.Header.SetContentEncoding("gzip")
	resp.SetBody(compressed)

	r := NewBodyRewriter()
	r.MaxBodySize = 64 << 10
	r.RewriteResponse([]byte("https://public"), []byte("http://upstream"), resp)

	qt.Check(t, qt.DeepEquals(resp.Body(), compressed))
}

func TestRewriteResponseSkipsPlainBodyOverLimit(t *testing.T) {
	plain := bytes.Repeat([]byte("http://upstream "), 1<<12)

	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseResponse(resp)
	resp.Header.SetContentType("text/plain")
	resp.SetBody(plain)

	r := NewBodyRewriter()
	r.MaxBodySize = 1024
	r.RewriteResponse([]byte("https://public"), []byte("http://upstream"), resp)

	qt.Check(t, qt.DeepEquals(resp.Body(), plain))
}
