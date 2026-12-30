variable "bot_token" {
  type      = string
  sensitive = true
}

resource "onpager_bot" "example" {
  messenger      = "telegram"
  display_name   = "Alert bot"
  enrollment_url = "https://t.me/example_bot"
  enabled        = false

  configuration = {
    mode     = "polling"
    base_url = "http://mock:8080/telegram"
  }

  secrets = {
    token = {
      action = "replace"
      value  = var.bot_token
    }
  }

  # Telegram discovers addressing_scope_id after an enabled runtime starts.
  # Use onpager_bot.example.id as address.bot_id in a team channel.
}

variable "mattermost_credentials" {
  type = object({
    token         = string
    action_secret = string
    slash_secret  = string
  })
  sensitive = true
}

resource "onpager_bot" "mattermost" {
  messenger           = "mattermost"
  display_name        = "Mattermost notifications"
  addressing_scope_id = "example-team-id"
  enabled             = false
  configuration       = { base_url = "https://mattermost.example.invalid" }

  secrets = {
    token         = { action = "replace", value = var.mattermost_credentials.token }
    action_secret = { action = "replace", value = var.mattermost_credentials.action_secret }
    slash_secret  = { action = "replace", value = var.mattermost_credentials.slash_secret }
  }
}

output "mattermost_slash_url" {
  value = onpager_bot.mattermost.slash_url
}
