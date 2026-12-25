package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

type integerRange struct{ min, max int64 }

func (v integerRange) Description(context.Context) string {
	return fmt.Sprintf("Use an integer from %d through %d.", v.min, v.max)
}
func (v integerRange) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }
func (v integerRange) ValidateInt64(ctx context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if n := req.ConfigValue.ValueInt64(); n < v.min || n > v.max {
		resp.Diagnostics.AddAttributeError(req.Path, "Integer outside the allowed range", v.Description(ctx))
	}
}
