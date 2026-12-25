resource "onpager_team_agent_scenario_override" "example" {
  team_id     = var.team_id
  scenario_id = var.scenario_id
  prompt      = "Compare query latency with connection pool usage and report missing evidence."
}

variable "team_id" {
  type        = string
  description = "UUID of the team that owns the assigned profile."
}

variable "scenario_id" {
  type        = string
  description = "UUID of an enabled, customizable scenario assigned to the team's enabled profile."
}
