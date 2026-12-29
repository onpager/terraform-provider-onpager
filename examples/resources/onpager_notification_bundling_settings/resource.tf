resource "onpager_notification_bundling_settings" "example" {
  enabled              = true
  bot_threshold        = 8
  bot_window_seconds   = 45
  bot_repeat_seconds   = 900
  voice_window_seconds = 120
  voice_repeat_seconds = 1800
  max_rows             = 5
}
