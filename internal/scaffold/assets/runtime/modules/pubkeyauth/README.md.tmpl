# `modules/pubkeyauth`

**Public-Key Challenge-Response Authentication with Out-of-Band Enrollment**（公鑰帶外註冊與挑戰—回應認證），built 100% on the Go standard library (`crypto/ed25519`) across PostgreSQL, MySQL 8.4, and SQLite.

> **NOT OAuth 2.0 Device Authorization Grant (RFC 8628).**
> Confirmation codes follow **RFC 10027 Section 6.1.16 (Request Initiation Verification)**:
> 1. The client generates an Ed25519 keypair locally and calls `StartEnrollment` with its public key, `hostname`, and `label` — **no confirmation code is issued during registration**.
> 2. An authenticated user approves in the browser (`ApproveEnrollment`). When account policy enables confirmation, the server generates a one-time code for display **in the browser** and transitions enrollment to `awaiting_confirmation`.
> 3. The client polls (`PollEnrollment`) and prompts the user to enter the browser-displayed code (`ConfirmEnrollment`), returning structured `InvalidCodeError{AttemptsLeft}` on wrong guesses and activating the key atomically on match.
> 4. Control channels and HTTP management APIs authenticate via single-use 32-byte server challenges (`IssueChallenge`) with configurable NUL-separated, audience-bound Ed25519 signatures over 3 configurable headers (`VerifyChallengeRequest` / `VerifyHTTPRequest`).
> 5. Authenticated users can also directly import an Ed25519 public key via `ImportKey`.

## Live Owner Account Liveness (Fail-Closed)

`Config.Accounts` (`AccountChecker`) is **required** at `NewService` construction (untyped `nil` and typed-nil values are rejected with `ErrAccountCheckerRequired` wrapping `ErrInvalid`):

- Pass `*modules/identity.Service` directly (`Accounts: idSvc`) — no wrapper or callback is needed.
- Optionally pass `Config.Membership` (`scope.MembershipChecker`, such as `*scope.Registry`) to also revalidate that `Key.Owner` remains admitted to `Key.Scope`.
- Only deployments without a local account authority or isolated protocol tests may opt out explicitly via `Accounts: pubkeyauth.WithoutAccountCheck()`.

Enforcement rules:

- `authorizeUserScope` requires a non-empty `PrincipalUser` even when `authz != nil`.
- `ApproveEnrollment`, `ImportKey`, and `IssueChallenge` reject inactive owners with `ErrOwnerInactive` (wrapping `scope.ErrDenied` and the underlying cause such as `identity.ErrAccountSuspended`).
- `ConfirmEnrollment` checks the confirmation code first, then revalidates the approved owner before creating the key.
- `VerifyChallenge`, `VerifyChallengeRequest`, `VerifyHTTPRequest`, and `RotateKey` verify Ed25519 signatures **before** checking owner liveness (preventing unauthenticated status probing or unnecessary DB reads), and check liveness **before** calling `ConsumeChallenge` or writing rotation proofs (so rejected verifications never burn challenges or update `last_used_at`).
- Authority outages or canceled contexts return `ErrAuthorityUnavailable` (wrapping `scope.ErrAuthorityUnavailable`, never `scope.ErrDenied`). `Verify` maps inactive owners to `security/identity.ErrUnauthenticated` and joins `ErrAuthorityUnavailable` / `scope.ErrAuthorityUnavailable` on outages.
- Admin inspection and revocation (`GetKey`, `ListKeysForOwner`, `RevokeKey`, `RevokeKeyWithReason`) remain available for suspended owners. `RevokeOwnerKeys` revokes all active keys owned by a user in the active scope without changing the `Store` interface.
