# Publishing

This is the maintainer-side checklist for publishing the `keelapi/keel`
Terraform provider to the public Terraform Registry. Do not generate, export,
commit, or upload signing key material from automation or from another person's
machine.

## Current state

- The provider is listed on the Terraform Registry as `keelapi/keel`, with
  versions 1.0.1 and 1.0.2 (protocol 6.0, 12 platforms each).
- The public GitHub repository is `keelapi/terraform-provider-keel`, and the
  Registry's release webhook is in place: a new GitHub release is picked up
  automatically.
- The signing key, GitHub Actions secrets and Registry public key from steps
  1-5 below are configured. Those steps are needed again only to rotate the
  signing key or recreate the listing.

To publish a new version, follow [Cutting a release](#cutting-a-release).

## Current automation audit

The release automation is configured for Terraform Registry releases after the
one-time GPG and Registry setup is complete.

- `.github/workflows/release.yml` runs on pushed `v*` tags. Its first job has
  no signing key and stops the release unless the tagged commit is on `main`
  (`scripts/check-tag-on-main.sh`).
- The release job runs in the GitHub environment named `release`, which holds
  the signing key secrets. See
  [Release environment and tag rule](#2-release-environment-secrets-and-tag-rule).
- The release job imports `secrets.GPG_PRIVATE_KEY` with
  `secrets.PASSPHRASE`, then passes the imported key fingerprint to GoReleaser
  as the `GPG_FINGERPRINT` environment variable.
- `.goreleaser.yml` builds zip archives for the supported Terraform provider
  platforms, includes `terraform-registry-manifest.json`, writes
  `terraform-provider-keel_<VERSION>_SHA256SUMS`, and creates a detached
  GPG signature at `terraform-provider-keel_<VERSION>_SHA256SUMS.sig`.
- The checksum signature uses `gpg2 --batch --local-user
  {{ .Env.GPG_FINGERPRINT }} --output ${signature} --detach-sign ${artifact}`.

The workflow consumes these secrets of the `release` environment:

| Name | Required | Purpose |
| ---- | -------- | ------- |
| `GPG_PRIVATE_KEY` | Yes | ASCII-armored private key export for the Terraform Registry release signing key. |
| `PASSPHRASE` | Only if the key has a passphrase | Passphrase for the private key. This workflow uses the HashiCorp/GoReleaser convention `PASSPHRASE`, not `GPG_PASSPHRASE`. |

`GPG_FINGERPRINT` is an environment variable used by GoReleaser, but it is not a
GitHub secret in this workflow. The workflow derives it from the imported key
via `steps.import_gpg.outputs.fingerprint`. Record the fingerprint locally so
the uploaded public key and first release logs can be checked against it.

## 1. Generate the GPG keypair

The maintainer should perform this step locally on a trusted machine.

```sh
gpg --full-generate-key
```

Use these choices unless Keel has a stricter internal key policy:

- Key type: `RSA and RSA`
- Key size: `4096`
- User ID: a Keel release-signing identity, such as
  `Keel Terraform Registry Signing <security@keelapi.com>`
- Passphrase: use a strong passphrase and store it in the team password manager

The public Terraform Registry accepts RSA and DSA signing keys, but not the
default ECC key type, so RSA 4096 is the safest first-publication choice.

Find the fingerprint:

```sh
gpg --list-secret-keys --keyid-format=long --fingerprint
```

Set a shell variable for the full fingerprint, with spaces removed:

```sh
export KEY_FINGERPRINT="PASTE_FULL_FINGERPRINT_WITHOUT_SPACES"
```

Export the public key for Terraform Registry upload:

```sh
gpg --armor --export "$KEY_FINGERPRINT" > terraform-provider-keel-public.asc
```

Export the private key outside the repository with owner-only permissions:

```sh
umask 077
KEY_EXPORT_DIR="$(mktemp -d)"
PRIVATE_KEY_FILE="$KEY_EXPORT_DIR/terraform-provider-keel-private.asc"
gpg --armor --export-secret-keys "$KEY_FINGERPRINT" > "$PRIVATE_KEY_FILE"
```

Treat `$PRIVATE_KEY_FILE` as sensitive. Do not copy it into the repository, add
it to shell history, send it in chat, or print it to a terminal transcript. The
repository ignores the historical filename and CI rejects tracked private-key
armor, but those controls do not replace key custody. Remove the temporary
export after the GitHub secret is confirmed unless Keel's approved key-custody
policy requires retaining an encrypted offline copy.

## 2. Release environment, secrets and tag rule

A repository admin sets these up in `keelapi/terraform-provider-keel` before
merging a change to the release workflow or pushing a tag. GitHub creates a
missing environment without any protection rules, so create it first.

1. **Settings > Environments > New environment**, named exactly `release`:
   - **Required reviewers**: add at least one release maintainer. Enable
     **Prevent self-review** only if a second maintainer can approve.
   - **Deployment branches and tags**: choose **Selected branches and tags** and
     add one **tag** rule, `v*`. Do not add a branch rule.
   - Turn off **Allow administrators to bypass configured protection rules**.
2. In that environment, under **Environment secrets**, add:
   - `GPG_PRIVATE_KEY`: the complete contents of `$PRIVATE_KEY_FILE`, including
     the `-----BEGIN PGP PRIVATE KEY BLOCK-----` and
     `-----END PGP PRIVATE KEY BLOCK-----` lines.
   - `PASSPHRASE`: the key passphrase, if the key has one.
3. Under **Settings > Secrets and variables > Actions**, make sure neither name
   exists as a repository or organization secret. Every workflow can read those;
   only a job in the `release` environment can read the environment's copy.
4. **Settings > Rules > Rulesets > New tag ruleset**: enforcement **Active**,
   target tags `v*`, with **Restrict creations**, **Restrict updates**,
   **Restrict deletions** and **Block force pushes**. Put only the release
   maintainers in the bypass list.
5. **Settings > Rules > Rulesets > New branch ruleset** for `main`: require a
   pull request and block force pushes, so that a commit on `main` has been
   reviewed.

Do not add key files to the repository. GitHub's automatically provided
`GITHUB_TOKEN` is already used by the workflow and does not need to be added as
a repository secret.

## 3. Upload the public key to the Terraform Registry

Sign in at `https://registry.terraform.io` with the GitHub account that can
administer the `keelapi` namespace.

Open `https://registry.terraform.io/settings/gpg-keys`, choose the `keelapi`
namespace, and upload the complete contents of
`terraform-provider-keel-public.asc`.

Confirm the Registry shows the same fingerprint recorded in Step 1.

## 4. Confirm the Registry namespace and repository name

The public Terraform Registry only detects public GitHub provider repositories
whose names match `terraform-provider-{NAME}`. For the provider address
`keelapi/keel`, the GitHub repository must be public and named
`terraform-provider-keel`; `keelapi/terraform-provider-keel` meets both.

Create or confirm the `keelapi` Registry namespace before submitting the
provider listing.

## 5. Submit the provider listing

Open `https://registry.terraform.io/publish/provider`.

1. Connect the GitHub account if prompted.
2. Select the `keelapi` namespace.
3. Select the `keelapi/terraform-provider-keel` repository.
4. Complete the provider publish flow.

Publishing creates the provider listing and a GitHub release webhook. Future
GitHub releases are detected by the Registry automatically.

## 6. Cutting a release

Before tagging, on the commit to release:

1. Move the `## Unreleased` entries in `CHANGELOG.md` under a
   `## MAJOR.MINOR.PATCH (YYYY-MM-DD)` heading. Use a minor version for schema
   additions or new provider arguments and a major version for removals.
2. Set `VERSION` in `GNUmakefile` to the release version, and update version
   constraints in `README.md` and `examples/` when the release adds features
   they use.
3. Run `make test`, `go vet ./...`, and `make generate-docs`; commit any
   regenerated `docs/` so the Registry documentation matches the schema.

Then cut the SemVer tag:

```sh
git fetch --tags origin
git tag --list 'v1*'
git tag vMAJOR.MINOR.PATCH origin/main
git push origin vMAJOR.MINOR.PATCH
```

The tagged commit must already be on `main`. Check the tag and commit, then
approve the waiting `release` deployment on the workflow run. The workflow then
creates the GitHub Release with:

- zipped provider binaries,
- `terraform-provider-keel_<VERSION>_manifest.json`,
- `terraform-provider-keel_<VERSION>_SHA256SUMS`,
- `terraform-provider-keel_<VERSION>_SHA256SUMS.sig`.

Do not modify or replace an already-published provider version. If a release
asset is wrong after publication, cut a new SemVer patch tag.

## Expected maintainer hand-time

Budget 30 to 60 minutes:

- 10 to 15 minutes to generate, export, and record the GPG keypair.
- 5 to 10 minutes to add GitHub Actions secrets.
- 5 to 10 minutes to upload the public key to the Terraform Registry.
- 10 to 20 minutes to confirm namespace access, submit the provider listing,
  cut the tag, and watch the first release and Registry ingestion.

## References

- HashiCorp provider publishing docs:
  `https://developer.hashicorp.com/terraform/registry/providers/publishing`
- GoReleaser GitHub Actions signing docs:
  `https://goreleaser.com/customization/ci/actions/`
