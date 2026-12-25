resource "onpager_production_calendar_year" "example" {
  country_code = "RU"
  year         = 2028
  weekend_days = [6, 7]
  manual_days = {
    "2028-02-29" = "shortened"
  }
}
