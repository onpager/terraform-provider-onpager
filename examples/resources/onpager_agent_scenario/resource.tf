resource "onpager_agent_scenario" "example" {
  name         = "database_latency"
  enabled      = true
  customizable = true
  profiles     = [var.profile_id]
  prompt       = "Identify the first slow database call and cite the supporting evidence."
  chat_mode    = "off"
}

variable "profile_id" {
  type        = string
  description = "UUID of an enabled investigation profile."
}
