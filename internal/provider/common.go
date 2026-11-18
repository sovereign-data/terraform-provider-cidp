package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/sovereign-data/terraform-provider-cidp/internal/client"
)

// ---- ETag in private state (TF-4) ----
//
// The ETag lives in the resource's private state, not in a computed
// attribute: a computed etag would change on every update (noisy plans, or
// "inconsistent result after apply" with UseStateForUnknown).

const etagKey = "etag"

type privateGetter interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateSetter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func getETag(ctx context.Context, p privateGetter) string {
	if p == nil {
		return ""
	}
	b, d := p.GetKey(ctx, etagKey)
	if d.HasError() || len(b) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return ""
	}
	return s
}

func setETag(ctx context.Context, p privateSetter, etag string) diag.Diagnostics {
	b, _ := json.Marshal(etag)
	return p.SetKey(ctx, etagKey, b)
}

// ---- diagnostics ----

// addAPIError reports an API failure. A 412 is reported as drift: the object
// changed after Terraform last read it, so the plan being applied is stale.
func addAPIError(d *diag.Diagnostics, action, what string, err error) {
	if client.IsPreconditionFailed(err) {
		d.AddError(
			fmt.Sprintf("%s changed outside Terraform", what),
			fmt.Sprintf("%s was changed after Terraform last read it (HTTP 412, If-Match did not match), so this plan is stale. "+
				"Run `terraform plan` again to see the change as a diff, then apply.\n\n%v", what, err),
		)
		return
	}
	d.AddError(fmt.Sprintf("Unable to %s %s", action, what), err.Error())
}

func clientFrom(data any, d *diag.Diagnostics) *client.Client {
	if data == nil {
		return nil // provider not configured yet (validate)
	}
	c, ok := data.(*client.Client)
	if !ok {
		d.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", data))
		return nil
	}
	return c
}

// splitID splits an import ID "a/b/c" into exactly n parts.
func splitID(id string, n int, format string) ([]string, error) {
	parts := strings.SplitN(id, "/", n)
	if len(parts) != n {
		return nil, fmt.Errorf("import ID %q must look like %s", id, format)
	}
	for _, p := range parts {
		if p == "" {
			return nil, fmt.Errorf("import ID %q must look like %s", id, format)
		}
	}
	return parts, nil
}

// ---- value conversions ----

func strPtr(v types.String) *string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	s := v.ValueString()
	return &s
}

// optString maps a JSON null or "" to a Terraform null.
func optString(p *string) types.String {
	if p == nil || *p == "" {
		return types.StringNull()
	}
	return types.StringValue(*p)
}

func setOfStrings(ctx context.Context, in []string, d *diag.Diagnostics) types.Set {
	if in == nil {
		in = []string{}
	}
	v, diags := types.SetValueFrom(ctx, types.StringType, in)
	d.Append(diags...)
	return v
}

func stringsFromSet(ctx context.Context, s types.Set, d *diag.Diagnostics) []string {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	var out []string
	d.Append(s.ElementsAs(ctx, &out, false)...)
	return out
}

// ---- immutable: create-only fields fail the plan instead of replacing ----
//
// The v1 API has no update for these fields. Replacing a workspace or a
// project would delete everything in it, so a change is refused at plan time
// with an explanation instead of silently planning a destroy.

type immutable struct {
	// identity: attributes whose change already forces a replace; when one
	// of them changes, the whole object is new and this check stands aside.
	identity []string
	hint     string
}

func (m immutable) Description(context.Context) string {
	return "The v1 API cannot change this attribute after create; changing it fails the plan."
}

func (m immutable) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (m immutable) check(ctx context.Context, attrPath path.Path, state, plan attr.Value, reqState, reqPlan interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, stateNull, planNull bool, d *diag.Diagnostics) {
	if stateNull || planNull || plan.IsUnknown() || plan.Equal(state) {
		return
	}
	for _, id := range m.identity {
		var a, b types.String
		reqState.GetAttribute(ctx, path.Root(id), &a)
		reqPlan.GetAttribute(ctx, path.Root(id), &b)
		if !a.Equal(b) {
			return // replaced anyway
		}
	}
	d.AddAttributeError(attrPath, "Attribute cannot be changed in place",
		fmt.Sprintf("The data API v1 has no update for %s, and replacing the object would delete what it holds. %s",
			attrPath, m.hint))
}

func (m immutable) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	m.check(ctx, req.Path, req.StateValue, req.PlanValue, req.State, req.Plan, req.State.Raw.IsNull(), req.Plan.Raw.IsNull(), &resp.Diagnostics)
}

func (m immutable) PlanModifySet(ctx context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	m.check(ctx, req.Path, req.StateValue, req.PlanValue, req.State, req.Plan, req.State.Raw.IsNull(), req.Plan.Raw.IsNull(), &resp.Diagnostics)
}

const immutableHint = "Change it in the portal and update the configuration to match, or recreate the object on purpose: `terraform taint <address>`, then apply. " +
	"(`terraform apply -replace` does not get past this check.)"

// ignoreNotFound treats a 404 on delete as already gone.
func ignoreNotFound(err error) error {
	if err == nil || client.IsNotFound(err) {
		return nil
	}
	return err
}

type diagsT = diag.Diagnostics
