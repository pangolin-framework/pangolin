package uow

import (
	"context"
	"errors"
	vo "github.com/pangolin-framework/pangolin/domain"
	"reflect"
)

var Absent = errors.New("absent")

type ManagedVO[T vo.Value] struct{ h *Managed[any] }

func ValueResource[T vo.Value](r *Registry, name string, seed T, merge func(T, T) (T, error)) (*ManagedVO[T], error) {
	if merge == nil {
		return nil, ErrOptionsInvalid
	}
	if e := vo.Certify(reflect.TypeFor[T]()); e != nil {
		return nil, e
	}
	if e := vo.Check(seed); e != nil {
		return nil, e
	}
	h, e := Register[any](r, name, seed, func(p, x any) (any, error) {
		c := x.(T)
		if p == nil {
			return c, vo.Check(c)
		}
		res, e := merge(p.(T), c)
		if e != nil {
			return nil, e
		}
		return res, vo.Check(res)
	})
	if e != nil {
		return nil, e
	}
	return &ManagedVO[T]{h}, nil
}
func (h ManagedVO[T]) Load(c context.Context) (z T, e error) {
	x, e := h.h.Load(c)
	if e != nil {
		return z, e
	}
	if x == nil {
		return z, Absent
	}
	return x.(T), nil
}
func (h ManagedVO[T]) Store(c context.Context, x T) error { return h.h.Store(c, x) }
