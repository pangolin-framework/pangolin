package cel

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/pangolin-framework/pangolin/modules/decisions"
)

// GraphNodeKind identifies the engine executed by one DecisionGraph node.
type GraphNodeKind string

const (
	NodeExpression    GraphNodeKind = "expression"
	NodeDecisionTable GraphNodeKind = "decision_table"
	NodeSubDecision   GraphNodeKind = "sub_decision"
)

// GraphNodeSpec defines one node in a parallel DAG DecisionGraphSpec.
type GraphNodeSpec struct {
	ID          string             `json:"id"`
	Kind        GraphNodeKind      `json:"kind"`
	DependsOn   []string           `json:"depends_on,omitempty"`
	Expression  string             `json:"expression,omitempty"`
	Table       *DecisionTableSpec `json:"table,omitempty"`
	SubDecision string             `json:"sub_decision,omitempty"`
}

// DecisionGraphSpec defines a DAG of CEL expressions, DMN tables, and
// sub-decisions. Independent nodes in the same topological level execute in parallel.
type DecisionGraphSpec struct {
	Nodes  []GraphNodeSpec `json:"nodes"`
	Output string          `json:"output"`
}

type compiledNode struct {
	spec  GraphNodeSpec
	prog  *Program
	table *CompiledTable
}

// CompiledGraph holds topologically leveled nodes ready for parallel evaluation.
type CompiledGraph struct {
	Spec   DecisionGraphSpec
	Levels [][]compiledNode
}

// CompileDecisionGraph validates node names, detects cycles via Kahn
// topological sort, compiles embedded CEL/DMN nodes, and groups independent
// nodes into parallel levels.
func CompileDecisionGraph(spec DecisionGraphSpec, env *TypeEnv, limits CostLimits) (*CompiledGraph, error) {
	if len(spec.Nodes) == 0 {
		return nil, diagErr("GRAPH_EMPTY", "decision graph requires at least one node", "/nodes", 0, 0, 0)
	}
	byID := make(map[string]GraphNodeSpec, len(spec.Nodes))
	inDeg := make(map[string]int, len(spec.Nodes))
	children := make(map[string][]string, len(spec.Nodes))
	for i, n := range spec.Nodes {
		if !isValidIdent(n.ID) {
			return nil, diagErr("GRAPH_NODE_ID", fmt.Sprintf("invalid node id %q", n.ID), fmt.Sprintf("/nodes/%d/id", i), 0, 0, 0)
		}
		if _, dup := byID[n.ID]; dup {
			return nil, diagErr("GRAPH_DUP_NODE", fmt.Sprintf("duplicate node id %q", n.ID), fmt.Sprintf("/nodes/%d/id", i), 0, 0, 0)
		}
		byID[n.ID] = n
		inDeg[n.ID] = 0
	}
	if _, ok := byID[spec.Output]; !ok {
		return nil, diagErr("GRAPH_OUTPUT", fmt.Sprintf("output node %q not found", spec.Output), "/output", 0, 0, 0)
	}
	for i, n := range spec.Nodes {
		seenDep := map[string]bool{}
		for _, dep := range n.DependsOn {
			if _, ok := byID[dep]; !ok {
				return nil, diagErr("GRAPH_DEP", fmt.Sprintf("node %q depends on unknown node %q", n.ID, dep), fmt.Sprintf("/nodes/%d/depends_on", i), 0, 0, 0)
			}
			if seenDep[dep] {
				continue
			}
			seenDep[dep] = true
			children[dep] = append(children[dep], n.ID)
			inDeg[n.ID]++
		}
	}

	// Kahn topological layering.
	var levelIDs [][]string
	var cur []string
	for _, n := range spec.Nodes {
		if inDeg[n.ID] == 0 {
			cur = append(cur, n.ID)
		}
	}
	visited := 0
	for len(cur) > 0 {
		levelIDs = append(levelIDs, cur)
		visited += len(cur)
		var next []string
		for _, id := range cur {
			for _, ch := range children[id] {
				inDeg[ch]--
				if inDeg[ch] == 0 {
					next = append(next, ch)
				}
			}
		}
		cur = next
	}
	if visited != len(spec.Nodes) {
		return nil, fmt.Errorf("%w: decision graph contains a dependency cycle", ErrCycle)
	}

	baseEnv := env.Clone()
	nodeTypes := make(map[string]Type, len(spec.Nodes))
	levels := make([][]compiledNode, 0, len(levelIDs))
	for _, lvl := range levelIDs {
		compiledLvl := make([]compiledNode, 0, len(lvl))
		for _, id := range lvl {
			ns := byID[id]
			nodeEnv := baseEnv.Clone()
			if len(ns.DependsOn) > 0 {
				fields := make(map[string]Type, len(ns.DependsOn))
				for _, dep := range ns.DependsOn {
					fields[dep] = nodeTypes[dep]
				}
				nodeEnv.Declare("nodes", ObjectType(fields))
			}
			cn := compiledNode{spec: ns}
			switch ns.Kind {
			case NodeExpression:
				prog, err := Compile(ns.Expression, CompileOptions{Env: nodeEnv, Limits: limits, AllowDyn: env != nil && env.allowDyn})
				if err != nil {
					return nil, err
				}
				cn.prog = prog
				nodeTypes[id] = prog.OutputType
			case NodeDecisionTable:
				if ns.Table == nil {
					return nil, diagErr("GRAPH_TABLE", fmt.Sprintf("node %q missing table spec", id), "", 0, 0, 0)
				}
				tbl, err := CompileDecisionTable(*ns.Table, nodeEnv)
				if err != nil {
					return nil, err
				}
				cn.table = tbl
				nodeTypes[id] = TypeDyn
			case NodeSubDecision:
				if !decisions.ValidDottedName(ns.SubDecision) {
					return nil, diagErr("GRAPH_SUB", fmt.Sprintf("node %q invalid sub_decision name %q", id, ns.SubDecision), "", 0, 0, 0)
				}
				nodeTypes[id] = TypeDyn
			default:
				return nil, diagErr("GRAPH_KIND", fmt.Sprintf("node %q has unknown kind %q", id, ns.Kind), "", 0, 0, 0)
			}
			compiledLvl = append(compiledLvl, cn)
		}
		levels = append(levels, compiledLvl)
	}
	return &CompiledGraph{Spec: spec, Levels: levels}, nil
}

// CheckGraphCycles performs startup cross-decision cycle verification across
// named DecisionGraphSpecs referencing sub-decisions.
func CheckGraphCycles(graphs map[string]DecisionGraphSpec) error {
	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := map[string]int{}
	var dfs func(name string) error
	dfs = func(name string) error {
		switch state[name] {
		case visiting:
			return fmt.Errorf("%w: cross-decision cycle involving %q", ErrCycle, name)
		case done:
			return nil
		}
		state[name] = visiting
		if g, ok := graphs[name]; ok {
			for _, n := range g.Nodes {
				if n.Kind == NodeSubDecision && n.SubDecision != "" {
					if err := dfs(n.SubDecision); err != nil {
						return err
					}
				}
			}
		}
		state[name] = done
		return nil
	}
	for name := range graphs {
		if err := dfs(name); err != nil {
			return err
		}
	}
	return nil
}

// SubDecisionEvaluator invokes a named sub-decision (e.g. *decisions.Service).
type SubDecisionEvaluator interface {
	EvaluateDynamic(ctx context.Context, name string, inputJSON json.RawMessage, opts ...decisions.EvalOptions) decisions.RawResult
}

// Eval executes independent nodes of each topological level in parallel and
// returns the output node's value. Any node error cancels sibling evaluations.
func (cg *CompiledGraph) Eval(ctx context.Context, input map[string]any, subEval SubDecisionEvaluator) (any, error) {
	if cg == nil {
		return nil, ErrInvalid
	}
	if ctx == nil {
		ctx = context.Background()
	}
	results := make(map[string]any, len(cg.Spec.Nodes))
	var mu sync.Mutex

	for _, lvl := range cg.Levels {
		if len(lvl) == 1 {
			node := lvl[0]
			val, err := evalGraphNode(ctx, node, input, results, subEval)
			if err != nil {
				return nil, fmt.Errorf("node %s: %w", node.spec.ID, err)
			}
			results[node.spec.ID] = val
			continue
		}
		lvlCtx, cancel := context.WithCancel(ctx)
		var (
			wg       sync.WaitGroup
			firstErr error
			errOnce  sync.Once
		)
		snapshot := make(map[string]any, len(results))
		for k, v := range results {
			snapshot[k] = v
		}
		for _, node := range lvl {
			n := node
			wg.Add(1)
			go func() {
				defer wg.Done()
				val, err := evalGraphNode(lvlCtx, n, input, snapshot, subEval)
				if err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("node %s: %w", n.spec.ID, err)
						cancel()
					})
					return
				}
				mu.Lock()
				results[n.spec.ID] = val
				mu.Unlock()
			}()
		}
		wg.Wait()
		cancel()
		if firstErr != nil {
			return nil, firstErr
		}
	}
	return results[cg.Spec.Output], nil
}

func evalGraphNode(ctx context.Context, n compiledNode, input, nodeOutputs map[string]any, subEval SubDecisionEvaluator) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env := make(map[string]any, len(input)+1)
	for k, v := range input {
		env[k] = v
	}
	if len(n.spec.DependsOn) > 0 {
		deps := make(map[string]any, len(n.spec.DependsOn))
		for _, d := range n.spec.DependsOn {
			deps[d] = nodeOutputs[d]
		}
		env["nodes"] = deps
	}
	switch n.spec.Kind {
	case NodeExpression:
		return n.prog.Eval(ctx, env)
	case NodeDecisionTable:
		val, matched, err := n.table.Eval(ctx, env)
		if err != nil {
			return nil, err
		}
		if !matched {
			return nil, fmt.Errorf("%w: decision table matched no rule", ErrEval)
		}
		return val, nil
	case NodeSubDecision:
		if subEval == nil {
			return nil, fmt.Errorf("%w: sub-decision evaluator not configured for %q", ErrEval, n.spec.SubDecision)
		}
		rawIn, err := json.Marshal(input)
		if err != nil {
			return nil, err
		}
		res := subEval.EvaluateDynamic(ctx, n.spec.SubDecision, rawIn)
		if !res.Determined {
			if res.Undetermined != nil {
				return nil, res.Undetermined
			}
			return nil, fmt.Errorf("%w: sub-decision %q undetermined", ErrEval, n.spec.SubDecision)
		}
		var out any
		if err := json.Unmarshal(res.ValueJSON, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: unknown node kind %q", ErrEval, n.spec.Kind)
	}
}
