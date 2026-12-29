resource "onpager_oidc_group_mapping" "example" {
  request_id    = var.create_request_id
  group_id      = var.group_id
  provider_slug = "primary"
  issuer        = "https://identity.example.invalid"
  client_id     = "onpager"
  external_key  = "Operations"
}

variable "group_id" {
  description = "Existing custom group UUID; each resource manages one explicit local mapping."
  type        = string
}

variable "create_request_id" {
  description = "Optional UUID for a single creation. Keep it stable on retry and change it for replacement."
  type        = string
  default     = null
}
