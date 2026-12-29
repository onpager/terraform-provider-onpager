variable "initial_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "onpager_user" "example" {
  request_id   = var.create_request_id
  display_name = "Example user"
  login        = "example-user"
  email        = "example-user@example.invalid"
  active       = true

  initial_password                 = var.initial_password
  initial_password_change_required = true
}

variable "create_request_id" {
  description = "Optional UUID for a single creation. Keep it stable on retry and change it for replacement."
  type        = string
  default     = null
}
