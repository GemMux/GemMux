package plugin

import (
	"context"
	"testing"
)

type testPlugin struct {
	BasePlugin
	name     string
	priority int
	mutates  bool
	order    *[]string
}

func (p *testPlugin) Name() string             { return p.name }
func (p *testPlugin) Priority() int            { return p.priority }
func (p *testPlugin) MutatesRequestJSON() bool { return p.mutates }
func (p *testPlugin) OnRequestNormalized(_ context.Context, _ *RequestContext) error {
	*p.order = append(*p.order, p.name)
	return nil
}

func TestRegistryOrderAndFastPathFlag(t *testing.T) {
	reg := NewRegistry()
	if reg.HasJSONMutationHook() {
		t.Fatalf("empty registry should not report JSON mutation hook")
	}

	var order []string
	reg.Register(&testPlugin{name: "late", priority: 200, order: &order})
	reg.Register(&testPlugin{name: "early", priority: 10, mutates: true, order: &order})

	if !reg.HasJSONMutationHook() {
		t.Fatalf("expected HasJSONMutationHook=true after registering mutating plugin")
	}
	if err := reg.RunRequestNormalized(context.Background(), &RequestContext{}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(order) != 2 || order[0] != "early" || order[1] != "late" {
		t.Fatalf("unexpected execution order: %v", order)
	}
}
