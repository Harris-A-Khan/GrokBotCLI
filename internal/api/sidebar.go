package api

import (
	"context"

	"gb/internal/box"
)

type SidebarSection struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	AgentIDs []string `json:"agentIds"`
}

type Sidebar struct {
	Pinned   []string
	Sections []SidebarSection
}

func (a *API) Sidebar(ctx context.Context) (Sidebar, error) {
	if a.UsesGatewayOverride() {
		var settings struct {
			PinnedAgentIDs  []string         `json:"pinnedAgentIds"`
			SidebarSections []SidebarSection `json:"sidebarSections"`
		}
		err := a.Call(ctx, "getHostSettings", nil, &settings)
		return Sidebar{Pinned: settings.PinnedAgentIDs, Sections: settings.SidebarSections}, err
	}
	var response struct {
		Settings struct {
			PinnedAgents struct {
				AgentIDs []string `json:"agentIds"`
			} `json:"pinnedAgents"`
			SidebarSections struct {
				Sections []SidebarSection `json:"sections"`
			} `json:"sidebarSections"`
		} `json:"settings"`
	}
	const method = "aiserver.v1.GrokBotService/GetGrokBotUserRuntimeSettings"
	err := box.Backend(ctx, a.P, method, struct{}{}, &response)
	return Sidebar{
		Pinned: response.Settings.PinnedAgents.AgentIDs, Sections: response.Settings.SidebarSections.Sections,
	}, err
}
