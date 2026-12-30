# Terraform Provider for OnPager

The OnPager provider manages configuration through the OnPager Control API.
Provider source: `onpager/onpager`.

## Requirements

- Terraform >= 1.11.0 and < 2.0.0.
- An accessible OnPager Control endpoint.
- A user personal access token or service-account bearer token with the native
  permissions required by the selected resources and data sources.

## Configuration

```hcl
terraform {
  required_version = ">= 1.11.0, < 2.0.0"
  required_providers {
    onpager = {
      source = "onpager/onpager"
    }
  }
}

variable "onpager_endpoint" {
  type = string
}

variable "onpager_token" {
  type      = string
  sensitive = true
}

provider "onpager" {
  endpoint = var.onpager_endpoint
  token    = var.onpager_token
  timezone = "Europe/Moscow"
}
```

Declare `onpager_token` as a sensitive input variable. Omitted or `null` provider
arguments use `ONPAGER_ENDPOINT` and `ONPAGER_TOKEN`. Explicit arguments take
precedence. The endpoint is the Control base URL, including any reverse-proxy
prefix; resource requests append `/v1`.

Optional `timezone` sets the `Onpager-Timezone` request header. The API interprets
local datetime input; explicit timestamp offsets continue to identify absolute
instants. See [authentication](docs/guides/authentication.md) for environment
configuration, Vault integration and timezone semantics.

## Documentation

- [Provider reference](docs/index.md)
- [Getting started](docs/guides/getting-started.md)
- [Authentication and permissions](docs/guides/authentication.md)
- [Lifecycle and state](docs/guides/lifecycle.md)
- [Suppression and enrichment](docs/guides/suppression-enrichment.md)
- [Glossary](docs/guides/glossary.md)
- [Resource reference](docs/resources)
- [Data source reference](docs/data-sources)
- [Examples](examples)

The provider includes 51 resources and seven data sources. Reference schemas are
built from the provider with `tfplugindocs`; templates contain lifecycle,
permissions and import contracts.

[Correlation rules](docs/resources/correlation_rule.md) group related alerts
using fixed or sliding windows. [Notification bundling](docs/resources/notification_bundling_settings.md)
combines automatic bot messages and voice calls during bursts. The
[tenant time zone](docs/resources/time_settings.md) sets a shared default
independently of the provider's request timezone.

[Investigation settings](docs/guides/investigations.md) connect shared MCP
servers, agent profiles, scenarios and team instructions. The
[combined example](examples/agent-configuration) uses write-only credentials
and limits the profile to one approved history tool.

[Local users](docs/resources/user.md) support creation with a write-only initial
password, metadata updates, activation and UUID import. Destroy deactivates the
user and revokes sessions/PATs; identity and history are retained.

[Production calendar years](docs/resources/production_calendar_year.md) manage
the weekend pattern and manual dates independently of synchronized source data.
Work calendars and rotations require Control with declaration endpoints for
calendar-local settings and retirement of individual rotations and overrides.

[Routing settings](docs/resources/routing_settings.md) own the tenant's fallback
recipient. [Team responder policies](docs/resources/team_responder_policy.md)
publish exact-importance fanout or chain snapshots, while
[guard policies](docs/resources/team_responder_guard_policy.md) manage explicit
per-team pending-request limits. Their destroy operations clear only the owned
setting or override.

Register a shared address with a [team channel](docs/resources/team_channel.md).
Use its UUID in a [service binding](docs/resources/service_alert_channel.md),
[schedule handover](docs/resources/schedule_handover.md) or
[schedule summaries](docs/resources/schedule_notifications.md).

## Development

See [CONTRIBUTING.md](CONTRIBUTING.md) for tool requirements, local provider
installation, test commands and documentation generation.

```sh
task setup
task verify
```

[GitHub Actions](.github/workflows/ci.yml) runs the verification gate and release
packaging checks for pull requests and main-branch pushes. Version tags build
signed draft releases; see [release setup](CONTRIBUTING.md#releases).
