package oidcserver

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const (
	subjectIndexCategory = "index_state"
	subjectIndexName     = "subject_index_v1"
	maxBackfillPerCall   = 500
)

type subjectRef struct {
	ID      string `json:"id"`
	Subject string `json:"sub"`
}

type subjectIndexState struct {
	Ready bool   `json:"ready"`
	Kind  string `json:"kind,omitempty"`
}

func subjectIndexPrefix(subject string) string {
	return digest(subject)[:32] + ":"
}

func subjectIndexKey(subject, id string) string {
	return subjectIndexPrefix(subject) + digest(id)[:32]
}

func putSubjectIndex(ctx context.Context, db Store, subKind, subject, id string) error {
	if subject == "" || id == "" {
		return nil
	}
	key := subjectIndexKey(subject, id)
	_, rev, err := db.Read(ctx, subKind, key)
	if err != nil || rev > 0 {
		return err
	}
	return save(ctx, db, subKind, key, 0, subjectRef{ID: id, Subject: subject})
}

func dropSubjectIndex(ctx context.Context, db Store, subKind, subject, id string) error {
	if subject == "" || id == "" {
		return nil
	}
	key := subjectIndexKey(subject, id)
	_, rev, err := db.Read(ctx, subKind, key)
	if err != nil || rev == 0 {
		return err
	}
	_, err = db.Delete(ctx, subKind, key, rev)
	return err
}

func (s *Server) saveSubjectIndexState(ctx context.Context, db Store, rev int64, state subjectIndexState) error {
	err := s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested}, func(nc context.Context) error {
		return save(nc, db, subjectIndexCategory, subjectIndexName, rev, state)
	})
	if err != nil {
		if rb := uow.RollbackStatus(ctx); rb != nil {
			return rb
		}
	}
	return nil
}

func (s *Server) ensureEmptyTenantSubjectIndex(ctx context.Context, db Store) error {
	_, rev, err := db.Read(ctx, subjectIndexCategory, subjectIndexName)
	if err != nil || rev > 0 {
		return err
	}
	for _, kind := range []string{"grant", "consent", "session"} {
		ids, err := db.IDs(ctx, kind, "", 1)
		if err != nil {
			return err
		}
		if len(ids) > 0 {
			return nil
		}
	}
	return s.saveSubjectIndexState(ctx, db, 0, subjectIndexState{Ready: true})
}
