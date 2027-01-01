package identity

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	names "github.com/pangolin-framework/pangolin/modules/identity/internal/username"
)

type accountKey struct {
	tenantID  string
	accountID string
}

type uniqueKey struct {
	scope string
	value string
}

type recoveryRecord struct {
	hash string
	used bool
}

// MemoryStore is a concurrency-safe in-memory implementation of Store for
// tests and lightweight single-process deployments.
type MemoryStore struct {
	exact           bool
	mu              sync.RWMutex
	accounts        map[accountKey]Account
	uniqueScopes    map[accountKey]string
	emailIndex      map[uniqueKey]accountKey
	usernameIndex   map[uniqueKey]accountKey
	recovery        map[accountKey][]recoveryRecord
	sessions        map[string]Session
	authentications map[string]map[string]time.Time
	sessionByHash   map[string]string
	refresh         map[string]RefreshToken
	refreshByHash   map[string]string
	events          []SecurityEvent
}

// NewMemoryStore creates an empty in-memory identity Store.
func NewMemoryStore() *MemoryStore {
	return NewMemoryStoreWithUsernameCase(false)
}

// CaseSensitiveUsername reports the comparison mode fixed at construction.
func (m *MemoryStore) CaseSensitiveUsername() bool { return m.exact }

// NewMemoryStoreWithUsernameCase creates a store with the specified name comparison mode.
func NewMemoryStoreWithUsernameCase(exact bool) *MemoryStore {
	return &MemoryStore{
		exact:           exact,
		accounts:        map[accountKey]Account{},
		uniqueScopes:    map[accountKey]string{},
		emailIndex:      map[uniqueKey]accountKey{},
		usernameIndex:   map[uniqueKey]accountKey{},
		recovery:        map[accountKey][]recoveryRecord{},
		sessions:        map[string]Session{},
		authentications: map[string]map[string]time.Time{},
		sessionByHash:   map[string]string{},
		refresh:         map[string]RefreshToken{},
		refreshByHash:   map[string]string{},
	}
}

func (m *MemoryStore) CreateAccount(_ context.Context, acc Account, uniqueScope string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	acc.Username = strings.TrimSpace(acc.Username)
	if !names.Valid(acc.Username) {
		return ErrInvalid
	}
	ak := accountKey{tenantID: acc.TenantID, accountID: acc.ID}
	emailNorm := strings.ToLower(strings.TrimSpace(acc.Email))
	uk := uniqueKey{scope: uniqueScope, value: names.Key(acc.Username, m.exact)}
	if _, exists := m.accounts[ak]; exists {
		return ErrConflict
	}
	if emailNorm != "" {
		ek := uniqueKey{scope: uniqueScope, value: emailNorm}
		if _, exists := m.emailIndex[ek]; exists {
			return ErrConflict
		}
	}
	if _, exists := m.usernameIndex[uk]; exists {
		return ErrConflict
	}
	m.accounts[ak] = acc
	m.uniqueScopes[ak] = uniqueScope
	if emailNorm != "" {
		m.emailIndex[uniqueKey{scope: uniqueScope, value: emailNorm}] = ak
	}
	m.usernameIndex[uk] = ak
	return nil
}

func (m *MemoryStore) GetAccount(_ context.Context, tenantID, accountID string) (Account, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	acc, ok := m.accounts[accountKey{tenantID: tenantID, accountID: accountID}]
	if !ok {
		return Account{}, ErrNotFound
	}
	return acc, nil
}

func (m *MemoryStore) FindAccountByIdentifier(_ context.Context, tenantID, identifier string) (Account, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	norm := names.Key(identifier, m.exact)
	if norm == "" {
		return Account{}, ErrNotFound
	}
	isEmail := strings.Contains(norm, "@")
	for _, acc := range m.accounts {
		if tenantID != "" && acc.TenantID != tenantID {
			continue
		}
		if isEmail {
			if names.Key(acc.Email, false) == norm {
				return acc, nil
			}
		} else if names.Key(acc.Username, m.exact) == norm {
			return acc, nil
		}
	}
	return Account{}, ErrNotFound
}

func (m *MemoryStore) ListAccounts(_ context.Context, tenantID string, state AccountState) ([]Account, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Account
	for _, acc := range m.accounts {
		if acc.TenantID != tenantID {
			continue
		}
		if state != "" && acc.State != state {
			continue
		}
		out = append(out, acc)
	}
	slices.SortFunc(out, func(a, b Account) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (m *MemoryStore) ListAccountsPage(ctx context.Context, q AccountPageQuery) ([]Account, int64, error) {
	if q.Limit <= 0 || q.Offset < 0 || strings.TrimSpace(q.TenantID) == "" {
		return nil, 0, ErrInvalid
	}
	all, err := m.ListAccounts(ctx, q.TenantID, q.State)
	if err != nil {
		return nil, 0, err
	}
	total := int64(len(all))
	var out []Account
	switch {
	case q.After != nil:
		for _, a := range all {
			if a.CreatedAt.After(q.After.CreatedAt) || (a.CreatedAt.Equal(q.After.CreatedAt) && a.ID > q.After.ID) {
				out = append(out, a)
				if len(out) >= q.Limit {
					break
				}
			}
		}
	case q.Offset < len(all):
		end := min(len(all), q.Offset+q.Limit)
		out = append([]Account(nil), all[q.Offset:end]...)
	}
	return out, total, nil
}

var _ AccountPageStore = (*MemoryStore)(nil)

func (m *MemoryStore) UpdateAccountState(_ context.Context, tenantID, accountID string, state AccountState, expectedRev int64, now time.Time) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return Account{}, ErrNotFound
	}
	if acc.Revision != expectedRev {
		return Account{}, ErrConflict
	}
	acc.State = state
	acc.Revision++
	acc.UpdatedAt = now
	m.accounts[ak] = acc
	return acc, nil
}

func (m *MemoryStore) UpdateAccountPassword(_ context.Context, tenantID, accountID, passwordHash string, expectedRev int64, now time.Time) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return Account{}, ErrNotFound
	}
	if acc.Revision != expectedRev {
		return Account{}, ErrConflict
	}
	acc.PasswordHash = passwordHash
	acc.Revision++
	acc.UpdatedAt = now
	m.accounts[ak] = acc
	return acc, nil
}

func (m *MemoryStore) UpdateAccountProfile(_ context.Context, tenantID, accountID, displayName string, email *string, uniqueScope string, expectedRev int64, now time.Time) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return Account{}, ErrNotFound
	}
	if expectedRev > 0 && acc.Revision != expectedRev {
		return Account{}, ErrConflict
	}
	scopeKey := uniqueScope
	if scopeKey == "" {
		scopeKey = m.uniqueScopes[ak]
	}
	if email != nil {
		oldNorm := strings.ToLower(strings.TrimSpace(acc.Email))
		newEmail := strings.ToLower(strings.TrimSpace(*email))
		if newEmail != oldNorm {
			if newEmail != "" {
				newKey := uniqueKey{scope: scopeKey, value: newEmail}
				if existingAK, exists := m.emailIndex[newKey]; exists && existingAK != ak {
					return Account{}, ErrConflict
				}
			}
			if oldNorm != "" {
				delete(m.emailIndex, uniqueKey{scope: scopeKey, value: oldNorm})
			}
			if newEmail != "" {
				m.emailIndex[uniqueKey{scope: scopeKey, value: newEmail}] = ak
			}
			acc.Email = newEmail
		}
	}
	acc.DisplayName = displayName
	acc.UpdatedAt = now
	m.accounts[ak] = acc
	return acc, nil
}

func (m *MemoryStore) DeleteAccount(_ context.Context, tenantID, accountID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return ErrNotFound
	}
	scopeKey := m.uniqueScopes[ak]
	if oldEmail := strings.ToLower(strings.TrimSpace(acc.Email)); oldEmail != "" {
		delete(m.emailIndex, uniqueKey{scope: scopeKey, value: oldEmail})
	}
	delete(m.usernameIndex, uniqueKey{scope: scopeKey, value: names.Key(acc.Username, m.exact)})
	delete(m.accounts, ak)
	delete(m.uniqueScopes, ak)
	delete(m.recovery, ak)
	for id, s := range m.sessions {
		if s.TenantID == tenantID && s.AccountID == accountID {
			delete(m.sessionByHash, s.TokenHash)
			delete(m.sessions, id)
			delete(m.authentications, id)
		}
	}
	for id, rt := range m.refresh {
		if rt.TenantID == tenantID && rt.AccountID == accountID {
			delete(m.refreshByHash, rt.TokenHash)
			delete(m.refresh, id)
		}
	}
	return nil
}

func (m *MemoryStore) SetPendingTOTPSecret(_ context.Context, tenantID, accountID, secretEnc string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return ErrNotFound
	}
	if acc.TOTPEnabled {
		return ErrConflict
	}
	acc.PendingTOTPSecretEnc = secretEnc
	acc.UpdatedAt = now
	m.accounts[ak] = acc
	return nil
}

func (m *MemoryStore) EnableTOTP(_ context.Context, tenantID, accountID string, step int64, recoveryHashes []string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return ErrNotFound
	}
	if acc.TOTPEnabled {
		return ErrConflict
	}
	if acc.PendingTOTPSecretEnc == "" {
		return ErrInvalidTOTP
	}
	acc.TOTPSecretEnc = acc.PendingTOTPSecretEnc
	acc.PendingTOTPSecretEnc = ""
	acc.TOTPEnabled = true
	acc.LastTOTPStep = step
	acc.UpdatedAt = now
	m.accounts[ak] = acc
	recs := make([]recoveryRecord, 0, len(recoveryHashes))
	for _, h := range recoveryHashes {
		recs = append(recs, recoveryRecord{hash: h})
	}
	m.recovery[ak] = recs
	return nil
}

func (m *MemoryStore) DisableTOTP(_ context.Context, tenantID, accountID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return ErrNotFound
	}
	acc.TOTPEnabled = false
	acc.TOTPSecretEnc = ""
	acc.PendingTOTPSecretEnc = ""
	acc.LastTOTPStep = 0
	acc.UpdatedAt = now
	m.accounts[ak] = acc
	delete(m.recovery, ak)
	return nil
}

func (m *MemoryStore) UpdateLastTOTPStep(_ context.Context, tenantID, accountID string, step int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	acc, ok := m.accounts[ak]
	if !ok {
		return ErrNotFound
	}
	if !acc.TOTPEnabled || step <= acc.LastTOTPStep {
		return ErrInvalidTOTP
	}
	acc.LastTOTPStep = step
	m.accounts[ak] = acc
	return nil
}

func (m *MemoryStore) ConsumeRecoveryCode(_ context.Context, tenantID, accountID, codeHash string, _ time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ak := accountKey{tenantID: tenantID, accountID: accountID}
	recs := m.recovery[ak]
	for i := range recs {
		if !recs[i].used && recs[i].hash == codeHash {
			recs[i].used = true
			m.recovery[ak] = recs
			return true, nil
		}
	}
	return false, nil
}

// CreateSessionWithRefreshToken publishes both records under one lock.
func (m *MemoryStore) CreateSessionWithRefreshToken(ctx context.Context, sess Session, rt RefreshToken) error {
	return m.createLogin(ctx, sess, rt, "")
}

func (m *MemoryStore) CreateAuthenticatedSession(ctx context.Context, sess Session, rt RefreshToken, method string) error {
	if method == "" {
		return ErrInvalid
	}
	return m.createLogin(ctx, sess, rt, method)
}

func (m *MemoryStore) HasSessionAuthentication(ctx context.Context, tenantID, sessionID, method string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	_, ok := m.authentications[sessionID][method]
	return ok && m.sessions[sessionID].TenantID == tenantID, nil
}

func (m *MemoryStore) createLogin(ctx context.Context, sess Session, rt RefreshToken, method string) error {
	if err := sess.ValidateInitialRefreshToken(rt); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, sessionExists := m.sessions[sess.ID]
	_, sessionHashExists := m.sessionByHash[sess.TokenHash]
	_, refreshExists := m.refresh[rt.ID]
	_, refreshHashExists := m.refreshByHash[rt.TokenHash]
	if sessionExists || sessionHashExists || refreshExists || refreshHashExists {
		return ErrConflict
	}
	m.insertSessionLocked(sess)
	m.insertRefreshLocked(rt)
	if method != "" {
		m.authentications[sess.ID] = map[string]time.Time{method: sess.CreatedAt}
	}
	return nil
}

func (m *MemoryStore) CreateSession(_ context.Context, sess Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.insertSessionLocked(sess)
	return nil
}

func (m *MemoryStore) insertSessionLocked(sess Session) {
	if sess.AccountRevision <= 0 {
		sess.AccountRevision = 1
	}
	delete(m.authentications, sess.ID)
	m.sessions[sess.ID] = sess
	m.sessionByHash[sess.TokenHash] = sess.ID
}

func (m *MemoryStore) GetSession(_ context.Context, tenantID, sessionID string) (Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.TenantID != tenantID {
		return Session{}, ErrNotFound
	}
	return s, nil
}

func (m *MemoryStore) GetSessionByTokenHash(_ context.Context, tokenHash string) (Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.sessionByHash[tokenHash]
	if !ok {
		return Session{}, ErrNotFound
	}
	return m.sessions[id], nil
}

func (m *MemoryStore) ListSessions(_ context.Context, tenantID, accountID string) ([]Session, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Session
	for _, s := range m.sessions {
		if s.TenantID == tenantID && s.AccountID == accountID {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Session) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

func (m *MemoryStore) TouchSession(_ context.Context, tenantID, sessionID string, lastSeenAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.TenantID != tenantID || s.Revoked {
		return nil
	}
	s.LastSeenAt = lastSeenAt
	m.sessions[sessionID] = s
	return nil
}

func (m *MemoryStore) RevokeSession(_ context.Context, tenantID, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.TenantID != tenantID {
		return ErrNotFound
	}
	s.Revoked = true
	m.sessions[sessionID] = s
	for id, rt := range m.refresh {
		if rt.TenantID == tenantID && rt.SessionID == sessionID {
			rt.Revoked = true
			m.refresh[id] = rt
		}
	}
	return nil
}

func (m *MemoryStore) RevokeOtherSessions(_ context.Context, tenantID, accountID, keepSessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		if s.TenantID == tenantID && s.AccountID == accountID && id != keepSessionID {
			s.Revoked = true
			m.sessions[id] = s
		}
	}
	return nil
}

func (m *MemoryStore) RevokeAllAccountSessions(_ context.Context, tenantID, accountID string) error {
	return m.RevokeOtherSessions(context.Background(), tenantID, accountID, "")
}

func (m *MemoryStore) CreateRefreshToken(_ context.Context, rt RefreshToken) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.insertRefreshLocked(rt)
	return nil
}

func (m *MemoryStore) insertRefreshLocked(rt RefreshToken) {
	if rt.AccountRevision <= 0 {
		rt.AccountRevision = 1
	}
	m.refresh[rt.ID] = rt
	m.refreshByHash[rt.TokenHash] = rt.ID
}

func (m *MemoryStore) GetRefreshTokenByHash(_ context.Context, tokenHash string) (RefreshToken, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.refreshByHash[tokenHash]
	if !ok {
		return RefreshToken{}, ErrNotFound
	}
	return m.refresh[id], nil
}

func (m *MemoryStore) MarkRefreshTokenUsedAndInsert(_ context.Context, oldID string, usedAt time.Time, next RefreshToken) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.refresh[oldID]
	if !ok {
		return false, nil
	}
	if rt.UsedAt != nil {
		return false, nil
	}
	sess, ok := m.sessions[rt.SessionID]
	if !ok || sess.TenantID != rt.TenantID || sess.Revoked || !sess.ExpiresAt.After(usedAt) {
		return false, ErrSessionRevoked
	}
	acc, ok := m.accounts[accountKey{tenantID: rt.TenantID, accountID: rt.AccountID}]
	if !ok || acc.State != StateActive {
		return false, ErrAccountSuspended
	}
	if (sess.AccountRevision > 0 && sess.AccountRevision != acc.Revision) || (rt.AccountRevision > 0 && rt.AccountRevision != acc.Revision) {
		return false, ErrSessionRevoked
	}
	if rt.Revoked || !rt.ExpiresAt.After(usedAt) {
		return false, ErrSessionRevoked
	}
	t := usedAt.UTC()
	rt.UsedAt = &t
	m.refresh[oldID] = rt
	if next.AccountRevision <= 0 {
		next.AccountRevision = acc.Revision
	}
	m.refresh[next.ID] = next
	m.refreshByHash[next.TokenHash] = next.ID
	return true, nil
}

func (m *MemoryStore) RevokeRefreshFamily(_ context.Context, familyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, rt := range m.refresh {
		if rt.FamilyID == familyID {
			rt.Revoked = true
			m.refresh[id] = rt
			if sess, ok := m.sessions[rt.SessionID]; ok && sess.TenantID == rt.TenantID {
				sess.Revoked = true
				m.sessions[rt.SessionID] = sess
			}
		}
	}
	return nil
}

// AdvanceSessionRevision updates an active kept session (and its unrevoked refresh
// tokens) from expectedRev to newRev after an authenticated password change.
func (m *MemoryStore) AdvanceSessionRevision(_ context.Context, tenantID, accountID, sessionID string, expectedRev, newRev int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok || s.TenantID != tenantID || s.AccountID != accountID || s.Revoked || s.AccountRevision != expectedRev {
		return nil
	}
	s.AccountRevision = newRev
	m.sessions[sessionID] = s
	for id, rt := range m.refresh {
		if rt.TenantID == tenantID && rt.AccountID == accountID && rt.SessionID == sessionID && !rt.Revoked && rt.AccountRevision == expectedRev {
			rt.AccountRevision = newRev
			m.refresh[id] = rt
		}
	}
	return nil
}

func (m *MemoryStore) RevokeAccountRefreshTokens(_ context.Context, tenantID, accountID, keepSessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, rt := range m.refresh {
		if rt.TenantID == tenantID && rt.AccountID == accountID && (keepSessionID == "" || rt.SessionID != keepSessionID) {
			rt.Revoked = true
			m.refresh[id] = rt
		}
	}
	return nil
}

func (m *MemoryStore) RecordSecurityEvent(_ context.Context, evt SecurityEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, evt)
	return nil
}

func (m *MemoryStore) ListSecurityEvents(_ context.Context, tenantID, accountID string, limit int) ([]SecurityEvent, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	var out []SecurityEvent
	for i := len(m.events) - 1; i >= 0 && len(out) < limit; i-- {
		e := m.events[i]
		if e.TenantID != tenantID {
			continue
		}
		if accountID != "" && e.AccountID != accountID {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

var _ Store = (*MemoryStore)(nil)

// ValidateAuthSnapshot verifies cached login state under one read lock.
func (m *MemoryStore) ValidateAuthSnapshot(_ context.Context, tenantID, accountID, sessionID string, revision int64) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	acc, ok := m.accounts[accountKey{tenantID: tenantID, accountID: accountID}]
	if !ok || acc.State != StateActive || acc.Revision != revision {
		return ErrSessionRevoked
	}
	if sessionID != "" {
		sess, ok := m.sessions[sessionID]
		if !ok || sess.TenantID != tenantID || sess.AccountID != accountID || sess.Revoked {
			return ErrSessionRevoked
		}
	}
	return nil
}
