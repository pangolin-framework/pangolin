# modules/decisions/policy

One-way bridge adapting `modules/decisions` (CEL / DMN / AI decision graphs) to
`security/policy.RuleEvaluator` and `policy.BatchRuleEvaluator`.

- Strict three-state fail-closed mapping: `Undetermined` always returns an error
  wrapping both `scope.ErrAuthorityUnavailable` and `*decisions.UndeterminedReason`.
- Set `RestrictOnly: true` for maintenance-window / guardrail rules that may
  only emit `Deny` or `Abstain`.
- Exempted under `V012_MODULE_ISOLATION` (like `modules/decisions/ai`); core
  `security/*` never imports `modules/decisions`.
