package provider

import (
	"crypto/rand"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
)

// Agent configuration IDs are assigned by the caller when creating revision 0.
func newAgentID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// An unconfirmed create cannot be adopted automatically. The next create
// would generate another UUID, so give the operator a way to find the first.
func uncertainAgentCreate(d *diag.Diagnostics, id string, err error) {
	d.AddError("OnPager creation outcome is unknown", fmt.Sprintf("%s. Check Control for UUID %s before retrying. If the object was created, verify its configuration and import it into Terraform. A new create will use a different UUID.", err, id))
}
