package actions

import "reflect"

// Unlisted reports whether the struct v, or one inside it, has a field with a
// value that listed does not name: what is shown to a person who approves it
// is written field by field, and a field added later must not go unseen.
// A struct type that listed gives no names is looked into no further; one
// that it lacks counts as unlisted.
func Unlisted(v any, listed map[reflect.Type][]string) bool {
	return unlisted(reflect.ValueOf(v), listed)
}

func unlisted(v reflect.Value, listed map[reflect.Type][]string) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return !v.IsNil() && unlisted(v.Elem(), listed)
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if unlisted(v.Index(i), listed) {
				return true
			}
		}
	case reflect.Struct:
		names, ok := listed[v.Type()]
		if !ok {
			return true
		}
		if names == nil {
			return false
		}
		known := map[string]bool{}
		for _, n := range names {
			known[n] = true
		}
		for i := range v.NumField() {
			f := v.Field(i)
			if !f.IsZero() && (!known[v.Type().Field(i).Name] || unlisted(f, listed)) {
				return true
			}
		}
	case reflect.Map:
		return v.Len() > 0
	}
	return false
}
