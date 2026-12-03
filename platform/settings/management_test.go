package settings

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/config"
	"github.com/pangolin-framework/pangolin/platform/cache"
	"github.com/pangolin-framework/pangolin/security/keyring"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func TestEncryptedSettingsAndChainInspection(t *testing.T) {
	ctx := contextFor(t, "tenant", "tenant")
	b, _ := scope.Current(ctx)

	krStore, err := keyring.NewMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	krMgr, err := keyring.NewManager(krStore, keyring.WithAutoInit(map[string]keyring.Algorithm{
		keyring.PurposeSettingsEncryption: keyring.AlgAES256GCM,
	}))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := keyring.NewAESGCMEncryptor(krMgr, true)
	if err != nil {
		t.Fatal(err)
	}

	mem := NewMemoryProvider(nil)
	cfgReader, err := config.ParseJSON([]byte(`{"Settings":{"smtp.host":"mail.env.local","smtp.password":"env-secret"}}`))
	if err != nil {
		t.Fatal(err)
	}
	prov, err := WithLockedConfiguration(mem, cfgReader, nil, "smtp.host")
	if err != nil {
		t.Fatal(err)
	}
	c, _ := cache.NewMemory("app", "v", 32)
	s, err := NewWithOptions(prov, c, nil, time.Minute,
		WithEncryptor(enc, keyring.PurposeSettingsEncryption),
		WithDefinitions(
			Definition{Key: "smtp.host", Group: "mail", Default: json.RawMessage(`"localhost"`), Inherit: true},
			Definition{Key: "smtp.password", Group: "mail", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true},
		),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Locked key rejects runtime Update and Delete.
	if _, err := s.Update(ctx, allow(true), "smtp.host", json.RawMessage(`"override.local"`)); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked Update = %v, want ErrLocked", err)
	}
	if _, err := s.Delete(ctx, allow(true), "smtp.host"); !errors.Is(err, ErrLocked) {
		t.Fatalf("locked Delete = %v, want ErrLocked", err)
	}
	// Even if underlying store somehow has a tenant entry, locked config wins!
	if _, err := mem.Put(ctx, Layer{Ref: b.Ref}, "smtp.host", json.RawMessage(`"stale-db.local"`)); err != nil {
		t.Fatal(err)
	}
	res, err := s.Resolve(ctx, "smtp.host")
	if err != nil || string(res.Value) != `"mail.env.local"` {
		t.Fatalf("locked Resolve = (%+v, %v), want mail.env.local", res, err)
	}
	insHost, err := s.Inspect(ctx, "smtp.host")
	if err != nil || !insHost.Locked || insHost.EffectiveLayer != LayerConfig || string(insHost.Effective) != `"mail.env.local"` {
		t.Fatalf("Inspect(smtp.host) = (%+v, %v)", insHost, err)
	}

	// Encrypted setting stores ciphertext (never plaintext) in MemoryProvider.
	if _, err := s.Update(ctx, allow(true), "smtp.password", json.RawMessage(`"top-secret-pw"`)); err != nil {
		t.Fatalf("Update encrypted: %v", err)
	}
	rawSnap, err := mem.ReadDetailed(ctx, []Layer{{Ref: b.Ref}}, "smtp.password")
	if err != nil {
		t.Fatal(err)
	}
	storedStr := string(rawSnap.ByLayer[Layer{Ref: b.Ref}])
	if strings.Contains(storedStr, "top-secret-pw") || !strings.Contains(storedStr, "__pangolin_enc") {
		t.Fatalf("expected encrypted envelope in store, got %s", storedStr)
	}
	// Resolve decrypts for authorized backend code.
	resPw, err := s.Resolve(ctx, "smtp.password")
	if err != nil || string(resPw.Value) != `"top-secret-pw"` {
		t.Fatalf("Resolve encrypted = (%+v, %v)", resPw, err)
	}
	// Inspect redacts encrypted values in both Effective and Chain!
	insPw, err := s.Inspect(ctx, "smtp.password")
	if err != nil || !insPw.Encrypted || string(insPw.Effective) != `"[REDACTED]"` || insPw.EffectiveLayer != LayerTenant {
		t.Fatalf("Inspect(smtp.password) = (%+v, %v)", insPw, err)
	}
	for _, entry := range insPw.Chain {
		if entry.Defined && string(entry.Value) != `"[REDACTED]"` {
			t.Fatalf("chain entry %s leaked unredacted secret: %s", entry.Layer, entry.Value)
		}
	}

	// Ciphertext transplanted to another tenant fails AAD verification.
	otherCtx := bindingFor(t, "tenant-evil", "tenant", "tenant-evil")
	otherB, _ := scope.Current(otherCtx)
	if _, err := mem.Put(otherCtx, Layer{Ref: otherB.Ref}, "smtp.password", rawSnap.ByLayer[Layer{Ref: b.Ref}]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(otherCtx, "smtp.password"); err == nil {
		t.Fatal("transplanted ciphertext across tenants must fail decryption")
	}

	// Encrypted setting without Encryptor fails closed.
	noEncSvc, _ := New(NewMemoryProvider(nil), c, nil, time.Minute, Definition{Key: "sec", Default: json.RawMessage(`""`), Encrypted: true})
	if _, err := noEncSvc.Update(ctx, allow(true), "sec", json.RawMessage(`"x"`)); !errors.Is(err, ErrEncryptorRequired) {
		t.Fatalf("expected ErrEncryptorRequired, got %v", err)
	}
}

func TestListValidationPreDeleteHooksAndReload(t *testing.T) {
	ctx := contextFor(t, "tenant", "tenant")
	inUse := map[string]bool{"ch-1": true}
	type channel struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}

	var reloaded []string
	mem := NewMemoryProvider(nil)
	c, _ := cache.NewMemory("app", "v", 32)
	s, err := NewWithOptions(mem, c, nil, time.Minute,
		WithReloadListener(func(_ context.Context, ch Change) {
			reloaded = append(reloaded, ch.Key)
		}),
		WithDefinitions(Definition{
			Key:     "notify.channels",
			Default: json.RawMessage(`[]`),
			Inherit: true,
			ListItemValidator: func(raw json.RawMessage) error {
				var ch channel
				if err := json.Unmarshal(raw, &ch); err != nil || ch.ID == "" || ch.Name == "" {
					return errors.New("invalid channel")
				}
				return nil
			},
			ListItemKey: func(raw json.RawMessage) (string, error) {
				var ch channel
				if err := json.Unmarshal(raw, &ch); err != nil {
					return "", err
				}
				return ch.ID, nil
			},
			BeforeItemRemove: func(_ context.Context, _ Layer, itemKey string, _ json.RawMessage) error {
				if inUse[itemKey] {
					return errors.New("channel is referenced")
				}
				return nil
			},
			BeforeDelete: func(_ context.Context, _ Layer, _ json.RawMessage) error {
				if inUse["ch-1"] {
					return errors.New("cannot reset while ch-1 in use")
				}
				return nil
			},
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Invalid list item rejected.
	if _, err := s.Update(ctx, allow(true), "notify.channels", json.RawMessage(`[{"id":"ch-1"}]`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid list item = %v, want ErrInvalid", err)
	}
	// Duplicate item keys rejected.
	if _, err := s.Update(ctx, allow(true), "notify.channels", json.RawMessage(`[{"id":"ch-1","name":"A"},{"id":"ch-1","name":"B"}]`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate list item key = %v, want ErrInvalid", err)
	}
	// Valid list write succeeds.
	if _, err := s.Update(ctx, allow(true), "notify.channels", json.RawMessage(`[{"id":"ch-1","name":"Email"},{"id":"ch-2","name":"SMS"}]`)); err != nil {
		t.Fatalf("valid list update: %v", err)
	}
	// Removing in-use item ch-1 blocked by BeforeItemRemove.
	if _, err := s.Update(ctx, allow(true), "notify.channels", json.RawMessage(`[{"id":"ch-2","name":"SMS"}]`)); !errors.Is(err, ErrDeleteProtected) {
		t.Fatalf("remove protected item = %v, want ErrDeleteProtected", err)
	}
	// Deleting entire setting blocked by BeforeDelete.
	if _, err := s.Delete(ctx, allow(true), "notify.channels"); !errors.Is(err, ErrDeleteProtected) {
		t.Fatalf("Delete protected setting = %v, want ErrDeleteProtected", err)
	}
	// Removing unused ch-2 succeeds.
	if _, err := s.Update(ctx, allow(true), "notify.channels", json.RawMessage(`[{"id":"ch-1","name":"Email"}]`)); err != nil {
		t.Fatalf("remove unused ch-2: %v", err)
	}
	// Once ch-1 is no longer in use, Delete succeeds and falls back to Default [].
	inUse["ch-1"] = false
	if _, err := s.Delete(ctx, allow(true), "notify.channels"); err != nil {
		t.Fatalf("Delete after release: %v", err)
	}
	res, err := s.Resolve(ctx, "notify.channels")
	if err != nil || string(res.Value) != `[]` {
		t.Fatalf("Resolve after delete = (%+v, %v)", res, err)
	}
	// Cross-node Reload triggers listener.
	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if !slices.Contains(reloaded, "notify.channels") || len(reloaded) < 3 {
		t.Fatalf("expected reload notifications, got %v", reloaded)
	}

	// RegisterPermissions declares all 4 settings permission codes cleanly.
	reg, err := policy.NewRegistry(policy.DefinitionProviderFunc(RegisterPermissions))
	if err != nil || !reg.Has(PermissionRead) || !reg.Has(PermissionWrite) || !reg.Has(PermissionWriteGlobal) || !reg.Has(PermissionWriteUser) {
		t.Fatalf("RegisterPermissions failed: reg=%v err=%v", reg, err)
	}
}
