package azugo

import (
	"fmt"
	"reflect"
	"strconv"
	"unsafe"

	"github.com/valyala/fasthttp"
)

// RequestAliases returns the paths of the strings and byte slices in v that view the reused
// request buffers of ctx.
func RequestAliases(ctx *Context, v any) []string {
	w := &requestAliasWalker{
		req:  ctx.Request(),
		seen: make(map[requestAliasVisit]struct{}),
	}
	w.walk(reflect.ValueOf(v), "")

	return w.found
}

type requestAliasVisit struct {
	ptr unsafe.Pointer
	typ reflect.Type
}

type requestAliasWalker struct {
	req   *fasthttp.Request
	seen  map[requestAliasVisit]struct{}
	found []string
}

func (w *requestAliasWalker) walk(v reflect.Value, path string) {
	switch v.Kind() { //nolint:exhaustive
	case reflect.String:
		s := v.String()
		if w.req.HoldsBytes(unsafe.Slice(unsafe.StringData(s), len(s))) { //nolint:gosec
			w.found = append(w.found, path)
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			if w.req.HoldsBytes(v.Bytes()) {
				w.found = append(w.found, path)
			}

			return
		}

		fallthrough
	case reflect.Array:
		// Numbers and booleans hold no references.
		if v.Type().Elem().Kind() < reflect.Array {
			return
		}

		for i := range v.Len() {
			w.walk(v.Index(i), path+"["+strconv.Itoa(i)+"]")
		}
	case reflect.Struct:
		for i := range v.NumField() {
			w.walk(v.Field(i), path+"."+v.Type().Field(i).Name)
		}
	case reflect.Map:
		if !w.visit(v) {
			return
		}

		for iter := v.MapRange(); iter.Next(); {
			key := fmt.Sprintf("[%v]", iter.Key())
			w.walk(iter.Key(), path+key+"(key)")
			w.walk(iter.Value(), path+key)
		}
	case reflect.Pointer:
		if v.Type() == reflect.TypeFor[*Context]() || !w.visit(v) {
			return
		}

		w.walk(v.Elem(), path)
	case reflect.Interface:
		w.walk(v.Elem(), path)
	}
}

// visit reports whether the map or pointer v is non-nil and seen for the first time.
func (w *requestAliasWalker) visit(v reflect.Value) bool {
	if v.IsNil() {
		return false
	}

	key := requestAliasVisit{ptr: v.UnsafePointer(), typ: v.Type()}
	if _, ok := w.seen[key]; ok {
		return false
	}

	w.seen[key] = struct{}{}

	return true
}
