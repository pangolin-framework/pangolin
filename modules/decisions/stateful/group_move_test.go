package stateful_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/pangolin-framework/pangolin/modules/decisions"
	"github.com/pangolin-framework/pangolin/modules/decisions/stateful"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestActiveGroupMove(t *testing.T) {
	c := bindTenant(t, "t-1")
	d, e := decisions.NewService(decisions.Config{})
	must(t, e)
	type input struct {
		Hot bool `json:"hot"`
	}
	sp, e := decisions.Define[input, bool]("node.hot")
	must(t, e)
	sp = sp.WithFallback(func(_ context.Context, i input) (bool, *float64, error) { return i.Hot, nil, nil })
	must(t, decisions.RegisterSpec(d, sp))
	s := stateful.NewMemoryStore()
	eng, e := stateful.NewEngine(stateful.Config{Decisions: d, Store: s})
	must(t, e)
	must(t, eng.RegisterRule(stateful.RuleSpec{ID: "rack", DecisionName: "node.hot", GroupBy: "rack", MinSubjects: 1}))
	for _, key := range []string{"A", "B"} {
		_, e = eng.Ingest(c, stateful.Observation{RuleID: "rack", SubjectKey: "one", GroupKey: key, Input: json.RawMessage(`{"hot":true}`)})
		must(t, e)
	}
	for _, key := range []string{"A", "B"} {
		g, found, e := s.GetGroupState(c, "rack", key)
		must(t, e)
		n, e := s.CountActiveSubjects(c, "rack", key)
		must(t, e)
		want := int64(0)
		wantState := stateful.StateInactive
		if key == "B" {
			want = 1
			wantState = stateful.StateActive
		}
		if !found || n != want || g.State != wantState || n != g.ActiveCount {
			t.Errorf("group %s found=%v state=%v recorded=%d actual=%d", key, found, g.State, g.ActiveCount, n)
		}
	}
}
