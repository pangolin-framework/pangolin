package journeys_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/modules/objecttags"
	objecttagsdb "github.com/pangolin-framework/pangolin/modules/objecttags/database"
	tagsl "github.com/pangolin-framework/pangolin/modules/objecttags/sharelink"
	"github.com/pangolin-framework/pangolin/modules/objectversioning"
	ovdb "github.com/pangolin-framework/pangolin/modules/objectversioning/database"
	"github.com/pangolin-framework/pangolin/modules/sharelink"
	sharelinkdb "github.com/pangolin-framework/pangolin/modules/sharelink/database"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/blob"
	blobdb "github.com/pangolin-framework/pangolin/platform/blob/database"
	bloblocal "github.com/pangolin-framework/pangolin/platform/blob/local"
	"github.com/pangolin-framework/pangolin/security/scope"
	"github.com/pangolin-framework/pangolin/tests/usecases/internal/ucharness"
)

func TestUC_JRN_03_DocumentCollaborationBlobVersionTagSharelinkBridge(t *testing.T) {
	ucharness.ForEachEngine(t, func(t *testing.T, env *ucharness.Env) {
		clk := ucharness.NewDefaultClock()
		ucharness.Migrate(t, env,
			ucharness.TenancyMigration(env.Engine),
			ucharness.ScopeMigration(env.Engine),
			ucharness.BlobMigration(env.Engine),
			ucharness.ObjectVersioningMigration(env.Engine),
			ucharness.ObjectTagsMigration(env.Engine),
			ucharness.SharelinkMigration(env.Engine),
		)
		mgr := env.NewUOW()
		actors := ucharness.NewActors(t, env)
		actors.EnsureScope(t, scope.ScopeRef{TenantID: "t-alpha", Kind: "tenant", ID: "t-alpha"})
		aliceCtx := actors.AsUser(t, "t-alpha", "alice")
		guestBaseCtx := actors.AsUser(t, "t-alpha", "guest")

		blobStore, _ := blobdb.NewStore(env.AppDB, env.Dialect)
		blobProv, _ := bloblocal.New(t.TempDir())
		blobReg, _ := blob.NewRegistry(blobProv, blobStore, blob.WithClock(clk))
		_ = blobReg.Register(blob.ContainerConfig{Name: "docs", StagingTTL: 5 * time.Minute})
		cont, _ := blobReg.Container("docs")

		ovStore, _ := ovdb.NewStore(env.AppDB, env.Dialect)
		ovSvc, _ := objectversioning.NewService(ovStore, objectversioning.WithClock(clk))

		slStore, _ := sharelinkdb.NewStore(env.AppDB, env.Dialect)
		slSvc, _ := sharelink.NewService(slStore, sharelink.WithClock(clk))
		bridge, _ := tagsl.NewBridge(slSvc, "doc")

		tagStore, _ := objecttagsdb.NewStore(env.AppDB, env.Dialect)
		tagSvc, _ := objecttags.NewService(tagStore, objecttags.WithReadSourceResolver(bridge))
		_ = tagSvc.RegisterTaggable(objecttags.TaggableSpec{
			Type:        "doc",
			DisplayName: "Document",
			VisibleFilter: bridge.WrapVisibleFilter(func(ctx context.Context, req objecttags.VisibilityRequest) ([]string, error) {
				if b, ok := scope.Current(ctx); ok && b.Principal.ID == "alice" {
					return req.CandidateIDs, nil
				}
				return nil, nil
			}),
		})

		var linkID, rawTok, tagID string

		t.Run("happy-stage-commit-overwrite-version-tag-share-redeem-and-revoke", func(t *testing.T) {
			// 1. Stage & Commit blob v1 + ObjectVersioning v1.
			s1, stageErr := cont.Stage(aliceCtx, "spec.txt", "text/plain", strings.NewReader("v1-content"))
			if stageErr != nil {
				t.Fatal(stageErr)
			}
			var v1, v2 objectversioning.Version
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := cont.Commit(work, s1.ID); err != nil {
					return err
				}
				var err error
				v1, _, err = ovSvc.Commit(work, objectversioning.CommitRequest{
					ObjectType: "doc", ObjectID: "doc-1", State: map[string]string{"blob_id": s1.ID, "body": "v1-content"},
				})
				return err
			}); err != nil {
				t.Fatalf("v1 commit: %v", err)
			}

			// 2. Overwrite with blob v2 + ObjectVersioning v2 (v1 preserved!).
			s2, stageErr2 := cont.Stage(aliceCtx, "spec.txt", "text/plain", strings.NewReader("v2-content"))
			if stageErr2 != nil {
				t.Fatal(stageErr2)
			}
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				if _, err := cont.Commit(work, s2.ID); err != nil {
					return err
				}
				var err error
				v2, _, err = ovSvc.Commit(work, objectversioning.CommitRequest{
					ObjectType: "doc", ObjectID: "doc-1", State: map[string]string{"blob_id": s2.ID, "body": "v2-content"},
				})
				return err
			}); err != nil || v2.Number != 2 {
				t.Fatalf("v2 commit = (%+v, %v)", v2, err)
			}

			// Verify blob v1 is still readable!
			_, rc1, err := cont.Open(aliceCtx, s1.ID)
			if err != nil {
				t.Fatalf("Open v1: %v", err)
			}
			b1, _ := io.ReadAll(rc1)
			_ = rc1.Close()
			if string(b1) != "v1-content" {
				t.Fatalf("v1 content=%q", string(b1))
			}
			_ = v1

			// 3. Tag doc-1 and doc-secret, create ShareLink for doc-1.
			if err := mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				tg, err := tagSvc.CreateTag(work, "contract", nil)
				if err != nil {
					return err
				}
				tagID = tg.ID
				if err := tagSvc.AssignTags(work, "doc", "doc-1", []string{tagID}); err != nil {
					return err
				}
				if err := tagSvc.AssignTags(work, "doc", "doc-secret", []string{tagID}); err != nil {
					return err
				}
				lk, tok, err := slSvc.Create(work, sharelink.CreateRequest{
					ResourceType: "doc", ResourceID: "doc-1", AllowedActions: []string{"read"}, AllowAnonymous: true, TTL: time.Hour,
				})
				linkID, rawTok = lk.ID, tok
				return err
			}); err != nil {
				t.Fatalf("tag & share: %v", err)
			}

			// 4. Guest redeems via bridge -> sees doc-1 tags only, NOT doc-secret!
			guestCtx, _, err := bridge.RedeemAndAttach(guestBaseCtx, rawTok, "read")
			if err != nil {
				t.Fatalf("RedeemAndAttach: %v", err)
			}
			sr, err := ucharness.InQuery(mgr, guestCtx, func(c context.Context) (objecttags.SearchPage, error) {
				return tagSvc.Search(c, objecttags.SearchRequest{TagIDs: []string{tagID}})
			})
			if err != nil || len(sr.Items) != 1 || sr.Items[0].ObjectID != "doc-1" {
				t.Fatalf("guest search = (%+v, %v), want doc-1 only", sr, err)
			}

			// 5. Revoke sharelink -> subsequent redeem rejected with ErrRevoked!
			if err := ucharness.Exec(mgr, aliceCtx, func(work context.Context) error { return slSvc.Revoke(work, linkID) }); err != nil {
				t.Fatalf("Revoke: %v", err)
			}
			if _, _, err := bridge.RedeemAndAttach(guestBaseCtx, rawTok, "read"); !errors.Is(err, sharelink.ErrRevoked) {
				t.Fatalf("post-revoke redeem err = %v, want ErrRevoked", err)
			}

			// Observer DB inventory
			if env.Observer.Count(t, env.Observer.Table("pangolin_blob", "objects"), "tenant_id='t-alpha' AND state='committed'") != 2 {
				t.Fatal("Observer expected 2 committed blobs")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_objectversioning", "versions"), "object_id='doc-1'") != 2 {
				t.Fatal("Observer expected 2 versions for doc-1")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_objecttags", "links"), "tag_id='"+tagID+"'") != 2 {
				t.Fatal("Observer expected 2 tag links")
			}
			if env.Observer.Count(t, env.Observer.Table("pangolin_sharelink", "links"), "id='"+linkID+"' AND revoked_at IS NOT NULL") != 1 {
				t.Fatal("Observer expected revoked sharelink row")
			}
		})

		t.Run("negative-guest-cannot-see-unshared-doc-or-use-revoked-link", func(t *testing.T) {
			if err := mgr.Within(guestBaseCtx, uow.Options{Mode: uow.ReadOnly}, func(c context.Context) error { return tagSvc.CheckVisible(c, "doc", "doc-secret", true) }); err == nil {
				t.Fatal("guest without sharelink saw doc-secret")
			}
		})

		t.Run("boundary-rolled-back-blob-commit-leaves-invisible", func(t *testing.T) {
			sRb, stageErr := cont.Stage(aliceCtx, "rb.txt", "text/plain", strings.NewReader("rb"))
			if stageErr != nil {
				t.Fatal(stageErr)
			}
			_ = mgr.Within(aliceCtx, uow.Options{Mode: uow.ReadWrite}, func(work context.Context) error {
				_, _ = cont.Commit(work, sRb.ID)
				return errors.New("abort")
			})
			if _, _, err := cont.Open(aliceCtx, sRb.ID); !errors.Is(err, blob.ErrNotFound) {
				t.Fatalf("rolled back blob Open err = %v, want ErrNotFound", err)
			}
		})
	})
}
