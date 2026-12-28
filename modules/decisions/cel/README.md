# modules/decisions/cel

Pure Go standard-library statically-typed CEL subset engine (zero ANTLR/Protobuf dependencies) supporting:

- Static type checking against `internal/jsonschema` schemas with line/column/JSON Pointer diagnostics
- Static worst-case cost budgeting (`CostLimits`) and linear-time RE2 `matches` (ReDoS-immune)
- Three ruleset kinds: Expressions, DMN Decision Tables (`unique`/`any`/`first`/`rule_order`/`collect` + static overlap & gap analysis), and parallel Decision Graphs (Kahn topological levels + cycle guards)
- Immutable SHA-256 versioned rulesets with mandatory test-case gates on both `Publish` and `Rollback`
- Strict 3-DB SQL predicate transpilation (`CompilePredicateSQL`) with allowlisted columns, `ESCAPE`d `LIKE` patterns, and NULL 3-valued logic equivalence

## Tests

```sh
go test -count=1 ./modules/decisions/cel/...
```

SQL translation of `contains`, `startsWith` and `endsWith` uses case-sensitive literal matching across PostgreSQL, MySQL and SQLite. Wildcard characters in the operand are literal.

Numeric decision tables analyze `not(...)` as the complement of the union of its ranges. Overlaps and gaps account for open endpoints, integer domains and nullable inputs. Missing numeric fields do not satisfy numeric tests, including negations. A wildcard still matches. An explicit `null` participates in negation only on a nullable column.
