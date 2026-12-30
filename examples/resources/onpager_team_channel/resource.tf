resource "onpager_team_channel" "example" {
  team_id = var.team_id
  label   = "Primary alerts"
  alerts  = true
  oncall  = true

  address = {
    bot_id  = var.telegram_bot_id
    scope   = { kind = "bot_account", id = var.telegram_account_id }
    chat_id = var.telegram_chat_id
    kind    = "chat"
  }
}

variable "team_id" {
  description = "UUID of the team that owns the channel."
  type        = string
}

variable "telegram_bot_id" {
  description = "UUID of an enabled Telegram bot in OnPager."
  type        = string
}

variable "telegram_account_id" {
  description = "The bot's addressing_scope_id after its runtime starts."
  type        = string
}

variable "telegram_chat_id" {
  description = "Negative Telegram group ID as a string."
  type        = string
  sensitive   = true
}
