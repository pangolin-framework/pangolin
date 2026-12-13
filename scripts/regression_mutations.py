"""Kill registered historical regressions in an isolated copy of the candidate."""
import argparse
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import tempfile

import contracts

ROOT = contracts.ROOT
# Exact replacements fail closed when implementation changes; reviewers must
# explicitly update the mutant and its independent regression oracle together.
MUTANTS = [
    ("N05-caught-replace-partial-commit", "platform/blob/database/store.go",
     "uow.Fail(ctx, err)", "_ = err",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_10_AtomicStoreReplaceCannotEscapeFailureOrForgeQuota"),
    ("N05-forged-quota-release", "platform/blob/database/store.go",
     "s.releaseQuotaWith(ctx, r, old.Container, old.TenantID, oldSize)", "s.releaseQuotaWith(ctx, r, old.Container, old.TenantID, old.SizeBytes)",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_10_AtomicStoreReplaceCannotEscapeFailureOrForgeQuota"),
    ("N02-delete-discards-links", "modules/identity/oidc/store_db.go",
     "AND NOT EXISTS (SELECT 1 FROM %s WHERE", "AND EXISTS (SELECT 1 FROM %s WHERE",
     "modules/identity/oidc", ".", "TestReviewProviderCASRejectsStaleWritersAndDeleteRetainsRevocationEvidence"),
    ("N04-gc-in-uow", "platform/blob/blob.go",
     "if _, active := uow.Current(ctx); active {\n\t\treturn GCReport{}", "if _, active := uow.Current(ctx); false && active {\n\t\treturn GCReport{}",
     ".", "./platform/blob", "TestReviewGCRejectsActiveUOWBeforePhysicalDelete"),
    ("N05-split-overwrite", "platform/blob/blob.go",
     "replacement, err := atomicStore.Replace(ctx, existing, staged, preserveOld, c.registry.now())",
     "_, _ = c.registry.store.MarkDeleting(ctx, existing.ID, existing.Container, existing.TenantID, existing.ScopeKind, existing.ScopeID)\n\t\treplacement, err := atomicStore.Replace(ctx, existing, staged, preserveOld, c.registry.now())",
     ".", "./platform/blob", "TestReviewStandaloneOverwriteFailurePreservesOriginal"),
    ("N06-lost-upload-tombstone", "platform/blob/blob.go",
     "return errors.Join(delErr, c.registry.store.ReserveAndInsertUploading(ctx, obj, -1))", "return errors.Join(delErr, nil)",
     ".", "./platform/blob", "TestReviewLateUploadCleanupFailureRetainsDurableTombstone"),
    ("N03-stale-provider-cas", "modules/identity/oidc/store_db.go",
     "AND revision=%s AND incarnation=%s", "AND revision>=%s AND incarnation=%s",
     "modules/identity/oidc", ".", "TestReviewProviderCASRejectsStaleWritersAndDeleteRetainsRevocationEvidence"),
    ("N01-silent-legacy-classification", "security/policy/database/migrations_sqlite/4920005_policy_role_assignment_origin.sql",
     "CHECK (unclassified_count = 0)", "CHECK (unclassified_count >= 0)",
     ".", "./tests/usecases/security/policy", "TestUC_POL_10_LegacyOriginsRequireExplicitReconciliation"),
    ("N07-global-worker-policy", "persistence/postgres/role_check.go",
     "WHERE p.polpermissive AND p.polcmd", "WHERE false AND p.polpermissive AND p.polcmd",
     ".", "./tests/usecases/persistence/postgres", "TestUC_PG_05_ApplicationRejectsGlobalWorkerPolicyRoles"),
    ("N08-empty-origin-lock", "security/policy/database/store.go",
     "@block:\t// Serialize the set even before its first assignment exists.", "\t// Verify all desired roles exist first",
     ".", "./tests/usecases/security/policy", "TestUC_POL_09_OriginSetHasStableLockEvenWhenEmpty"),
    # Review 5a4ca2e (ADR18): each mutant restores exactly one fixed defect.
    ("M02-stale-provider-snapshot", "modules/identity/oidc/oidc.go",
     "if p.Revision != current.Revision || p.Incarnation != current.Incarnation {", "if false {",
     "modules/identity/oidc", ".", "TestUC_OIDC_05_ProviderRevisionAndIncarnationFence"),
    ("M06-reused-provider-incarnation", "modules/identity/oidc/oidc.go",
     "pending.ProviderIncarnation != p.Incarnation || ", "",
     "modules/identity/oidc", ".", "TestUC_OIDC_05_ProviderRevisionAndIncarnationFence"),
    ("M03-unfenced-role-sync", "modules/identity/oidc/oidc.go",
     "\treturn uow.Fail(ctx, err)\n}", "\t_ = uow.Fail\n\treturn nil\n}",
     "modules/identity/oidc", ".", "TestUC_OIDC_06_CallbackRoleSyncAndUnbindShareOneFence"),
    ("M03-snapshot-link-fence", "modules/identity/oidc/store_db.go",
     "if inTx && d.Engine != dbport.EngineSQLite {", "if false && inTx && d.Engine != dbport.EngineSQLite {",
     "modules/identity/oidc", ".", "TestUC_OIDC_06_CallbackRoleSyncAndUnbindShareOneFence"),
    ("M04-unfenced-gc-reclaim", "platform/blob/blob.go",
     "fenced = obj.State == StateUploading", "fenced = false",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_11_HardLeaseAndLateWriteFence"),
    ("M04-put-outlives-lease", "platform/blob/blob.go",
     "\t\t\t\t\t\t\tcancelPut()\n\t\t\t\t\t\t\treturn", "\t\t\t\t\t\t\treturn",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_11_HardLeaseAndLateWriteFence"),
    ("M05-soft-upload-lease", "platform/blob/database/store.go",
     "expires_at = %s WHERE id = %s AND state = %s AND upload_token = %s AND upload_lease_until IS NOT NULL AND upload_lease_until > %s",
     "expires_at = %s WHERE id = %s AND state = %s AND upload_token = %s AND upload_lease_until IS NOT NULL AND (upload_lease_until > %s OR 1=1)",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_11_HardLeaseAndLateWriteFence"),
    ("M07-unscoped-entry-authorization-read", "security/policy/database/store.go",
     "\tscoped := bound && s.Dialect.Effective().Engine == dbport.EnginePostgres", "\tscoped := false && bound && s.Dialect.Effective().Engine == dbport.EnginePostgres",
     ".", "./tests/usecases/security/policy", "TestUC_POL_02_CrossTenantGrantIsolation"),
    # Standalone policy management (UC-POL-11): the store-owned transaction must
    # carry the bound scope for every read and write outside a business UOW.
    ("S01-unscoped-standalone-policy-management", "security/policy/database/store.go",
     "\tif scoped {\n", "\tif false && scoped {\n",
     ".", "./tests/usecases/security/policy", "TestUC_POL_11_StandaloneManagementFollowsBoundScope"),
    ("M07-standalone-version-archive", "modules/objectversioning/blob/bridge.go",
     "if err := uow.Check(ctx, true); err != nil {", "if err := uow.Check(ctx, true); false && err != nil {",
     ".", "./modules/objectversioning/blob", "TestBlobVersioningBridgeOverwriteAndPruneCleanup"),
    ("N09-shared-subject-origin", "modules/identity/oidc/oidc.go",
     "subjectHash := sha256.Sum256([]byte(subject))", "subjectHash := sha256.Sum256([]byte(\"shared-subject\"))",
     "modules/identity/oidc", ".", "TestReviewProviderCASRejectsStaleWritersAndDeleteRetainsRevocationEvidence"),
    # Review 8aa3c5b (ADR20): each mutant restores one reviewed defect (A-01..A-06).
    ("A01-key-only-link-fence", "modules/identity/oidc/store_db.go",
     "UPDATE %s SET synced_roles_json = %s WHERE tenant_id = %s AND provider_id = %s AND provider_generation = %s AND external_subject = %s AND link_id = %s AND account_id = %s",
     "UPDATE %s SET synced_roles_json = %s WHERE tenant_id = %s AND provider_id = %s AND provider_generation = %s AND external_subject = %s AND (link_id = %s OR 1=1) AND (account_id = %s OR 1=1)",
     "modules/identity/oidc", ".", "TestUC_OIDC_07_LinkIdentityABAAndRolelessFence"),
    ("A05-roleless-login-skips-fence", "modules/identity/oidc/oidc.go",
     "if verifyErr := s.cfg.Store.VerifyLink(ctx, link); verifyErr != nil {",
     "if verifyErr := s.cfg.Store.VerifyLink(ctx, link); false && verifyErr != nil {",
     "modules/identity/oidc", ".", "TestUC_OIDC_07_LinkIdentityABAAndRolelessFence"),
    ("A02-unverified-finalize-fence", "platform/blob/database/store.go",
     "DELETE FROM %s WHERE id = %s AND state = %s AND upload_lease_until IS NOT NULL AND upload_lease_until <= %s AND upload_lease_until = %s",
     "DELETE FROM %s WHERE id = %s AND state = %s AND upload_lease_until IS NOT NULL AND (upload_lease_until <= %s OR 1=1) AND (upload_lease_until = %s OR 1=1)",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_11_HardLeaseAndLateWriteFence"),
    ("A03-mark-deleting-clears-upload-lease", "platform/blob/database/store.go",
     "UPDATE %s SET state = %s, upload_token = '', upload_lease_until = NULL WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND state IN (%s, %s)",
     "UPDATE %s SET state = %s, upload_token = '', upload_lease_until = NULL WHERE id = %s AND container = %s AND tenant_id = %s AND scope_kind = %s AND scope_id = %s AND (state IN (%s, %s) OR state = 'uploading')",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_11_HardLeaseAndLateWriteFence"),
    ("A06-unconditional-cleanup-delete", "platform/blob/blob.go",
     "if abandonErr != nil && !errors.Is(abandonErr, ErrNotFound) {",
     "if false && abandonErr != nil && !errors.Is(abandonErr, ErrNotFound) {",
     ".", "./tests/usecases/platform/blob", "TestUC_BLB_11_HardLeaseAndLateWriteFence"),
    ("A04-precommit-physical-prune-delete", "modules/objectversioning/blob/bridge.go",
     "if _, err := c.MarkDeleting(ctx, oid); err != nil && !errors.Is(err, pblob.ErrNotFound) {",
     "_ = c.Provider().Delete(ctx, storageKey)\n\t\tif _, err := c.MarkDeleting(ctx, oid); err != nil && !errors.Is(err, pblob.ErrNotFound) {",
     ".", "./tests/usecases/modules/objectversioning", "TestUC_VER_11_BlobBridgePruneRollbackRetryAndSharedReferenceSafety"),
]
REQUIRED = {m[0] for m in MUTANTS}


def source_hash():
    digest = hashlib.sha256()
    for name in sorted(set(contracts.command(["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard"]).splitlines())):
        path = ROOT / name
        if path.is_file():
            digest.update(name.encode() + b"\0" + path.read_bytes())
    return digest.hexdigest()


def validate(report, candidate, directory):
    if report.get("candidate") != candidate or report.get("status") != "passed" or report.get("source_sha256") != source_hash():
        raise ValueError("mutation evidence is not for this passing candidate")
    records = report.get("mutants", [])
    if len(records) != len(REQUIRED) or {r["id"] for r in records} != REQUIRED:
        raise ValueError("registered mutation evidence missing or duplicated")
    for record in records:
        for phase in ("baseline", "mutant"):
            proof = record[phase]
            path = (Path(directory) / proof["log"]).resolve()
            if not path.is_relative_to(Path(directory).resolve()) or contracts.digest(path) != proof["sha256"]:
                raise ValueError("mutation raw evidence hash mismatch")
            events = [json.loads(l) for l in path.read_text(encoding="utf-8").splitlines() if l.startswith("{")]
            if any(e.get("Action") == "skip" for e in events):
                raise ValueError("mutation verification cannot skip required real services")
            target = next(m[6] for m in MUTANTS if m[0] == record["id"])
            action = "pass" if phase == "baseline" else "fail"
            if sum(e.get("Test") == target and e.get("Action") == "run" for e in events) != 1 or sum(e.get("Test") == target and e.get("Action") == action for e in events) != 1 or not any(not e.get("Test") and e.get("Action") == action for e in events) or (phase == "baseline" and any(e.get("Action") == "fail" for e in events)):
                raise ValueError("mutant must fail its actual regression test, not compilation")
            if (proof["exit_code"] == 0) != (phase == "baseline"):
                raise ValueError("mutation process outcome mismatch")


def run(output):
    output = Path(output).resolve()
    output.mkdir(parents=True, exist_ok=True)
    report = {"candidate": contracts.revision(), "source_sha256": source_hash(), "working_tree_dirty": not contracts.clean(), "status": "failed", "mutants": []}
    env = contracts.go_environment(ROOT)
    env.update(GOWORK="off", GOFLAGS="-buildvcs=false")
    try:
        (ROOT / ".cache").mkdir(exist_ok=True)
        with tempfile.TemporaryDirectory(prefix="regression-mutants-", dir=ROOT / ".cache") as temporary:
            root = Path(temporary)
            for name in contracts.command(["git", "-c", "core.quotepath=false", "ls-files", "--cached", "--others", "--exclude-standard"]).splitlines():
                source = ROOT / name
                if source.is_file():
                    destination = root / name
                    destination.parent.mkdir(parents=True, exist_ok=True)
                    shutil.copyfile(source, destination)
            for identifier, file, before, after, module, package, test in MUTANTS:
                path = root / file
                original = path.read_bytes()
                text = original.decode("utf-8").replace("\r\n", "\n")
                if before.startswith("@block:"):
                    start, end = before.removeprefix("@block:"), after
                    if text.count(start) != 1 or text.count(end) != 1:
                        raise ValueError("mutation block anchors changed: " + identifier)
                    before, after = text[text.index(start):text.index(end)], ""
                if text.count(before) != 1:
                    raise ValueError("mutation anchor missing or ambiguous: " + identifier)
                record = {"id": identifier}
                for phase in ("baseline", "mutant"):
                    path.write_text(text if phase == "baseline" else text.replace(before, after, 1), encoding="utf-8")
                    result = subprocess.run(["go", "test", "-count=1", "-timeout=90s", "-json", "-run", "^" + test + "$", package], cwd=root / module,
                                            env=env, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=120)
                    raw = result.stdout + result.stderr
                    log = identifier + "-" + phase + ".jsonl"
                    (output / log).write_text(raw, encoding="utf-8")
                    record[phase] = {"exit_code": result.returncode, "log": log, "sha256": contracts.digest(output / log)}
                path.write_bytes(original)
                report["mutants"].append(record)
                print(identifier, flush=True)
        report["status"] = "passed"
        validate(report, contracts.revision(), output)
    except BaseException:
        report["status"] = "failed"
        raise
    finally:
        (output / "regression-mutations.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", default="artifacts/regression-mutations")
    run(parser.parse_args().output)
