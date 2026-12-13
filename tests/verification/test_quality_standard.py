"""Unit tests for the raised 7-dimension testing & acceptance quality gate."""
from __future__ import annotations

import json
from pathlib import Path
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
import contracts
import test_quality_gate


class TestQualityGateStandard(unittest.TestCase):
    def test_repo_static_manifest_passes(self) -> None:
        result = test_quality_gate.check_static(ROOT)
        self.assertEqual(result["status"], "passed")
        self.assertGreaterEqual(result["overall_statement_coverage_min"], 92)
        self.assertGreaterEqual(result["framework_package_coverage_min"], 90)
        self.assertEqual(result["dimensions"], 7)
        self.assertGreaterEqual(result["fuzz_targets"], 20)
        self.assertGreaterEqual(result["benchmark_packages"], 10)

    def test_overall_coverage_boundary_fail_closed(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            cov_path = Path(tmp) / "coverage.json"
            base = {
                "overall": {"covered_statements": 9199, "total_statements": 10000},
                "packages": {
                    contracts.MODULE + "/domain": {"covered_statements": 950, "total_statements": 1000},
                },
            }
            cov_path.write_text(json.dumps(base), encoding="utf-8")
            with self.assertRaises(ValueError):
                test_quality_gate.check_coverage(cov_path, ROOT)

            base["overall"] = {"covered_statements": 9200, "total_statements": 10000}
            cov_path.write_text(json.dumps(base), encoding="utf-8")
            res = test_quality_gate.check_coverage(cov_path, ROOT)
            self.assertEqual(res["status"], "passed")
            self.assertEqual(res["overall_percent"], 92.0)

    def test_per_framework_package_boundary_fail_closed(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            cov_path = Path(tmp) / "coverage.json"
            data = {
                "overall": {"covered_statements": 9500, "total_statements": 10000},
                "packages": {
                    contracts.MODULE + "/modules/serialnumber": {"covered_statements": 8999, "total_statements": 10000},
                    contracts.MODULE + "/examples/bookstore": {"covered_statements": 500, "total_statements": 1000},
                },
            }
            cov_path.write_text(json.dumps(data), encoding="utf-8")
            with self.assertRaises(ValueError) as ctx:
                test_quality_gate.check_coverage(cov_path, ROOT)
            self.assertIn("modules/serialnumber", str(ctx.exception))

            data["packages"][contracts.MODULE + "/modules/serialnumber"] = {
                "covered_statements": 9000,
                "total_statements": 10000,
            }
            cov_path.write_text(json.dumps(data), encoding="utf-8")
            res = test_quality_gate.check_coverage(cov_path, ROOT)
            self.assertEqual(res["status"], "passed")
            self.assertEqual(res["checked_framework_packages"], 1)

    def test_missing_fuzz_target_fails_static_gate(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            fake_root = Path(tmp)
            std = json.loads((ROOT / "tests/quality/standard.json").read_text(encoding="utf-8"))
            std["dimensions"]["T2_fuzz_and_property"]["fuzz_targets"] = [
                f"domain:FuzzNonExistent{i}" for i in range(10)
            ]
            (fake_root / "tests" / "quality").mkdir(parents=True)
            (fake_root / "tests" / "quality" / "standard.json").write_text(
                json.dumps(std), encoding="utf-8"
            )
            with self.assertRaises(ValueError) as ctx:
                test_quality_gate.check_static(fake_root)
            self.assertIn("FuzzNonExistent0", str(ctx.exception))


if __name__ == "__main__":
    unittest.main()
