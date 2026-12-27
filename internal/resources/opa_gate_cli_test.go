package resources_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// opaGate is a copy of examples/opa-policy-gate that runs its real gate.sh
// with the real terraform and opa CLIs, this repository's provider and a fake
// Keel API.
type opaGate struct {
	fake *fakeKeel
	dir  string
	env  []string
}

func newOPAGate(t *testing.T) *opaGate {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the provider and runs the terraform CLI")
	}
	requireTerraformCLI(t)
	if _, err := exec.LookPath("opa"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("opa is not on PATH")
		}
		t.Skip("opa CLI not found on PATH")
	}

	dir, bin := t.TempDir(), t.TempDir()
	for _, name := range []string{"gate.sh", "main.tf", "policy.rego"} {
		data, err := os.ReadFile(filepath.Join("../../examples/opa-policy-gate", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	build := exec.Command("go", "build", "-o", filepath.Join(bin, "terraform-provider-keel"), "../..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build provider: %v\n%s", err, out)
	}
	if err := os.Symlink(os.Getenv("TF_ACC_TERRAFORM_PATH"), filepath.Join(bin, "terraform")); err != nil {
		t.Fatal(err)
	}
	cliConfig := filepath.Join(bin, "terraform.rc")
	overrides := fmt.Sprintf("provider_installation {\n  dev_overrides {\n    \"keelapi/keel\" = %q\n  }\n  direct {}\n}\n", bin)
	if err := os.WriteFile(cliConfig, []byte(overrides), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := newFakeKeel(t)
	return &opaGate{fake: fake, dir: dir, env: append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TF_CLI_CONFIG_FILE="+cliConfig,
		"TF_INPUT=0",
		"KEEL_BASE_URL="+fake.URL(),
		"KEEL_API_KEY="+fakeAdminKey,
		"KEEL_USER_TOKEN="+fakeUserToken,
		"TF_VAR_org_id="+fakeOrgID,
		"TF_VAR_user_id="+fakeMemberUserID,
	)}
}

func (g *opaGate) run(role, approvals string) (string, error) {
	cmd := exec.Command("sh", "./gate.sh")
	cmd.Dir = g.dir
	cmd.Env = append(append([]string{}, g.env...), "TF_VAR_member_role="+role, "TF_VAR_owner_grant_approvals="+approvals)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// role returns the member's role in the fake Keel API, or "" if absent.
func (g *opaGate) role() string {
	g.fake.mu.Lock()
	defer g.fake.mu.Unlock()
	for _, m := range g.fake.members {
		if m["user_id"] == fakeMemberUserID {
			return m["role"].(string)
		}
	}
	return ""
}

func (g *opaGate) requireBlocked(t *testing.T, wantRole string) {
	t.Helper()
	out, err := g.run("owner", "{}")
	if err == nil {
		t.Fatalf("gate.sh exited 0 for a denied plan:\n%s", out)
	}
	if !strings.Contains(out, "owner role grant for org/user "+fakeOrgID+"/"+fakeMemberUserID) {
		t.Fatalf("gate.sh failed for another reason than the policy: %v\n%s", err, out)
	}
	if got := g.role(); got != wantRole {
		t.Fatalf("denied plan was applied: role = %q, want %q", got, wantRole)
	}
}

func (g *opaGate) requireApplied(t *testing.T, role, approvals string) {
	t.Helper()
	if out, err := g.run(role, approvals); err != nil {
		t.Fatalf("gate.sh blocked an allowed plan: %v\n%s", err, out)
	}
	if got := g.role(); got != role {
		t.Fatalf("role = %q, want %q", got, role)
	}
}

// TestOPAGateExample: a denied plan makes gate.sh exit non-zero and never
// reaches apply, for a new owner and for a member promoted to owner. Clean and
// approved plans are applied.
func TestOPAGateExample(t *testing.T) {
	g := newOPAGate(t)

	g.requireBlocked(t, "")
	g.requireApplied(t, "member", "{}")
	g.requireBlocked(t, "member")
	g.requireApplied(t, "owner", fmt.Sprintf(`{%q={approved_by="security@example.com"}}`, fakeOrgID+"/"+fakeMemberUserID))
}
