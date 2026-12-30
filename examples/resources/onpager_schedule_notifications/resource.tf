resource "onpager_schedule_notifications" "example" {
  team_id            = var.team_id
  schedule_id        = var.schedule_id
  oncall_channel_ids = [var.team_channel_id]
  zone               = "Europe/Berlin"
  time               = "17:00"
  tomorrow           = false
  week               = false
  weekday            = 5
  gaps_only          = true
  coverage           = "rotations"
  minimum            = 1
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
