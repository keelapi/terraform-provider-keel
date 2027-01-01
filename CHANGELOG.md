# Changelog

## 2.0.0 (2027-01-01)

### Changed

- **Terraform can no longer make admin keys.** The Keel API is changing so that
  only a signed-in person can make an admin key, in the dashboard. A new
  `keel_api_key` with `scope = "admin"`, or without a `scope`, now stops at plan
  time and says what to do. Set `scope = "client"` for a key your application
  uses.
- **`keel_api_key.scope` has no default.** It was `admin`. For a key that already
  exists, leaving `scope` out keeps the scope the key has. This also means that
  removing `scope = "client"` from an existing key no longer replaces it with an
  admin key.
- **Existing admin keys are kept.** The upgrade does not replace or revoke them,
  with `scope = "admin"` or without a `scope`. They can still be refreshed,
  imported and destroyed.
- A change that would replace a key with an admin key stops at plan time, before
  the current key is revoked. The plan warns when it replaces an admin key with
  another kind of key, because Terraform cannot make the admin key again.

### Upgrading

- Set `scope = "client"` on keys that do not exist yet. Change nothing for admin
  keys that Terraform already manages. State files need no change.
- Upgrade before you change an admin key. Version 1.3.1 and older do not check
  this: they revoke the key first, and then Keel refuses to make the new one.
- See [Upgrading](docs/resources/api_key.md#upgrading-from-131-or-older) for the
  steps.

## 1.3.1 (2026-12-27)

### Fixed

- Destroying a `keel_organization_member` warns when another open invitation
  for the person could remain. Keel lists only the 100 newest open invitations;
  before, destroy ended without saying that an older one could be missing from
  the list.
- The OPA policy gate example no longer allows input that has a
  `format_version` but is not a plan, such as a state file. Plans without
  changes still pass. If you copied `policy.rego`, take it again.

### Changed

- The examples ask for provider `~> 1.3`, the first version that supports
  invitations. State files need no change.

## 1.3.0 (2026-12-26)

### Changed

- **`keel_organization_member` supports invitations.** The Keel API is changing
  so that a person joins an organization only by accepting an invitation. The
  resource stores an open invitation as `status = "invited"` with
  `invitation_id` and `invitation_expires_at`, and `id` and `created_at` stay
  null until the person is a member (`status = "active"`). Repeated applies do
  not send another invitation, a role change replaces the open invitation, and
  destroy withdraws it. An invitation that was declined, withdrawn or has
  expired is planned as a new one, with a warning. Existing state files and Keel
  APIs that add members directly keep working. **Upgrade before the Keel API
  starts sending invitations:** 1.2.0 and older store an invitation as a member,
  plan it again on every run, and leave it open on destroy.

### Security

- The OPA policy gate example (`examples/opa-policy-gate`) now stops before
  `terraform apply` when the policy denies the plan. It previously printed the
  denials and applied the plan anyway. Its policy also covers members promoted
  to `owner` by a role update or a replacement, and denies a role or IDs that
  are not known at plan time, and input that is not a plan. If you copied
  `gate.sh` or `policy.rego`, take both files again. The policy treats an
  invitation as owner as an owner grant, including one that is sent again.

### Changed

- Built with Go 1.26.12 and current `golang.org/x/*` and gRPC modules. Go 1.26
  binaries need macOS 12 or later.
- The release workflow signs only tags on `main`, in the `release` environment.

## 1.2.0 (2026-11-20)

Adds reason-code constants for codes the Keel API returns as of
2026-11-20. No resource, data source or schema changes.

### Added

- Reason-code constants `ReasonBudgetMinuteCapExceeded`
  (`budget.minute_cap_exceeded`) and `ReasonBudgetHourlyCapExceeded`
  (`budget.hourly_cap_exceeded`), for the Keel API's minute and hourly spend
  caps (`deny_if_cost_exceeds` windows `minute` and `hourly`).
- Reason-code constants `ReasonPolicyProjectPolicyMissing`
  (`policy.project_policy_missing`: no project policy can evaluate the request,
  an onboarding precondition rather than a rule denial) and
  `ReasonPolicyRuleAllowed` (`policy.rule_allowed`: an allow rule matched and
  granted the request). The API already returns both.

## 1.1.0 (2026-09-23)

This release makes the provider work end to end against the current Keel API.
Several configurations that could never succeed are now rejected at plan time
with an explanation; see **Changed** before upgrading.

### Added

- **`user_token` provider argument** (`KEEL_USER_TOKEN`), used only by
  `keel_organization_member`. Keel's organization member routes accept a
  signed-in user's credential, not an API key. User tokens are short-lived (a
  Keel dashboard session token expires after 30 minutes).
- **`keel_api_key.agent_principal_id`**: bind a key to an agent principal
  (`POST /v1/api-keys`), and read the binding back.
- **`keel_permit` `permits[*].outcome_kind`**: `decision`, `precondition` or
  `unclassified`.
- **Plan-time validation** for `keel_api_key.scope` (`admin`, `client`,
  `approval`), `keel_api_key.expires_at` (RFC 3339 with a UTC offset),
  `keel_organization_member.role` (`owner`, `admin`, `member`, `viewer`),
  `keel_permit.decision` and `keel_permit.limit` (1-200).
- **Reason-code constants** for all 27 codes in Keel's permit-decision lexicon,
  plus `policy.explicit_authorization_required`.

### Changed

- **`keel_api_key.project_id` is read-only.** Keys are always created, read,
  imported and revoked through `/v1/api-keys`, in the project of the
  provider's API key. Remove `project_id` from configurations that set it
  (that mode needed a user credential and failed with an API key).
- **`keel_organization_member` requires `user_token`.** Without it the
  provider fails at plan time instead of sending the API key, which Keel
  always rejected with 401.
- **The provider needs `api_key` or `user_token`** (previously `api_key` was
  required). Each resource reports the credential it is missing.
- **`keel_organization_member.role` must be lowercase.** Keel stores roles
  lowercase; `"Member"` used to apply and then fail with "Provider produced
  inconsistent result".
- **`keel_permit.decision` takes `allow`, `deny`, `review` or `throttle`.**
- **Errors report Keel's error code and message** (and the field, for
  validation errors) instead of the raw response body.
- **HTTP 429**: the retry wait comes from `Retry-After` or the error body's
  `retry_after_seconds`. Authentication-failure 429s and waits over 60 seconds
  are returned without a retry.

### Fixed

- `keel_api_key`: every plan, refresh, import and destroy after the first
  apply failed with 401 "Missing or invalid user token.", so Terraform could
  not revoke the keys it created.
- `keel_api_key` with `scope = "approval"`: a pending dual-control response
  (HTTP 202) was stored as a key with no ID, including the secret of a key that
  did not exist yet. The apply now fails with the pending change's ID and
  expiry and stores nothing. The 403 Keel returns when the project does not
  enforce dual control now shows Keel's message.
- `keel_api_key.expires_at`: a timestamp Keel returns re-serialized (for example
  `Z` for `+00:00`) no longer causes "Provider produced inconsistent result",
  or a replacement after import.
- `keel_permit`: `reason_code`, `message` and `reason_detail` were always null.
  They now come from the permit's decision details (`reason_code` falls back to
  `reason`).
- `keel_permit` with `decision = "challenge"` failed with HTTP 400.
- Release binaries reported provider version `dev`; `make install` installed
  the build as version 0.1.0.
- `examples/opa-policy-gate` pinned `~> 0.1`, which no release matches.

### Deprecated

- `keel_permit.decision = "challenge"`: use `"review"`. The provider sends
  `review` and warns.
- `keel_permit` `permits[*].outcome_detail`: the permit list has no outcome
  detail, so it is always null. It will be removed in the next major version.

## 1.0.2 (2026-05-23)

Documentation release; the provider code is identical to 1.0.1.

### Added

- Terraform Registry documentation under `docs/`, generated by `tfplugindocs`
  from `templates/` and `examples/` (`make generate-docs`, with `make docs` as
  an alias).

### Changed

- `docs/blockers.md` is marked as an internal tracker, outside the published
  provider reference.

## 1.0.1 (2026-05-23)

First Terraform Registry release (`keelapi/keel`). Changes since the `v0.1.0`
source tag, which was never published:

### Added

- **`keel_organization_member` resource** backed by
  `/v1/organizations/{org_id}/members`, including create, read, update,
  delete, import support, acceptance tests, and example configuration.
- **API key import support**, a computed `created_by`, and an optional
  `project_id` on `keel_api_key`.
- **OPA policy gate example** under `examples/opa-policy-gate`, showing
  `terraform plan` JSON export, Rego evaluation, and gated apply.
- **Blocker documentation** for deferred resources under `docs/blockers.md`.
- **HTTP 429 throttle handling with auto-retry** (default 1 retry, hard cap
  3), with `ThrottledError` and `APIError` error types.
- **`keel_permit` attributes** `reason_code`, `reason_detail`,
  `outcome_detail` and `message`.
- **Reason-code constants** for 11 dot-namespaced codes.
- **Terraform Registry publication**: GoReleaser configuration, signed
  checksums, registry manifest, and a tag-driven release workflow.

### Changed

- **`keel_api_key` scope default is `admin`**, matching `/v1/api-keys`. It was
  `client`.

### Removed

- The `keel_project`, `keel_policy_rule`, `keel_budget_envelope`,
  `keel_routing_config` and `keel_provider_key` resources and the
  `keel_project` and `keel_usage_summary` data sources, which were not backed
  by routes that accept an API key.

### Known issues (fixed in the next release)

- `keel_api_key` could be created but not refreshed, imported or destroyed
  (401), and `project_id` mode never worked with an API key.
- `keel_organization_member` never worked with an API key (401).
- `scope = "approval"` stored a pending approval as a key.
- `keel_permit` `reason_code`, `reason_detail`, `outcome_detail` and `message`
  were always null.
- Release binaries report version `dev`.
