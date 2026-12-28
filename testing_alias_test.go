package azugo

import (
	"strings"
	"testing"

	"azugo.io/core/http"
	"github.com/go-quicktest/qt"
)

type aliasRecord struct {
	Name   string
	owned  string
	Tags   []string
	Raw    []byte
	ByName map[string]*aliasRecord
	Any    any
	Next   *aliasRecord
	Sizes  []int
}

func TestRequestAliases(t *testing.T) {
	a := NewTestApp()
	a.Start(t)
	defer a.Stop()

	var aliased []string

	var owned []string

	a.Post("/items/{id}", func(ctx *Context) {
		name, _ := ctx.Query.String("name")
		tag := ctx.Header.Get("X-Tag")
		agent := ctx.UserAgent()
		body, _ := ctx.Body.Bytes()

		kept := &aliasRecord{
			Name:  name,
			owned: strings.Clone(name),
			Tags:  []string{"static", tag},
			Raw:   body,
			ByName: map[string]*aliasRecord{
				agent: {owned: agent},
			},
			Any:   &name,
			Sizes: []int{1, 2},
		}
		// A cycle is walked once.
		kept.Next = kept

		aliased = RequestAliases(ctx, kept)

		owned = RequestAliases(ctx, &aliasRecord{
			Name:   strings.Clone(name),
			Tags:   []string{strings.Clone(tag), ctx.Params.String("id")},
			Raw:    append([]byte(nil), body...),
			ByName: map[string]*aliasRecord{strings.Clone(agent): nil},
			Any:    ctx,
		})

		ctx.StatusCode(http.StatusNoContent)
	})

	c := a.TestClient()
	resp, err := c.Post("/items/item-1", []byte("payload"),
		c.WithQuery(map[string]any{"name": "gopher"}),
		c.WithHeader(http.HeaderUserAgent, "test/1.0"),
		c.WithHeader("X-Tag", "blue"))
	qt.Assert(t, qt.IsNil(err))
	qt.Assert(t, qt.Equals(resp.StatusCode(), http.StatusNoContent))

	qt.Check(t, qt.DeepEquals(aliased, []string{
		".Name",
		".Tags[1]",
		".Raw",
		".ByName[test/1.0](key)",
		".ByName[test/1.0].owned",
		".Any",
	}))
	qt.Check(t, qt.HasLen(owned, 0))
}
