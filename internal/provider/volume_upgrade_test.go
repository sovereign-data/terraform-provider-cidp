package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// A volume in state from before volume_type (schema version 0) upgrades to a
// MANAGED volume with no storage location or path, and keeps everything else.
func TestVolumeStateUpgradeV0(t *testing.T) {
	ctx := context.Background()
	r := &volumeResource{}
	up := r.UpgradeState(ctx)[0]

	prior := tfsdk.State{Schema: *up.PriorSchema}
	old := volumeModelV0{
		ID: types.StringValue("ws/cat/sch/vol"), Workspace: types.StringValue("ws"), Catalog: types.StringValue("cat"),
		Schema: types.StringValue("sch"), Name: types.StringValue("vol"), Comment: types.StringNull(),
		OwnerGroup: types.StringValue("admins"), ForceDestroy: types.BoolValue(true),
		VolumeID: types.StringValue("0b6c1c6e-0000-4000-8000-000000000001"), FullName: types.StringValue("cat.sch.vol"),
		ReadOnly: types.BoolValue(false), CreatedAt: types.StringValue("2026-11-01T00:00:00Z"), CreatedBy: types.StringValue("tf"),
	}
	if d := prior.Set(ctx, old); d.HasError() {
		t.Fatal(d)
	}

	var cur resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &cur)
	resp := resource.UpgradeStateResponse{State: tfsdk.State{Schema: cur.Schema}}
	up.StateUpgrader(ctx, resource.UpgradeStateRequest{State: &prior}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}

	var got volumeModel
	if d := resp.State.Get(ctx, &got); d.HasError() {
		t.Fatal(d)
	}
	if got.VolumeType.ValueString() != "MANAGED" || !got.StorageLocation.IsNull() || !got.StoragePath.IsNull() {
		t.Errorf("new fields: %v %v %v", got.VolumeType, got.StorageLocation, got.StoragePath)
	}
	if got.ID != old.ID || got.OwnerGroup != old.OwnerGroup || !got.ForceDestroy.ValueBool() || got.CreatedBy != old.CreatedBy {
		t.Errorf("kept fields changed: %+v", got)
	}
}
