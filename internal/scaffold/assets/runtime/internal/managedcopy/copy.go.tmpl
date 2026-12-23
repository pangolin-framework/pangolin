package managedcopy

import (
	"errors"
	"fmt"
	vo "github.com/pangolin-framework/pangolin/domain"
	"reflect"
	"time"
)

var ErrSnapshot = errors.New("UOW_UNSUPPORTED_SNAPSHOT")

type visit struct {
	t reflect.Type
	p uintptr
	n int
}
type copier struct {
	path map[visit]bool
	memo map[visit]reflect.Value
	left int
}

func Copy[T any](x T) (z T, err error) {
	if ok, e := vo.Guard(x); ok {
		if e != nil {
			return z, e
		}
		return x, nil
	}
	c := copier{path: make(map[visit]bool), left: 1 << 17}
	err = c.copy(reflect.ValueOf(&z).Elem(), reflect.ValueOf(&x).Elem(), 0)
	return z, err
}
func (c *copier) copy(dst, v reflect.Value, d int) error {
	c.left--
	if d > 64 || c.left < 0 {
		return fmt.Errorf("%w: depth/size", ErrSnapshot)
	}
	t := v.Type()
	if v.CanInterface() {
		if ok, e := vo.Guard(v.Interface()); ok {
			if e != nil {
				return e
			}
			dst.Set(v)
			return nil
		}
	}
	if t == reflect.TypeFor[time.Time]() {
		if v.Interface().(time.Time).Location() != time.UTC {
			return fmt.Errorf("%w: non-UTC timestamp", ErrSnapshot)
		}
		dst.Set(v)
		return nil
	}
	switch v.Kind() {
	case reflect.Map, reflect.Pointer, reflect.Slice:
		if v.IsNil() {
			return nil
		}
		id := visit{t, v.Pointer(), 0}
		if v.Kind() == reflect.Slice {
			id.n = v.Len()
		}
		if prior, done := c.memo[id]; done {
			dst.Set(prior)
			return nil
		}
		if c.path[id] {
			return fmt.Errorf("%w: cycle", ErrSnapshot)
		}
		c.path[id] = true
		defer delete(c.path, id)
		if c.memo == nil {
			c.memo = make(map[visit]reflect.Value)
		}
		defer func() { c.memo[id] = dst }()
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return nil
		}
		x := reflect.New(v.Elem().Type()).Elem()
		if e := c.copy(x, v.Elem(), d+1); e != nil {
			return e
		}
		dst.Set(x)
	case reflect.Pointer:
		x := reflect.New(t.Elem())
		if e := c.copy(x.Elem(), v.Elem(), d+1); e != nil {
			return e
		}
		dst.Set(x)
	case reflect.Map:
		switch t.Key().Kind() {
		case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		default:
			return fmt.Errorf("%w: map key %v", ErrSnapshot, t.Key())
		}
		if v.Len() > c.left {
			return ErrSnapshot
		}
		dst.Set(reflect.MakeMapWithSize(t, v.Len()))
		iter := v.MapRange()
		for iter.Next() {
			x := reflect.New(t.Elem()).Elem()
			if e := c.copy(x, iter.Value(), d+1); e != nil {
				return e
			}
			dst.SetMapIndex(iter.Key(), x)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if !t.Field(i).IsExported() {
				return fmt.Errorf("%w: private field in %v", ErrSnapshot, t)
			}
			if e := c.copy(dst.Field(i), v.Field(i), d+1); e != nil {
				return e
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice {
			if v.Len() > c.left && t.Elem().Kind() != reflect.Uint8 {
				return ErrSnapshot
			}
			dst.Set(reflect.MakeSlice(t, v.Len(), v.Len()))
			if t.Elem().Kind() == reflect.Uint8 {
				reflect.Copy(dst, v)
				return nil
			}
		}
		for i := 0; i < v.Len(); i++ {
			if e := c.copy(dst.Index(i), v.Index(i), d+1); e != nil {
				return e
			}
		}
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		dst.Set(v)
	default:
		return fmt.Errorf("%w: %v", ErrSnapshot, t)
	}
	return nil
}
