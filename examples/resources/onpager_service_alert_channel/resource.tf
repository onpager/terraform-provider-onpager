resource "onpager_service_alert_channel" "example" {
  service_id      = var.service_id
  team_channel_id = var.team_channel_id
}

variable "service_id" {
  description = "UUID of the active service."
  type        = string
}

variable "team_channel_id" {
  description = "UUID of an available channel in the service owner's team catalog."
  type        = string
}
