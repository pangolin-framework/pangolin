import copy
import hashlib
import json
from pathlib import Path
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import regression_mutations
import history_regressions
import regression_governance
from _regression_proofs import fixture


class RegressionProofs(unittest.TestCase):
    def test_history_log_preserves_lf_and_crlf_bytes(self):
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            path = Path(tmp) / "raw.log"
            for raw in ('[\n"ORD-011"\n]\n', '[\r\n"ORD-011"\r\n]\r\n'):
                digest = history_regressions.write_raw_log(path, raw)
                self.assertEqual(path.read_bytes(), raw.encode("utf-8"))
                self.assertEqual(digest, hashlib.sha256(raw.encode("utf-8")).hexdigest())

    def test_mutants_require_actual_target_failure_and_positive_control(self):
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            root = Path(tmp)
            _, proof, _ = fixture(root)
            regression_mutations.validate(proof, "a" * 40, root)
            changes = [lambda p: p.update(candidate="b" * 40), lambda p: p.update(source_sha256="0" * 64),
                       lambda p: p["mutants"].pop(), lambda p: p["mutants"].append(p["mutants"][0]),
                       lambda p: p["mutants"][0]["baseline"].update(exit_code=1),
                       lambda p: p["mutants"][0]["mutant"].update(exit_code=0),
                       lambda p: p["mutants"][0]["mutant"].update(sha256="0" * 64)]
            for change in changes:
                altered = copy.deepcopy(proof); change(altered)
                with self.assertRaises(ValueError): regression_mutations.validate(altered, "a" * 40, root)
            for events in ([{"Action": "fail", "Package": "fixture"}], [{"Action": "skip", "Test": regression_mutations.MUTANTS[0][6]}]):
                altered = copy.deepcopy(proof)
                file = root / altered["mutants"][0]["mutant"]["log"]
                file.write_text("\n".join(json.dumps(e) for e in events), encoding="utf-8")
                altered["mutants"][0]["mutant"]["sha256"] = contracts.digest(file)
                with self.assertRaises(ValueError): regression_mutations.validate(altered, "a" * 40, root)

    def test_history_requires_original_runtime_and_raw_high_water(self):
        with tempfile.TemporaryDirectory(dir=ROOT / ".cache") as tmp:
            root = Path(tmp)
            _, _, proof = fixture(root)
            history_regressions.validate(proof, "a" * 40, root)
            changes = [lambda p: p.update(candidate="b" * 40), lambda p: p.update(legacy_commit="0" * 40),
                       lambda p: p["histories"].pop(), lambda p: p["commands"].pop(),
                       lambda p: p["commands"][0].update(exit_code=1), lambda p: p.update(observer_sha256="0" * 64)]
            for change in changes:
                altered = copy.deepcopy(proof); change(altered)
                with self.assertRaises(ValueError): history_regressions.validate(altered, "a" * 40, root)
            command = next(c for c in proof["commands"] if c["argv"][-1] == "next")
            (root / command["log"]).write_text('["ORD-001"]', encoding="utf-8")
            command["sha256"] = contracts.digest(root / command["log"])
            with self.assertRaises(ValueError): history_regressions.validate(proof, "a" * 40, root)

    def test_traceability_and_adoption_fail_closed(self):
        values = [json.loads((ROOT / p).read_text(encoding="utf-8")) for p in ("tests/usecases/manifest.json", "tests/quality/invariants.json", "tests/quality/governance.json")]
        regression_governance.validate(*values)
        mutations = [lambda v: v[0][0].update(invariants=[]), lambda v: v[1][0]["usecases"].pop(),
                     lambda v: v[1][0]["oracle"].update(sources=[]), lambda v: v[2]["rules"][0].update(status="ENFORCED")]
        for change in mutations:
            altered = copy.deepcopy(values); change(altered)
            with self.assertRaises(ValueError): regression_governance.validate(*altered)


if __name__ == "__main__": unittest.main()
