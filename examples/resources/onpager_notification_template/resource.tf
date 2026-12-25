resource "onpager_notification_template" "example" {
  type              = "alert_direct"
  delivery_provider = "telegram"
  language          = "en"
  format            = "telegram_html"
  body              = "Alert: {{.Alert.Title | escape}}"
}

resource "onpager_notification_template" "bundle" {
  type              = "alert_bundle"
  delivery_provider = "zvonok"
  language          = "en"
  format            = "plain"
  body              = "Active alerts for {{ .Bundle.TeamName }}: {{ .Bundle.AlertCount }}"
}
