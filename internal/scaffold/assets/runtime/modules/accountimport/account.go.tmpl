package accountimport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strings"

	"filippo.io/edwards25519"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/apikey"
	id "github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/modules/pubkeyauth"
	sec "github.com/pangolin-framework/pangolin/security/identity"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

func (r *run) account(c context.Context, a Account, row *Result) error {
	if !valid(a.ID, 128) || len(a.DisplayName) > 191 || !validText(a.DisplayName) || !validText(a.Username) || !validText(a.Email) {
		return row.reject(Invalid, "account")
	}
	if id.ValidatePasswordHash(a.PasswordPHC) != nil {
		return row.reject(Invalid, "password_format")
	}
	if a.State == "" {
		a.State = id.StateActive
	}
	switch a.State {
	case id.StateActive, id.StatePending, id.StateSuspended, id.StateRejected:
	default:
		return row.reject(Invalid, "state")
	}
	if a.State != id.StateActive && (len(a.Keys) != 0 || len(a.Devices) != 0) {
		return row.reject(Invalid, "inactive_credentials")
	}
	store := r.cfg.Accounts
	email, name, norm, e := id.ImportIdentifiers(store, a.Email, a.Username, r.cfg.AllowOptionalEmail)
	if e != nil {
		return row.reject(Invalid, "identifier")
	}
	tenant := r.target.TenantID
	unique, lookup := tenant, tenant
	if r.cfg.Uniqueness == id.UniquenessGlobal {
		unique = "__global__"
		lookup = ""
	}
	old, e := store.GetAccount(c, tenant, a.ID)
	if e == nil {
		if old.Username == name && old.Email == email {
			return row.reject(Exists, "account_id")
		}
		return row.reject(Conflict, "account_id")
	}
	if !errors.Is(e, id.ErrNotFound) {
		return e
	}
	used := map[string]bool{}
	reserve := func(kind, value string) bool {
		key := kind + ":" + value
		if used[key] || r.seen[key] {
			row.reject(Conflict, kind)
			return false
		}
		used[key] = true
		return true
	}
	if !reserve("account_id", a.ID) || !reserve("username", norm) {
		return nil
	}
	if email != "" && !reserve("email", strings.ToLower(email)) {
		return nil
	}
	for _, identifier := range []string{name, email} {
		if identifier == "" {
			continue
		}
		_, e = store.FindAccountByIdentifier(c, lookup, identifier)
		if e == nil {
			return row.reject(Conflict, "identifier")
		}
		if !errors.Is(e, id.ErrNotFound) {
			return e
		}
	}
	if !r.validGrants(a.Grants) {
		return row.reject(Invalid, "grants")
	}
	assigned := map[string]bool{}
	for _, role := range a.RoleIDs {
		expected := r.available[role]
		if expected.ID == "" || assigned[role] {
			return row.reject(Dependency, "role_id")
		}
		assigned[role] = true
		if !r.dry {
			live, err := r.cfg.Roles.GetRole(c, r.target, role)
			if errors.Is(err, policy.ErrNotFound) {
				return row.reject(Dependency, "role_id")
			}
			if err != nil {
				return err
			}
			field, err := r.matchRole(c, expected, live)
			if err != nil {
				return err
			}
			if field != "" {
				return row.reject(Dependency, field)
			}
		}
	}
	owner := scope.PrincipalRef{Kind: sec.PrincipalUser, ID: a.ID}
	// A reused ID must not silently inherit orphaned grants or assignments.
	roles, e := r.cfg.Roles.PrincipalRoleIDs(c, r.target, owner)
	if e != nil {
		return e
	}
	grants, e := r.cfg.Roles.ListGrants(c, r.target, policy.ProviderUser, policy.PrincipalKey(owner))
	if e != nil {
		return e
	}
	if len(roles) > 0 || len(grants) > 0 {
		return row.reject(Conflict, "existing_authority")
	}
	keys, e := r.cfg.Keys.ListByCreator(c, r.target, owner)
	if e != nil {
		return e
	}
	devices, e := r.cfg.Devices.ListKeys(c, r.target, owner)
	if e != nil {
		return e
	}
	if len(keys) > 0 || len(devices) > 0 {
		return row.reject(Conflict, "existing_credentials")
	}
	now := clock.Effective(r.cfg.Clock).Now().UTC()
	for _, k := range a.Keys {
		if len(k.SHA256) != 64 {
			return row.reject(Invalid, "api_key")
		}
		digest, e := hex.DecodeString(k.SHA256)
		if e != nil || len(digest) != 32 || !k.Mode.Valid() || !valid(k.ID, 128) || !valid(k.Name, 191) || len(k.Prefix) > 64 || !validText(k.Prefix) || len(k.Permissions) == 0 || k.ExpiresAt != nil && !k.ExpiresAt.After(now) {
			return row.reject(Invalid, "api_key")
		}
		for _, p := range k.Permissions {
			if r.cfg.Registry.ValidateForScope(p, r.target.Kind) != nil {
				return row.reject(Invalid, "api_permission")
			}
		}
		hash := hex.EncodeToString(digest)
		if !reserve("key_id", k.ID) || !reserve("key_digest", hash) {
			return nil
		}
		_, e = r.cfg.Keys.Get(c, r.target, k.ID)
		if e == nil {
			return row.reject(Conflict, "key_id")
		}
		if !errors.Is(e, apikey.ErrNotFound) {
			return e
		}
		_, e = r.cfg.Keys.FindBySecretHash(c, hash)
		if e == nil {
			return row.reject(Conflict, "key_digest")
		}
		if !errors.Is(e, apikey.ErrNotFound) {
			return e
		}
	}
	for _, k := range a.Devices {
		if !valid(k.ID, 128) || !valid(k.Label, 128) || !validDeviceKey(k.PublicKey) {
			return row.reject(Invalid, "device")
		}
		if !reserve("device_id", k.ID) {
			return nil
		}
		_, e = r.cfg.Devices.GetKey(c, k.ID)
		if e == nil {
			return row.reject(Conflict, "device_id")
		}
		if !errors.Is(e, pubkeyauth.ErrNotFound) {
			return e
		}
	}
	if r.dry {
		for key := range used {
			r.seen[key] = true
		}
		return nil
	}
	// All dependency and conflict checks precede the first mutation.
	// Constraint races still roll back this entire group inside one().
	acc := id.Account{ID: a.ID, TenantID: tenant, Username: name, Email: email, DisplayName: a.DisplayName, PasswordHash: a.PasswordPHC, State: a.State, Revision: 1, CreatedAt: now, UpdatedAt: now}
	if err := store.CreateAccount(c, acc, unique); err != nil {
		return err
	}
	for _, role := range a.RoleIDs {
		if err := r.cfg.Roles.AssignRole(c, policy.RoleAssignment{Scope: r.target, Principal: owner, RoleID: role}); err != nil {
			return err
		}
	}
	if e = r.grant(c, policy.ProviderUser, policy.PrincipalKey(owner), a.Grants); e != nil {
		return e
	}
	for _, k := range a.Keys {
		key := apikey.APIKey{ID: k.ID, Scope: r.target, Name: k.Name, Prefix: k.Prefix, SecretHash: strings.ToLower(k.SHA256), Creator: owner, AuthorityMode: k.Mode, Permissions: k.Permissions, ExpiresAt: k.ExpiresAt, CreatedAt: now, UpdatedAt: now}
		if e = r.cfg.Keys.Create(c, key); e != nil {
			return e
		}
	}
	for _, k := range a.Devices {
		key := pubkeyauth.Key{ID: k.ID, Scope: r.target, Owner: owner, Label: k.Label, PublicKey: k.PublicKey, Fingerprint: pubkeyauth.PublicKeyFingerprint(k.PublicKey), CreatedAt: now, UpdatedAt: now}
		if e = r.cfg.Devices.CreateKey(c, key); e != nil {
			return e
		}
	}
	return nil
}

// Reject invalid encodings and small-order public keys before persisting
// credentials. A byte count alone does not establish a usable device key.
func validDeviceKey(raw []byte) bool {
	if len(raw) != ed25519.PublicKeySize {
		return false
	}
	point, err := new(edwards25519.Point).SetBytes(raw)
	if err != nil || !bytes.Equal(point.Bytes(), raw) {
		return false
	}
	return new(edwards25519.Point).MultByCofactor(point).Equal(edwards25519.NewIdentityPoint()) == 0
}
