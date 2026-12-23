package azugo

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-quicktest/qt"
	"github.com/lafriks/http2"
	"github.com/valyala/fasthttp"
)

// startHTTP2 serves the test app over TLS with HTTP/2 the way App.Start does
// and returns its base URL and a net/http client that speaks HTTP/2 to it.
func startHTTP2(t *testing.T, a *TestApp) (string, *nethttp.Client) {
	t.Helper()

	server := &fasthttp.Server{
		NoDefaultServerHeader:        true,
		Handler:                      a.Handler,
		StreamRequestBody:            true,
		DisablePreParseMultipartForm: true,
	}
	http2.ConfigureServer(server, http2.ServerConfig{
		PingInterval:         30 * time.Second,
		MaxConcurrentStreams: 256,
	})

	certData, keyData, err := fasthttp.GenerateTestCertificate("localhost")
	qt.Assert(t, qt.IsNil(err))

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	qt.Assert(t, qt.IsNil(err))

	go func() {
		_ = server.ServeTLSEmbed(ln, certData, keyData)
	}()

	transport := &nethttp.Transport{
		ForceAttemptHTTP2: true,
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
	}

	t.Cleanup(func() {
		transport.CloseIdleConnections()

		_ = ln.Close()
	})

	return "https://" + ln.Addr().String(), &nethttp.Client{
		Transport: transport,
		Timeout:   10 * time.Second,
	}
}

func TestHTTP2Requests(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	a.Get("/hello/{name}", func(ctx *Context) {
		ctx.Text("hello " + ctx.Params.String("name"))
	})
	a.Post("/echo", func(ctx *Context) {
		body, err := ctx.Body.ReadAll()
		if err != nil {
			ctx.Error(err)

			return
		}

		ctx.Raw(body)
	})

	base, client := startHTTP2(t, a)

	resp, err := client.Get(base + "/hello/world")
	qt.Assert(t, qt.IsNil(err))
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(resp.ProtoMajor, 2))
	qt.Check(t, qt.Equals(resp.StatusCode, nethttp.StatusOK))
	qt.Check(t, qt.Equals(string(body), "hello world"))

	// larger than one DATA frame and the initial flow-control window
	payload := strings.Repeat("0123456789abcdef", 16<<10)

	echo, err := client.Post(base+"/echo", "application/octet-stream", strings.NewReader(payload))
	qt.Assert(t, qt.IsNil(err))
	defer echo.Body.Close()
	echoed, err := io.ReadAll(echo.Body)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(echo.ProtoMajor, 2))
	qt.Check(t, qt.Equals(echo.StatusCode, nethttp.StatusOK))
	qt.Check(t, qt.Equals(string(echoed), payload))
}

func TestHTTP2ConcurrentHandlers(t *testing.T) {
	const requests = 32

	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	// every handler waits until all of them are running, which only
	// happens when the streams of one connection are served concurrently
	var running sync.WaitGroup

	running.Add(requests)

	a.Get("/wait/{id}", func(ctx *Context) {
		id := ctx.Params.String("id")
		ctx.SetUserValue("id", id)
		running.Done()
		running.Wait()

		ctx.Text(fmt.Sprint(ctx.UserValue("id")))
	})

	base, client := startHTTP2(t, a)

	// the first request opens the connection the others share
	warm, err := client.Get(base + "/missing")
	qt.Assert(t, qt.IsNil(err))
	_ = warm.Body.Close()

	results := make(chan string, requests)

	for i := range requests {
		go func() {
			id := strconv.Itoa(i)

			resp, err := client.Get(base + "/wait/" + id)
			if err != nil {
				results <- err.Error()

				return
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				results <- err.Error()

				return
			}

			if string(body) != id || resp.ProtoMajor != 2 {
				results <- fmt.Sprintf("request %s: got %q over HTTP/%d", id, body, resp.ProtoMajor)

				return
			}

			results <- ""
		}()
	}

	for range requests {
		qt.Check(t, qt.Equals(<-results, ""))
	}
}

func TestHTTP2ProxyStreamsResponse(t *testing.T) {
	received := make(chan struct{})
	upstream := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		if r.URL.Path == "/page" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, "<a href=\"http://%s/x\">", r.Host)

			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write([]byte("first"))
		w.(nethttp.Flusher).Flush()

		select {
		case <-received:
			_, _ = w.Write([]byte("second"))
		case <-time.After(5 * time.Second):
		}
	}))
	defer upstream.Close()
	target, err := url.Parse(upstream.URL)
	qt.Assert(t, qt.IsNil(err))

	a := NewTestApp()
	a.Start(t)
	defer a.Stop()
	a.Proxy("/proxy", ProxyUpstream(target))

	base, client := startHTTP2(t, a)

	resp, err := client.Get(base + "/proxy/file")
	qt.Assert(t, qt.IsNil(err))
	defer resp.Body.Close()
	qt.Check(t, qt.Equals(resp.ProtoMajor, 2))

	// the first chunk arrives while the upstream still holds the rest back
	first := make([]byte, 5)
	_, err = io.ReadFull(resp.Body, first)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(first), "first"))
	close(received)

	rest, err := io.ReadAll(resp.Body)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(string(rest), "second"))

	page, err := client.Get(base + "/proxy/page")
	qt.Assert(t, qt.IsNil(err))
	defer page.Body.Close()
	rewritten, err := io.ReadAll(page.Body)
	qt.Assert(t, qt.IsNil(err))
	qt.Check(t, qt.Equals(page.ProtoMajor, 2))
	qt.Check(t, qt.Equals(string(rewritten), `<a href="https://`+strings.TrimPrefix(base, "https://")+`/proxy/x">`))
}
