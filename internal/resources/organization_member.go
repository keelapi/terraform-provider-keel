package resources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/keelapi/terraform-provider-keel/internal/client"
	"github.com/keelapi/terraform-provider-keel/internal/validators"
)

var _ resource.Resource = &organizationMemberResource{}
var _ resource.ResourceWithImportState = &organizationMemberResource{}

type organizationMemberResource struct {
	client *client.Client
}

type organizationMemberResourceModel struct {
	ID        types.String `tfsdk:"id"`
	OrgID     types.String `tfsdk:"org_id"`
	UserID    types.String `tfsdk:"user_id"`
	Role      types.String `tfsdk:"role"`
	CreatedAt types.String `tfsdk:"created_at"`

	Status              types.String `tfsdk:"status"`
	InvitationID        types.String `tfsdk:"invitation_id"`
	InvitationExpiresAt types.String `tfsdk:"invitation_expires_at"`
}

// Values of the status attribute. State written before the attribute existed
// has none and describes a member.
const (
	memberStatusActive  = "active"
	memberStatusInvited = "invited"
)

func (m organizationMemberResourceModel) invited() bool {
	return m.Status.ValueString() == memberStatusInvited
}

func NewOrganizationMemberResource() resource.Resource {
	return &organizationMemberResource{}
}

func (r *organizationMemberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_member"
}

func (r *organizationMemberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a person's membership and role in a Keel organization. Requires the provider's user_token (or KEEL_USER_TOKEN): Keel's organization member routes do not accept API keys.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "Organization membership ID. Null while the invitation is open.",
				PlanModifiers: []planmodifier.String{
					keepForActiveMember{},
				},
			},
			"org_id": schema.StringAttribute{
				Required:    true,
				Description: "Keel organization ID.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"user_id": schema.StringAttribute{
				Required:    true,
				Description: "Keel user ID of the person to invite or add.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"role": schema.StringAttribute{
				Required:    true,
				Description: "Organization role to assign to the user: \"owner\", \"admin\", \"member\", or \"viewer\" (lowercase, as Keel stores it). An organization admin can grant only \"member\" and \"viewer\".",
				Validators: []validator.String{
					validators.OneOf("owner", "admin", "member", "viewer"),
				},
			},
			"created_at": schema.StringAttribute{
				Computed:    true,
				Description: "Membership creation timestamp. Null while the invitation is open.",
				PlanModifiers: []planmodifier.String{
					keepForActiveMember{},
				},
			},
			"status": schema.StringAttribute{
				Computed:    true,
				Description: "\"invited\" while the person has an open invitation and is not a member, \"active\" once they are a member.",
				PlanModifiers: []planmodifier.String{
					keepForActiveMember{},
				},
			},
			"invitation_id": schema.StringAttribute{
				Computed:    true,
				Description: "ID of the open invitation. Null for a member.",
				PlanModifiers: []planmodifier.String{
					keepForActiveMember{},
				},
			},
			"invitation_expires_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the open invitation expires. Null for a member.",
				PlanModifiers: []planmodifier.String{
					keepForActiveMember{},
				},
			},
		},
	}
}

// keepForActiveMember plans the stored value, null included, for a member: a
// role change leaves the other attributes alone. For an open invitation they
// stay unknown, because a role change replaces the invitation, and the person
// may accept it between plan and apply.
type keepForActiveMember struct{}

func (keepForActiveMember) Description(context.Context) string {
	return "A member's value does not change; an open invitation's can."
}

func (m keepForActiveMember) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepForActiveMember) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}
	var status types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("status"), &status)...)
	if status.ValueString() == memberStatusActive || (status.IsNull() && !req.StateValue.IsNull()) {
		resp.PlanValue = req.StateValue
	}
}

func (r *organizationMemberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data := configuredProviderData(req, resp)
	if data == nil {
		return
	}
	if data.UserToken == nil {
		resp.Diagnostics.AddError(missingUserTokenSummary, missingUserTokenDetail)
		return
	}
	r.client = data.UserToken
}

type organizationMemberAPIModel struct {
	ID        string `json:"id,omitempty"`
	OrgID     string `json:"org_id,omitempty"`
	UserID    string `json:"user_id,omitempty"`
	Role      string `json:"role,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

type organizationMemberCreateRequest struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
}

type organizationMemberPatchRequest struct {
	Role string `json:"role"`
}

type organizationMemberListResponse struct {
	Items []organizationMemberAPIModel `json:"items"`
}

// organizationInvitationAPIModel is an open invitation. It has the fields of a
// member as well, so status is what tells the two apart.
type organizationInvitationAPIModel struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	OrgID     string `json:"org_id"`
	UserID    string `json:"user_id"`
	Role      string `json:"role"`
	ExpiresAt string `json:"expires_at"`
}

type organizationInvitationListResponse struct {
	Items []organizationInvitationAPIModel `json:"items"`
}

// maxListedInvitations is how many open invitations Keel lists, newest first.
// The response does not say when there are more.
const maxListedInvitations = 100

type pendingChangeResponse struct {
	ID         string `json:"id,omitempty"`
	Status     string `json:"status,omitempty"`
	TargetType string `json:"target_type,omitempty"`
	TargetRef  string `json:"target_ref,omitempty"`
}

func (r *organizationMemberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan organizationMemberResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(r.add(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// add asks Keel to add the planned person and records what came of it: an open
// invitation, or a member from an API that adds people directly.
func (r *organizationMemberResource) add(ctx context.Context, plan *organizationMemberResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics
	orgID, userID := plan.OrgID.ValueString(), plan.UserID.ValueString()

	body, statusCode, err := r.client.PostWithStatus(ctx, organizationMembersPath(orgID), organizationMemberCreateRequest{
		UserID: userID,
		Role:   plan.Role.ValueString(),
	})
	if err != nil {
		detail := userTokenErrorDetail(err)
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.Code == "organization_invitation_exists" {
			detail = fmt.Sprintf("User %s already has an open invitation to organization %s that this configuration does not manage. "+
				"Import it with `terraform import ADDRESS %s/%s`, or withdraw it in Keel.\n\n%s", userID, orgID, orgID, userID, detail)
		}
		diags.AddError("Error creating organization member", detail)
		return diags
	}

	result, err := parseOrganizationMemberMutation(body)
	if err == nil && result.member != nil && statusCode == http.StatusAccepted {
		err = errors.New("Keel accepted the request without saying that the person is a member")
	}
	if err != nil {
		diags.AddError("Error parsing response", err.Error())
		return diags
	}

	switch {
	case result.pending != nil:
		diags.Append(pendingApprovalError(result.pending))
	case result.invitation != nil:
		applyOrganizationInvitationToState(plan, *result.invitation)
		diags.AddWarning(
			"Invitation sent, not a member yet",
			fmt.Sprintf("User %s joins organization %s when they accept the invitation in Keel. It expires at %s.", userID, orgID, result.invitation.ExpiresAt),
		)
	default:
		applyOrganizationMemberToState(plan, *result.member)
	}
	return diags
}

func (r *organizationMemberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state organizationMemberResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID, userID := state.OrgID.ValueString(), state.UserID.ValueString()
	found, err := r.find(ctx, orgID, userID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading organization member", userTokenErrorDetail(err))
		return
	}

	switch {
	case found.member != nil:
		applyOrganizationMemberToState(&state, *found.member)
	case found.invitation != nil:
		applyOrganizationInvitationToState(&state, *found.invitation)
	case state.invited() && found.noInvitationRoutes:
		// Not evidence that the invitation is closed. Dropping it here would
		// make the next apply add the person without asking them.
		resp.Diagnostics.AddError(
			"Error reading organization invitation",
			fmt.Sprintf("Keel at this base_url has no invitation routes, so the invitation of user %s cannot be checked.", userID),
		)
		return
	case state.invited() && found.listCut && !expired(state.InvitationExpiresAt.ValueString()):
		resp.Diagnostics.AddWarning(
			"Invitation not confirmed",
			fmt.Sprintf("Keel lists only the %d newest open invitations of organization %s, and the one for user %s is not among them. The stored values are kept.", maxListedInvitations, orgID, userID),
		)
	default:
		if state.invited() {
			resp.Diagnostics.AddWarning(
				"Invitation closed without a membership",
				fmt.Sprintf("The invitation of user %s to organization %s was declined, was withdrawn or has expired; Keel does not say which. "+
					"The next apply sends a new one. If the person does not want to join, remove this resource from the configuration.", userID, orgID),
			)
		}
		resp.State.RemoveResource(ctx)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *organizationMemberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan organizationMemberResourceModel
	var state organizationMemberResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if state.invited() {
		isMember, withdrawn, err := r.withdrawForRoleChange(ctx, state)
		if err != nil {
			resp.Diagnostics.AddError("Error updating organization invitation", userTokenErrorDetail(err))
			return
		}
		if !isMember {
			resp.Diagnostics.Append(r.add(ctx, &plan)...)
			if resp.Diagnostics.HasError() {
				if withdrawn {
					resp.Diagnostics.AddError(
						"The person has no open invitation now",
						"An invitation's role cannot be changed, so the previous invitation was withdrawn first, and the new one was not sent. The next apply tries again.",
					)
				}
				return
			}
			resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
			return
		}
	}

	apiReq := organizationMemberPatchRequest{
		Role: plan.Role.ValueString(),
	}

	body, err := r.client.Patch(ctx, organizationMemberPath(state.OrgID.ValueString(), state.UserID.ValueString()), apiReq)
	if err != nil {
		resp.Diagnostics.AddError("Error updating organization member", userTokenErrorDetail(err))
		return
	}

	result, err := parseOrganizationMemberMutation(body)
	if err == nil && result.invitation != nil {
		err = errors.New("Keel answered a role change with an invitation")
	}
	if err != nil {
		resp.Diagnostics.AddError("Error parsing response", err.Error())
		return
	}
	if result.pending != nil {
		resp.Diagnostics.Append(pendingApprovalError(result.pending))
		return
	}

	applyOrganizationMemberToState(&plan, *result.member)
	resp.Diagnostics.Append(resp.State.Set(ctx, plan)...)
}

// withdrawForRoleChange makes room for an invitation with another role. The
// person may have accepted since the plan; isMember is then true and nothing
// is withdrawn.
func (r *organizationMemberResource) withdrawForRoleChange(ctx context.Context, state organizationMemberResourceModel) (isMember, withdrawn bool, err error) {
	orgID, userID := state.OrgID.ValueString(), state.UserID.ValueString()
	found, err := r.find(ctx, orgID, userID)
	if err != nil {
		return false, false, err
	}
	if found.member != nil {
		return true, false, nil
	}
	invitationID := state.InvitationID.ValueString()
	if found.invitation != nil {
		invitationID = found.invitation.ID
	}
	err = r.client.Delete(ctx, organizationInvitationPath(orgID, invitationID))
	if err == nil {
		return false, true, nil
	}
	if !isNotFound(err) {
		return false, false, err
	}
	member, err := r.findOrganizationMember(ctx, orgID, userID)
	return member != nil, false, err
}

// Delete leaves the person neither a member nor invited, whatever happened to
// the invitation since the state was written.
func (r *organizationMemberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state organizationMemberResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, userID := state.OrgID.ValueString(), state.UserID.ValueString()

	if state.invited() {
		err := r.client.Delete(ctx, organizationInvitationPath(orgID, state.InvitationID.ValueString()))
		if err == nil {
			return
		}
		if !isNotFound(err) {
			resp.Diagnostics.AddError("Error withdrawing organization invitation", userTokenErrorDetail(err))
			return
		}
	}

	err := r.client.Delete(ctx, organizationMemberPath(orgID, userID))
	if err == nil {
		return
	}
	if !isNotFound(err) {
		resp.Diagnostics.AddError("Error deleting organization member", userTokenErrorDetail(err))
		return
	}

	// Neither the stored invitation nor a member: look for a newer invitation.
	found, err := r.find(ctx, orgID, userID)
	switch {
	case err != nil:
	case found.member != nil:
		err = r.client.Delete(ctx, organizationMemberPath(orgID, userID))
	case found.invitation != nil:
		err = r.client.Delete(ctx, organizationInvitationPath(orgID, found.invitation.ID))
	}
	if err != nil {
		resp.Diagnostics.AddError("Error deleting organization member", userTokenErrorDetail(err))
		return
	}
	if found.member == nil && found.invitation == nil && found.listCut {
		resp.Diagnostics.AddWarning(
			"Another open invitation may remain",
			fmt.Sprintf("User %s is not a member of organization %s. Keel lists only the %d newest open invitations, and none of them is for this user, so an older one could still be open. "+
				"If someone invited this user again outside Terraform, withdraw that invitation in Keel.", userID, orgID, maxListedInvitations),
		)
	}
}

func (r *organizationMemberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.Split(req.ID, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError(
			"Invalid Organization Member Import ID",
			"Import ID must be org_id/user_id.",
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("org_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), parts[1])...)
}

func (r *organizationMemberResource) findOrganizationMember(ctx context.Context, orgID, userID string) (*organizationMemberAPIModel, error) {
	body, err := r.client.Get(ctx, organizationMembersPath(orgID))
	if err != nil {
		return nil, err
	}

	var apiResp organizationMemberListResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return nil, fmt.Errorf("parsing organization member list response: %w", err)
	}

	for i := range apiResp.Items {
		if apiResp.Items[i].UserID == userID {
			return &apiResp.Items[i], nil
		}
	}
	return nil, nil
}

// foundMembership is what Keel has for one person in one organization. At most
// one of member and invitation is set.
type foundMembership struct {
	member     *organizationMemberAPIModel
	invitation *organizationInvitationAPIModel
	// listCut: no invitation was found, but Keel may not have listed them all.
	listCut bool
	// noInvitationRoutes: this API adds members directly.
	noInvitationRoutes bool
}

func (r *organizationMemberResource) find(ctx context.Context, orgID, userID string) (foundMembership, error) {
	var found foundMembership
	var err error
	if found.member, err = r.findOrganizationMember(ctx, orgID, userID); err != nil || found.member != nil {
		return found, err
	}

	body, err := r.client.Get(ctx, organizationInvitationsPath(orgID))
	var apiErr *client.APIError
	switch {
	case errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound && apiErr.Code == "":
		// An unknown path has no Keel error code; an unknown organization does.
		found.noInvitationRoutes = true
		return found, nil
	case err != nil:
		return found, err
	}
	var list organizationInvitationListResponse
	if err := json.Unmarshal(body, &list); err != nil {
		return found, fmt.Errorf("parsing organization invitation list response: %w", err)
	}
	for i := range list.Items {
		if list.Items[i].UserID == userID && list.Items[i].Status == memberStatusInvited {
			found.invitation = &list.Items[i]
			return found, nil
		}
	}
	found.listCut = len(list.Items) >= maxListedInvitations

	// The person may have accepted between the two requests.
	found.member, err = r.findOrganizationMember(ctx, orgID, userID)
	return found, err
}

// organizationMemberMutation is Keel's answer to a change. Exactly one field
// is set.
type organizationMemberMutation struct {
	member     *organizationMemberAPIModel
	invitation *organizationInvitationAPIModel
	pending    *pendingChangeResponse
}

func parseOrganizationMemberMutation(body []byte) (organizationMemberMutation, error) {
	var result organizationMemberMutation
	var invitation organizationInvitationAPIModel
	if err := json.Unmarshal(body, &invitation); err != nil {
		return result, err
	}
	isPerson := invitation.ID != "" && invitation.OrgID != "" && invitation.UserID != "" && invitation.Role != ""

	switch {
	case isPerson && invitation.Status == memberStatusInvited:
		result.invitation = &invitation
		return result, nil
	case isPerson && invitation.Status == "":
		result.member = &organizationMemberAPIModel{}
		return result, json.Unmarshal(body, result.member)
	case !isPerson && invitation.ID != "" && invitation.Status != "":
		result.pending = &pendingChangeResponse{}
		return result, json.Unmarshal(body, result.pending)
	}
	return result, fmt.Errorf("response did not contain an organization member, an invitation or a pending change")
}

func pendingApprovalError(pending *pendingChangeResponse) diag.Diagnostic {
	return diag.NewErrorDiagnostic(
		"Organization member change is pending approval",
		fmt.Sprintf("Keel returned pending change %s with status %s for %s. Terraform cannot manage this resource until the change is approved.", pending.ID, pending.Status, pending.TargetRef),
	)
}

func isNotFound(err error) bool {
	var apiErr *client.APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

func expired(expiresAt string) bool {
	at, err := time.Parse(time.RFC3339, expiresAt)
	return err == nil && !at.After(time.Now())
}

func applyOrganizationMemberToState(state *organizationMemberResourceModel, member organizationMemberAPIModel) {
	state.ID = stringValueOrNull(member.ID)
	state.OrgID = stringValueOrNull(member.OrgID)
	state.UserID = stringValueOrNull(member.UserID)
	state.Role = stringValueOrNull(member.Role)
	state.CreatedAt = stringValueOrNull(member.CreatedAt)
	state.Status = types.StringValue(memberStatusActive)
	state.InvitationID = types.StringNull()
	state.InvitationExpiresAt = types.StringNull()
}

func applyOrganizationInvitationToState(state *organizationMemberResourceModel, invitation organizationInvitationAPIModel) {
	state.ID = types.StringNull()
	state.OrgID = stringValueOrNull(invitation.OrgID)
	state.UserID = stringValueOrNull(invitation.UserID)
	state.Role = stringValueOrNull(invitation.Role)
	state.CreatedAt = types.StringNull()
	state.Status = types.StringValue(memberStatusInvited)
	state.InvitationID = stringValueOrNull(invitation.ID)
	state.InvitationExpiresAt = stringValueOrNull(invitation.ExpiresAt)
}

func organizationMembersPath(orgID string) string {
	return fmt.Sprintf("/v1/organizations/%s/members", url.PathEscape(orgID))
}

func organizationMemberPath(orgID, userID string) string {
	return fmt.Sprintf("%s/%s", organizationMembersPath(orgID), url.PathEscape(userID))
}

func organizationInvitationsPath(orgID string) string {
	return fmt.Sprintf("/v1/organizations/%s/invitations", url.PathEscape(orgID))
}

func organizationInvitationPath(orgID, invitationID string) string {
	return fmt.Sprintf("%s/%s", organizationInvitationsPath(orgID), url.PathEscape(invitationID))
}
