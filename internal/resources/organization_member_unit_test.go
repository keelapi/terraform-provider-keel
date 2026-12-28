package resources

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/keelapi/terraform-provider-keel/internal/client"
)

func TestOrganizationMemberResourceFindOrganizationMember(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/organizations/org_1/members" {
			t.Fatalf("path = %q, want /v1/organizations/org_1/members", r.URL.Path)
		}
		fmt.Fprint(w, `{"items":[{"id":"member_1","org_id":"org_1","user_id":"user_1","role":"member","created_at":"2026-01-01T00:00:00Z"}]}`)
	}))
	defer srv.Close()

	r := &organizationMemberResource{client: client.New(srv.URL, "test-key")}
	member, err := r.findOrganizationMember(context.Background(), "org_1", "user_1")
	if err != nil {
		t.Fatalf("findOrganizationMember returned error: %v", err)
	}
	if member == nil {
		t.Fatal("expected user_1 to be found")
	}
	if member.Role != "member" {
		t.Fatalf("Role = %q, want member", member.Role)
	}
}

func TestParseOrganizationMemberMutation(t *testing.T) {
	const person = `"id":"i_1","org_id":"org_1","user_id":"user_1","role":"owner","created_at":"2026-01-01T00:00:00Z"`
	tests := []struct{ name, body, want string }{
		{"member", `{` + person + `,"can_create_projects":false}`, "member"},
		{"invitation", `{` + person + `,"status":"invited","expires_at":"2026-01-15T00:00:00Z"}`, "invitation"},
		{"pending change", `{"id":"chg_1","status":"pending","target_type":"organization_member","target_ref":"user_1"}`, "pending"},
		{"unknown status", `{` + person + `,"status":"suspended"}`, "error"},
		{"no role", `{"id":"i_1","org_id":"org_1","user_id":"user_1"}`, "error"},
		{"empty", `{}`, "error"},
		{"not JSON", `oops`, "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := parseOrganizationMemberMutation([]byte(tt.body))
			got := "error"
			switch {
			case err != nil:
			case result.member != nil:
				got = "member"
			case result.invitation != nil:
				got = "invitation"
			case result.pending != nil:
				got = "pending"
			}
			if got != tt.want {
				t.Fatalf("read as %s, want %s (err %v)", got, tt.want, err)
			}
		})
	}
}

// script answers requests in order and records them. Each entry is
// "METHOD path-suffix status body"; an unexpected request fails the test.
func script(t *testing.T, entries ...string) *organizationMemberResource {
	t.Helper()
	next := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1/organizations/org_1/")
		if next >= len(entries) {
			t.Errorf("unexpected request %s", got)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		parts := strings.SplitN(entries[next], " ", 4)
		next++
		if want := parts[0] + " " + parts[1]; got != want {
			t.Errorf("request %d = %s, want %s", next, got, want)
		}
		status, _ := strconv.Atoi(parts[2])
		w.WriteHeader(status)
		if len(parts) == 4 {
			fmt.Fprint(w, parts[3])
		}
	}))
	t.Cleanup(func() {
		srv.Close()
		if next != len(entries) {
			t.Errorf("%d of %d expected requests were sent", next, len(entries))
		}
	})
	return &organizationMemberResource{client: client.New(srv.URL, "test-token")}
}

const (
	noItems       = `{"items":[]}`
	aMember       = `{"id":"m_1","org_id":"org_1","user_id":"user_1","role":"member","created_at":"2026-01-01T00:00:00Z"}`
	aViewer       = `{"id":"m_1","org_id":"org_1","user_id":"user_1","role":"viewer","created_at":"2026-01-01T00:00:00Z"}`
	invitation2   = `{"id":"i_2","status":"invited","org_id":"org_1","user_id":"user_1","role":"member","created_at":"2026-01-01T00:00:00Z","expires_at":"2099-01-15T00:00:00Z"}`
	keelNotFound  = `{"error":{"code":"not_found","message":"Not found."}}`
	routeNotFound = `{"detail":"Not Found"}`
)

func invitedState() map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"org_id": tfString("org_1"), "user_id": tfString("user_1"), "role": tfString("member"),
		"status": tfString("invited"), "invitation_id": tfString("i_1"), "invitation_expires_at": tfString("2099-01-15T00:00:00Z"),
	}
}

// memberState is what the provider stored before it knew invitations.
func memberState() map[string]tftypes.Value {
	return map[string]tftypes.Value{
		"id": tfString("m_1"), "org_id": tfString("org_1"), "user_id": tfString("user_1"),
		"role": tfString("member"), "created_at": tfString("2026-01-01T00:00:00Z"),
	}
}

// Destroy leaves the person neither a member nor invited, also when the state
// is older than what happened to the invitation.
func TestOrganizationMemberDelete(t *testing.T) {
	tests := []struct {
		name      string
		state     map[string]tftypes.Value
		script    []string
		wantError bool
	}{
		{"invited", invitedState(), []string{"DELETE invitations/i_1 204"}, false},
		{"accepted since", invitedState(), []string{"DELETE invitations/i_1 404 " + keelNotFound, "DELETE members/user_1 204"}, false},
		{"closed", invitedState(), []string{
			"DELETE invitations/i_1 404 " + keelNotFound, "DELETE members/user_1 404 " + keelNotFound,
			"GET members 200 " + noItems, "GET invitations 200 " + noItems, "GET members 200 " + noItems}, false},
		{"invited again", invitedState(), []string{
			"DELETE invitations/i_1 404 " + keelNotFound, "DELETE members/user_1 404 " + keelNotFound,
			"GET members 200 " + noItems, `GET invitations 200 {"items":[` + invitation2 + `]}`, "DELETE invitations/i_2 204"}, false},
		{"may not withdraw", invitedState(), []string{`DELETE invitations/i_1 403 {"error":{"code":"forbidden","message":"Forbidden."}}`}, true},
		{"member", memberState(), []string{"DELETE members/user_1 204"}, false},
		{"member gone, API without invitations", memberState(), []string{
			"DELETE members/user_1 404 " + keelNotFound, "GET members 200 " + noItems, "GET invitations 404 " + routeNotFound}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := script(t, tt.script...)
			s := resourceSchema(t, r)
			resp := resource.DeleteResponse{State: testState(t, s, tt.state)}
			r.Delete(context.Background(), resource.DeleteRequest{State: testState(t, s, tt.state)}, &resp)
			if resp.Diagnostics.HasError() != tt.wantError {
				t.Fatalf("diagnostics = %s, want error %v", diagText(resp.Diagnostics), tt.wantError)
			}
		})
	}
}

// A newer invitation can be hidden by the list limit, so destroy must not look
// as if it had checked.
func TestOrganizationMemberDeleteWarnsWhenListIsCut(t *testing.T) {
	for _, tt := range []struct {
		name  string
		state map[string]tftypes.Value
		first []string
	}{
		{"invited", invitedState(), []string{"DELETE invitations/i_1 404 " + keelNotFound}},
		{"member", memberState(), nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := script(t, append(tt.first, "DELETE members/user_1 404 "+keelNotFound,
				"GET members 200 "+noItems, "GET invitations 200 "+fullList(), "GET members 200 "+noItems)...)
			s := resourceSchema(t, r)
			resp := resource.DeleteResponse{State: testState(t, s, tt.state)}
			r.Delete(context.Background(), resource.DeleteRequest{State: testState(t, s, tt.state)}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(diagText(resp.Diagnostics))
			}
			if text := diagText(resp.Diagnostics); !strings.Contains(text, "Another open invitation may remain") {
				t.Fatalf("diagnostics = %q, want a warning", text)
			}
		})
	}
}

// fullList is an invitation list at its limit, without user_1.
func fullList() string {
	return `{"items":[` + strings.TrimSuffix(strings.Repeat(`{"id":"x","status":"invited","org_id":"org_1","user_id":"other","role":"member"},`, maxListedInvitations), ",") + `]}`
}

func TestOrganizationMemberRead(t *testing.T) {
	expired := invitedState()
	expired["invitation_expires_at"] = tfString("2026-01-15T00:00:00Z")
	full := fullList()

	tests := []struct {
		name       string
		state      map[string]tftypes.Value
		script     []string
		wantStatus string // "" when the resource is removed
		wantText   string
		wantError  bool
	}{
		{"accepted between the two lists", invitedState(), []string{
			"GET members 200 " + noItems, "GET invitations 200 " + noItems, `GET members 200 {"items":[` + aMember + `]}`}, "active", "", false},
		{"closed", invitedState(), []string{
			"GET members 200 " + noItems, "GET invitations 200 " + noItems, "GET members 200 " + noItems}, "", "declined, was withdrawn or has expired", false},
		{"not listed, list cut", invitedState(), []string{
			"GET members 200 " + noItems, "GET invitations 200 " + full, "GET members 200 " + noItems}, "invited", "Invitation not confirmed", false},
		{"not listed, list cut, expired", expired, []string{
			"GET members 200 " + noItems, "GET invitations 200 " + full, "GET members 200 " + noItems}, "", "has expired", false},
		{"invited, API without invitations", invitedState(), []string{
			"GET members 200 " + noItems, "GET invitations 404 " + routeNotFound}, "invited", "no invitation routes", true},
		{"invitations not readable", invitedState(), []string{
			"GET members 200 " + noItems, `GET invitations 403 {"error":{"code":"forbidden","message":"Forbidden."}}`}, "invited", "forbidden", true},
		{"state from an older provider", memberState(), []string{`GET members 200 {"items":[` + aMember + `]}`}, "active", "", false},
		{"older state, member removed, API without invitations", memberState(), []string{
			"GET members 200 " + noItems, "GET invitations 404 " + routeNotFound}, "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := script(t, tt.script...)
			s := resourceSchema(t, r)
			resp := resource.ReadResponse{State: testState(t, s, tt.state)}
			r.Read(context.Background(), resource.ReadRequest{State: testState(t, s, tt.state)}, &resp)
			if resp.Diagnostics.HasError() != tt.wantError {
				t.Fatalf("diagnostics = %s, want error %v", diagText(resp.Diagnostics), tt.wantError)
			}
			if text := diagText(resp.Diagnostics); !strings.Contains(text, tt.wantText) || (tt.wantText == "" && text != "") {
				t.Fatalf("diagnostics = %q, want %q", text, tt.wantText)
			}
			got := ""
			if !resp.State.Raw.IsNull() {
				got, _ = stateString(t, resp.State, "status")
			}
			if got != tt.wantStatus {
				t.Fatalf("status = %q, want %q", got, tt.wantStatus)
			}
		})
	}
}

// The person may answer between plan and apply.
func TestOrganizationMemberUpdateWhileInvited(t *testing.T) {
	viewerInvitation := strings.Replace(invitation2, `"role":"member"`, `"role":"viewer"`, 1)
	tests := []struct {
		name       string
		script     []string
		wantStatus string
	}{
		{"still open", []string{
			"GET members 200 " + noItems, `GET invitations 200 {"items":[` + strings.Replace(invitation2, "i_2", "i_1", 1) + `]}`,
			"DELETE invitations/i_1 204", "POST members 202 " + viewerInvitation}, "invited"},
		{"accepted before", []string{
			`GET members 200 {"items":[` + aMember + `]}`, "PATCH members/user_1 200 " + aViewer}, "active"},
		{"accepted during", []string{
			"GET members 200 " + noItems, `GET invitations 200 {"items":[` + strings.Replace(invitation2, "i_2", "i_1", 1) + `]}`,
			"DELETE invitations/i_1 404 " + keelNotFound, `GET members 200 {"items":[` + aMember + `]}`, "PATCH members/user_1 200 " + aViewer}, "active"},
		{"declined", []string{
			"GET members 200 " + noItems, "GET invitations 200 " + noItems, "GET members 200 " + noItems,
			"DELETE invitations/i_1 404 " + keelNotFound, "GET members 200 " + noItems, "POST members 202 " + viewerInvitation}, "invited"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := script(t, tt.script...)
			s := resourceSchema(t, r)
			resp := resource.UpdateResponse{State: testState(t, s, invitedState())}
			r.Update(context.Background(), resource.UpdateRequest{
				State: testState(t, s, invitedState()),
				Plan: testPlan(t, s, map[string]tftypes.Value{
					"org_id": tfString("org_1"), "user_id": tfString("user_1"), "role": tfString("viewer"),
				}),
			}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(diagText(resp.Diagnostics))
			}
			if got, _ := stateString(t, resp.State, "status"); got != tt.wantStatus {
				t.Fatalf("status = %q, want %q", got, tt.wantStatus)
			}
			if got, _ := stateString(t, resp.State, "role"); got != "viewer" {
				t.Fatalf("role = %q, want viewer", got)
			}
		})
	}
}

// A 202 is never a membership, whatever its body looks like.
func TestOrganizationMemberCreateAcceptedWithoutStatus(t *testing.T) {
	r := script(t, "POST members 202 "+aMember)
	s := resourceSchema(t, r)
	resp := resource.CreateResponse{State: emptyState(t, s)}
	r.Create(context.Background(), resource.CreateRequest{Plan: testPlan(t, s, map[string]tftypes.Value{
		"org_id": tfString("org_1"), "user_id": tfString("user_1"), "role": tfString("member"),
	})}, &resp)
	if !resp.Diagnostics.HasError() || !resp.State.Raw.IsNull() {
		t.Fatalf("diagnostics = %q, state = %v; want an error and no state", diagText(resp.Diagnostics), resp.State.Raw)
	}
}

// State files written by provider 1.2.0 and older do not have the invitation
// attributes.
func TestOrganizationMemberOldStateFile(t *testing.T) {
	ctx := context.Background()
	r := NewOrganizationMemberResource()
	typ := resourceSchema(t, r).Type().TerraformType(ctx)
	raw := tfprotov6.RawState{JSON: []byte(aMember)}
	value, err := raw.UnmarshalWithOpts(typ, tfprotov6.UnmarshalOpts{})
	if err != nil {
		t.Fatalf("the old state cannot be read: %v", err)
	}
	st := tfsdk.State{Schema: resourceSchema(t, r), Raw: value}
	if _, ok := stateString(t, st, "status"); ok {
		t.Fatal("status is set, want null")
	}
	if id, _ := stateString(t, st, "id"); id != "m_1" {
		t.Fatalf("id = %q, want m_1", id)
	}
}

func TestOrganizationMemberPaths(t *testing.T) {
	if got, want := organizationMembersPath("org_1"), "/v1/organizations/org_1/members"; got != want {
		t.Fatalf("organizationMembersPath = %q, want %q", got, want)
	}
	if got, want := organizationMemberPath("org_1", "user_1"), "/v1/organizations/org_1/members/user_1"; got != want {
		t.Fatalf("organizationMemberPath = %q, want %q", got, want)
	}
}
