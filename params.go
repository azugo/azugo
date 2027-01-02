package azugo

import (
	"net/url"
	"strconv"
)

// paramTagNumeric is the validator tag used for numeric parse errors.
const paramTagNumeric = "numeric"

// ParamsCtx represents the parameters of route URL.
type ParamsCtx struct {
	noCopy noCopy

	ctx *Context
}

// Has the given name specified in route params.
func (p *ParamsCtx) Has(key string) bool {
	return p.ctx.context.Value(key) != nil
}

// String gets the percent-decoded value of the given name in route params, or the value as sent when it
// is not validly encoded. A decoded value may contain slashes.
func (p *ParamsCtx) String(key string) string {
	v := p.ctx.context.Value(key)
	if v == nil {
		return ""
	}

	s, ok := v.(string)
	if !ok {
		return ""
	}

	if d, err := url.PathUnescape(s); err == nil {
		return d
	}

	return s
}

// Int64 returns the value of the parameter as int64.
func (p *ParamsCtx) Int64(key string) (int64, error) {
	s := p.String(key)
	if s == "" {
		return 0, nil
	}

	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, ParamInvalidError{key, paramTagNumeric, err}
	}

	return v, nil
}

// Int returns the value of the parameter as int.
func (p *ParamsCtx) Int(key string) (int, error) {
	v, err := p.Int64(key)
	if err != nil {
		return 0, err
	}

	return int(v), nil
}
