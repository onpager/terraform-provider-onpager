resource "onpager_integration" "example" {
  name        = "Metrics"
  source_kind = "alertmanager"

  polling = {
    enabled                = false
    base_url               = "https://alertmanager.example.test"
    receivers              = ["oncall"]
    respect_route_schedule = true
  }
}
