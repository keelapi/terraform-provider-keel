#!/usr/bin/env sh
set -eu

terraform plan -out=plan.tfplan
terraform show -json plan.tfplan > plan.json

# Show the reasons, then stop unless the policy allows the plan. --fail stops
# only when a query has no result, and a lone comparison that is false still has
# one (false), so keep the two parts of the second query.
opa eval --format pretty -d policy.rego -i plan.json 'data.policy.deny'
if ! opa eval --fail -d policy.rego -i plan.json 'ok := data.policy.allow; ok == true' >/dev/null; then
  echo "The policy does not allow this plan. Nothing was applied." >&2
  exit 1
fi

terraform apply plan.tfplan
