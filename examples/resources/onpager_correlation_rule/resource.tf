resource "onpager_correlation_rule" "example" {
  name             = "Database alerts by cluster"
  all_integrations = true
  expression       = "labels['component'] == 'database'"
  fields           = ["cluster", "database.id"]
  window_minutes   = 15
  enabled          = false

  grouping_enabled     = true
  grouping_max_minutes = 60
  grouping_priority    = 10
}
