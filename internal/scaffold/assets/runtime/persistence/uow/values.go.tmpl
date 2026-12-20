package uow

type valueState[T any] struct {
	v     T
	dirty bool
}
type staging[T any] struct {
	parent, child *valueState[T]
	combine       func(T, T) (T, error)
	next          T
	publish       bool
}

func (s *staging[T]) prepare() error {
	if !s.child.dirty {
		return nil
	}
	n, e := s.combine(s.parent.v, s.child.v)
	if e != nil {
		return e
	}
	s.next = n
	s.publish = true
	return nil
}
func (s *staging[T]) dispose() error { s.child = nil; return nil }
func (s *staging[T]) install() {
	if s.publish {
		s.parent.v = s.next
		s.parent.dirty = true
	}
}
