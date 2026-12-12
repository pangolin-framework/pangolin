package objecttags_test

import (
	"context"
	"errors"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	objecttagsdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func p1SetupObjectTags(t *testing.T, env *ucharness.Env, opts ...objecttags.Option) (*objecttags.Service, uow.UnitOfWorkManager, *ucharness.Actors) {
	t.Helper()
	ucharness.Migrate(t, env,
		ucharness.TenancyMigration(env.Engine),
		ucharness.ScopeMigration(env.Engine),
		ucharness.ObjectTagsMigration(env.Engine),
	)
	st, err := objecttagsdb.NewStore(env.AppDB, env.Dialect)
	if err != nil {
		t.Fatalf("objecttagsdb.NewStore: %v", err)
	}
	svc, err := objecttags.NewService(st, opts...)
	if err != nil {
		t.Fatalf("objecttags.NewService: %v", err)
	}
	actors := ucharness.NewActors(t, env)
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
	actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-beta", Kind: "tenant", ID: "t-beta"})
	return svc, env.NewUOW(), actors
}

func TestUC_TAG_05_ImpactReportAndDeleteTagCascade(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		svc, mgr, actors := p1SetupObjectTags(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		betaCtx := actors.AsUser(t, "t-beta", "bob")
		linksTbl := env.Observer.Table("pangolin_objecttags", "links")

		allVisible := func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
			return req.CandidateIDs, nil
		}
		if err := svc.RegisterTaggable(objecttags.TaggableSpec{
			Type: "book", DisplayName: "Book", VisibleFilter: allVisible,
		}); err != nil {
			t.Fatalf("RegisterTaggable book: %v", err)
		}
		if err := svc.RegisterTaggable(objecttags.TaggableSpec{
			Type: "article", DisplayName: "Article", VisibleFilter: allVisible,
		}); err != nil {
			t.Fatalf("RegisterTaggable article: %v", err)
		}

		var tagFeatured, tagUnused objecttags.Tag
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			tagFeatured, err = svc.CreateTag(work, "featured", nil)
			if err != nil {
				return err
			}
			tagUnused, err = svc.CreateTag(work, "unused", nil)
			if err != nil {
				return err
			}
			if err := svc.AssignTags(work, "book", "b-1", []string{tagFeatured.ID}); err != nil {
				return err
			}
			if err := svc.AssignTags(work, "book", "b-2", []string{tagFeatured.ID}); err != nil {
				return err
			}
			return svc.AssignTags(work, "article", "a-1", []string{tagFeatured.ID})
		}); err != nil {
			t.Fatalf("seed tags/links: %v", err)
		}

		t.Run("happy-impact-reports-per-type-counts-and-delete-cascades-assignments", func(t *testing.T) {
			rep, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.ImpactReport, error) { return svc.Impact(c, tagFeatured.ID) })
			if err != nil {
				t.Fatalf("Impact: %v", err)
			}
			if rep.TagID != tagFeatured.ID || rep.Total != 3 {
				t.Fatalf("Impact = %+v, want Total=3", rep)
			}
			byType := map[string]int64{}
			for _, it := range rep.ByType {
				byType[it.ObjectType] = it.Count
			}
			if byType["book"] != 2 || byType["article"] != 1 {
				t.Fatalf("Impact ByType = %+v, want book=2 article=1", rep.ByType)
			}

			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.DeleteTag(work, tagFeatured.ID)
			}); err != nil {
				t.Fatalf("DeleteTag: %v", err)
			}

			p1 := env.Observer.Placeholder(1)
			if cnt := env.Observer.Count(t, linksTbl, "tag_id="+p1, tagFeatured.ID); cnt != 0 {
				t.Fatalf("expected 0 remaining links for deleted tag, got %d", cnt)
			}
			booksMap, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "book", []string{"b-1", "b-2"})
			})
			if err != nil || len(booksMap["b-1"]) != 0 || len(booksMap["b-2"]) != 0 {
				t.Fatalf("BatchTagsForObjects after delete = (%+v, %v), want empty", booksMap, err)
			}
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.ImpactReport, error) { return svc.Impact(c, tagFeatured.ID) }); !errors.Is(err, objecttags.ErrNotFound) {
				t.Fatalf("Impact on deleted tag err = %v, want ErrNotFound", err)
			}
		})

		t.Run("negative-cross-tenant-or-missing-tag-impact-and-delete-rejected", func(t *testing.T) {
			if _, err := ucharness.InQuery(mgr, betaCtx, func(c context.Context) (objecttags.ImpactReport, error) { return svc.Impact(c, tagUnused.ID) }); !errors.Is(err, objecttags.ErrNotFound) {
				t.Fatalf("cross-tenant Impact err = %v, want ErrNotFound", err)
			}
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.ImpactReport, error) { return svc.Impact(c, "tag_nonexistent") }); !errors.Is(err, objecttags.ErrNotFound) {
				t.Fatalf("missing tag Impact err = %v, want ErrNotFound", err)
			}
			// Beta deleting alpha's tag must fail with ErrNotFound and leave alpha's tag intact.
			err := mgr.Within(betaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.DeleteTag(work, tagUnused.ID)
			})
			if !errors.Is(err, objecttags.ErrNotFound) {
				t.Fatalf("cross-tenant DeleteTag err = %v, want ErrNotFound", err)
			}
			tags, listErr := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) ([]objecttags.Tag, error) { return svc.ListTags(c, "unused") })
			if listErr != nil || len(tags) != 1 || tags[0].ID != tagUnused.ID {
				t.Fatalf("alpha unused tag affected by cross-tenant delete: (%+v, %v)", tags, listErr)
			}
		})

		t.Run("boundary-unused-tag-has-zero-impact-and-empty-id-invalid", func(t *testing.T) {
			rep, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.ImpactReport, error) { return svc.Impact(c, tagUnused.ID) })
			if err != nil || rep.Total != 0 || len(rep.ByType) != 0 {
				t.Fatalf("unused tag Impact = (%+v, %v), want Total=0 ByType=[]", rep, err)
			}
			if _, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (objecttags.ImpactReport, error) { return svc.Impact(c, "   ") }); !errors.Is(err, objecttags.ErrInvalid) {
				t.Fatalf("empty Impact err = %v, want ErrInvalid", err)
			}
			err = mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				return svc.DeleteTag(work, "")
			})
			if !errors.Is(err, objecttags.ErrInvalid) {
				t.Fatalf("empty DeleteTag err = %v, want ErrInvalid", err)
			}
		})
	})
}

func TestUC_TAG_06_PurgeOrphansRemovesDeletedObjectAssignments(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		svc, mgr, actors := p1SetupObjectTags(t, env)
		alphaCtx := actors.AsUser(t, "t-alpha", "alice")
		linksTbl := env.Observer.Table("pangolin_objecttags", "links")

		liveNotes := map[string]bool{
			"n-keep":  true,
			"n-gone1": true,
			"n-gone2": true,
		}
		var failExists bool
		existsErr := errors.New("exists filter failure")

		if err := svc.RegisterTaggable(objecttags.TaggableSpec{
			Type:        "note",
			DisplayName: "Note",
			VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
				return req.CandidateIDs, nil
			},
			ExistsFilter: func(_ context.Context, ids []string) (map[string]bool, error) {
				if failExists {
					return nil, existsErr
				}
				out := make(map[string]bool, len(ids))
				for _, id := range ids {
					out[id] = liveNotes[id]
				}
				return out, nil
			},
		}); err != nil {
			t.Fatalf("RegisterTaggable note: %v", err)
		}

		// Second type without ExistsFilter must be safely skipped by PurgeOrphans.
		if err := svc.RegisterTaggable(objecttags.TaggableSpec{
			Type:        "noexists",
			DisplayName: "NoExistsFilter",
			VisibleFilter: func(_ context.Context, req objecttags.VisibilityRequest) ([]string, error) {
				return req.CandidateIDs, nil
			},
		}); err != nil {
			t.Fatalf("RegisterTaggable noexists: %v", err)
		}

		var t1, t2 objecttags.Tag
		if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
			var err error
			t1, err = svc.CreateTag(work, "alpha", nil)
			if err != nil {
				return err
			}
			t2, err = svc.CreateTag(work, "beta", nil)
			if err != nil {
				return err
			}
			if err := svc.AssignTags(work, "note", "n-keep", []string{t1.ID}); err != nil {
				return err
			}
			if err := svc.AssignTags(work, "note", "n-gone1", []string{t1.ID, t2.ID}); err != nil {
				return err
			}
			if err := svc.AssignTags(work, "note", "n-gone2", []string{t2.ID}); err != nil {
				return err
			}
			return svc.AssignTags(work, "noexists", "ne-1", []string{t1.ID})
		}); err != nil {
			t.Fatalf("seed notes: %v", err)
		}

		// Simulate deletion of n-gone1 and n-gone2 in the business domain.
		delete(liveNotes, "n-gone1")
		delete(liveNotes, "n-gone2")

		t.Run("negative-exists-filter-error-aborts-purge-without-deleting-links", func(t *testing.T) {
			failExists = true
			defer func() { failExists = false }()
			err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, err := svc.PurgeOrphans(work)
				return err
			})
			if !errors.Is(err, existsErr) {
				t.Fatalf("PurgeOrphans err = %v, want %v", err, existsErr)
			}
			if cnt := env.Observer.Count(t, linksTbl, "tenant_id='t-alpha'"); cnt != 5 {
				t.Fatalf("expected all 5 links preserved on error, got %d", cnt)
			}
		})

		t.Run("happy-purge-orphans-cleans-deleted-objects-and-preserves-live", func(t *testing.T) {
			var rep objecttags.PurgeReport
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				rep, err = svc.PurgeOrphans(work)
				return err
			}); err != nil {
				t.Fatalf("PurgeOrphans: %v", err)
			}
			if rep.Scanned != 3 || rep.Purged != 3 {
				t.Fatalf("PurgeReport = %+v, want Scanned=3 Purged=3", rep)
			}
			tagsMap, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "note", []string{"n-keep", "n-gone1", "n-gone2"})
			})
			if err != nil {
				t.Fatalf("BatchTagsForObjects: %v", err)
			}
			if len(tagsMap["n-keep"]) != 1 || len(tagsMap["n-gone1"]) != 0 || len(tagsMap["n-gone2"]) != 0 {
				t.Fatalf("unexpected tags after PurgeOrphans: %+v", tagsMap)
			}
		})

		t.Run("boundary-repeat-purge-is-noop-and-nil-exists-filter-type-preserved", func(t *testing.T) {
			var rep objecttags.PurgeReport
			if err := mgr.Within(alphaCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				var err error
				rep, err = svc.PurgeOrphans(work)
				return err
			}); err != nil {
				t.Fatalf("repeat PurgeOrphans: %v", err)
			}
			if rep.Purged != 0 {
				t.Fatalf("repeat PurgeOrphans Purged = %d, want 0", rep.Purged)
			}
			neMap, err := ucharness.InQuery(mgr, alphaCtx, func(c context.Context) (map[string][]objecttags.Tag, error) {
				return svc.BatchTagsForObjects(c, "noexists", []string{"ne-1"})
			})
			if err != nil || len(neMap["ne-1"]) != 1 {
				t.Fatalf("type without ExistsFilter altered: (%+v, %v)", neMap, err)
			}
		})
	})
}
