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
	if err := RegisterPermissions(nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("RegisterPermissions(nil) = %v, want ErrInvalid", err)
	}
}

type stubEncryptor struct {
	encErr error
	decOut []byte
	decErr error
	decRaw bool
}

func (e stubEncryptor) Encrypt(_ context.Context, _ string, plaintext, _ []byte) ([]byte, error) {
	if e.encErr != nil {
		return nil, e.encErr
	}
	return append([]byte("enc:"), plaintext...), nil
}

func (e stubEncryptor) Decrypt(_ context.Context, _ string, ciphertext, _ []byte) ([]byte, error) {
	if e.decErr != nil {
		return nil, e.decErr
	}
	if e.decRaw {
		return e.decOut, nil
	}
	return []byte(strings.TrimPrefix(string(ciphertext), "enc:")), nil
}

type plainOnlyProvider struct {
	mu      map[string]Snapshot
	readErr error
}

func (p plainOnlyProvider) Read(_ context.Context, _ []Layer, key string) (Snapshot, error) {
	if p.readErr != nil {
		return Snapshot{}, p.readErr
	}
	return p.mu[key], nil
}

type plainMutableProvider struct {
	plainOnlyProvider
	putCalled bool
	delCalled bool
}

func (p *plainMutableProvider) Put(context.Context, Layer, string, json.RawMessage) (uint64, error) {
	p.putCalled = true
	return 1, nil
}

func (p *plainMutableProvider) Delete(context.Context, Layer, string) (uint64, error) {
	p.delCalled = true
	return 1, nil
}

type failingDetailedProvider struct {
	err error
}

func (f failingDetailedProvider) Read(context.Context, []Layer, string) (Snapshot, error) {
	return Snapshot{}, f.err
}

func (f failingDetailedProvider) ReadDetailed(context.Context, []Layer, string) (DetailedSnapshot, error) {
	return DetailedSnapshot{}, f.err
}

func TestManagementOptionsAndEdgeCases(t *testing.T) {
	ctx := contextFor(t, "tenant", "tenant")
	b, _ := scope.Current(ctx)
	c, _ := cache.NewMemory("app", "v", 64)
	mem := NewMemoryProvider(nil)

	// NewWithOptions validation and nil option handling.
	if _, err := NewWithOptions(nil, c, nil, time.Minute); !errors.Is(err, ErrInvalid) {
		t.Fatalf("NewWithOptions nil provider = %v", err)
	}
	if _, err := NewWithOptions(mem, c, nil, time.Minute, WithDefinitions(Definition{Key: "", Default: json.RawMessage(`1`)})); !errors.Is(err, ErrInvalid) {
		t.Fatalf("WithDefinitions empty key = %v", err)
	}
	if _, err := NewWithOptions(mem, c, nil, time.Minute,
		WithDefinitions(Definition{Key: "dup", Default: json.RawMessage(`1`)}, Definition{Key: "dup", Default: json.RawMessage(`2`)}),
	); !errors.Is(err, ErrInvalid) {
		t.Fatalf("WithDefinitions duplicate = %v", err)
	}
	if _, err := NewWithOptions(mem, c, nil, time.Minute, WithEncryptor(nil, "")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("WithEncryptor nil = %v", err)
	}
	if _, err := NewWithOptions(mem, c, nil, time.Minute, WithLockedKeys(" ")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("WithLockedKeys blank = %v", err)
	}
	if _, err := NewWithOptions(mem, c, nil, time.Minute, WithReloadListener(nil)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("WithReloadListener nil = %v", err)
	}

	// Build service with nil option, WithLockedKeys, WithEncryptor(empty purpose), OnReload.
	var onReloadCalls []string
	svc, err := NewWithOptions(mem, c, nil, time.Minute,
		nil,
		WithEncryptor(stubEncryptor{}, ""),
		WithLockedKeys("locked.via.opt"),
		WithDefinitions(
			Definition{
				Key:     "validated",
				Default: json.RawMessage(`"ok"`),
				Inherit: true,
				Validate: func(v json.RawMessage) error {
					if string(v) == `"bad"` {
						return errors.New("bad")
					}
					return nil
				},
			},
			Definition{Key: "locked.via.opt", Default: json.RawMessage(`"def"`), Inherit: true},
			Definition{Key: "secret", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true},
			Definition{
				Key:     "list",
				Default: json.RawMessage(`[]`),
				Inherit: true,
				ListItemKey: func(raw json.RawMessage) (string, error) {
					var m map[string]string
					if err := json.Unmarshal(raw, &m); err != nil {
						return "", err
					}
					return m["id"], nil
				},
				BeforeItemRemove: func(_ context.Context, _ Layer, _ string, _ json.RawMessage) error {
					return nil
				},
			},
		),
	)
	if err != nil {
		t.Fatal(err)
	}

	// OnReload edge cases and registration.
	var nilSvc *Service
	nilSvc.OnReload(func(context.Context, Change) {})
	svc.OnReload(nil)
	svc.OnReload(func(_ context.Context, ch Change) {
		onReloadCalls = append(onReloadCalls, ch.Key)
	})

	// HandleChange & Reload edge cases.
	if err := nilSvc.HandleChange(ctx, Change{Key: "validated"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nilSvc.HandleChange = %v", err)
	}
	if err := svc.HandleChange(nil, Change{Key: "validated"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("HandleChange nil ctx = %v", err)
	}
	if err := svc.HandleChange(ctx, Change{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("HandleChange empty key = %v", err)
	}
	// HandleChange without bound scope still notifies listeners.
	if err := svc.HandleChange(context.Background(), Change{Key: "validated"}); err != nil {
		t.Fatalf("HandleChange unbound = %v", err)
	}
	if err := nilSvc.Reload(ctx); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nilSvc.Reload = %v", err)
	}
	if err := svc.Reload(ctx, "no.such.key"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Reload unknown key = %v", err)
	}
	if err := svc.Reload(ctx, "validated"); err != nil {
		t.Fatalf("Reload explicit key = %v", err)
	}
	if len(onReloadCalls) < 2 {
		t.Fatalf("expected OnReload calls, got %v", onReloadCalls)
	}

	// UpdateLayer across LayerUser, LayerGlobal, own layer, invalid layer, unbound ctx, denied auth, unknown key, locked key, validate error.
	if _, err := svc.UpdateLayer(context.Background(), allow(true), LayerTenant, "validated", json.RawMessage(`"x"`)); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UpdateLayer unbound = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerConfig, "validated", json.RawMessage(`"x"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateLayer bad layer = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(false), LayerGlobal, "validated", json.RawMessage(`"x"`)); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("UpdateLayer denied = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerUser, "validated", json.RawMessage(`"u"`)); err != nil {
		t.Fatalf("UpdateLayer user = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerGlobal, "validated", json.RawMessage(`"g"`)); err != nil {
		t.Fatalf("UpdateLayer global = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), "", "unknown", json.RawMessage(`"x"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateLayer unknown key = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerTenant, "locked.via.opt", json.RawMessage(`"x"`)); !errors.Is(err, ErrLocked) {
		t.Fatalf("UpdateLayer locked via opt = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerTenant, "validated", json.RawMessage(`"bad"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateLayer Validate reject = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerTenant, "list", json.RawMessage(`"not-an-array"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateLayer non-array list = %v", err)
	}
	if _, err := svc.UpdateLayer(ctx, allow(true), LayerTenant, "list", json.RawMessage(`[{"id":"   "}]`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateLayer empty list item key = %v", err)
	}

	// ListInspections & Inspect error paths.
	list, err := svc.ListInspections(ctx)
	if err != nil || len(list) != 4 {
		t.Fatalf("ListInspections = (%d, %v)", len(list), err)
	}
	if _, err := svc.ListInspections(context.Background()); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("ListInspections unbound = %v", err)
	}
	if _, err := svc.Inspect(ctx, "unknown"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Inspect unknown = %v", err)
	}
	orgCtx := contextFor(t, "org.organization", "o1")
	if _, err := svc.Inspect(orgCtx, "validated"); !errors.Is(err, scope.ErrAuthorityUnavailable) {
		t.Fatalf("Inspect org without ancestry = %v", err)
	}

	// Delete & DeleteLayer error paths.
	if _, err := svc.Delete(context.Background(), allow(true), "validated"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("Delete unbound = %v", err)
	}
	if _, err := svc.DeleteLayer(context.Background(), allow(true), LayerTenant, "validated"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("DeleteLayer unbound = %v", err)
	}
	if _, err := svc.DeleteLayer(ctx, allow(true), LayerConfig, "validated"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteLayer bad layer = %v", err)
	}
	if _, err := svc.DeleteLayer(ctx, allow(false), LayerTenant, "validated"); !errors.Is(err, scope.ErrDenied) {
		t.Fatalf("DeleteLayer denied = %v", err)
	}
	if _, err := svc.DeleteLayer(ctx, allow(true), LayerTenant, "unknown"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteLayer unknown = %v", err)
	}
	if _, err := svc.DeleteLayer(ctx, allow(true), LayerTenant, "locked.via.opt"); !errors.Is(err, ErrLocked) {
		t.Fatalf("DeleteLayer locked = %v", err)
	}

	// Encrypted seal/open error paths.
	badEncSvc, _ := NewWithOptions(mem, c, nil, time.Minute,
		WithEncryptor(stubEncryptor{encErr: errors.New("enc fail"), decRaw: true, decOut: []byte("not-json")}, ""),
		WithDefinitions(Definition{Key: "sec", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true}),
	)
	if _, err := badEncSvc.Update(ctx, allow(true), "sec", json.RawMessage(`"x"`)); err == nil {
		t.Fatal("expected sealValue encrypt error")
	}
	// Stored malformed envelope -> ErrInvalid on openValue.
	_, _ = mem.Put(ctx, Layer{Ref: b.Ref}, "sec", json.RawMessage(`{"__pangolin_enc":""}`))
	if _, err := badEncSvc.Resolve(ctx, "sec"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty ciphertext envelope = %v, want ErrInvalid", err)
	}
	if _, err := badEncSvc.Inspect(ctx, "sec"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Inspect malformed envelope = %v, want ErrInvalid", err)
	}
	// Stored envelope decrypting to invalid JSON -> ErrInvalid.
	_, _ = mem.Put(ctx, Layer{Ref: b.Ref}, "sec", json.RawMessage(`{"__pangolin_enc":"abc"}`))
	if _, err := badEncSvc.Resolve(ctx, "sec"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("decrypted non-json = %v, want ErrInvalid", err)
	}
	// Open without encryptor -> ErrEncryptorRequired.
	noEncSvc, _ := New(mem, c, nil, time.Minute, Definition{Key: "sec", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true})
	if _, err := noEncSvc.Resolve(ctx, "sec"); !errors.Is(err, ErrEncryptorRequired) {
		t.Fatalf("openValue without encryptor = %v, want ErrEncryptorRequired", err)
	}

	// Stored invalid plaintext triggers validateDefinitionValue in resolveDetailed & Inspect.
	_, _ = mem.Put(ctx, Layer{Ref: b.Ref}, "validated", json.RawMessage(`"bad"`))
	if _, err := svc.Resolve(ctx, "validated"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("resolveDetailed stored invalid value = %v", err)
	}
	if _, err := svc.Inspect(ctx, "validated"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Inspect stored invalid value = %v", err)
	}

	// ConfigValue invalid in resolveDetailed (both locked and unlocked) and Inspect.
	badCfgR, _ := config.ParseJSON([]byte(`{"Settings":{"validated":"bad"}}`))
	badCfgUnlocked, _ := WithConfiguration(NewMemoryProvider(nil), badCfgR, nil)
	badCfgLocked, _ := WithLockedConfiguration(NewMemoryProvider(nil), badCfgR, nil, "validated")
	defVal := Definition{Key: "validated", Default: json.RawMessage(`"ok"`), Inherit: true, Validate: func(v json.RawMessage) error {
		if string(v) == `"bad"` {
			return errors.New("bad")
		}
		return nil
	}}
	for _, p := range []Provider{badCfgUnlocked, badCfgLocked} {
		cs, _ := New(p, c, nil, time.Minute, defVal)
		if _, err := cs.Resolve(ctx, "validated"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Resolve invalid config = %v", err)
		}
		if _, err := cs.Inspect(ctx, "validated"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("Inspect invalid config = %v", err)
		}
	}

	// checkRemovedListItems defensive branches.
	defList := Definition{
		Key:     "l",
		Default: json.RawMessage(`[]`),
		ListItemKey: func(raw json.RawMessage) (string, error) {
			var m map[string]string
			if err := json.Unmarshal(raw, &m); err != nil {
				return "", err
			}
			return m["id"], nil
		},
		BeforeItemRemove: func(context.Context, Layer, string, json.RawMessage) error { return nil },
	}
	if err := checkRemovedListItems(ctx, defList, Layer{}, json.RawMessage(`"not-arr"`), json.RawMessage(`[]`)); err != nil {
		t.Fatalf("non-array prevRaw = %v", err)
	}
	if err := checkRemovedListItems(ctx, defList, Layer{}, json.RawMessage(`[]`), json.RawMessage(`"not-arr"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-array nextRaw = %v", err)
	}
	if err := checkRemovedListItems(ctx, defList, Layer{}, json.RawMessage(`[]`), json.RawMessage(`[123]`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad item in nextRaw = %v", err)
	}
	if err := checkRemovedListItems(ctx, defList, Layer{}, json.RawMessage(`[123]`), json.RawMessage(`[]`)); err != nil {
		t.Fatalf("bad item in prevRaw should be skipped, got %v", err)
	}

	// Non-DetailedProvider Resolve (cache miss + cache hit + invalid value + encrypted) & Inspect & Put/Delete unsupported.
	plain := plainOnlyProvider{mu: map[string]Snapshot{
		"k":   {Version: 7, Values: []json.RawMessage{json.RawMessage(`"v7"`)}},
		"bad": {Version: 1, Values: []json.RawMessage{json.RawMessage(`"bad"`)}},
	}}
	cPlain, _ := cache.NewMemory("app", "v", 16)
	plainSvc, _ := New(plain, cPlain, nil, time.Minute,
		Definition{Key: "k", Default: json.RawMessage(`"def"`), Inherit: true},
		Definition{Key: "bad", Default: json.RawMessage(`"ok"`), Inherit: true, Validate: func(v json.RawMessage) error {
			if string(v) == `"bad"` {
				return errors.New("bad")
			}
			return nil
		}},
		Definition{Key: "enc", Default: json.RawMessage(`""`), Inherit: true, Encrypted: true},
	)
	res1, err := plainSvc.Resolve(ctx, "k")
	if err != nil || string(res1.Value) != `"v7"` {
		t.Fatalf("plain Resolve miss = (%+v, %v)", res1, err)
	}
	res2, err := plainSvc.Resolve(ctx, "k")
	if err != nil || string(res2.Value) != `"v7"` {
		t.Fatalf("plain Resolve hit = (%+v, %v)", res2, err)
	}
	if _, err := plainSvc.Resolve(ctx, "bad"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("plain Resolve bad value = %v", err)
	}
	if _, err := plainSvc.Resolve(ctx, "enc"); !errors.Is(err, ErrEncryptorRequired) {
		t.Fatalf("plain Resolve encrypted = %v", err)
	}
	if ins, err := plainSvc.Inspect(ctx, "k"); err != nil || ins.Version != 7 {
		t.Fatalf("plain Inspect = (%+v, %v)", ins, err)
	}
	if _, err := plainSvc.Update(ctx, allow(true), "k", json.RawMessage(`"x"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("plain Update = %v", err)
	}
	if _, err := plainSvc.Delete(ctx, allow(true), "k"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("plain Delete = %v", err)
	}
	if _, exists, err := plainSvc.readLayerPlaintext(ctx, Definition{Key: "k"}, Layer{}); exists || !errors.Is(err, ErrInvalid) {
		t.Fatalf("plain readLayerPlaintext = (%v, %v), want (false, ErrInvalid)", exists, err)
	}
	// BeforeDelete & BeforeItemRemove MUST fail closed on non-DetailedProvider (both direct and wrapped in ConfigurationProvider).
	cfgPlain, _ := config.ParseJSON([]byte(`{"Settings":{}}`))
	for _, wrap := range []bool{false, true} {
		pm := &plainMutableProvider{plainOnlyProvider: plainOnlyProvider{mu: map[string]Snapshot{}}}
		var prov Provider = pm
		if wrap {
			prov, _ = WithConfiguration(pm, cfgPlain, nil)
		}
		protSvc, err := New(prov, cPlain, nil, time.Minute, Definition{
			Key:              "prot",
			Default:          json.RawMessage(`[]`),
			Inherit:          true,
			ListItemKey:      func(json.RawMessage) (string, error) { return "id", nil },
			BeforeItemRemove: func(context.Context, Layer, string, json.RawMessage) error { return nil },
			BeforeDelete:     func(context.Context, Layer, json.RawMessage) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := protSvc.Update(ctx, allow(true), "prot", json.RawMessage(`[]`)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("wrap=%v Update with BeforeItemRemove on non-DetailedProvider must fail closed, got %v", wrap, err)
		}
		if _, err := protSvc.Delete(ctx, allow(true), "prot"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("wrap=%v Delete with BeforeDelete on non-DetailedProvider must fail closed, got %v", wrap, err)
		}
		if pm.putCalled || pm.delCalled {
			t.Fatalf("wrap=%v non-DetailedProvider Put/Delete must NOT be called when hooks fail closed", wrap)
		}
	}

	// Plain provider error on Inspect, DetailedProvider error on Resolve / Inspect / readLayerPlaintext (BeforeItemRemove + BeforeDelete).
	plainErrSvc, _ := New(plainOnlyProvider{readErr: errors.New("plain down")}, cPlain, nil, time.Minute, Definition{Key: "k", Default: json.RawMessage(`"def"`), Inherit: true})
	if _, err := plainErrSvc.Inspect(ctx, "k"); err == nil {
		t.Fatal("expected plain Inspect error")
	}
	detErr := errors.New("detailed down")
	detErrSvc, _ := New(failingDetailedProvider{err: detErr}, cPlain, nil, time.Minute,
		Definition{
			Key: "k", Default: json.RawMessage(`[]`), Inherit: true,
			ListItemKey:      func(json.RawMessage) (string, error) { return "id", nil },
			BeforeItemRemove: func(context.Context, Layer, string, json.RawMessage) error { return nil },
			BeforeDelete:     func(context.Context, Layer, json.RawMessage) error { return nil },
		},
	)
	if _, err := detErrSvc.Resolve(ctx, "k"); !errors.Is(err, detErr) {
		t.Fatalf("detErrSvc.Resolve = %v", err)
	}
	if _, err := detErrSvc.Inspect(ctx, "k"); !errors.Is(err, detErr) {
		t.Fatalf("detErrSvc.Inspect = %v", err)
	}
	if _, err := detErrSvc.Update(ctx, allow(true), "k", json.RawMessage(`[]`)); !errors.Is(err, detErr) {
		t.Fatalf("detErrSvc.Update readLayerPlaintext = %v", err)
	}
	if _, err := detErrSvc.Delete(ctx, allow(true), "k"); !errors.Is(err, detErr) {
		t.Fatalf("detErrSvc.Delete readLayerPlaintext = %v", err)
	}

	// MemoryProvider Read / ReadDetailed / Delete edge cases.
	pubFail := errors.New("pub fail")
	mp := NewMemoryProvider(PublisherFunc(func(context.Context, Change) error { return pubFail }))
	if _, err := mp.Read(nil, nil, "k"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mp.Read(nil) = %v", err)
	}
	if _, err := mp.ReadDetailed(nil, nil, "k"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mp.ReadDetailed(nil) = %v", err)
	}
	if _, err := mp.Delete(nil, Layer{}, "k"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("mp.Delete(nil) = %v", err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := mp.ReadDetailed(canceledCtx, nil, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("mp.ReadDetailed(canceled) = %v", err)
	}
	if _, err := mp.Delete(canceledCtx, Layer{}, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("mp.Delete(canceled) = %v", err)
	}
	if v, err := mp.Delete(ctx, Layer{}, "k"); v == 0 || !errors.Is(err, pubFail) {
		t.Fatalf("mp.Delete publish fail = (%d, %v)", v, err)
	}
}

func TestDisallowUserLayerAndIsLocked(t *testing.T) {
	c, _ := cache.NewMemory("app", "v", 64)
	mem := NewMemoryProvider(nil)
	cfgReader, err := config.ParseJSON([]byte(`{"Settings":{"policy.locked":"cfg-val"}}`))
	if err != nil {
		t.Fatal(err)
	}
	prov, err := WithLockedConfiguration(mem, cfgReader, nil, "policy.locked")
	if err != nil {
		t.Fatal(err)
	}
	enterprise := scope.ScopeRef{TenantID: "tenant", Kind: "org.enterprise", ID: "enterprise"}
	svc, err := NewWithOptions(prov, c, parent{ref: enterprise}, time.Minute,
		WithLockedKeys("policy.opt_locked"),
		WithDefinitions(
			Definition{Key: "policy.key", Default: json.RawMessage(`"default"`), Inherit: true, DisallowUserLayer: true},
			Definition{Key: "policy.flat", Default: json.RawMessage(`"flat-def"`), Inherit: false, DisallowUserLayer: true},
			Definition{Key: "policy.locked", Default: json.RawMessage(`"def"`), Inherit: true, DisallowUserLayer: true},
			Definition{Key: "policy.opt_locked", Default: json.RawMessage(`"def"`), Inherit: true, DisallowUserLayer: true},
		),
	)
	if err != nil {
		t.Fatal(err)
	}

	// IsLocked checks across nil receiver, empty key, unlocked, WithLockedKeys, and WithLockedConfiguration.
	var nilSvc *Service
	if nilSvc.IsLocked("policy.locked") || svc.IsLocked("") || svc.IsLocked("policy.key") {
		t.Fatal("expected unlocked/nil/empty IsLocked to be false")
	}
	if !svc.IsLocked("policy.locked") || !svc.IsLocked("policy.opt_locked") {
		t.Fatal("expected locked keys to report IsLocked == true")
	}

	tenantCtx := contextFor(t, "tenant", "tenant")
	entCtx := contextFor(t, "org.enterprise", "enterprise")
	orgCtx := contextFor(t, "org.organization", "org")
	tb, _ := scope.Current(tenantCtx)

	// Layers omits LayerUser across all scope kinds and Inherit modes.
	if got, err := svc.Layers(tenantCtx, "policy.key"); err != nil || !slices.Equal(got, []LayerName{LayerTenant, LayerGlobal, LayerConfig, LayerDefault}) {
		t.Fatalf("tenant Layers = (%v, %v)", got, err)
	}
	if got, err := svc.Layers(entCtx, "policy.key"); err != nil || !slices.Equal(got, []LayerName{LayerEnterprise, LayerTenant, LayerGlobal, LayerConfig, LayerDefault}) {
		t.Fatalf("enterprise Layers = (%v, %v)", got, err)
	}
	if got, err := svc.Layers(orgCtx, "policy.key"); err != nil || !slices.Equal(got, []LayerName{LayerOrganization, LayerEnterprise, LayerTenant, LayerGlobal, LayerConfig, LayerDefault}) {
		t.Fatalf("org Layers = (%v, %v)", got, err)
	}
	if got, err := svc.Layers(tenantCtx, "policy.flat"); err != nil || !slices.Equal(got, []LayerName{LayerTenant, LayerDefault}) {
		t.Fatalf("flat Layers = (%v, %v)", got, err)
	}

	// UpdateLayer & DeleteLayer targeting LayerUser MUST fail closed even with full permission.
	if _, err := svc.UpdateLayer(tenantCtx, allow(true), LayerUser, "policy.key", json.RawMessage(`"user-bypass"`)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("UpdateLayer(LayerUser) = %v, want ErrInvalid", err)
	}
	if _, err := svc.DeleteLayer(tenantCtx, allow(true), LayerUser, "policy.key"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteLayer(LayerUser) = %v, want ErrInvalid", err)
	}

	// Even if a rogue user-layer entry exists directly in storage, Resolve and Inspect ignore it!
	if _, err := mem.Put(tenantCtx, Layer{Ref: tb.Ref, User: tb.Principal}, "policy.key", json.RawMessage(`"rogue-user"`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateLayer(tenantCtx, allow(true), LayerGlobal, "policy.key", json.RawMessage(`"global-val"`)); err != nil {
		t.Fatalf("UpdateLayer(LayerGlobal): %v", err)
	}
	if _, err := svc.UpdateLayer(tenantCtx, allow(true), LayerTenant, "policy.key", json.RawMessage(`"tenant-val"`)); err != nil {
		t.Fatalf("UpdateLayer(LayerTenant): %v", err)
	}
	res, err := svc.Resolve(tenantCtx, "policy.key")
	if err != nil || string(res.Value) != `"tenant-val"` {
		t.Fatalf("Resolve ignored rogue user layer = (%+v, %v), want tenant-val", res, err)
	}
	ins, err := svc.Inspect(tenantCtx, "policy.key")
	if err != nil || !ins.DisallowUserLayer || ins.EffectiveLayer != LayerTenant || string(ins.Effective) != `"tenant-val"` {
		t.Fatalf("Inspect = (%+v, %v)", ins, err)
	}
	for _, entry := range ins.Chain {
		if entry.Layer == LayerUser {
			t.Fatalf("Inspect chain unexpectedly included LayerUser: %+v", ins.Chain)
		}
	}
	// Resetting LayerTenant falls back cleanly to LayerGlobal (still ignoring rogue user row).
	if _, err := svc.DeleteLayer(tenantCtx, allow(true), LayerTenant, "policy.key"); err != nil {
		t.Fatalf("DeleteLayer(LayerTenant): %v", err)
	}
	res, err = svc.Resolve(tenantCtx, "policy.key")
	if err != nil || string(res.Value) != `"global-val"` {
		t.Fatalf("Resolve after tenant delete = (%+v, %v), want global-val", res, err)
	}
}

func TestMemoryProviderRunAtomicCommitRollbackAndErrors(t *testing.T) {
	ctx := context.Background()
	var published []Change
	var pubErr error
	mp := NewMemoryProvider(PublisherFunc(func(_ context.Context, ch Change) error {
		published = append(published, ch)
		return pubErr
	}))

	// Invalid args & canceled context.
	var nilMP *MemoryProvider
	if err := nilMP.RunAtomic(ctx, func(WritableProvider) error { return nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nilMP.RunAtomic = %v", err)
	}
	if err := mp.RunAtomic(nil, func(WritableProvider) error { return nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("RunAtomic(nil ctx) = %v", err)
	}
	if err := mp.RunAtomic(ctx, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("RunAtomic(nil fn) = %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := mp.RunAtomic(cctx, func(WritableProvider) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunAtomic(canceled) = %v", err)
	}

	// Commit with Read, ReadDetailed, Put, Delete inside tx.
	l := Layer{}
	if err := mp.RunAtomic(ctx, func(tx WritableProvider) error {
		if _, err := tx.Put(ctx, l, "k1", json.RawMessage(`"v1"`)); err != nil {
			return err
		}
		if _, err := tx.Put(ctx, l, "k2", json.RawMessage(`"v2"`)); err != nil {
			return err
		}
		snap, err := tx.Read(ctx, []Layer{l}, "k1")
		if err != nil || string(snap.Values[0]) != `"v1"` {
			t.Fatalf("tx.Read = (%+v, %v)", snap, err)
		}
		ds, err := tx.ReadDetailed(ctx, []Layer{l}, "k2")
		if err != nil || string(ds.ByLayer[l]) != `"v2"` {
			t.Fatalf("tx.ReadDetailed = (%+v, %v)", ds, err)
		}
		if _, err := tx.Delete(ctx, l, "k2"); err != nil {
			return err
		}
		// Exercise tx validation & canceled checks.
		if _, err := tx.Read(nil, []Layer{l}, "k1"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tx.Read(nil) = %v", err)
		}
		if _, err := tx.Read(cctx, []Layer{l}, "k1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("tx.Read(canceled) = %v", err)
		}
		if _, err := tx.ReadDetailed(nil, []Layer{l}, "k1"); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tx.ReadDetailed(nil) = %v", err)
		}
		if _, err := tx.ReadDetailed(cctx, []Layer{l}, "k1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("tx.ReadDetailed(canceled) = %v", err)
		}
		if _, err := tx.Put(ctx, l, "", json.RawMessage(`1`)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tx.Put empty = %v", err)
		}
		if _, err := tx.Put(cctx, l, "k3", json.RawMessage(`1`)); !errors.Is(err, context.Canceled) {
			t.Fatalf("tx.Put canceled = %v", err)
		}
		if _, err := tx.Delete(ctx, l, ""); !errors.Is(err, ErrInvalid) {
			t.Fatalf("tx.Delete empty = %v", err)
		}
		if _, err := tx.Delete(cctx, l, "k1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("tx.Delete canceled = %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("RunAtomic commit failed: %v", err)
	}
	if len(published) != 3 {
		t.Fatalf("expected 3 published changes, got %d", len(published))
	}

	// Rollback on error leaves existing state untouched and publishes nothing.
	published = nil
	boom := errors.New("abort tx")
	if err := mp.RunAtomic(ctx, func(tx WritableProvider) error {
		if _, err := tx.Put(ctx, l, "k1", json.RawMessage(`"mutated"`)); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("RunAtomic rollback = %v, want boom", err)
	}
	if len(published) != 0 {
		t.Fatalf("rolled back tx must not publish: %+v", published)
	}
	ds, _ := mp.ReadDetailed(ctx, []Layer{l}, "k1")
	if string(ds.ByLayer[l]) != `"v1"` {
		t.Fatalf("rollback failed to restore k1: %s", string(ds.ByLayer[l]))
	}

	// Round 1 P1 #2: memTx.Read must return dense slice (no nil holes for missing layers) and deep-copied bytes.
	missingLayer := Layer{Ref: scope.ScopeRef{TenantID: "t-missing", Kind: "tenant", ID: "t-missing"}}
	if err := mp.RunAtomic(ctx, func(tx WritableProvider) error {
		snap, err := tx.Read(ctx, []Layer{missingLayer, l}, "k1")
		if err != nil {
			return err
		}
		if len(snap.Values) != 1 || string(snap.Values[0]) != `"v1"` {
			t.Fatalf("memTx.Read expected dense slice [`\"v1\"`], got %+v", snap.Values)
		}
		snap.Values[0][0] = 'X' // mutate returned slice; must not corrupt store
		return nil
	}); err != nil {
		t.Fatalf("dense read check failed: %v", err)
	}
	if dsCheck, _ := mp.ReadDetailed(ctx, []Layer{l}, "k1"); string(dsCheck.ByLayer[l]) != `"v1"` {
		t.Fatalf("memTx.Read leaked internal slice: %s", string(dsCheck.ByLayer[l]))
	}

	// Round 1 P1 #3: panic inside fn(tx) must release write lock (no deadlock) and roll back mutations.
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic to propagate")
			}
		}()
		_ = mp.RunAtomic(ctx, func(tx WritableProvider) error {
			_, _ = tx.Put(ctx, l, "k1", json.RawMessage(`"panicked"`))
			panic("boom inside RunAtomic")
		})
	}()
	// Lock must be released and k1 untouched.
	if dsAfter, err := mp.ReadDetailed(ctx, []Layer{l}, "k1"); err != nil || string(dsAfter.ByLayer[l]) != `"v1"` {
		t.Fatalf("after panic: ds=%+v err=%v", dsAfter, err)
	}

	// Round 1 P3: Publish failures must still attempt all remaining changes and aggregate errors via errors.Join.
	published = nil
	pubErr = errors.New("pub failed")
	if err := mp.RunAtomic(ctx, func(tx WritableProvider) error {
		if _, err := tx.Put(ctx, l, "k3", json.RawMessage(`"v3"`)); err != nil {
			return err
		}
		_, err := tx.Put(ctx, l, "k4", json.RawMessage(`"v4"`))
		return err
	}); !errors.Is(err, pubErr) {
		t.Fatalf("RunAtomic pubErr = %v", err)
	}
	if len(published) != 2 {
		t.Fatalf("expected Publish called for all 2 changes despite 1st error, got %d", len(published))
	}
}
