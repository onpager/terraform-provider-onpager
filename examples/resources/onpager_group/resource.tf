resource "onpager_group" "example" {
  request_id  = var.create_request_id
  key         = "operations"
  name        = "Operations"
  description = "Operators with explicitly assigned access."
}

variable "create_request_id" {
  description = "Optional UUID for a single creation. Keep it stable on retry and change it for replacement."
  type        = string
  default     = null
}
