resource "onpager_schedule_handover" "example" {
  team_id            = var.team_id
  schedule_id        = var.schedule_id
  oncall_channel_ids = [var.team_channel_id]
  enabled            = false
}

variable "team_id" {
  description = "UUID of the team that owns the schedule and channel."
  type        = string
}

variable "schedule_id" {
  description = "Schedule UUID."
  type        = string
}

variable "team_channel_id" {
  description = "UUID of a team channel with oncall enabled."
  type        = string
}
