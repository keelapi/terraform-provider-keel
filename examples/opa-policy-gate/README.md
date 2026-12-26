# OPA Policy Gate

This example gates a Keel Terraform plan with Open Policy Agent before apply:

```sh
export KEEL_API_KEY="..."    # admin-scope Keel API key
export KEEL_USER_TOKEN="..." # Keel user token of an organization owner or admin
terraform init
./gate.sh
```

The configuration manages a `keel_api_key`, a `keel_organization_member` and
reads `keel_permit`, so it needs both provider credentials: the API key serves
the API key and permit routes, and the user token serves the organization
member routes, which do not accept API keys. User tokens are short-lived (a
Keel dashboard session token expires after 30 minutes), so export a fresh one
before running the gate: `gate.sh` applies the saved plan right after
evaluating it, and the token must still be valid at apply time.

The pipeline is:

```sh
terraform plan -out=plan.tfplan &&
  terraform show -json plan.tfplan > plan.json &&
  opa eval --format pretty -d policy.rego -i plan.json 'data.policy.deny' && # show the reasons
  opa eval --fail -d policy.rego -i plan.json 'ok := data.policy.allow; ok == true' &&
  terraform apply plan.tfplan
```

The second `opa eval` is the gate: it exits non-zero unless the policy allows the plan, also when OPA fails or the file is not a plan, and the `&&` chain then stops before `terraform apply`. If you write your own query, check its exit code with a plan that must be denied: `opa eval --fail` exits 0 for a comparison that is `false`.

`policy.rego` denies every change that makes a user an `owner` (a new `keel_organization_member`, a role update, or a replacement) unless the plan includes an approval annotation in `owner_grant_approvals`, keyed by `org_id/user_id`. An invitation counts as a grant, because whoever accepts it is an owner without another plan; sending an open owner invitation again needs the approval too. It also denies a grant whose role, organization or user is not known until apply. Whoever can set that variable can approve a grant, so take it from a source that needs its own review.

Test the policy with `opa test .`.

Example approval input:

```hcl
member_role = "owner"

owner_grant_approvals = {
  "00000000-0000-0000-0000-000000000000/11111111-1111-1111-1111-111111111111" = {
    approved_by = "security@example.com"
    reason      = "Break-glass production access"
  }
}
```

Use this pattern when Terraform is the change surface but governance rules need to be enforced independently before infrastructure changes are applied.
