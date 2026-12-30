variable "pachca_bot_id" {
  type        = string
  description = "UUID of an enabled Pachca bot in OnPager."
}

variable "pachca_account_id" {
  type        = string
  description = "The bot's addressing_scope_id in Pachca."
}

resource "onpager_delivery_target" "ops_alerts" {
  channel_id = var.pachca_bot_id
  snapshot_json = jsonencode({
    BotID       = var.pachca_bot_id
    Scope       = { Kind = "bot_account", ID = var.pachca_account_id }
    Kind        = "conversation"
    ChannelName = "ops-alerts"
  })
}
