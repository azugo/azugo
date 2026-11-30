package middleware

import (
	"fmt"
	"testing"

	"azugo.io/azugo"

	"azugo.io/core/http"
	"github.com/go-quicktest/qt"
	"github.com/valyala/fasthttp"
)

func TestRealIPMiddleware(t *testing.T) {
	for _, test := range []struct {
		name        string
		limit       int
		trusted     []string
		headerName  string
		headerValue string
		expectedIP  string
	}{
		{
			limit:       1,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       1,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1, 1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       1,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1,1.1.1.1",
			expectedIP:  "1.1.1.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderRealIP, http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1,1.1.1.1",
			expectedIP:  "1.0.0.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderRealIP, http.HeaderXForwardedFor},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1",
			expectedIP:  "1.0.0.1",
		},
		{
			limit:       2,
			trusted:     []string{"CF-Connecting-IP"},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1",
			expectedIP:  "<nil>",
		},
		{
			limit:       2,
			trusted:     []string{"CF-Connecting-IP"},
			headerName:  "CF-Connecting-IP",
			headerValue: "1.0.0.1",
			expectedIP:  "1.0.0.1",
		},
		{
			limit:       2,
			trusted:     []string{http.HeaderRealIP},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1, 1.1.1.1",
			expectedIP:  "<nil>",
		},
		{
			limit:       0,
			trusted:     []string{http.HeaderXForwardedFor},
			headerName:  http.HeaderXForwardedFor,
			headerValue: "1.0.0.1, 1.1.1.1",
			expectedIP:  "<nil>",
		},
		{
			limit:       0,
			trusted:     []string{http.HeaderRealIP, http.HeaderXForwardedFor},
			headerName:  http.HeaderRealIP,
			headerValue: "1.0.0.1",
			expectedIP:  "1.0.0.1",
		},
	} {
		t.Run(fmt.Sprintf("%s: %s limit=%d", test.headerName, test.headerValue, test.limit), func(t *testing.T) {
			a := azugo.NewTestApp()
			defer a.Stop()

			a.RouterOptions().Proxy.Clear()
			a.RouterOptions().Proxy.Add("*")
			a.RouterOptions().Proxy.TrustedHeaders = test.trusted
			a.RouterOptions().Proxy.ForwardLimit = test.limit
			a.Use(RealIP)

			a.Get("/", func(ctx *azugo.Context) {
				qt.Check(t, qt.Equals(ctx.IP().String(), test.expectedIP))
			})

			a.Start(t)
			defer a.Stop()

			c := a.TestClient()
			resp, err := c.Get("/", c.WithHeader(test.headerName, test.headerValue))
			qt.Assert(t, qt.IsNil(err))
			defer fasthttp.ReleaseResponse(resp)
		})
	}
}

// TestRealIPMiddlewareMultipleHeaderLines covers X-Forwarded-For sent as
// multiple separate header lines (as opposed to one comma-separated value),
// which forwardedFor must join before applying the forward limit.
func TestRealIPMiddlewareMultipleHeaderLines(t *testing.T) {
	a := azugo.NewTestApp()
	defer a.Stop()

	a.RouterOptions().Proxy.Clear()
	a.RouterOptions().Proxy.Add("*")
	a.RouterOptions().Proxy.TrustedHeaders = []string{http.HeaderXForwardedFor}
	a.RouterOptions().Proxy.ForwardLimit = 1
	a.Use(RealIP)

	a.Get("/", func(ctx *azugo.Context) {
		qt.Check(t, qt.Equals(ctx.IP().String(), "1.1.1.1"))
	})

	a.Start(t)
	defer a.Stop()

	c := a.TestClient()
	resp, err := c.Get("/",
		c.WithHeader(http.HeaderXForwardedFor, "1.0.0.1"),
		c.WithHeader(http.HeaderXForwardedFor, "1.1.1.1"),
	)
	qt.Assert(t, qt.IsNil(err))
	defer fasthttp.ReleaseResponse(resp)
}
