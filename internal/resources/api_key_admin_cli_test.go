package resources_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// These tests drive the Terraform CLI against a fake Keel API that refuses to
// make admin keys. What matters in each is whether the existing key survives.

var (
	errNewAdminKey     = regexp.MustCompile(`Terraform\s+cannot\s+make\s+an\s+admin\s+API\s+key`)
	errReplaceAdminKey = regexp.MustCompile(`Replacing\s+this\s+API\s+key\s+would\s+revoke\s+it\s+and\s+then\s+fail`)
)

func apiKeyConfig(attrs string) string {
	return "resource \"keel_api_key\" \"test\" {\n" + attrs + "\n}\n"
}

// revoked reports whether a key has been revoked in the fake Keel API.
func (f *fakeKeel) revoked(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, record := range f.apiKeys {
		if record["id"] == id {
			return record["revoked_at"] != nil
		}
	}
	f.t.Fatalf("no key %s", id)
	return false
}

// keyActive fails if the key was revoked before this step.
func (f *fakeKeel) keyActive(id string) func() {
	return func() {
		if f.revoked(id) {
			f.t.Fatalf("key %s was revoked", id)
		}
	}
}

// importStep brings an admin key made outside Terraform into state, which is
// what an earlier provider version left there after a create.
func importStep(config, id string) resource.TestStep {
	return resource.TestStep{
		Config:             config,
		ResourceName:       "keel_api_key.test",
		ImportState:        true,
		ImportStateId:      id,
		ImportStatePersist: true,
	}
}

func TestAPIKeyCreateAdminStopsAtPlan(t *testing.T) {
	requireTerraformCLI(t)
	fake := newFakeKeel(t)
	var steps []resource.TestStep
	for _, attrs := range []string{`name = "k"`, `scope = "admin"`} {
		steps = append(steps, resource.TestStep{
			Config:      fake.providerConfig() + apiKeyConfig(attrs),
			PlanOnly:    true,
			ExpectError: errNewAdminKey,
		})
	}
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
	if fake.refusedAdminKeys != 0 {
		t.Fatal("an admin key was requested from Keel")
	}
}

// TestAPIKeyExistingAdminKeyLifecycle: import, refresh and plan leave an admin
// key alone, a change is refused without revoking it, and destroy revokes it.
func TestAPIKeyExistingAdminKeyLifecycle(t *testing.T) {
	requireTerraformCLI(t)
	for _, scope := range []string{"", "\nscope = \"admin\""} {
		t.Run(fmt.Sprintf("scope %q", scope), func(t *testing.T) {
			fake := newFakeKeel(t)
			keyID := fake.addKey(map[string]any{"name": "deployer"})
			config := fake.providerConfig() + apiKeyConfig(`name = "deployer"`+scope)
			renamed := fake.providerConfig() + apiKeyConfig(`name = "renamed"`+scope)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				CheckDestroy: func(*terraform.State) error {
					if !fake.revoked(keyID) {
						return fmt.Errorf("destroy did not revoke key %s", keyID)
					}
					return nil
				},
				Steps: []resource.TestStep{
					importStep(config, keyID),
					{
						Config: config,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction("keel_api_key.test", plancheck.ResourceActionNoop),
						}},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr("keel_api_key.test", "id", keyID),
							resource.TestCheckResourceAttr("keel_api_key.test", "scope", "admin"),
						),
					},
					{RefreshState: true},
					{PreConfig: fake.keyActive(keyID), Config: renamed, ExpectError: errReplaceAdminKey},
					{PreConfig: fake.keyActive(keyID), Config: config, Destroy: true},
				},
			})
		})
	}
}

// TestAPIKeyAdminKeyRemovedFromConfig: removing the resource revokes the key.
func TestAPIKeyAdminKeyRemovedFromConfig(t *testing.T) {
	requireTerraformCLI(t)
	fake := newFakeKeel(t)
	keyID := fake.addKey(map[string]any{"name": "deployer"})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			importStep(fake.providerConfig()+apiKeyConfig(`name = "deployer"`), keyID),
			{PreConfig: fake.keyActive(keyID), Config: fake.providerConfig() + `data "keel_permit" "none" {}`},
		},
	})
	if !fake.revoked(keyID) {
		t.Fatal("the removed admin key was not revoked")
	}
}

// TestAPIKeyTaintedAdminKeyIsNotRevoked: Terraform plans a tainted key as a
// create without state, so only the create check can stop it.
func TestAPIKeyTaintedAdminKeyIsNotRevoked(t *testing.T) {
	requireTerraformCLI(t)
	fake := newFakeKeel(t)
	keyID := fake.addKey(map[string]any{"name": "deployer"})
	config := fake.providerConfig() + apiKeyConfig(`name = "deployer"`)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			importStep(config, keyID),
			{Config: config, Taint: []string{"keel_api_key.test"}, ExpectError: errNewAdminKey},
			{PreConfig: fake.keyActive(keyID), RefreshState: true, ExpectNonEmptyPlan: true, ExpectError: errNewAdminKey},
		},
	})
}

func TestAPIKeyAdminReplacedByClient(t *testing.T) {
	requireTerraformCLI(t)
	fake := newFakeKeel(t)
	keyID := fake.addKey(map[string]any{"name": "deployer"})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             fake.checkCreatedKeysRevoked,
		Steps: []resource.TestStep{
			importStep(fake.providerConfig()+apiKeyConfig(`name = "deployer"`), keyID),
			{
				Config: fake.providerConfig() + apiKeyConfig("name = \"deployer\"\nscope = \"client\""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("keel_api_key.test", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr("keel_api_key.test", "scope", "client"),
			},
		},
	})
	if !fake.revoked(keyID) {
		t.Fatal("the replaced admin key was not revoked")
	}
}

// TestAPIKeyScopeKnownOnlyAtApply: a scope that turns out to be "admin" during
// apply is stopped by the provider, before any request.
func TestAPIKeyScopeKnownOnlyAtApply(t *testing.T) {
	requireTerraformCLI(t)
	fake := newFakeKeel(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{{
			Config: fake.providerConfig() + `
resource "terraform_data" "scope" {
  input = "admin"
}
` + apiKeyConfig(`scope = terraform_data.scope.output`),
			ExpectError: errNewAdminKey,
		}},
	})
	if fake.refusedAdminKeys != 0 {
		t.Fatal("an admin key was requested from Keel")
	}
}
