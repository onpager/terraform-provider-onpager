variable "mcp_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "onpager_agent_mcp_server" "example" {
  name          = "obs"
  url           = "https://mcp.example.invalid/mcp"
  enabled       = false
  token         = var.mcp_token
  token_version = 1

  tools = [
    {
      name        = "logs"
      description = "Search logs for a time range."
      fixed_json  = jsonencode({ limit = 50 })
    }
  ]
}
