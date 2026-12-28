// Package examples tests the scripts under examples/.
package examples

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeTerraform prints $PLAN_JSON for `show` and records `apply`.
const fakeTerraform = `#!/bin/sh
case "$1" in
  show) cat "$PLAN_JSON" ;;
  apply) echo "$2" > applied ;;
esac
`

// change is one keel_organization_member entry of resource_changes.
func change(actions, before, after string) string {
	return `{"address":"keel_organization_member.reviewer","type":"keel_organization_member","change":{"actions":` +
		actions + `,"before":` + before + `,"after":` + after + `}}`
}

func member(user, role string) string {
	return `{"org_id":"o1","user_id":"` + user + `","role":"` + role + `"}`
}

// person is a member or an invitation as provider versions with a status
// attribute write it.
func person(user, role, status string) string {
	return `{"org_id":"o1","user_id":"` + user + `","role":"` + role + `","status":` + status + `}`
}

// planBody is what `terraform show -json` writes for every plan.
const planBody = `"format_version":"1.2","planned_values":{"root_module":{}},"configuration":{"root_module":{}}`

func plan(approvals string, changes ...string) string {
	return `{` + planBody + `,"variables":{` + approvals + `},"resource_changes":[` + strings.Join(changes, ",") + `]}`
}

func approvals(value string) string {
	return `"owner_grant_approvals":{"value":` + value + `}`
}

// TestOPAPolicyGate runs the example's gate.sh and policy with the real opa
// and checks whether `terraform apply` is reached.
func TestOPAPolicyGate(t *testing.T) {
	if _, err := exec.LookPath("opa"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("opa is not on PATH")
		}
		t.Skip("opa is not on PATH")
	}

	none := approvals(`{}`)
	approved := approvals(`{"o1/u1":{"approved_by":"security@example.com","reason":null}}`)
	created := change(`["create"]`, `null`, member("u1", "owner"))
	updated := change(`["update"]`, member("u1", "member"), member("u1", "owner"))

	tests := []struct {
		name    string
		plan    string
		applied bool
	}{
		{"owner created", plan(none, created), false},
		{"owner by update", plan(none, updated), false},
		{"owner by update, before without ids", plan(none, change(`["update"]`, `{"role":"member"}`, member("u1", "owner"))), false},
		{"owner by replacement", plan(none, change(`["delete","create"]`, member("u0", "owner"), member("u1", "owner"))), false},
		{"owner by create-first replacement", plan(none, change(`["create","delete"]`, member("u1", "member"), member("u1", "owner"))), false},
		{"one of two not approved", plan(approved, created, change(`["create"]`, `null`, member("u2", "owner"))), false},
		{"approval for another user", plan(approvals(`{"o1/u2":{"approved_by":"security@example.com"}}`), created), false},
		{"approval without a name", plan(approvals(`{"o1/u1":{"approved_by":" "}}`), created), false},
		{"approval with a null name", plan(approvals(`{"o1/u1":{"approved_by":null}}`), created), false},
		{"no approvals variable", plan(``, created), false},
		{"user not known yet", plan(approved, change(`["create"]`, `null`, `{"org_id":"o1","role":"owner"}`)), false},
		{"role not known yet", plan(none, change(`["update"]`, member("u1", "member"), `{"org_id":"o1","user_id":"u1"}`)), false},
		{"owner invited", plan(none, change(`["create"]`, `null`, member("u1", "owner"))), false},
		{"open invitation raised to owner", plan(none, change(`["update"]`, person("u1", "member", `"invited"`), member("u1", "owner"))), false},
		{"open owner invitation sent again", plan(none, change(`["delete","create"]`, person("u1", "owner", `"invited"`), member("u1", "owner"))), false},
		{"owner with an unknown status replaced", plan(none, change(`["delete","create"]`, person("u1", "owner", `null`), member("u1", "owner"))), false},
		{"not a plan", `{}`, false},
		{"not JSON", `oops`, false},
		{"only a version", `{"format_version":"1.2"}`, false},
		{"a state file", `{"format_version":"1.0","values":{"root_module":{}}}`, false},

		{"owner created, approved", plan(approved, created), true},
		{"owner by update, approved", plan(approved, updated), true},
		{"member created", plan(none, change(`["create"]`, `null`, member("u1", "member"))), true},
		{"owner to member", plan(none, change(`["update"]`, member("u1", "owner"), member("u1", "member"))), true},
		{"owner kept", plan(none, change(`["no-op"]`, member("u1", "owner"), member("u1", "owner"))), true},
		{"owner replaced by the same owner", plan(none, change(`["delete","create"]`, member("u1", "owner"), member("u1", "owner"))), true},
		{"active owner replaced by the same owner", plan(none, change(`["delete","create"]`, person("u1", "owner", `"active"`), member("u1", "owner"))), true},
		{"open owner invitation sent again, approved", plan(approved, change(`["delete","create"]`, person("u1", "owner", `"invited"`), member("u1", "owner"))), true},
		{"open owner invitation kept", plan(none, change(`["no-op"]`, person("u1", "owner", `"invited"`), person("u1", "owner", `"invited"`))), true},
		{"open owner invitation lowered", plan(none, change(`["update"]`, person("u1", "owner", `"invited"`), member("u1", "member"))), true},
		{"owner removed", plan(none, change(`["delete"]`, member("u1", "owner"), `null`)), true},
		{"other resource", plan(none, `{"type":"keel_api_key","change":{"actions":["create"],"before":null,"after":{"name":"k"}}}`), true},
		{"no changes", `{` + planBody + `}`, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for _, name := range []string{"gate.sh", "policy.rego"} {
				data, err := os.ReadFile(filepath.Join("..", "..", "examples", "opa-policy-gate", name))
				if err != nil {
					t.Fatal(err)
				}
				write(t, filepath.Join(dir, name), string(data))
			}
			write(t, filepath.Join(dir, "input.json"), tt.plan)
			write(t, filepath.Join(dir, "bin", "terraform"), fakeTerraform)

			cmd := exec.Command("sh", "gate.sh")
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"PLAN_JSON="+filepath.Join(dir, "input.json"),
				"PATH="+filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()

			_, statErr := os.Stat(filepath.Join(dir, "applied"))
			if applied := statErr == nil; applied != tt.applied {
				t.Errorf("applied = %v, want %v\n%s", applied, tt.applied, out)
			}
			if (err == nil) != tt.applied {
				t.Errorf("gate.sh error = %v, want success %v\n%s", err, tt.applied, out)
			}
		})
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}
