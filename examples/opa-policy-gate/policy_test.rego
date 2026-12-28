package policy_test

import data.policy
import rego.v1

# Run with: opa test .

member(role) := {"org_id": "o1", "user_id": "u1", "role": role}

no_changes := {"format_version": "1.2", "planned_values": {"root_module": {}}, "configuration": {"root_module": {}}}

plan(change) := object.union(no_changes, {"resource_changes": [{"type": "keel_organization_member", "change": change}]})

approved_by(plan_input, approver) := object.union(
	plan_input,
	{"variables": {"owner_grant_approvals": {"value": {"o1/u1": {"approved_by": approver}}}}},
)

create_owner := plan({"actions": ["create"], "before": null, "after": member("owner"), "after_unknown": {"id": true}})

promote := plan({"actions": ["update"], "before": member("member"), "after": member("owner"), "after_unknown": {}})

test_create_owner_denied if count(policy.deny) == 1 with input as create_owner

test_update_to_owner_denied if count(policy.deny) == 1 with input as promote

test_replacement_with_owner_denied if {
	count(policy.deny) == 1 with input as plan({
		"actions": ["delete", "create"],
		"before": object.union(member("owner"), {"user_id": "u0"}),
		"after": member("owner"),
		"after_unknown": {"id": true},
	})
}

test_approved_grants_allowed if {
	count(policy.deny) == 0 with input as approved_by(create_owner, "security@example.com")
	count(policy.deny) == 0 with input as approved_by(promote, "security@example.com")
}

test_empty_approver_denied if {
	every approver in ["", " ", null] {
		count(policy.deny) == 1 with input as approved_by(promote, approver)
	}
}

test_approval_for_another_user_denied if {
	count(policy.deny) == 1 with input as object.union(
		promote,
		{"variables": {"owner_grant_approvals": {"value": {"o1/u2": {"approved_by": "security@example.com"}}}}},
	)
}

test_unknown_user_denied if {
	count(policy.deny) == 1 with input as plan({
		"actions": ["create"],
		"before": null,
		"after": {"org_id": "o1", "role": "owner"},
		"after_unknown": {"id": true, "user_id": true},
	})
}

test_unknown_role_denied if {
	count(policy.deny) == 1 with input as plan({
		"actions": ["update"],
		"before": member("member"),
		"after": {"org_id": "o1", "user_id": "u1"},
		"after_unknown": {"role": true},
	})
}

test_other_changes_allowed if {
	every change in [
		{"actions": ["create"], "before": null, "after": member("member"), "after_unknown": {"id": true}},
		{"actions": ["update"], "before": member("owner"), "after": member("member"), "after_unknown": {}},
		{"actions": ["no-op"], "before": member("owner"), "after": member("owner"), "after_unknown": {}},
		{"actions": ["delete"], "before": member("owner"), "after": null, "after_unknown": {}},
	] {
		count(policy.deny) == 0 with input as plan(change)
	}
}

# gate.sh applies only when `allow` is true.
test_allow_needs_a_plan_without_denials if {
	policy.allow with input as approved_by(promote, "security@example.com")
	not policy.allow with input as promote
	policy.allow with input as no_changes
	not policy.allow with input as {}
	not policy.allow with input as {"format_version": "1.2"}
	not policy.allow with input as object.remove(no_changes, ["planned_values"])
	not policy.allow with input as object.remove(no_changes, ["configuration"])

	# A state file.
	not policy.allow with input as {"format_version": "1.0", "values": {"root_module": {}}}
}
