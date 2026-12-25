resource "onpager_work_calendar_entry" "example" {
  team_id       = var.team_id
  calendar_id   = var.calendar_id
  calendar_zone = var.calendar_zone
  name          = "Maintenance"
  effect        = "non_working"
  rule_type     = "weekly"
  weekdays      = ["MO", "WE"]
  start_date    = "2027-01-01"
  end_date      = "2027-12-31"

  clock = {
    start_time       = "09:00:00"
    duration_seconds = 3600
  }
}

variable "team_id" {
  description = "Existing owning team UUID."
  type        = string
}

variable "calendar_id" {
  description = "Existing work calendar UUID in this team."
  type        = string
}

variable "calendar_zone" {
  description = "Current IANA zone of the parent calendar, for example Europe/Berlin."
  type        = string
}
