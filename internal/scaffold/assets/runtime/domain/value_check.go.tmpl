package domain

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/maphash"
	"reflect"
	"sort"
	"sync"
)

var Invalid = errors.New("invalid VO")

type Nested interface{ NestedValues() []Value }
type collection interface {
	Value
	parts() []reflect.Type
}
type plan struct {
	err       error
	children  []int
	container bool
}

var cache sync.Map

func certified(t reflect.Type) plan {
	if t == nil {
		return plan{err: Invalid}
	}
	if p, ok := cache.Load(t); ok {
		return p.(plan)
	}
	p := inspect(t, 0)
	v, _ := cache.LoadOrStore(t, p)
	return v.(plan)
}
func inspect(t reflect.Type, d int) plan {
	bad := plan{err: Invalid}
	if d > 32 || t.Kind() != reflect.Struct || !t.Implements(reflect.TypeFor[Value]()) || t.Name() == "" {
		return bad
	}
	if t.PkgPath() == reflect.TypeFor[ValueObject]().PkgPath() && t.Implements(reflect.TypeFor[collection]()) {
		c := reflect.Zero(t).Interface().(collection)
		for _, a := range c.parts() {
			if inspect(a, d+1).err != nil {
				return bad
			}
		}
		return plan{container: true}
	}
	if t.NumField() < 2 {
		return bad
	}
	f := t.Field(0)
	if !f.Anonymous || f.Type != reflect.TypeFor[ValueObject]() {
		return bad
	}
	if reflect.PointerTo(t).Implements(reflect.TypeFor[Custom]()) && !t.Implements(reflect.TypeFor[Custom]()) {
		return bad
	}
	p := plan{}
	for i := 1; i < t.NumField(); i++ {
		a := t.Field(i)
		if a.IsExported() || a.Anonymous || a.Name == "_" {
			return bad
		}
		switch a.Type.Kind() {
		case reflect.Bool, reflect.String, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		case reflect.Struct:
			inner := inspect(a.Type, d+1)
			if inner.err != nil {
				return bad
			}
			p.children = append(p.children, i)
		default:
			return bad
		}
	}
	if len(p.children) > 0 && !t.Implements(reflect.TypeFor[Nested]()) {
		return plan{err: fmt.Errorf("%w: declare nested values", Invalid)}
	}
	return p
}
func Certify(t reflect.Type) error { return certified(t).err }
func Check(x Value) error {
	t := reflect.TypeOf(x)
	p := certified(t)
	if p.err != nil {
		return p.err
	}
	if len(p.children) > 0 {
		children := x.(Nested).NestedValues()
		if len(children) != len(p.children) {
			return Invalid
		}
		v := reflect.ValueOf(x)
		for j, i := range p.children {
			a, b := v.Field(i), reflect.ValueOf(children[j])
			if !b.IsValid() || a.Type() != b.Type() || !bytes.Equal(key(nil, a), key(nil, b)) {
				return Invalid
			}
			if e := Check(children[j]); e != nil {
				return e
			}
		}
	}
	if e := x.Validate(); e != nil {
		return e
	}
	if custom, ok := x.(Custom); ok && len(custom.EqualityComponents()) == 0 {
		return Invalid
	}
	return nil
}
func Guard(x any) (bool, error) {
	if _, ok := x.(Marker); !ok {
		return false, nil
	}
	v, ok := x.(Value)
	if !ok {
		return true, Invalid
	}
	return true, Check(v)
}

var seed = maphash.MakeSeed()

func text(b []byte, x string) []byte { return append(binary.AppendUvarint(b, uint64(len(x))), x...) }
func key(b []byte, x reflect.Value) []byte {
	b = append(b, byte(x.Kind()))
	switch x.Kind() {
	case reflect.Bool:
		if x.Bool() {
			return append(b, 1)
		}
		return append(b, 0)
	case reflect.String:
		return text(b, x.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return binary.AppendVarint(b, x.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return binary.AppendUvarint(b, x.Uint())
	case reflect.Struct:
		for i := 0; i < x.NumField(); i++ {
			b = key(b, x.Field(i))
		}
		return b
	case reflect.Slice:
		b = binary.AppendUvarint(b, uint64(x.Len()))
		for i := 0; i < x.Len(); i++ {
			b = key(b, x.Index(i))
		}
		return b
	case reflect.Map:
		rows := make([]string, 0, x.Len())
		it := x.MapRange()
		for it.Next() {
			rows = append(rows, string(key(key(nil, it.Key()), it.Value())))
		}
		sort.Strings(rows)
		b = binary.AppendUvarint(b, uint64(len(rows)))
		for _, row := range rows {
			b = text(b, row)
		}
		return b
	}
	panic(x.Kind())
}

type Custom interface{ EqualityComponents() []string }
type encoded interface{ canonical() string }

func semantic(x Value) string {
	if c, ok := x.(Custom); ok {
		b := []byte{1}
		for _, s := range c.EqualityComponents() {
			b = text(b, s)
		}
		return string(b)
	}
	if c, ok := x.(encoded); ok {
		return c.canonical()
	}
	v := reflect.ValueOf(x)
	p := certified(v.Type())
	if len(p.children) == 0 {
		return string(key(nil, v))
	}
	parts := x.(Nested).NestedValues()
	j := 0
	var b []byte
	for i := 1; i < v.NumField(); i++ {
		if j < len(p.children) && p.children[j] == i {
			b = text(b, semantic(parts[j]))
			j++
		} else {
			b = key(b, v.Field(i))
		}
	}
	return string(b)
}
func Equal(x, y Value) bool {
	if reflect.TypeOf(x) != reflect.TypeOf(y) || Check(x) != nil || Check(y) != nil {
		return false
	}
	return semantic(x) == semantic(y)
}
func Hash(x Value) (uint64, error) {
	if e := Check(x); e != nil {
		return 0, e
	}
	t := reflect.TypeOf(x)
	buf := text(text(nil, t.PkgPath()), t.String())
	return maphash.Bytes(seed, text(buf, semantic(x))), nil
}
