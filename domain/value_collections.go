package domain

import (
	"errors"
	"reflect"
	"slices"
	"sort"
)

type List[T Value] struct{ items []T }

func (List[T]) base()                 {}
func (l List[T]) Validate() error     { return nil }
func (List[T]) parts() []reflect.Type { return []reflect.Type{reflect.TypeFor[T]()} }
func NewList[T Value](xs ...T) (List[T], error) {
	if e := Certify(reflect.TypeFor[T]()); e != nil {
		return List[T]{}, e
	}
	a := slices.Clone(xs)
	for _, v := range a {
		if e := Check(v); e != nil {
			return List[T]{}, e
		}
	}
	return List[T]{a}, nil
}
func (l List[T]) Add(v T) (List[T], error) {
	if e := Check(v); e != nil {
		return List[T]{}, e
	}
	a := make([]T, len(l.items)+1)
	copy(a, l.items)
	a[len(l.items)] = v
	return List[T]{a}, nil
}
func (l List[T]) Values() []T { return slices.Clone(l.items) }
func (l List[T]) At(i int) T  { return l.items[i] }
func (l List[T]) Len() int    { return len(l.items) }

type Key interface {
	Value
}

func (l List[T]) canonical() string {
	var b []byte
	for _, x := range l.items {
		b = text(b, semantic(x))
	}
	return string(b)
}
func sorted[V any](m map[string]V, value func(V) string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b []byte
	for _, k := range keys {
		b = text(b, k)
		if value != nil {
			b = text(b, value(m[k]))
		}
	}
	return string(b)
}

type Set[K Key] struct{ m map[string]K }

func (Set[K]) base()                 {}
func (Set[K]) parts() []reflect.Type { return []reflect.Type{reflect.TypeFor[K]()} }
func (Set[K]) Validate() error       { return nil }
func (s Set[K]) canonical() string   { return sorted(s.m, nil) }
func (s Set[K]) Len() int            { return len(s.m) }
func (s Set[K]) Has(x K) bool {
	if Check(x) != nil {
		return false
	}
	_, ok := s.m[semantic(x)]
	return ok
}
func NewSet[K Key](a ...K) (Set[K], error) {
	if e := Certify(reflect.TypeFor[K]()); e != nil {
		return Set[K]{}, e
	}
	m := map[string]K{}
	for _, x := range a {
		if e := Check(x); e != nil {
			return Set[K]{}, e
		}
		id := semantic(x)
		if _, ok := m[id]; !ok {
			m[id] = x
		}
	}
	return Set[K]{m}, nil
}

type pair[K Key, V Value] struct {
	k K
	v V
}
type Dict[K Key, V Value] struct{ m map[string]pair[K, V] }

func (Dict[K, V]) base() {}
func (Dict[K, V]) parts() []reflect.Type {
	return []reflect.Type{reflect.TypeFor[K](), reflect.TypeFor[V]()}
}
func (Dict[K, V]) Validate() error { return nil }
func (d Dict[K, V]) canonical() string {
	return sorted(d.m, func(x pair[K, V]) string { return semantic(x.v) })
}

var Duplicate = errors.New("duplicate semantic key")

type Entry[K Key, V Value] struct {
	K K
	V V
}

func NewDict[K interface {
	Value
	comparable
}, V Value](src map[K]V) (Dict[K, V], error) {
	var a []Entry[K, V]
	for k, v := range src {
		a = append(a, Entry[K, V]{k, v})
	}
	return FromEntries(a...)
}
func FromEntries[K Key, V Value](src ...Entry[K, V]) (Dict[K, V], error) {
	if e := Certify(reflect.TypeFor[Dict[K, V]]()); e != nil {
		return Dict[K, V]{}, e
	}
	m := make(map[string]pair[K, V], len(src))
	for _, row := range src {
		k, v := row.K, row.V
		if e := Check(k); e != nil {
			return Dict[K, V]{}, e
		}
		if e := Check(v); e != nil {
			return Dict[K, V]{}, e
		}
		id := semantic(k)
		if _, ok := m[id]; ok {
			return Dict[K, V]{}, Duplicate
		}
		m[id] = pair[K, V]{k, v}
	}
	return Dict[K, V]{m}, nil
}
func (d Dict[K, V]) Entries() []Entry[K, V] {
	a := make([]Entry[K, V], 0, len(d.m))
	for _, p := range d.m {
		a = append(a, Entry[K, V]{p.k, p.v})
	}
	return a
}
func (d Dict[K, V]) Get(k K) (z V, ok bool) {
	if Check(k) != nil {
		return z, false
	}
	p, ok := d.m[semantic(k)]
	return p.v, ok
}
func (s Set[K]) Values() []K {
	xs := make([]K, 0, len(s.m))
	for _, v := range s.m {
		xs = append(xs, v)
	}
	return xs
}
