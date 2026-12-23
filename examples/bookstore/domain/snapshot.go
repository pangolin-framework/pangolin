package domain

import (
	vo "github.com/pangolin-framework/pangolin/domain"
	"strings"
)

// BookSnapshot preserves a version and the identity of the operation that
// observed it. It never grants the holder permission to read the book.
type BookSnapshot struct {
	vo.ValueObject
	id, title                         string
	version                           int64
	tenant, kind, owner, actor, state string
}

func (b Book) Snapshot(tenant, kind, owner, actor, state string) (BookSnapshot, error) {
	s := BookSnapshot{id: b.ID, title: b.Title, version: b.Version, tenant: tenant, kind: kind, owner: owner, actor: actor, state: state}
	if err := vo.Check(s); err != nil {
		return BookSnapshot{}, err
	}
	return s, nil
}
func (s BookSnapshot) Validate() error {
	if s.id == "" || strings.TrimSpace(s.title) == "" || len(s.title) > 200 || s.version < 1 || s.tenant == "" || s.kind == "" || s.owner == "" || s.actor == "" || s.state == "" {
		return ErrInvalidBook
	}
	return nil
}
func (s BookSnapshot) Book() (Book, error) {
	if e := s.Validate(); e != nil {
		return Book{}, e
	}
	return Book{ID: s.id, Title: s.title, Version: s.version}, nil
}
func (s BookSnapshot) Owner() (tenant, kind, owner string) { return s.tenant, s.kind, s.owner }
func (s BookSnapshot) Actor() string                       { return s.actor }
func (s BookSnapshot) State() string                       { return s.state }
