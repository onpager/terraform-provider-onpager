package provider

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func samePollingOrigin(a, b string) bool {
	port := func(u *url.URL) string {
		if u.Port() != "" {
			return u.Port()
		}
		if u.Scheme == "https" {
			return "443"
		}
		return "80"
	}
	x, err := url.Parse(a)
	if err != nil || x.Hostname() == "" {
		return false
	}
	y, err := url.Parse(b)
	return err == nil && x.Scheme == y.Scheme && strings.ToLower(x.Hostname()) == strings.ToLower(y.Hostname()) && port(x) == port(y)
}

// Match Control's normalization while retaining the configured spelling in state.
func canonicalPollingURL(base string) string {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return ""
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String()
}

func pollingAPISuffix(kind, base string) bool {
	suffix := "/api/v2/alerts"
	if kind == "prometheus" {
		suffix = "/api/v1/alerts"
	} else if kind != "alertmanager" {
		return false
	}
	return strings.HasSuffix(canonicalPollingURL(base), suffix)
}

// A credential already in state is not permission to send it to a new host.
// The marker is local to Terraform. Control only receives the explicit value.
func pollingWriteSecret(old, next types.Object, kind string, planning, creating bool, d *diag.Diagnostics) bool {
	if next.IsNull() {
		return false
	}
	p := path.Root("polling")
	unknown := func() {
		if !planning {
			d.AddAttributeError(p, "Incomplete polling settings", "Resolve the polling address, authentication and credentials before applying.")
		}
	}
	if next.IsUnknown() {
		unknown()
		return false
	}
	a := next.Attributes()
	url := a["base_url"].(types.String)
	auth := a["auth_kind"].(types.String)
	version := a["credential_version"].(types.Int64)
	if url.IsUnknown() || auth.IsUnknown() || version.IsUnknown() {
		unknown()
		return false
	}
	if pollingAPISuffix(kind, url.ValueString()) {
		d.AddAttributeError(p.AtName("base_url"), "Unexpected alerts API path", "Remove the source API suffix. Control appends the alerts path to the configured base URL.")
	}
	if !version.IsNull() && (version.ValueInt64() < 1 || auth.ValueString() == "none") {
		d.AddAttributeError(p.AtName("credential_version"), "Invalid polling credential version", "Use a positive integer only with Basic or Bearer authentication.")
	}
	field := "token"
	switch auth.ValueString() {
	case "basic":
		field = "password"
	case "bearer":
	default:
		return false
	}
	secret := a[field].(types.String)
	if secret.IsUnknown() {
		unknown()
		return false
	}
	before := old.Attributes()
	sameAuth := !old.IsNull() && !old.IsUnknown() && auth.Equal(before["auth_kind"])
	force := !version.IsNull() && (!sameAuth || !version.Equal(before["credential_version"]))
	// An omitted block on an existing integration hides retained, disabled
	// settings. Control alone can verify whether it can reuse that secret.
	if old.IsNull() && !creating && !force && secret.IsNull() {
		return false
	}
	if (force || !sameAuth || creating) && secret.IsNull() {
		d.AddAttributeError(p.AtName(field), "Missing polling credential", "Supply the credential when configuring authentication or changing credential_version. A Basic password may be an explicit empty string.")
		return false
	}
	if !sameAuth || force || !secret.IsNull() && !secret.Equal(before[field]) {
		return true
	}
	if !samePollingOrigin(before["base_url"].(types.String).ValueString(), url.ValueString()) {
		d.AddAttributeError(p.AtName(field), "Confirm credentials for the new polling address", "Changing the scheme, host or effective port requires a new credential. To explicitly reuse the configured value, supply it and set or change polling.credential_version.")
	}
	return false
}

// When a refresh drops a known credential, its old value is no longer
// available for comparison. Keep only the authorized origin and local marker
// across subsequent reads until Terraform commits a new polling declaration.
const pollingDriftKey = "polling_credential_origin"

type pollingOrigin struct {
	Origin  string
	Version int64
}

func rememberPollingDrift(ctx context.Context, data interface {
	SetKey(context.Context, string, []byte) diag.Diagnostics
}, old, current types.Object, d *diag.Diagnostics) {
	if d.HasError() || old.IsNull() || old.IsUnknown() {
		return
	}
	before := old.Attributes()
	if before["token"].IsNull() && before["password"].IsNull() {
		return
	}
	if !current.IsNull() && !current.IsUnknown() {
		after := current.Attributes()
		if !after["token"].IsNull() || !after["password"].IsNull() {
			return
		}
	}
	u, err := url.Parse(before["base_url"].(types.String).ValueString())
	if err != nil || u.Hostname() == "" {
		d.AddError("Invalid polling credential origin", "Unable to verify the address previously associated with the polling credential.")
		return
	}
	origin := url.URL{Scheme: u.Scheme, Host: u.Host}
	raw, _ := json.Marshal(pollingOrigin{Origin: origin.String(), Version: before["credential_version"].(types.Int64).ValueInt64()})
	d.Append(data.SetKey(ctx, pollingDriftKey, raw)...)
}

func checkPollingOrigin(ctx context.Context, data interface {
	GetKey(context.Context, string) ([]byte, diag.Diagnostics)
}, next types.Object, d *diag.Diagnostics) {
	raw, diags := data.GetKey(ctx, pollingDriftKey)
	d.Append(diags...)
	if d.HasError() || len(raw) == 0 {
		return
	}
	var old pollingOrigin
	if json.Unmarshal(raw, &old) != nil || old.Origin == "" {
		d.AddError("Invalid polling credential origin", "Unable to verify the address previously associated with the polling credential.")
		return
	}
	a := next.Attributes()
	version := a["credential_version"].(types.Int64)
	if !samePollingOrigin(old.Origin, a["base_url"].(types.String).ValueString()) && (version.IsNull() || version.ValueInt64() == old.Version) {
		d.AddAttributeError(path.Root("polling").AtName("credential_version"), "Confirm credentials for the new polling address", "The polling configuration changed outside Terraform. To send a credential to another origin, set or change polling.credential_version with the configured secret.")
	}
}
