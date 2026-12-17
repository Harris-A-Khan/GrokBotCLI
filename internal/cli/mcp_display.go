package cli

import (
	"context"
	"strconv"

	"gb/internal/api"
	"gb/internal/box"
)

// The desktop app builds its display list from the dashboard. Newer gateways
// no longer expose getMcpState. Keep management operations on their own API.
type dashboardMCP struct {
	ID                         int
	Name                       string
	PluginID                   string
	PluginDisplayName          string
	ServerIdentifier           string
	ServedBy                   string
	Type                       string
	Enabled                    bool
	IsTeamServer               bool
	DisabledByTeamAdminPolicy  bool
	UserHasAccessToken         bool
	HasStaticCredentialHeaders bool
	Accounts                   []struct {
		AccountKey, ServerIdentifier string
		UserHasAccessToken           bool
	}
}

func displayServers(ctx context.Context, x *api.API) ([]mcpServer, error) {
	if !x.UsesGatewayOverride() {
		var result struct{ Servers []dashboardMCP }
		if err := box.Backend(ctx, x.P, "aiserver.v1.DashboardService/GetAvailableMcpServers", struct{}{}, &result); err == nil {
			var rows []mcpServer
			for _, s := range result.Servers {
				rows = append(rows, s.displayRows()...)
			}
			return rows, nil
		}
	}
	return mcpState(ctx, x)
}

func (s dashboardMCP) displayRows() []mcpServer {
	if s.DisabledByTeamAdminPolicy || !s.Enabled {
		return nil
	}
	id := strconv.Itoa(s.ID)
	if s.ServedBy == "MCP_SERVED_BY_GROK" {
		if s.ServerIdentifier == "" {
			return nil
		}
		id = "grok:" + s.ServerIdentifier
	}
	name := s.PluginDisplayName
	if name == "" {
		name = s.Name
	}
	base := mcpServer{
		ID: id, Name: name, PluginID: s.PluginID, ServerIdentifier: s.ServerIdentifier,
		Transport: s.Type, IsTeamServer: s.IsTeamServer, Status: "connected",
	}
	if len(s.Accounts) == 0 {
		if !s.UserHasAccessToken && !s.HasStaticCredentialHeaders {
			return nil
		}
		return []mcpServer{base}
	}
	var rows []mcpServer
	for _, a := range s.Accounts {
		if !a.UserHasAccessToken {
			continue
		}
		row := base
		row.AccountKey = a.AccountKey
		if a.ServerIdentifier != "" {
			row.ServerIdentifier = a.ServerIdentifier
		}
		rows = append(rows, row)
	}
	return rows
}
