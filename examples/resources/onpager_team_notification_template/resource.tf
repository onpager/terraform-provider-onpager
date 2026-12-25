resource "onpager_team_notification_template" "example" {
  team_id           = "11111111-1111-4111-8111-111111111111"
  type              = "alert_direct"
  delivery_provider = "telegram"
  language          = "en"
  format            = "telegram_html"
  body              = "Alert: {{.Alert.Title | escape}}"
}

resource "onpager_team_notification_template" "reminder" {
  team_id           = "11111111-1111-4111-8111-111111111111"
  type              = "schedule_reminder"
  delivery_provider = "telegram"
  language          = "en"
  format            = "telegram_html"
  body              = "Your shift on {{ .Schedule.ScheduleName | escape }} starts at {{ .Schedule.From | escape }}."
}
