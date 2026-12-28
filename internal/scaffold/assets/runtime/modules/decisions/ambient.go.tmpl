package decisions

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/pangolin-framework/pangolin/kernel/ambient"
)

type callFrame struct {
	decisionID string
	depth      int
	stack      []string
	deadline   time.Time
}

var callFrameVar = ambient.New[callFrame]()

// CurrentCallID returns the enclosing decision's DecisionID when evaluating a
// nested sub-decision, or "" at the top level.
func CurrentCallID(ctx context.Context) string {
	f, ok := callFrameVar.Current(ctx)
	if !ok {
		return ""
	}
	return f.decisionID
}

// CurrentDeadline returns the bounded deadline inherited from any enclosing
// decision call frame.
func CurrentDeadline(ctx context.Context) (time.Time, bool) {
	f, ok := callFrameVar.Current(ctx)
	if !ok || f.deadline.IsZero() {
		return time.Time{}, false
	}
	return f.deadline, true
}

func pushCallFrame(ctx context.Context, decisionName, decisionID string, maxDepth int, deadline time.Time) (context.Context, string, error) {
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	parent, hasParent := callFrameVar.Current(ctx)
	parentID := ""
	depth := 0
	var stack []string
	effectiveDeadline := deadline
	if hasParent {
		parentID = parent.decisionID
		depth = parent.depth + 1
		if slices.Contains(parent.stack, decisionName) {
			return ctx, parentID, fmt.Errorf("%w: decision %q already active in call stack %v", ErrCycleDetected, decisionName, parent.stack)
		}
		if depth >= maxDepth {
			return ctx, parentID, fmt.Errorf("%w: decision depth %d reached limit %d", ErrMaxDepthExceeded, depth, maxDepth)
		}
		stack = make([]string, len(parent.stack)+1)
		copy(stack, parent.stack)
		stack[len(parent.stack)] = decisionName
		if !parent.deadline.IsZero() && (effectiveDeadline.IsZero() || parent.deadline.Before(effectiveDeadline)) {
			effectiveDeadline = parent.deadline
		}
	} else {
		stack = []string{decisionName}
	}
	nextCtx := callFrameVar.With(ctx, callFrame{
		decisionID: decisionID,
		depth:      depth,
		stack:      stack,
		deadline:   effectiveDeadline,
	})
	return nextCtx, parentID, nil
}
