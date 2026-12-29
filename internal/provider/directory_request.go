package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/onpager/terraform-provider-onpager/internal/client"
)

func directoryRequestIDAttribute(credentials bool) schema.StringAttribute {
	description := "Optional nonzero canonical lowercase UUID for the create request's Idempotency-Key header. Omission or null sends no key. Use a fresh UUID for each intentional creation. For replacements, change or remove an existing key in the same plan. Stored locally, unavailable on import. Changing it alone updates only the local value for a future create. "
	if credentials {
		description += "After a committed local user creation, any reuse returns HTTP 409. Verify and import the user after a lost response. The password cannot be recovered."
	} else {
		description += "Repeat the same creation with the same principal, key and payload to recover a lost receipt. The provider verifies the current object before adopting it. A different payload returns HTTP 409."
	}
	return schema.StringAttribute{Optional: true, Validators: []validator.String{stringRule{uuid: true}}, MarkdownDescription: description}
}

// Catch key reuse before Terraform retires the existing object. Terraform
// can plan a replacement even when the new immutable value is still unknown.
func directoryReplacement() []planmodifier.String {
	const description = "Replacement requires changing or removing an existing request_id in the same plan."
	return []planmodifier.String{stringplanmodifier.RequiresReplaceIf(func(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
		resp.RequiresReplace = true
		key := path.Root("request_id")
		var old, next types.String
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, key, &old)...)
		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, key, &next)...)
		if !next.IsNull() && !next.IsUnknown() && next.Equal(old) {
			resp.Diagnostics.AddAttributeError(key, "Use a fresh request_id on replacement", description+" A previous creation may already have consumed this key.")
		}
	}, description, description)}
}

func validDirectoryKey(id types.String, d *diag.Diagnostics) bool {
	if id.IsNull() {
		return true
	}
	if id.IsUnknown() || !validID(id.ValueString()) {
		d.AddAttributeError(path.Root("request_id"), "Invalid directory request ID", "Supply a known nonzero canonical lowercase UUID or omit request_id.")
		return false
	}
	return true
}

// Control may replay a historical 201 receipt even after the object was
// deleted or edited. Never adopt it, or deactivate an account, on that basis.
func verifyDirectoryReceipt(d *diag.Diagnostics, id string, matches bool, err error) bool {
	if err == nil && matches {
		return true
	}
	detail := "Control returned an earlier creation receipt for " + id + ". Verify the current object before importing it. Use a fresh request_id for an intentional new creation."
	if err != nil {
		detail = "Unable to confirm creation receipt " + id + ". " + err.Error() + ". Verify the object before retrying with the same request_id or importing it."
	}
	d.AddError("Unconfirmed directory creation", detail)
	return false
}

func directoryCreateDiagnostic(d *diag.Diagnostics, operation string, err error) {
	var api *client.APIError
	if errors.As(err, &api) && api.StatusCode == 409 && api.Code == "idempotency_key_reused" {
		d.AddAttributeError(path.Root("request_id"), "OnPager request ID already used", api.Error()+". Inspect the original object and import it if appropriate. Local user creation cannot be replayed. Use a fresh request_id only for a different intentional creation.")
		return
	}
	apiDiagnostic(d, operation, err)
}
