package resources_test

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// TestAccOrganizationMemberResource_basic needs an API that sends invitations
// and a user who is neither a member nor invited. Nobody accepts, so the user
// never becomes a member, and destroy withdraws the invitation.
func TestAccOrganizationMemberResource_basic(t *testing.T) {
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { testAccOrganizationMemberPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    organizationMemberInvitationSteps(),
	})
}

// The same steps against the fake API, so they cannot go stale unnoticed.
func TestOrganizationMemberAcceptanceSteps(t *testing.T) {
	requireTerraformCLI(t)
	fake := newInvitingFakeKeel(t)
	t.Setenv("KEEL_BASE_URL", fake.URL())
	t.Setenv("KEEL_USER_TOKEN", fakeUserToken)
	t.Setenv("KEEL_TEST_ORG_ID", fakeOrgID)
	t.Setenv("KEEL_TEST_USER_ID", fakeMemberUserID)
	resource.UnitTest(t, resource.TestCase{
		PreCheck:                 func() { testAccOrganizationMemberPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             fake.checkMembersRemoved,
		Steps:                    organizationMemberInvitationSteps(),
	})
}

func organizationMemberInvitationSteps() []resource.TestStep {
	invited := func(role string) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(
			isInvited(role),
			resource.TestCheckResourceAttr(memberAddress, "org_id", os.Getenv("KEEL_TEST_ORG_ID")),
			resource.TestCheckResourceAttr(memberAddress, "user_id", os.Getenv("KEEL_TEST_USER_ID")),
		)
	}
	return []resource.TestStep{
		{Config: testAccOrganizationMemberConfig("member"), Check: invited("member")},
		// Applying again sends nothing.
		{Config: testAccOrganizationMemberConfig("member"), ConfigPlanChecks: plansAction(plancheck.ResourceActionNoop)},
		// Another role withdraws the invitation and sends a new one.
		{Config: testAccOrganizationMemberConfig("viewer"), Check: invited("viewer")},
		{
			ResourceName:                         memberAddress,
			ImportState:                          true,
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "user_id",
			ImportStateIdFunc:                    testAccOrganizationMemberImportID(memberAddress),
		},
	}
}

func testAccOrganizationMemberConfig(role string) string {
	return fmt.Sprintf(`
resource "keel_organization_member" "test" {
  org_id  = %[1]q
  user_id = %[2]q
  role    = %[3]q
}
`, os.Getenv("KEEL_TEST_ORG_ID"), os.Getenv("KEEL_TEST_USER_ID"), role)
}

func testAccOrganizationMemberImportID(resourceName string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource not found: %s", resourceName)
		}
		orgID := rs.Primary.Attributes["org_id"]
		userID := rs.Primary.Attributes["user_id"]
		if orgID == "" || userID == "" {
			return "", fmt.Errorf("org_id and user_id must be set")
		}
		return fmt.Sprintf("%s/%s", orgID, userID), nil
	}
}
