package scim

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/clock"
	"github.com/pangolin-framework/pangolin/modules/identity"
	"github.com/pangolin-framework/pangolin/persistence/uow"
	"github.com/pangolin-framework/pangolin/platform/audit"
	"github.com/pangolin-framework/pangolin/security/policy"
	"github.com/pangolin-framework/pangolin/security/scope"
)

// Config configures the SCIM 2.0 provisioning Service.
type Config struct {
	ProviderID  string
	Store       Store
	Identity    *identity.Service
	Grants      policy.GrantStore
	APIKeys     APIKeyRevoker
	OIDCRevoker ExternalGrantRevoker
	Audit       *audit.Recorder
	UOW         uow.UnitOfWorkManager
	Clock       clock.Clock
	RoleMapper  func(group GroupResource) []string
	MaxPageSize int
	BaseURL     string
}

// Service implements tenant-isolated SCIM 2.0 User/Group provisioning,
// origin-scoped role reconciliation, and atomic full-chain deprovisioning.
type Service struct {
	cfg     Config
	ifMatch string
}

// NewService validates cfg and returns a SCIM provisioning Service.
func NewService(cfg Config) (*Service, error) {
	cfg.ProviderID = strings.TrimSpace(cfg.ProviderID)
	if cfg.ProviderID == "" || cfg.Store == nil {
		return nil, fmt.Errorf("%w: provider_id and store are required", ErrInvalid)
	}
	if cfg.MaxPageSize <= 0 {
		cfg.MaxPageSize = 100
	}
	if cfg.MaxPageSize > 500 {
		cfg.MaxPageSize = 500
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.Clock = clock.Effective(cfg.Clock)
	return &Service{cfg: cfg}, nil
}

// WithIfMatch binds an ETag list to a request-local copy. The service checks
// the tag on the exact snapshot used for the conditional mutation.
func (s Service) WithIfMatch(value string) *Service {
	s.ifMatch = strings.TrimSpace(value)
	return &s
}

func (s *Service) checkVersion(found bool, version int64) error {
	if !found {
		if s.ifMatch != "" {
			return ErrPreconditionFailed
		}
		return ErrNotFound
	}
	if s.ifMatch == "" || s.ifMatch == "*" {
		return nil
	}
	current := fmt.Sprintf(`W/"%d"`, version)
	for tag := range strings.SplitSeq(s.ifMatch, ",") {
		if strings.TrimSpace(tag) == current {
			return nil
		}
	}
	return ErrPreconditionFailed
}

func (s *Service) writeError(err error) error {
	if s.ifMatch != "" && errors.Is(err, ErrVersionConflict) {
		return ErrPreconditionFailed
	}
	return err
}

func identityEmail(u UserResource) string {
	if email := u.PrimaryEmail(); email != "" {
		return email
	}
	if strings.Contains(u.UserName, "@") {
		return strings.TrimSpace(u.UserName)
	}
	return ""
}

// A username used as the account email disappears on a rename to a plain
// name. Materialize it before persisting the new resource so later writes
// still have an address to synchronize. Explicit email changes take priority.
func (s *Service) retainImplicitEmail(cur UserResource, next *UserResource) {
	if s.cfg.Identity == nil || len(next.Emails) != 0 || cur.PrimaryEmail() != "" || identityEmail(*next) != "" {
		return
	}
	if email := identityEmail(cur); email != "" {
		next.Emails = []EmailValue{{Value: email, Primary: true}}
	}
}

// RoleOrigin returns the policy.RoleAssignment origin ("scim:<provider_id>").
func (s *Service) RoleOrigin() string { return "scim:" + s.cfg.ProviderID }

func (s *Service) now() time.Time { return clock.Effective(s.cfg.Clock).Now().UTC() }

func (s *Service) withinWrite(ctx context.Context, fn func(context.Context) error) error {
	if sc, ok := uow.Current(ctx); ok && sc.Options().Mode == uow.ReadWrite {
		return uow.Fail(ctx, fn(ctx))
	}
	if s.cfg.UOW == nil {
		return fn(ctx)
	}
	return s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadWrite, Transaction: uow.Transactional}, fn)
}

func (s *Service) withinRead(ctx context.Context, fn func(context.Context) error) error {
	if _, ok := uow.Current(ctx); ok || s.cfg.UOW == nil {
		return fn(ctx)
	}
	return s.cfg.UOW.Within(ctx, uow.Options{Mode: uow.ReadOnly}, fn)
}

func newID(prefix string) (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + "_" + hex.EncodeToString(b[:]), nil
}

func tenantFromCtx(ctx context.Context) (scope.ScopeRef, error) {
	b, ok := scope.Current(ctx)
	if !ok || b.Ref.TenantID == "" {
		return scope.ScopeRef{}, scope.ErrDenied
	}
	return scope.ScopeRef{TenantID: b.Ref.TenantID, Kind: "tenant", ID: b.Ref.TenantID}, nil
}

func (s *Service) recordAudit(ctx context.Context, action, resource, result string) error {
	if s.cfg.Audit == nil {
		return nil
	}
	return s.cfg.Audit.Record(ctx, audit.Record{
		Action:   action,
		Resource: resource,
		Result:   result,
		Trace:    s.RoleOrigin(),
	})
}

func (s *Service) fillUserMeta(u *UserResource, now time.Time) {
	if len(u.Schemas) == 0 {
		u.Schemas = []string{SchemaUser}
	}
	if u.EnterpriseUser != nil && !slices.Contains(u.Schemas, SchemaEnterpriseUser) {
		u.Schemas = append(u.Schemas, SchemaEnterpriseUser)
	}
	if u.Meta.Created == nil {
		t := now
		u.Meta.Created = &t
	}
	t := now
	u.Meta.LastModified = &t
	u.Meta.ResourceType = "User"
	u.Meta.Version = fmt.Sprintf(`W/"%d"`, u.Version)
	if s.cfg.BaseURL != "" {
		u.Meta.Location = s.cfg.BaseURL + "/Users/" + u.ID
	}
}

func (s *Service) fillGroupMeta(g *GroupResource, now time.Time) {
	if len(g.Schemas) == 0 {
		g.Schemas = []string{SchemaGroup}
	}
	if g.Meta.Created == nil {
		t := now
		g.Meta.Created = &t
	}
	t := now
	g.Meta.LastModified = &t
	g.Meta.ResourceType = "Group"
	g.Meta.Version = fmt.Sprintf(`W/"%d"`, g.Version)
	if s.cfg.BaseURL != "" {
		g.Meta.Location = s.cfg.BaseURL + "/Groups/" + g.ID
	}
}

func (s *Service) normalizePage(startIndex, count int) (int, int) {
	if startIndex < 1 {
		startIndex = 1
	}
	if count <= 0 {
		count = s.cfg.MaxPageSize
	}
	if count > s.cfg.MaxPageSize {
		count = s.cfg.MaxPageSize
	}
	return startIndex, count
}

// CreateUser provisions a SCIM user and optionally creates a linked identity.Account.
func (s *Service) CreateUser(ctx context.Context, req UserResource) (UserResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return UserResource{}, err
	}
	if strings.TrimSpace(req.UserName) == "" {
		return UserResource{}, fmt.Errorf("%w: userName is required", ErrInvalidSyntax)
	}
	id, err := newID("scimu")
	if err != nil {
		return UserResource{}, err
	}
	now := s.now()
	active := req.IsActive()
	u := req
	u.ID = id
	u.TenantID = ref.TenantID
	u.UserName = strings.TrimSpace(req.UserName)
	u.Active = &active
	u.Version = 1
	s.fillUserMeta(&u, now)

	err = s.withinWrite(ctx, func(txCtx context.Context) error {
		if s.cfg.Identity != nil {
			email := identityEmail(u)
			acc, err := s.cfg.Identity.CreateExternalAccountWithOptions(txCtx, identity.ExternalAccountRequest{
				TenantID:     ref.TenantID,
				Email:        email,
				Username:     u.UserName,
				DisplayName:  u.DisplayName,
				InitialState: identity.StateActive,
			})
			if err != nil {
				return mapIdentityErr(err)
			}
			u.AccountID = acc.ID
		} else {
			u.AccountID = u.ID
		}
		if err := s.cfg.Store.CreateUser(txCtx, u); err != nil {
			return err
		}
		if !active {
			if err := s.deprovisionUserTx(txCtx, ref, u, "scim.create_inactive"); err != nil {
				return err
			}
		}
		return s.recordAudit(txCtx, "scim.user.created", u.ID, "ok")
	})
	if err != nil {
		return UserResource{}, err
	}
	return u, nil
}

// GetUser retrieves one SCIM user inside the bound tenant.
func (s *Service) GetUser(ctx context.Context, id string) (UserResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return UserResource{}, err
	}
	var (
		u  UserResource
		ok bool
	)
	if err := s.withinRead(ctx, func(rCtx context.Context) error {
		var rerr error
		u, ok, rerr = s.cfg.Store.GetUser(rCtx, ref.TenantID, id)
		return rerr
	}); err != nil {
		return UserResource{}, err
	}
	if !ok {
		return UserResource{}, ErrNotFound
	}
	return u, nil
}

// ListUsers runs an allowlisted RFC 7644 filter and paginated query.
func (s *Service) ListUsers(ctx context.Context, filter string, startIndex, count int) (ListResponse, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return ListResponse{}, err
	}
	expr, err := ParseFilter("User", filter)
	if err != nil {
		return ListResponse{}, err
	}
	startIndex, count = s.normalizePage(startIndex, count)
	var (
		items []UserResource
		total int
	)
	if err := s.withinRead(ctx, func(rCtx context.Context) error {
		var rerr error
		items, total, rerr = s.cfg.Store.ListUsers(rCtx, ref.TenantID, ListQuery{
			Filter: expr, StartIndex: startIndex, Count: count,
		})
		return rerr
	}); err != nil {
		return ListResponse{}, err
	}
	return ListResponse{
		Schemas:      []string{SchemaListResponse},
		TotalResults: total,
		StartIndex:   startIndex,
		ItemsPerPage: len(items),
		Resources:    items,
	}, nil
}

// ReplaceUser handles PUT /Users/{id}, triggering atomic deprovisioning if active=false.
func (s *Service) ReplaceUser(ctx context.Context, id string, req UserResource) (UserResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return UserResource{}, err
	}
	if strings.TrimSpace(req.UserName) == "" {
		return UserResource{}, fmt.Errorf("%w: userName is required", ErrInvalidSyntax)
	}
	var updated UserResource
	err = s.withinWrite(ctx, func(txCtx context.Context) error {
		cur, ok, err := s.cfg.Store.GetUser(txCtx, ref.TenantID, id)
		if err != nil {
			return err
		}
		if err := s.checkVersion(ok, cur.Version); err != nil {
			return err
		}
		wasActive := cur.IsActive()
		nextActive := req.IsActive()
		updated = req
		updated.ID = cur.ID
		updated.TenantID = cur.TenantID
		updated.AccountID = cur.AccountID
		updated.UserName = strings.TrimSpace(req.UserName)
		updated.Active = &nextActive
		// A retried PUT must retain the same address even after activation.
		// An explicit empty list is distinct from an omitted field.
		if (!nextActive || s.cfg.Identity != nil) && req.Emails == nil && identityEmail(updated) == "" {
			updated.Emails = slices.Clone(cur.Emails)
			s.retainImplicitEmail(cur, &updated)
		}
		updated.Version = cur.Version + 1
		updated.Meta.Created = cur.Meta.Created
		s.fillUserMeta(&updated, s.now())
		if err := s.cfg.Store.UpdateUser(txCtx, updated, cur.Version); err != nil {
			return s.writeError(err)
		}
		if err := s.syncUserProfileTx(txCtx, ref, cur, updated); err != nil {
			return err
		}
		return s.reconcileUserActivationTx(txCtx, ref, updated, wasActive, nextActive, "scim.user.deprovisioned")
	})
	if err != nil {
		return UserResource{}, err
	}
	return updated, nil
}

// PatchUser handles PATCH /Users/{id}, supporting Entra ID and Okta quirks.
func (s *Service) PatchUser(ctx context.Context, id string, ops []PatchOperation) (UserResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return UserResource{}, err
	}
	var updated UserResource
	err = s.withinWrite(ctx, func(txCtx context.Context) error {
		cur, ok, err := s.cfg.Store.GetUser(txCtx, ref.TenantID, id)
		if err != nil {
			return err
		}
		if err := s.checkVersion(ok, cur.Version); err != nil {
			return err
		}
		wasActive := cur.IsActive()
		updated = cloneUser(cur)
		if err := ApplyUserPatch(&updated, ops); err != nil {
			return err
		}
		nextActive := updated.IsActive()
		updated.Active = &nextActive
		s.retainImplicitEmail(cur, &updated)
		updated.Version = cur.Version + 1
		s.fillUserMeta(&updated, s.now())
		if err := s.cfg.Store.UpdateUser(txCtx, updated, cur.Version); err != nil {
			return s.writeError(err)
		}
		if err := s.syncUserProfileTx(txCtx, ref, cur, updated); err != nil {
			return err
		}
		return s.reconcileUserActivationTx(txCtx, ref, updated, wasActive, nextActive, "scim.user.deprovisioned")
	})
	if err != nil {
		return UserResource{}, err
	}
	return updated, nil
}

func mapIdentityErr(err error) error {
	if errors.Is(err, identity.ErrConflict) {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	if errors.Is(err, identity.ErrInvalid) {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return err
}

func (s *Service) syncUserProfileTx(txCtx context.Context, ref scope.ScopeRef, cur, updated UserResource) error {
	if s.cfg.Identity == nil || updated.AccountID == "" {
		return nil
	}
	curEmail := identityEmail(cur)
	nextEmail := identityEmail(updated)
	if cur.DisplayName == updated.DisplayName && curEmail == nextEmail {
		return nil
	}
	var emailPtr *string
	if curEmail != nextEmail {
		emailPtr = &nextEmail
	}
	if _, err := s.cfg.Identity.UpdateProfile(txCtx, ref.TenantID, updated.AccountID, updated.DisplayName, emailPtr); err != nil {
		return mapIdentityErr(err)
	}
	return nil
}

// DeleteUser removes a user from all groups, atomically executes full-chain
// deprovisioning (identity suspension, session/refresh revocation, creator-bound
// API keys, OIDC grants, SCIM-origin roles, audit), and deletes the SCIM record.
func (s *Service) DeleteUser(ctx context.Context, id string) error {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return err
	}
	return s.withinWrite(ctx, func(txCtx context.Context) error {
		cur, ok, err := s.cfg.Store.GetUser(txCtx, ref.TenantID, id)
		if err != nil {
			return err
		}
		if err := s.checkVersion(ok, cur.Version); err != nil {
			return err
		}
		// The store calls cleanup only after it has secured the user's version.
		// Conflicts during cleanup concern other resources, not this If-Match.
		versionMatched := false
		err = s.cfg.Store.DeleteUser(txCtx, ref.TenantID, cur.ID, cur.Version, func() error {
			versionMatched = true
			if err := s.deprovisionUserTx(txCtx, ref, cur, "scim.user.deleted"); err != nil {
				return err
			}
			return s.cfg.Store.RemoveUserFromAllGroups(txCtx, ref.TenantID, cur.ID)
		})
		if versionMatched {
			return err
		}
		return s.writeError(err)
	})
}

func (s *Service) reconcileUserActivationTx(txCtx context.Context, ref scope.ScopeRef, u UserResource, wasActive, nextActive bool, reason string) error {
	// A repeated disable repairs partial offboarding from an earlier attempt.
	if !nextActive {
		return s.deprovisionUserTx(txCtx, ref, u, reason)
	}
	if !wasActive && nextActive {
		if s.cfg.Identity != nil && u.AccountID != "" {
			if _, err := s.cfg.Identity.ActivateAccountSystem(txCtx, ref.TenantID, u.AccountID); err != nil {
				return mapIdentityErr(err)
			}
		}
		if err := s.syncUserRolesTx(txCtx, ref, u); err != nil {
			return err
		}
		return s.recordAudit(txCtx, "scim.user.reactivated", u.ID, "ok")
	}
	return nil
}

// deprovisionUserTx runs ALL five immediate revocation steps inside one writable UOW.
func (s *Service) deprovisionUserTx(txCtx context.Context, ref scope.ScopeRef, u UserResource, reason string) error {
	subject := u.AccountID
	if subject == "" {
		subject = u.ID
	}
	if s.cfg.Identity != nil && u.AccountID != "" {
		if _, err := s.cfg.Identity.SuspendAccountSystem(txCtx, ref.TenantID, u.AccountID, reason); err != nil {
			return mapIdentityErr(err)
		}
	}
	if s.cfg.APIKeys != nil {
		if _, err := s.cfg.APIKeys.RevokeCreatorBoundByUser(txCtx, ref.TenantID, subject, reason); err != nil {
			return err
		}
	}
	if s.cfg.OIDCRevoker != nil {
		if _, err := s.cfg.OIDCRevoker.RevokeSubjectGrants(txCtx, subject, reason); err != nil {
			return err
		}
	}
	if s.cfg.Grants != nil {
		principal := scope.PrincipalRef{Kind: "user", ID: subject}
		if err := s.cfg.Grants.SyncOriginRoles(txCtx, ref, principal, s.RoleOrigin(), nil); err != nil {
			return err
		}
	}
	return s.recordAudit(txCtx, "scim.user.deprovisioned", u.ID, "revoked")
}

func (s *Service) rolesForGroup(g GroupResource) []string {
	if s.cfg.RoleMapper != nil {
		return s.cfg.RoleMapper(g)
	}
	return g.RoleIDs
}

func (s *Service) syncUserRolesTx(txCtx context.Context, ref scope.ScopeRef, u UserResource) error {
	if s.cfg.Grants == nil {
		return nil
	}
	subject := u.AccountID
	if subject == "" {
		subject = u.ID
	}
	principal := scope.PrincipalRef{Kind: "user", ID: subject}
	if !u.IsActive() {
		return s.cfg.Grants.SyncOriginRoles(txCtx, ref, principal, s.RoleOrigin(), nil)
	}
	groups, err := s.cfg.Store.ListUserGroups(txCtx, ref.TenantID, u.ID)
	if err != nil {
		return err
	}
	roleSet := map[string]struct{}{}
	for _, g := range groups {
		for _, rID := range s.rolesForGroup(g) {
			if rID = strings.TrimSpace(rID); rID != "" {
				roleSet[rID] = struct{}{}
			}
		}
	}
	desired := make([]string, 0, len(roleSet))
	for rID := range roleSet {
		desired = append(desired, rID)
	}
	slices.Sort(desired)
	return s.cfg.Grants.SyncOriginRoles(txCtx, ref, principal, s.RoleOrigin(), desired)
}

func (s *Service) syncAffectedUsersTx(txCtx context.Context, ref scope.ScopeRef, userIDs map[string]struct{}) error {
	if s.cfg.Grants == nil {
		return nil
	}
	for uid := range userIDs {
		u, ok, err := s.cfg.Store.GetUser(txCtx, ref.TenantID, uid)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := s.syncUserRolesTx(txCtx, ref, u); err != nil {
			return err
		}
	}
	return nil
}

func memberIDSet(members []GroupMember) map[string]struct{} {
	out := make(map[string]struct{}, len(members))
	for _, m := range members {
		if m.Value != "" {
			out[m.Value] = struct{}{}
		}
	}
	return out
}

func unionSets(a, b map[string]struct{}) map[string]struct{} {
	out := make(map[string]struct{}, len(a)+len(b))
	for k := range a {
		out[k] = struct{}{}
	}
	for k := range b {
		out[k] = struct{}{}
	}
	return out
}

// CreateGroup creates a SCIM group and syncs SCIM-origin roles for all members.
func (s *Service) CreateGroup(ctx context.Context, req GroupResource) (GroupResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return GroupResource{}, err
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		return GroupResource{}, fmt.Errorf("%w: displayName is required", ErrInvalidSyntax)
	}
	id, err := newID("scimg")
	if err != nil {
		return GroupResource{}, err
	}
	g := req
	g.ID = id
	g.TenantID = ref.TenantID
	g.DisplayName = strings.TrimSpace(req.DisplayName)
	g.Members = dedupMembers(req.Members)
	g.Version = 1
	s.fillGroupMeta(&g, s.now())

	err = s.withinWrite(ctx, func(txCtx context.Context) error {
		if err := s.cfg.Store.CreateGroup(txCtx, g); err != nil {
			return err
		}
		if err := s.syncAffectedUsersTx(txCtx, ref, memberIDSet(g.Members)); err != nil {
			return err
		}
		return s.recordAudit(txCtx, "scim.group.created", g.ID, "ok")
	})
	if err != nil {
		return GroupResource{}, err
	}
	return g, nil
}

// GetGroup retrieves one SCIM group inside the bound tenant.
func (s *Service) GetGroup(ctx context.Context, id string) (GroupResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return GroupResource{}, err
	}
	var (
		g  GroupResource
		ok bool
	)
	if err := s.withinRead(ctx, func(rCtx context.Context) error {
		var rerr error
		g, ok, rerr = s.cfg.Store.GetGroup(rCtx, ref.TenantID, id)
		return rerr
	}); err != nil {
		return GroupResource{}, err
	}
	if !ok {
		return GroupResource{}, ErrNotFound
	}
	return g, nil
}

// ListGroups runs an allowlisted RFC 7644 filter and paginated group query.
func (s *Service) ListGroups(ctx context.Context, filter string, startIndex, count int) (ListResponse, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return ListResponse{}, err
	}
	expr, err := ParseFilter("Group", filter)
	if err != nil {
		return ListResponse{}, err
	}
	startIndex, count = s.normalizePage(startIndex, count)
	var (
		items []GroupResource
		total int
	)
	if err := s.withinRead(ctx, func(rCtx context.Context) error {
		var rerr error
		items, total, rerr = s.cfg.Store.ListGroups(rCtx, ref.TenantID, ListQuery{
			Filter: expr, StartIndex: startIndex, Count: count,
		})
		return rerr
	}); err != nil {
		return ListResponse{}, err
	}
	return ListResponse{
		Schemas:      []string{SchemaListResponse},
		TotalResults: total,
		StartIndex:   startIndex,
		ItemsPerPage: len(items),
		Resources:    items,
	}, nil
}

// ReplaceGroup handles PUT /Groups/{id} and reconciles SCIM-origin roles.
func (s *Service) ReplaceGroup(ctx context.Context, id string, req GroupResource) (GroupResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return GroupResource{}, err
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		return GroupResource{}, fmt.Errorf("%w: displayName is required", ErrInvalidSyntax)
	}
	var updated GroupResource
	err = s.withinWrite(ctx, func(txCtx context.Context) error {
		cur, ok, err := s.cfg.Store.GetGroup(txCtx, ref.TenantID, id)
		if err != nil {
			return err
		}
		if err := s.checkVersion(ok, cur.Version); err != nil {
			return err
		}
		affected := unionSets(memberIDSet(cur.Members), memberIDSet(req.Members))
		updated = req
		updated.ID = cur.ID
		updated.TenantID = cur.TenantID
		updated.DisplayName = strings.TrimSpace(req.DisplayName)
		updated.Members = dedupMembers(req.Members)
		if updated.RoleIDs == nil {
			updated.RoleIDs = cur.RoleIDs
		}
		updated.Version = cur.Version + 1
		updated.Meta.Created = cur.Meta.Created
		s.fillGroupMeta(&updated, s.now())
		if err := s.cfg.Store.UpdateGroup(txCtx, updated, cur.Version); err != nil {
			return s.writeError(err)
		}
		return s.syncAffectedUsersTx(txCtx, ref, affected)
	})
	if err != nil {
		return GroupResource{}, err
	}
	return updated, nil
}

// PatchGroup handles PATCH /Groups/{id} and reconciles SCIM-origin roles.
func (s *Service) PatchGroup(ctx context.Context, id string, ops []PatchOperation) (GroupResource, error) {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return GroupResource{}, err
	}
	var updated GroupResource
	err = s.withinWrite(ctx, func(txCtx context.Context) error {
		cur, ok, err := s.cfg.Store.GetGroup(txCtx, ref.TenantID, id)
		if err != nil {
			return err
		}
		if err := s.checkVersion(ok, cur.Version); err != nil {
			return err
		}
		before := memberIDSet(cur.Members)
		updated = cloneGroup(cur)
		if err := ApplyGroupPatch(&updated, ops); err != nil {
			return err
		}
		updated.Version = cur.Version + 1
		s.fillGroupMeta(&updated, s.now())
		if err := s.cfg.Store.UpdateGroup(txCtx, updated, cur.Version); err != nil {
			return s.writeError(err)
		}
		return s.syncAffectedUsersTx(txCtx, ref, unionSets(before, memberIDSet(updated.Members)))
	})
	if err != nil {
		return GroupResource{}, err
	}
	return updated, nil
}

// DeleteGroup deletes a group and removes only roles contributed exclusively by it
// under s.RoleOrigin().
func (s *Service) DeleteGroup(ctx context.Context, id string) error {
	ref, err := tenantFromCtx(ctx)
	if err != nil {
		return err
	}
	return s.withinWrite(ctx, func(txCtx context.Context) error {
		cur, ok, err := s.cfg.Store.GetGroup(txCtx, ref.TenantID, id)
		if err != nil {
			return err
		}
		if err := s.checkVersion(ok, cur.Version); err != nil {
			return err
		}
		affected := memberIDSet(cur.Members)
		if err := s.cfg.Store.DeleteGroup(txCtx, ref.TenantID, cur.ID, cur.Version); err != nil {
			return s.writeError(err)
		}
		if err := s.syncAffectedUsersTx(txCtx, ref, affected); err != nil {
			return err
		}
		return s.recordAudit(txCtx, "scim.group.deleted", cur.ID, "ok")
	})
}

// ServiceProviderConfig returns the RFC 7644 discovery payload.
func (s *Service) ServiceProviderConfig() ServiceProviderConfig {
	return ServiceProviderConfig{
		Schemas:        []string{SchemaSPConfig},
		Patch:          SupportFlag{Supported: true},
		Bulk:           BulkSupportFlag{Supported: false},
		Filter:         FilterSupport{Supported: true, MaxResults: s.cfg.MaxPageSize},
		ChangePassword: SupportFlag{Supported: false},
		Sort:           SupportFlag{Supported: false},
		ETag:           SupportFlag{Supported: true},
	}
}

// ResourceTypes returns the RFC 7644 ResourceType discovery entries.
func (s *Service) ResourceTypes() []ResourceType {
	return []ResourceType{
		{Schemas: []string{SchemaResourceType}, ID: "User", Name: "User", Endpoint: "/Users", Schema: SchemaUser},
		{Schemas: []string{SchemaResourceType}, ID: "Group", Name: "Group", Endpoint: "/Groups", Schema: SchemaGroup},
	}
}

// Schemas returns the RFC 7643 Schema discovery entries.
func (s *Service) Schemas() []SchemaDefinition {
	return []SchemaDefinition{
		{Schemas: []string{SchemaDefinitionURN}, ID: SchemaUser, Name: "User", Description: "Core User Account"},
		{Schemas: []string{SchemaDefinitionURN}, ID: SchemaEnterpriseUser, Name: "EnterpriseUser", Description: "Enterprise User Extension"},
		{Schemas: []string{SchemaDefinitionURN}, ID: SchemaGroup, Name: "Group", Description: "Group"},
	}
}
