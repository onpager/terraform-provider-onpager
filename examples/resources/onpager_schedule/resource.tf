resource "onpager_schedule" "example" {
  team_id          = var.team_id
  name             = "Operations"
  enabled          = true
  work_calendar_id = var.work_calendar_id
  calendar_usage   = "working_hours"
}

variable "work_calendar_id" {
  description = "Optional work calendar UUID from the owning team."
  type        = string
  default     = null
}

variable "team_id" {
  description = "Existing active owning team UUID."
  type        = string
}
