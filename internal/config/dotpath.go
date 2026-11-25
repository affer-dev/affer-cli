package config

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/affer-dev/affer/internal/schema"
)

// checkPath rejects prototype-pollution vector segments.
func checkPath(dotPath string) error {
	segs := strings.Split(dotPath, ".")
	for _, s := range segs {
		if schema.IsForbiddenKey(s) {
			return fmt.Errorf("forbidden key %q in path %q", s, dotPath)
		}
	}
	return nil
}

// Get resolves a dot path against cfg, returning the value and whether
// it exists. Map keys (providers.foo, mcpServers.bar) and numeric array
// indices (contextPaths.0) are supported, as are nested fields like
// permissions.defaultMode and model.provider.
func Get(cfg *Config, dotPath string) (any, bool) {
	if err := checkPath(dotPath); err != nil {
		return nil, false
	}
	segs := strings.Split(dotPath, ".")
	v := reflect.ValueOf(cfg).Elem()
	for i, seg := range segs {
		v = navigateStep(v, seg)
		if !v.IsValid() {
			return nil, false
		}
		if i == len(segs)-1 {
			break
		}
		if v.Kind() == reflect.Struct && v.Type() == reflect.TypeOf(ModelRef{}) {
			// allow drilling into model.provider / model.id
			continue
		}
	}
	if !v.IsValid() {
		return nil, false
	}
	if v.Type() == reflect.TypeOf(ModelRef{}) {
		return v.Interface(), true
	}
	return v.Interface(), true
}

func navigateStep(v reflect.Value, seg string) reflect.Value {
	if !v.IsValid() {
		return v
	}
	switch v.Kind() {
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(ModelRef{}) {
			switch seg {
			case "provider":
				return v.FieldByName("Provider")
			case "id":
				return v.FieldByName("ID")
			}
			return reflect.Value{}
		}
		f, ok := structFieldByJSONTag(v, seg)
		if !ok {
			return reflect.Value{}
		}
		return f
	case reflect.Map:
		if v.IsNil() {
			return reflect.Value{}
		}
		return v.MapIndex(reflect.ValueOf(seg).Convert(v.Type().Key()))
	case reflect.Slice:
		idx, err := strconv.Atoi(seg)
		if err != nil || idx < 0 || idx >= v.Len() {
			return reflect.Value{}
		}
		return v.Index(idx)
	case reflect.Ptr:
		if v.IsNil() {
			return reflect.Value{}
		}
		return navigateStep(v.Elem(), seg)
	}
	return reflect.Value{}
}

func structFieldByJSONTag(v reflect.Value, name string) (reflect.Value, bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" {
			continue
		}
		if comma := strings.Index(tag, ","); comma >= 0 {
			tag = tag[:comma]
		}
		if tag == name {
			return v.Field(i), true
		}
	}
	return reflect.Value{}, false
}

// Set assigns value at the dot path on cfg, creating intermediate maps
// and structs as needed. It returns an error for forbidden keys or
// paths that do not resolve to an assignable leaf.
func Set(cfg *Config, dotPath string, value any) error {
	if err := checkPath(dotPath); err != nil {
		return err
	}
	segs := strings.Split(dotPath, ".")
	v := reflect.ValueOf(cfg).Elem()

	// Walk to the parent container.
	for i := 0; i < len(segs)-1; i++ {
		next := navigateForSet(v, segs[i])
		if !next.IsValid() {
			return fmt.Errorf("cannot navigate %q at segment %q", dotPath, segs[i])
		}
		v = next
	}
	leaf := segs[len(segs)-1]

	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			if !v.CanSet() {
				return fmt.Errorf("map at %q is not settable", dotPath)
			}
			v.Set(reflect.MakeMap(v.Type()))
		}
		// Existing entry drill-in for nested structs behind map values.
		if existing := v.MapIndex(reflect.ValueOf(leaf).Convert(v.Type().Key())); existing.IsValid() {
			ev := existing
			if ev.Kind() == reflect.Ptr && !ev.IsNil() && isStructWithLeaf(ev, leaf, dotPath, value) {
				return nil
			}
		}
		coerced, err := coerceValue(v.Type().Elem(), value)
		if err != nil {
			return fmt.Errorf("set %q: %v", dotPath, err)
		}
		v.SetMapIndex(reflect.ValueOf(leaf).Convert(v.Type().Key()), coerced)
		return nil
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(ModelRef{}) {
			ref := v.Interface().(ModelRef)
			if err := setModelRefLeaf(&ref, leaf, value); err != nil {
				return fmt.Errorf("set %q: %v", dotPath, err)
			}
			v.Set(reflect.ValueOf(ref))
			return nil
		}
		f, ok := structFieldByJSONTag(v, leaf)
		if !ok {
			return fmt.Errorf("unknown key %q", dotPath)
		}
		return setFieldValue(f, leaf, value, dotPath)
	}
	return fmt.Errorf("cannot set %q", dotPath)
}

// isStructWithLeaf handles map entries holding pointer-to-struct where
// the final segment is a struct field (providers.foo.apiKey).
func isStructWithLeaf(ev reflect.Value, leaf, dotPath string, value any) bool {
	st := ev.Elem()
	if st.Kind() != reflect.Struct {
		return false
	}
	f, ok := structFieldByJSONTag(st, leaf)
	if !ok {
		return false
	}
	_ = setFieldValue(f, leaf, value, dotPath)
	return true
}

func navigateForSet(v reflect.Value, seg string) reflect.Value {
	if !v.IsValid() {
		return v
	}
	switch v.Kind() {
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(ModelRef{}) {
			return navigateStep(v, seg)
		}
		f, ok := structFieldByJSONTag(v, seg)
		if !ok {
			return reflect.Value{}
		}
		// Allocate maps/struct pointers as we descend.
		switch f.Kind() {
		case reflect.Map:
			if f.IsNil() {
				f.Set(reflect.MakeMap(f.Type()))
			}
			return f
		case reflect.Ptr:
			if f.IsNil() {
				f.Set(reflect.New(f.Type().Elem()))
			}
			return f.Elem()
		}
		return f
	case reflect.Map:
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
		key := reflect.ValueOf(seg).Convert(v.Type().Key())
		if existing := v.MapIndex(key); existing.IsValid() {
			if existing.Kind() == reflect.Ptr {
				if existing.IsNil() {
					existing.Set(reflect.New(existing.Type().Elem()))
				}
				return existing.Elem()
			}
			return existing
		}
		et := v.Type().Elem()
		if et.Kind() == reflect.Ptr {
			p := reflect.New(et.Elem())
			v.SetMapIndex(key, p)
			return p.Elem()
		}
		nv := reflect.New(et).Elem()
		v.SetMapIndex(key, nv)
		return reflect.Value{} // copies are not addressable

	case reflect.Ptr:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		return navigateForSet(v.Elem(), seg)
	case reflect.Slice:
		idx, err := strconv.Atoi(seg)
		if err != nil || idx < 0 || idx >= v.Len() {
			return reflect.Value{}
		}
		return v.Index(idx)
	}
	return reflect.Value{}
}

func setFieldValue(f reflect.Value, leaf string, value any, dotPath string) error {
	// ModelRef leaf: "provider/id" string or struct.
	if f.Type() == reflect.TypeOf(ModelRef{}) {
		var ref ModelRef
		if s, ok := value.(string); ok {
			ref = ParseModelRef(s)
		} else if m, ok := value.(ModelRef); ok {
			ref = m
		} else if m, ok := value.(map[string]any); ok {
			coerced, err := coerceValue(reflect.TypeOf(ModelRef{}), m)
			if err != nil {
				return err
			}
			ref = coerced.Interface().(ModelRef)
		} else {
			return fmt.Errorf("cannot assign %T to model", value)
		}
		if !f.CanSet() {
			return fmt.Errorf("field %q is not settable", leaf)
		}
		f.Set(reflect.ValueOf(ref))
		return nil
	}
	coerced, err := coerceValue(f.Type(), value)
	if err != nil {
		return err
	}
	if !f.CanSet() {
		return fmt.Errorf("field %q is not settable", dotPath)
	}
	f.Set(coerced)
	return nil
}

func setModelRefLeaf(ref *ModelRef, leaf string, value any) error {
	s, ok := value.(string)
	if !ok {
		return fmt.Errorf("cannot assign %T to model.%s", value, leaf)
	}
	switch leaf {
	case "provider":
		ref.Provider = s
	case "id":
		ref.ID = s
	default:
		return fmt.Errorf("unknown model field %q", leaf)
	}
	return nil
}

var modelRefType = reflect.TypeOf(ModelRef{})

func coerceValue(t reflect.Type, value any) (reflect.Value, error) {
	if value == nil {
		return reflect.Value{}, fmt.Errorf("cannot assign null")
	}
	if t == modelRefType {
		switch v := value.(type) {
		case string:
			return reflect.ValueOf(ParseModelRef(v)), nil
		case ModelRef:
			return reflect.ValueOf(v), nil
		}
	}
	switch t.Kind() {
	case reflect.String:
		switch v := value.(type) {
		case string:
			return reflect.ValueOf(v).Convert(t), nil
		case float64:
			return reflect.ValueOf(strconv.FormatFloat(v, 'g', -1, 64)).Convert(t), nil
		case int:
			return reflect.ValueOf(strconv.Itoa(v)).Convert(t), nil
		}
	case reflect.Int, reflect.Int64:
		switch v := value.(type) {
		case float64:
			return reflect.ValueOf(int(v)).Convert(t), nil
		case int:
			return reflect.ValueOf(v).Convert(t), nil
		case string:
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return reflect.Value{}, fmt.Errorf("cannot parse %q as number", v)
			}
			return reflect.ValueOf(int(n)).Convert(t), nil
		}
	case reflect.Bool:
		switch v := value.(type) {
		case bool:
			return reflect.ValueOf(v).Convert(t), nil
		case string:
			b, err := strconv.ParseBool(v)
			if err != nil {
				return reflect.Value{}, fmt.Errorf("cannot parse %q as bool", v)
			}
			return reflect.ValueOf(b).Convert(t), nil
		}
	case reflect.Slice:
		items, ok := value.([]any)
		if !ok {
			// allow typed slices like []string
			rv := reflect.ValueOf(value)
			if rv.Type().ConvertibleTo(t) {
				return rv.Convert(t), nil
			}
			return reflect.Value{}, fmt.Errorf("cannot assign %T to array", value)
		}
		out := reflect.MakeSlice(t, len(items), len(items))
		for i, it := range items {
			cv, err := coerceValue(t.Elem(), it)
			if err != nil {
				return reflect.Value{}, err
			}
			out.Index(i).Set(cv)
		}
		return out, nil
	case reflect.Map:
		m, ok := value.(map[string]any)
		if !ok {
			return reflect.Value{}, fmt.Errorf("cannot assign %T to object", value)
		}
		out := reflect.MakeMap(t)
		for k, mv := range m {
			cv, err := coerceValue(t.Elem(), mv)
			if err != nil {
				return reflect.Value{}, err
			}
			out.SetMapIndex(reflect.ValueOf(k).Convert(t.Key()), cv)
		}
		return out, nil
	case reflect.Struct:
		m, ok := value.(map[string]any)
		if !ok {
			return reflect.Value{}, fmt.Errorf("cannot assign %T to object", value)
		}
		return mapToStruct(t, m)
	case reflect.Ptr:
		inner, err := coerceValue(t.Elem(), value)
		if err != nil {
			return reflect.Value{}, err
		}
		p := reflect.New(t.Elem())
		p.Elem().Set(inner)
		return p, nil
	case reflect.Interface:
		return reflect.ValueOf(value), nil
	}
	rv := reflect.ValueOf(value)
	if rv.Type() == t || rv.Type().ConvertibleTo(t) {
		return rv.Convert(t), nil
	}
	return reflect.Value{}, fmt.Errorf("cannot assign %T to %s", value, t)
}

func mapToStruct(t reflect.Type, m map[string]any) (reflect.Value, error) {
	// Route through JSON for simplicity and correctness.
	raw, err := jsonMarshal(m)
	if err != nil {
		return reflect.Value{}, err
	}
	p := reflect.New(t)
	if err := jsonUnmarshalInto(raw, p.Interface()); err != nil {
		return reflect.Value{}, err
	}
	return p.Elem(), nil
}
