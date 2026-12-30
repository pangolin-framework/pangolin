package oidcserver

import (
	"context"

	"github.com/pangolin-framework/pangolin/persistence/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
)

const (
	subjectIndexCategory   = "index_state"
	subjectIndexName       = "subject_index_v1"
	maxBackfillPerCall     = 500
	backfillSavepointBatch = 50
)

type subjectRef struct {
	ID      string `json:"id"`
	Subject string `json:"sub"`
}

type subjectIndexState struct {
	Ready bool `json:"ready"`
}

type pendingSubjectIndex struct {
	subKind string
	key     string
	ref     subjectRef
}

func subjectIndexPrefix(subject string) string {
	return digest(subject)[:32] + ":"
}

func subjectIndexKey(subject, id string) string {
	return subjectIndexPrefix(subject) + digest(id)[:32]
}

func (s *Server) putSubjectIndex(ctx context.Context, db Store, subKind, subject, id string) (bool, error) {
	if subject == "" || id == "" {
		return false, nil
	}
	key := subjectIndexKey(subject, id)
	_, rev, err := db.Read(ctx, subKind, key)
	if err != nil || rev > 0 {
		return false, err
	}
	if s != nil && s.cfg.UOW != nil {
		if _, inUOW := uow.Current(ctx); inUOW {
			err = s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested}, func(nc context.Context) error {
				return save(nc, db, subKind, key, 0, subjectRef{ID: id, Subject: subject})
			})
			if err == nil {
				return true, nil
			}
			if rb := uow.RollbackStatus(ctx); rb != nil {
				return false, rb
			}
			_, curRev, rerr := db.Read(ctx, subKind, key)
			if rerr != nil {
				return false, rerr
			}
			if curRev > 0 || database.IsUniqueViolation(err) {
				return false, nil
			}
			return false, err
		}
	}
	if err := save(ctx, db, subKind, key, 0, subjectRef{ID: id, Subject: subject}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Server) flushSubjectIndexBatch(ctx context.Context, db Store, batch []pendingSubjectIndex) error {
	for len(batch) > 0 {
		failedIdx := -1
		err := s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite, Propagation: uow.Nested}, func(nc context.Context) error {
			for i, it := range batch {
				if werr := save(nc, db, it.subKind, it.key, 0, it.ref); werr != nil {
					failedIdx = i
					return werr
				}
			}
			return nil
		})
		if err == nil {
			return nil
		}
		if rb := uow.RollbackStatus(ctx); rb != nil {
			return rb
		}
		if failedIdx < 0 {
			return err
		}
		_, curRev, rerr := db.Read(ctx, batch[failedIdx].subKind, batch[failedIdx].key)
		if rerr != nil {
			return rerr
		}
		if curRev == 0 && !database.IsUniqueViolation(err) {
			return err
		}
		if failedIdx > 0 {
			if err := s.flushSubjectIndexBatch(ctx, db, batch[:failedIdx]); err != nil {
				return err
			}
		}
		batch = batch[failedIdx+1:]
	}
	return nil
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
		cur, curRev, rerr := load[subjectIndexState](ctx, db, subjectIndexCategory, subjectIndexName)
		if rerr != nil {
			return rerr
		}
		if (curRev > rev && (cur.Ready || !state.Ready)) || (rev == 0 && state.Ready && database.IsUniqueViolation(err)) {
			return nil
		}
		return err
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
