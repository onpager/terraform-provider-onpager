resource "onpager_work_calendar" "example" {
  team_id       = var.team_id
  name          = "Office hours"
  calendar_zone = "Europe/Berlin"

  base_schedule = {
    MO = [{ start = "09:00", end = "17:00" }]
    TU = [{ start = "09:00", end = "17:00" }]
    WE = [{ start = "09:00", end = "17:00" }]
    TH = [{ start = "09:00", end = "17:00" }]
    FR = [{ start = "09:00", end = "17:00" }]
    SA = []
    SU = []
  }

  working_weekend_schedule = {
    SA = [{ start = "09:00", end = "15:00" }]
    SU = []
  }

  inherit_production_calendar = true
  production_country_code     = "RU"
  shorten_minutes             = 60
}

variable "team_id" {
  description = "Existing owning team UUID."
  type        = string
}
