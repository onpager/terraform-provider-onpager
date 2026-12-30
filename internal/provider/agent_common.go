package provider

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// An unconfirmed create cannot be adopted automatically. The next create
// would generate another UUID, so give the operator a way to find the first.
func uncertainAgentCreate(d *diag.Diagnostics, id string, err error) {
	d.AddError("OnPager creation outcome is unknown", fmt.Sprintf("%s. Check Control for UUID %s before retrying. If the object was created, verify its configuration and import it into Terraform. A new create will use a different UUID.", err, id))
}
