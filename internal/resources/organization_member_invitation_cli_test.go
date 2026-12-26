package resources_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const memberAddress = "keel_organization_member.test"

func memberTest(t *testing.T, fake *fakeKeel, steps ...resource.TestStep) {
	t.Helper()
	requireTerraformCLI(t)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy:             fake.checkMembersRemoved,
		Steps:                    steps,
	})
}

// isInvited checks that the state holds an open invitation and nothing that
// reads as a membership.
func isInvited(role string) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(memberAddress, "status", "invited"),
		resource.TestCheckResourceAttr(memberAddress, "role", role),
		resource.TestCheckResourceAttrSet(memberAddress, "invitation_id"),
		resource.TestCheckResourceAttrSet(memberAddress, "invitation_expires_at"),
		resource.TestCheckNoResourceAttr(memberAddress, "id"),
		resource.TestCheckNoResourceAttr(memberAddress, "created_at"),
	)
}

func isActive(role string) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(memberAddress, "status", "active"),
		resource.TestCheckResourceAttr(memberAddress, "role", role),
		resource.TestCheckResourceAttrSet(memberAddress, "id"),
		resource.TestCheckResourceAttrSet(memberAddress, "created_at"),
		resource.TestCheckNoResourceAttr(memberAddress, "invitation_id"),
		resource.TestCheckNoResourceAttr(memberAddress, "invitation_expires_at"),
	)
}

func (f *fakeKeel) checkSent(want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.invitationsSent != want {
			return fmt.Errorf("invitations sent = %d, want %d", f.invitationsSent, want)
		}
		return nil
	}
}

func plansAction(action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
		plancheck.ExpectResourceAction(memberAddress, action),
	}}
}

// Every step also fails by itself when a plan after it is not empty.
func TestOrganizationMemberInvitationAcceptedLater(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	config := memberConfig(fake, "member")
	memberTest(t, fake,
		resource.TestStep{Config: config, Check: resource.ComposeTestCheckFunc(isInvited("member"), fake.checkSent(1))},
		// Applying again while it is open sends nothing.
		resource.TestStep{
			Config:           config,
			ConfigPlanChecks: plansAction(plancheck.ResourceActionNoop),
			Check:            resource.ComposeTestCheckFunc(isInvited("member"), fake.checkSent(1)),
		},
		resource.TestStep{
			PreConfig:        fake.do(func() { fake.acceptInvitation(fakeMemberUserID) }),
			Config:           config,
			ConfigPlanChecks: plansAction(plancheck.ResourceActionNoop),
			Check:            resource.ComposeTestCheckFunc(isActive("member"), fake.checkSent(1)),
		},
		// From here it is an ordinary member; the test ends with destroy.
		resource.TestStep{
			Config:           memberConfig(fake, "viewer"),
			ConfigPlanChecks: plansAction(plancheck.ResourceActionUpdate),
			Check:            resource.ComposeTestCheckFunc(isActive("viewer"), fake.checkSent(1)),
		},
	)
}

// The API answers the same for a declined, an expired and a withdrawn
// invitation: it is no longer open. The plan shows the new invitation as a
// create, and one apply sends exactly one.
func TestOrganizationMemberInvitationClosed(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	config := memberConfig(fake, "member")
	memberTest(t, fake,
		resource.TestStep{Config: config, Check: fake.checkSent(1)},
		resource.TestStep{
			PreConfig:          fake.do(func() { fake.closeInvitation(fakeMemberUserID) }),
			Config:             config,
			PlanOnly:           true,
			ExpectNonEmptyPlan: true,
		},
		resource.TestStep{
			Config:           config,
			ConfigPlanChecks: plansAction(plancheck.ResourceActionCreate),
			Check:            resource.ComposeTestCheckFunc(isInvited("member"), fake.checkSent(2)),
		},
	)
}

func TestOrganizationMemberInvitationDestroyedWhilePending(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	config := memberConfig(fake, "owner")
	memberTest(t, fake,
		resource.TestStep{Config: config, Check: isInvited("owner")},
		resource.TestStep{Config: config, Destroy: true, Check: func(s *terraform.State) error {
			return fake.checkMembersRemoved(s)
		}},
	)
}

func TestOrganizationMemberInvitationRoleChange(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	memberTest(t, fake,
		resource.TestStep{Config: memberConfig(fake, "member"), Check: isInvited("member")},
		resource.TestStep{
			Config:           memberConfig(fake, "viewer"),
			ConfigPlanChecks: plansAction(plancheck.ResourceActionUpdate),
			Check: resource.ComposeTestCheckFunc(isInvited("viewer"), fake.checkSent(2), func(*terraform.State) error {
				if len(fake.invitations) != 1 || fake.invitations[0]["role"] != "viewer" {
					return fmt.Errorf("open invitations = %v, want one for viewer", fake.invitations)
				}
				return nil
			}),
		},
		// Replaced outside Terraform by one with another role.
		resource.TestStep{
			PreConfig: fake.do(func() {
				fake.closeInvitation(fakeMemberUserID)
				fake.invite(fakeMemberUserID, "admin")
			}),
			Config:           memberConfig(fake, "viewer"),
			ConfigPlanChecks: plansAction(plancheck.ResourceActionUpdate),
			Check:            resource.ComposeTestCheckFunc(isInvited("viewer"), fake.checkSent(4)),
		},
	)
}

func TestOrganizationMemberInvitationRoleChangeHeld(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	fake.heldRole = "admin"
	memberTest(t, fake,
		resource.TestStep{Config: memberConfig(fake, "member"), Check: isInvited("member")},
		resource.TestStep{
			Config:      memberConfig(fake, "admin"),
			ExpectError: regexp.MustCompile(`(?s)pending\s+approval.*previous\s+invitation\s+was\s+withdrawn`),
		},
	)
}

func TestOrganizationMemberInvitationImport(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	fake.do(func() { fake.invite(fakeMemberUserID, "member") })()
	id := fakeOrgID + "/" + fakeMemberUserID
	memberTest(t, fake,
		// Not adopted silently: somebody else sent it.
		resource.TestStep{
			Config:      memberConfig(fake, "member"),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+an\s+open\s+invitation.*terraform\s+import`),
		},
		resource.TestStep{
			Config:             memberConfig(fake, "member"),
			ResourceName:       memberAddress,
			ImportState:        true,
			ImportStatePersist: true,
			ImportStateId:      id,
			ImportStateCheck: func(states []*terraform.InstanceState) error {
				if len(states) != 1 || states[0].Attributes["status"] != "invited" || states[0].Attributes["id"] != "" {
					return fmt.Errorf("imported state = %v, want one open invitation", states)
				}
				return nil
			},
		},
		resource.TestStep{
			Config:           memberConfig(fake, "member"),
			ConfigPlanChecks: plansAction(plancheck.ResourceActionNoop),
			Check:            resource.ComposeTestCheckFunc(isInvited("member"), fake.checkSent(1)),
		},
	)
}

func TestOrganizationMemberImportNothing(t *testing.T) {
	for name, fake := range map[string]*fakeKeel{"invitations": newInvitingFakeKeel(t), "direct": newFakeKeel(t)} {
		t.Run(name, func(t *testing.T) {
			memberTest(t, fake, resource.TestStep{
				Config:        memberConfig(fake, "member"),
				ResourceName:  memberAddress,
				ImportState:   true,
				ImportStateId: fakeOrgID + "/" + fakeMemberUserID,
				ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
			})
		})
	}
}

// Members added by the API that adds them directly stay as they are when the
// API starts sending invitations.
func TestOrganizationMemberKeptWhenInvitationsStart(t *testing.T) {
	fake := newFakeKeel(t)
	config := memberConfig(fake, "member")
	memberTest(t, fake,
		resource.TestStep{Config: config, Check: isActive("member")},
		resource.TestStep{
			PreConfig:        fake.do(func() { fake.invites = true; fake.requests = nil }),
			Config:           config,
			ConfigPlanChecks: plansAction(plancheck.ResourceActionNoop),
			Check: resource.ComposeTestCheckFunc(isActive("member"), fake.checkSent(0), func(*terraform.State) error {
				for _, r := range fake.requests {
					if strings.Contains(r, "/invitations") {
						return fmt.Errorf("a member needs no invitation request, got %v", fake.requests)
					}
				}
				return nil
			}),
		},
	)
}

// An organization can have more open invitations than the API lists. One that
// is not listed is then not known to be closed.
func TestOrganizationMemberInvitationBeyondTheList(t *testing.T) {
	fake := newInvitingFakeKeel(t)
	config := memberConfig(fake, "member")
	crowd := func(change func(user string)) func() {
		return fake.do(func() {
			for i := 0; i < 100; i++ {
				change(fmt.Sprintf("11111111-0000-4000-8000-%012d", i))
			}
		})
	}
	memberTest(t, fake,
		resource.TestStep{Config: config, Check: isInvited("member")},
		resource.TestStep{
			PreConfig:        crowd(func(user string) { fake.invite(user, "viewer") }),
			Config:           config,
			ConfigPlanChecks: plansAction(plancheck.ResourceActionNoop),
			Check:            resource.ComposeTestCheckFunc(isInvited("member"), fake.checkSent(101)),
		},
		// Destroying it must not depend on the list.
		resource.TestStep{Config: config, Destroy: true, Check: func(*terraform.State) error {
			for _, invitation := range fake.invitations {
				if invitation["user_id"] == fakeMemberUserID {
					return fmt.Errorf("the invitation is still open: %v", invitation)
				}
			}
			fake.invitations = nil
			return nil
		}},
	)
}
