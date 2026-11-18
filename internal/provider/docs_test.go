package provider

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	dschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

// Every resource, data source and attribute has a description, so the
// generated registry docs document each one.
func TestEveryAttributeIsDescribed(t *testing.T) {
	ctx := context.Background()
	p := New("test")()
	var meta provider.MetadataResponse
	p.Metadata(ctx, provider.MetadataRequest{}, &meta)

	for _, f := range p.Resources(ctx) {
		r := f()
		var m resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: meta.TypeName}, &m)
		var s resource.SchemaResponse
		r.Schema(ctx, resource.SchemaRequest{}, &s)
		if s.Schema.MarkdownDescription == "" {
			t.Errorf("%s has no description", m.TypeName)
		}
		for name, a := range s.Schema.Attributes {
			if a.GetMarkdownDescription() == "" {
				t.Errorf("%s.%s has no description", m.TypeName, name)
			}
			if n, ok := a.(rschema.NestedAttribute); ok {
				for sub, b := range n.GetNestedObject().GetAttributes() {
					if b.GetMarkdownDescription() == "" {
						t.Errorf("%s.%s.%s has no description", m.TypeName, name, sub)
					}
				}
			}
		}
	}
	for _, f := range p.DataSources(ctx) {
		d := f()
		var m datasource.MetadataResponse
		d.Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: meta.TypeName}, &m)
		var s datasource.SchemaResponse
		d.Schema(ctx, datasource.SchemaRequest{}, &s)
		if s.Schema.MarkdownDescription == "" {
			t.Errorf("%s has no description", m.TypeName)
		}
		for name, a := range s.Schema.Attributes {
			if a.GetMarkdownDescription() == "" {
				t.Errorf("%s.%s has no description", m.TypeName, name)
			}
			if n, ok := a.(dschema.NestedAttribute); ok {
				for sub, b := range n.GetNestedObject().GetAttributes() {
					if b.GetMarkdownDescription() == "" {
						t.Errorf("%s.%s.%s has no description", m.TypeName, name, sub)
					}
				}
			}
		}
	}
}
