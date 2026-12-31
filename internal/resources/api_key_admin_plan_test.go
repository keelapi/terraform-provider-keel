package resources_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const plannedKeyID = "a9c8b5b1-b657-4688-9bf3-94db0f3e55d8"

// apiKeyPlanner calls the provider's PlanResourceChange as Terraform does, so
// defaults, attribute plan modifiers and ModifyPlan all run.
type apiKeyPlanner struct {
	t      *testing.T
	server tfprotov6.ProviderServer
	typ    tftypes.Object
	// computed holds the attributes a null configuration leaves to the provider.
	computed map[string]bool
}

func newAPIKeyPlanner(t *testing.T) *apiKeyPlanner {
	t.Helper()
	server, err := testAccProtoV6ProviderFactories["keel"]()
	if err != nil {
		t.Fatal(err)
	}
	schemas, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	s := schemas.ResourceSchemas["keel_api_key"]
	p := &apiKeyPlanner{t: t, server: server, typ: s.ValueType().(tftypes.Object), computed: map[string]bool{}}
	for _, a := range s.Block.Attributes {
		p.computed[a.Name] = a.Computed
	}
	return p
}

func (p *apiKeyPlanner) object(attrs map[string]any) tftypes.Value {
	vals := map[string]tftypes.Value{}
	for name, typ := range p.typ.AttributeTypes {
		vals[name] = tftypes.NewValue(typ, attrs[name])
	}
	return tftypes.NewValue(p.typ, vals)
}

func (p *apiKeyPlanner) dynamic(v tftypes.Value) *tfprotov6.DynamicValue {
	p.t.Helper()
	d, err := tfprotov6.NewDynamicValue(p.typ, v)
	if err != nil {
		p.t.Fatal(err)
	}
	return &d
}

type apiKeyPlan struct {
	resp    *tfprotov6.PlanResourceChangeResponse
	planned map[string]tftypes.Value
	noop    bool
}

// plan plans config against state; a nil state is a create.
func (p *apiKeyPlanner) plan(config, state map[string]any) apiKeyPlan {
	p.t.Helper()
	prior := tftypes.NewValue(p.typ, nil)
	proposed := map[string]any{}
	for name, v := range config {
		proposed[name] = v
	}
	if state != nil {
		prior = p.object(state)
		// Terraform proposes the prior value for a computed attribute that the
		// configuration leaves out.
		for name, v := range state {
			if proposed[name] == nil && p.computed[name] {
				proposed[name] = v
			}
		}
	}
	resp, err := p.server.PlanResourceChange(context.Background(), &tfprotov6.PlanResourceChangeRequest{
		TypeName:         "keel_api_key",
		PriorState:       p.dynamic(prior),
		ProposedNewState: p.dynamic(p.object(proposed)),
		Config:           p.dynamic(p.object(config)),
	})
	if err != nil {
		p.t.Fatal(err)
	}
	out := apiKeyPlan{resp: resp}
	if resp.PlannedState != nil {
		v, err := resp.PlannedState.Unmarshal(p.typ)
		if err != nil {
			p.t.Fatal(err)
		}
		out.noop = v.Equal(prior)
		if err := v.As(&out.planned); err != nil {
			p.t.Fatal(err)
		}
	}
	return out
}

// check fails unless the plan has exactly one diagnostic of the severity, or
// none when severity is invalid, containing every wanted text.
func (p apiKeyPlan) check(t *testing.T, severity tfprotov6.DiagnosticSeverity, wants ...string) {
	t.Helper()
	var text strings.Builder
	for _, d := range p.resp.Diagnostics {
		fmt.Fprintf(&text, "%s: %s: %s\n", d.Severity, d.Summary, d.Detail)
	}
	if severity == tfprotov6.DiagnosticSeverityInvalid {
		if len(p.resp.Diagnostics) != 0 {
			t.Fatalf("want no diagnostics, got:\n%s", text.String())
		}
		return
	}
	if len(p.resp.Diagnostics) != 1 || p.resp.Diagnostics[0].Severity != severity {
		t.Fatalf("want one %s, got:\n%s", severity, text.String())
	}
	for _, want := range wants {
		if !strings.Contains(text.String(), want) {
			t.Errorf("diagnostic is missing %q:\n%s", want, text.String())
		}
	}
}

func existingKey(scope string) map[string]any {
	return map[string]any{
		"id": plannedKeyID, "project_id": fakeProjectID, "name": "deployer", "scope": scope,
		"prefix": "keel_sk_IG", "raw_key": "keel_sk_IG_secret",
		"created_at": "2026-09-23T03:45:55Z", "status": "active",
	}
}

func TestAPIKeyPlanCreate(t *testing.T) {
	p := newAPIKeyPlanner(t)

	t.Run("scope omitted", func(t *testing.T) {
		p.plan(map[string]any{"name": "deployer"}, nil).check(t, tfprotov6.DiagnosticSeverityError,
			"Terraform cannot make an admin API key", "has no scope", `scope = "client"`, "Keel dashboard")
	})
	t.Run("admin", func(t *testing.T) {
		p.plan(map[string]any{"name": "deployer", "scope": "admin"}, nil).check(t, tfprotov6.DiagnosticSeverityError,
			"Terraform cannot make an admin API key", `has scope = "admin"`, `scope = "client"`, "Keel dashboard")
	})
	for _, scope := range []string{"client", "approval"} {
		t.Run(scope, func(t *testing.T) {
			plan := p.plan(map[string]any{"name": "app", "scope": scope}, nil)
			plan.check(t, tfprotov6.DiagnosticSeverityInvalid)
			if !plan.planned["scope"].Equal(tftypes.NewValue(tftypes.String, scope)) {
				t.Fatalf("planned scope = %s, want %q", plan.planned["scope"], scope)
			}
		})
	}
	t.Run("scope not known yet", func(t *testing.T) {
		p.plan(map[string]any{"scope": tftypes.UnknownValue}, nil).check(t, tfprotov6.DiagnosticSeverityInvalid)
	})
}

// TestAPIKeyPlanExistingKeyIsKept: neither the missing default nor the refusal
// of new admin keys may touch a key that is already in state.
func TestAPIKeyPlanExistingKeyIsKept(t *testing.T) {
	p := newAPIKeyPlanner(t)
	for _, tc := range []struct {
		name, scope string
		config      map[string]any
	}{
		{"admin key, scope omitted", "admin", map[string]any{"name": "deployer"}},
		{"admin key, scope admin", "admin", map[string]any{"name": "deployer", "scope": "admin"}},
		{"client key, scope omitted", "client", map[string]any{"name": "deployer"}},
		{"client key, scope client", "client", map[string]any{"name": "deployer", "scope": "client"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := p.plan(tc.config, existingKey(tc.scope))
			plan.check(t, tfprotov6.DiagnosticSeverityInvalid)
			if !plan.noop || len(plan.resp.RequiresReplace) != 0 {
				t.Fatalf("want no change, got %v replacing %v", plan.planned, plan.resp.RequiresReplace)
			}
		})
	}
}

func TestAPIKeyPlanReplacement(t *testing.T) {
	p := newAPIKeyPlanner(t)
	const (
		none = tfprotov6.DiagnosticSeverityInvalid
		warn = tfprotov6.DiagnosticSeverityWarning
		fail = tfprotov6.DiagnosticSeverityError
	)
	for _, tc := range []struct {
		name, scope string
		config      map[string]any
		severity    tfprotov6.DiagnosticSeverity
		wants       []string
	}{
		{"admin renamed, scope omitted", "admin", map[string]any{"name": "new"}, fail,
			[]string{"would revoke it and then fail", plannedKeyID, "was not changed", "undo the change", "Keel dashboard"}},
		{"admin renamed, scope admin", "admin", map[string]any{"name": "new", "scope": "admin"}, fail,
			[]string{"would revoke it and then fail", plannedKeyID}},
		{"client to admin", "client", map[string]any{"name": "deployer", "scope": "admin"}, fail,
			[]string{"would revoke it and then fail", plannedKeyID, `scope = "client"`}},
		{"client renamed, scope omitted", "client", map[string]any{"name": "new"}, fail,
			[]string{"would revoke it and then fail", plannedKeyID, `scope = "client"`}},
		{"admin to client", "admin", map[string]any{"name": "deployer", "scope": "client"}, warn,
			[]string{"revokes an admin API key", plannedKeyID, "cannot make the admin key again"}},
		{"admin to approval", "admin", map[string]any{"name": "deployer", "scope": "approval"}, warn,
			[]string{"would revoke it and then fail", plannedKeyID}},
		{"admin to a scope not known yet", "admin", map[string]any{"name": "deployer", "scope": tftypes.UnknownValue}, warn,
			[]string{"may revoke it and then fail", plannedKeyID}},
		{"client to a scope not known yet", "client", map[string]any{"name": "deployer", "scope": tftypes.UnknownValue}, warn,
			[]string{"may revoke it and then fail", plannedKeyID}},
		{"client renamed", "client", map[string]any{"name": "new", "scope": "client"}, none, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := p.plan(tc.config, existingKey(tc.scope))
			plan.check(t, tc.severity, tc.wants...)
			if tc.severity != fail && len(plan.resp.RequiresReplace) == 0 {
				t.Fatal("want a replacement")
			}
		})
	}
}
