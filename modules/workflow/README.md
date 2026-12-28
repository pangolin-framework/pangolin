# modules/workflow

Neutral long-running workflow contracts (`Runtime`, `Store`, `Definition`) and lightweight pure-Go DB-backed `Engine` supporting durable steps, branching, `WaitForEvent`, `WaitUntil`, `StepBack` checkpoints, reverse `Compensate` chains, distributed locking, optimistic versioning, and suspended-tenant deferral.

Use `ConditionalDefinitionSpec` and `ConditionalStepSpec` for declarative branches. Set the embedded `StepSpec.Kind` to `branch`, provide ordered cases and an optional default, then call `CompileDefinitionSpecWithConditions` with an evaluator. Ordinary steps remain comparable.
