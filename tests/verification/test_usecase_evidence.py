"""Adversarial tests for the UC evidence gate, independent of Go execution."""
import copy
import json
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "scripts"))
import usecase_evidence as uc


class UsecaseEvidence(unittest.TestCase):
    def setUp(self):
        self.sha = "a" * 40
        self.expected = {"pkg:TestUC_A": {"paths": ["TestUC_A/sqlite/happy", "TestUC_A/postgres/negative"]},
                         "pkg:TestUC_B": {"paths": ["TestUC_B/boundary"]}}
        self.events = []
        for test in ("TestUC_A", "TestUC_A/sqlite", "TestUC_A/sqlite/happy", "TestUC_A/postgres", "TestUC_A/postgres/negative", "TestUC_B", "TestUC_B/boundary"):
            self.events += [{"Action": "run", "Package": "pkg", "Test": test}, {"Action": "pass", "Package": "pkg", "Test": test}]
        self.events.append({"Action": "pass", "Package": "pkg"})

    def verify(self, events=None, **kwargs):
        return uc.validate("\n".join(json.dumps(e) for e in (self.events if events is None else events)), self.expected,
                           commit=self.sha, expected_commit=kwargs.pop("expected_commit", self.sha), **kwargs)

    def test_complete_required_leaves(self):
        self.assertEqual(len(self.verify()["tests"]), 3)

    def test_missing_expected_case(self):
        with self.assertRaisesRegex(ValueError, "missing required"):
            self.verify([e for e in self.events if not e.get("Test", "").startswith("TestUC_B")])

    def test_missing_leaf(self):
        with self.assertRaisesRegex(ValueError, "missing required"):
            self.verify([e for e in self.events if e.get("Test") != "TestUC_A/sqlite/happy"])

    def test_truncated_package(self):
        with self.assertRaisesRegex(ValueError, "terminal"):
            self.verify(self.events[:-1])

    def test_duplicate_result(self):
        with self.assertRaisesRegex(ValueError, "duplicate"):
            self.verify(self.events + [self.events[1]])

    def test_pass_without_run(self):
        with self.assertRaisesRegex(ValueError, "without run"):
            self.verify(self.events[1:])

    def test_unterminated_test(self):
        with self.assertRaisesRegex(ValueError, "unterminated"):
            self.verify([e for e in self.events if not (e.get("Test") == "TestUC_A/sqlite/happy" and e["Action"] == "pass")])

    def test_failure(self):
        with self.assertRaisesRegex(ValueError, "failure"):
            self.verify(self.events + [{"Action": "fail", "Package": "pkg"}])

    def test_release_rejects_environment_skip(self):
        events = copy.deepcopy(self.events)
        events[5]["Action"] = "skip"
        events.insert(5, {"Action": "output", "Package": "pkg", "Test": "TestUC_A/sqlite/happy", "Output": "UC-ENV: missing"})
        with self.assertRaisesRegex(ValueError, "skip"):
            self.verify(events)
        self.assertEqual(len(self.verify(events, profile="fast")["tests"]), 2)

    def test_fast_rejects_unmarked_skip(self):
        events = copy.deepcopy(self.events)
        events[5]["Action"] = "skip"
        with self.assertRaisesRegex(ValueError, "skip"):
            self.verify(events, profile="fast")

    def test_wrong_commit(self):
        with self.assertRaisesRegex(ValueError, "SHA"):
            self.verify(expected_commit="b" * 40)

    def test_unknown_test(self):
        with self.assertRaisesRegex(ValueError, "unknown UC"):
            self.verify(self.events + [{"Action": "run", "Package": "pkg", "Test": "TestUC_UNKNOWN"}])

    def test_malformed_json(self):
        with self.assertRaisesRegex(ValueError, "JSON"):
            uc.validate('{broken', self.expected, commit=self.sha, expected_commit=self.sha)

    def test_no_events(self):
        with self.assertRaises(ValueError):
            uc.validate('', self.expected, commit=self.sha, expected_commit=self.sha)

    def test_package_skip(self):
        events = copy.deepcopy(self.events)
        events[-1]["Action"] = "skip"
        with self.assertRaises(ValueError): self.verify(events)

    def test_log_and_contract_hashes(self):
        result = self.verify()
        self.assertEqual(len(result["log_sha256"]), 64)
        self.assertEqual(len(result["contract_sha256"]), 64)

    def test_unknown_leaf(self):
        events = self.events + [{"Action":"run","Package":"pkg","Test":"TestUC_A/undeclared"},{"Action":"pass","Package":"pkg","Test":"TestUC_A/undeclared"}]
        with self.assertRaisesRegex(ValueError,"unknown UC leaf"): self.verify(events)
