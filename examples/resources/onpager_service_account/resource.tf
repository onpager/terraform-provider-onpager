resource "onpager_service_account" "example" {
  request_id   = var.create_request_id
  display_name = "Configuration automation"
  active       = true
  # Omitted owner_team_id selects tenant-level management.
  # No roles or tokens are created by this resource.
}

variable "create_request_id" {
  description = "Optional UUID for a single creation. Keep it stable on retry and change it for replacement."
  type        = string
  default     = null
}
