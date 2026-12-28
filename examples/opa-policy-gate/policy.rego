package policy

import rego.v1

# gate.sh applies the plan only when this is true, so input that is not a
# Terraform plan does not pass. `terraform show -json` writes these two objects
# for every plan, also one without changes, and for no state file. It leaves
# resource_changes out when there are none, so that cannot be required.
allow if {
	is_string(input.format_version)
	is_object(input.planned_values)
	is_object(input.configuration)
	count(deny) == 0
}

# A create, an update and a replacement can all make a user an owner, or invite
# one: whoever accepts the invitation is an owner without another plan.
deny contains msg if {
	some change in member_changes
	change.change.after.role == "owner"
	not already_owner(change.change)
	not approved_owner_grant(change.change.after)

	msg := sprintf("%s: owner role grant for org/user %s/%s requires owner_grant_approvals[\"org_id/user_id\"].approved_by", [
		object.get(change, "address", "keel_organization_member"),
		object.get(change.change.after, "org_id", "(known after apply)"),
		object.get(change.change.after, "user_id", "(known after apply)"),
	])
}

# Terraform leaves a value it does not know yet out of `after`.
deny contains msg if {
	some change in member_changes
	not is_string(object.get(change.change.after, "role", null))

	msg := sprintf("%s: the role is not known at plan time, so it cannot be checked", [object.get(change, "address", "keel_organization_member")])
}

member_changes contains change if {
	some change in input.resource_changes
	change.type == "keel_organization_member"
	some action in change.change.actions
	action in {"create", "update"}
}

# The same user is an owner of the same organization before this change. An
# open invitation is not a membership yet. Provider versions that only knew
# members had no status.
already_owner(change) if {
	change.before.role == "owner"
	object.get(change.before, "status", "active") == "active"
	change.before.org_id == change.after.org_id
	change.before.user_id == change.after.user_id
}

approved_owner_grant(after) if {
	key := sprintf("%s/%s", [after.org_id, after.user_id])
	approval := input.variables.owner_grant_approvals.value[key]
	is_string(approval.approved_by)
	trim_space(approval.approved_by) != ""
}
