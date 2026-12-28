package azugo

import (
	"bytes"
	"errors"
	"mime/multipart"
	"strconv"
	"strings"
	"sync"

	"azugo.io/azugo/internal/utils"

	"azugo.io/core/http"
	"github.com/valyala/fasthttp"
)

type formKeyValuer interface {
	Value(key string) string
	Values(key string) []string
	File(key string) *multipart.FileHeader
	Files(key string) []*multipart.FileHeader
	Reset(ctx *Context)
}

// FormCtx represents the post form key-value pairs.
type FormCtx struct {
	noCopy noCopy

	once sync.Once
	form formKeyValuer
	err  error

	ctx *Context
}

// values parses the request form on first access.
func (f *FormCtx) values() formKeyValuer {
	f.once.Do(func() {
		if f.ctx.method != http.MethodPost && f.ctx.method != http.MethodPut &&
			f.ctx.method != http.MethodPatch && f.ctx.method != http.MethodQuery {
			return
		}

		req := f.ctx.Request()
		contentType, _, _ := strings.Cut(utils.B2S(req.Header.ContentType()), ";")
		contentType = strings.TrimSpace(contentType)

		isURLEncoded := strings.EqualFold(contentType, http.ContentTypeFormURLEncoded)
		if !isURLEncoded && !strings.EqualFold(contentType, http.ContentTypeMultipartFormData) {
			return
		}

		body, err := f.ctx.readBody()
		if err != nil {
			f.err = err

			return
		}

		if isURLEncoded {
			limit := 1000
			if f.ctx.formFieldLimit > 0 {
				limit = f.ctx.formFieldLimit
			} else if conf := f.ctx.app.Config(); conf != nil && conf.Server != nil && conf.Server.MaxFormFields > 0 {
				limit = conf.Server.MaxFormFields
			}

			// Each field costs far more memory than its bytes in the body.
			if bytes.Count(body, []byte{'&'}) >= limit {
				f.err = RequestEntityTooLargeError{}

				return
			}

			f.form = &postArgs{args: req.PostArgs()}
		} else if form, err := req.MultipartFormWithLimit(f.ctx.maxBodySize()); err == nil {
			f.form = &multiPartArgs{args: form}
		} else if errors.Is(err, fasthttp.ErrBodyTooLarge) {
			f.err = RequestEntityTooLargeError{}
		} else {
			f.err = BadRequestError{"invalid form", err}
		}
	})

	return f.form
}

// nilArgs represents noop form key-value pairs.
type nilArgs struct {
	noCopy noCopy
}

func (a *nilArgs) Value(string) string {
	return ""
}

func (a *nilArgs) Values(string) []string {
	return nil
}

func (a *nilArgs) File(string) *multipart.FileHeader {
	return nil
}

func (a *nilArgs) Files(string) []*multipart.FileHeader {
	return nil
}

func (a *nilArgs) Reset(*Context) {}

type postArgs struct {
	noCopy noCopy

	args *fasthttp.Args
}

func (a *postArgs) Value(key string) string {
	return utils.B2S(a.args.Peek(key))
}

func (a *postArgs) Values(key string) []string {
	data := make([]string, 0, 1)

	for k, val := range a.args.All() {
		if !strings.EqualFold(key, utils.B2S(k)) {
			continue
		}

		if bytes.Contains(val, []byte{','}) {
			values := bytes.Split(val, []byte{','})
			for i := range values {
				data = append(data, utils.B2S(values[i]))
			}
		} else {
			data = append(data, utils.B2S(val))
		}
	}

	return data
}

func (a *postArgs) File(string) *multipart.FileHeader {
	return nil
}

func (a *postArgs) Files(string) []*multipart.FileHeader {
	return nil
}

func (a *postArgs) Reset(*Context) {}

type multiPartArgs struct {
	noCopy noCopy

	args *multipart.Form
}

func (a *multiPartArgs) Value(key string) string {
	if v, ok := a.args.Value[key]; ok && len(v) > 0 {
		return v[0]
	}

	return ""
}

func (a *multiPartArgs) Values(key string) []string {
	return a.args.Value[key]
}

func (a *multiPartArgs) File(key string) *multipart.FileHeader {
	if v, ok := a.args.File[key]; ok && len(v) > 0 {
		return a.args.File[key][0]
	}

	return nil
}

func (a *multiPartArgs) Files(key string) []*multipart.FileHeader {
	return a.args.File[key]
}

func (a *multiPartArgs) Reset(ctx *Context) {
	ctx.Request().RemoveMultipartFormFiles()
}

// Values returns all values associated with the given key in form.
func (f *FormCtx) Values(key string) ([]string, error) {
	v := f.values().Values(key)

	return v, f.err
}

// String gets the first value associated with the given key in form.
// If there are no values associated with the key or value is empty returns ParamRequiredError error.
func (f *FormCtx) String(key string) (string, error) {
	v := f.values().Value(key)
	if len(v) == 0 {
		if f.err != nil {
			return "", f.err
		}

		return "", ParamRequiredError{key}
	}

	return v, nil
}

// StringOptional gets the first value associated with the given key in form or nil if empty.
func (f *FormCtx) StringOptional(key string) (*string, error) {
	v := f.values().Value(key)
	if len(v) == 0 {
		return nil, f.err
	}

	return &v, nil
}

// Int64 returns the value of the parameter as int64.
func (f *FormCtx) Int64(key string) (int64, error) {
	s, err := f.String(key)
	if err != nil {
		return 0, err
	}

	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, ParamInvalidError{key, paramTagNumeric, err}
	}

	return v, nil
}

// Int64Optional returns the value of the parameter as optional int64 or null if value is empty.
func (f *FormCtx) Int64Optional(key string) (*int64, error) {
	s, err := f.StringOptional(key)
	if err != nil {
		return nil, err
	}

	if s == nil {
		return nil, nil
	}

	v, err := strconv.ParseInt(*s, 10, 64)
	if err != nil {
		return nil, ParamInvalidError{key, paramTagNumeric, err}
	}

	return &v, nil
}

// Int returns the value of the parameter as int.
func (f *FormCtx) Int(key string) (int, error) {
	v, err := f.Int64(key)
	if err != nil {
		return 0, err
	}

	return int(v), nil
}

// IntOptional returns the value of the parameter as optional int or null if value is empty.
func (f *FormCtx) IntOptional(key string) (*int, error) {
	v, err := f.Int64Optional(key)
	if err != nil {
		return nil, err
	}

	if v == nil {
		return nil, nil
	}

	iv := int(*v)

	return &iv, nil
}

// Bool returns the value of the parameter as bool.
//
// "true", "on" and "1" are true; any other value is false.
func (f *FormCtx) Bool(key string) (bool, error) {
	v, err := f.String(key)
	if err != nil {
		return false, err
	}

	return utils.ParseBoolValue(v), nil
}

// BoolOptional returns the value of the parameter as optional bool or null if value is empty.
//
// "true", "on" and "1" are true; any other value is false.
func (f *FormCtx) BoolOptional(key string) (*bool, error) {
	v, err := f.StringOptional(key)
	if err != nil {
		return nil, err
	}

	if v == nil {
		return nil, nil
	}

	iv := utils.ParseBoolValue(*v)

	return &iv, nil
}

// File returns uploaded file data.
func (f *FormCtx) File(key string) (*multipart.FileHeader, error) {
	v := f.values().File(key)
	if v == nil {
		if f.err != nil {
			return nil, f.err
		}

		return nil, ParamRequiredError{key}
	}

	return v, nil
}

// FileOptional returns uploaded file data if it's provided.
func (f *FormCtx) FileOptional(key string) (*multipart.FileHeader, error) {
	v := f.values().File(key)

	return v, f.err
}

// Files returns uploaded files.
func (f *FormCtx) Files(key string) ([]*multipart.FileHeader, error) {
	v := f.values().Files(key)

	return v, f.err
}
