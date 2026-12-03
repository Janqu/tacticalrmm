package httpapi

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed mcp_prompts.json
var mcpPromptsJSON []byte

func registerMCPPrompts(server *mcp.Server) {
	var prompts []struct {
		mcp.Prompt
		Body string `json:"body"`
	}
	if err := json.Unmarshal(mcpPromptsJSON, &prompts); err != nil {
		panic(err)
	}
	for _, prompt := range prompts {
		server.AddPrompt(&prompt.Prompt, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			a := req.Params.Arguments
			allowed := map[string]bool{}
			for _, arg := range prompt.Arguments {
				allowed[arg.Name] = true
				if arg.Required && a[arg.Name] == "" {
					return nil, fmt.Errorf("argument %s is required", arg.Name)
				}
			}
			for name, value := range a {
				if !allowed[name] || len(value) > 4096 {
					return nil, fmt.Errorf("invalid prompt argument %s", name)
				}
			}
			prefix := ""
			body := prompt.Body
			switch prompt.Name {
			case "triage_device":
				prefix = fmt.Sprintf("Triage the device '%s' in QDT RMM and report what is wrong.", a["hostname"])
			case "register_snmp_device":
				prefix = fmt.Sprintf("Register the SNMP device at %s in QDT RMM.", a["ip"])
				if a["site_hint"] != "" {
					prefix += " It should belong to: " + a["site_hint"] + "."
				}
			case "find_management_cards":
				prefix = "Find HPE iLO and Dell iDRAC management cards"
				if a["cidr"] != "" {
					prefix += " over " + a["cidr"]
				}
				if a["site_hint"] != "" {
					prefix += " at: " + a["site_hint"]
				}
				prefix += "."
			case "plan_backup":
				prefix = fmt.Sprintf("Plan a backup for the device '%s' in QDT RMM.", a["hostname"])
			case "recover_backup":
				prefix = fmt.Sprintf("Recover data of the device '%s' from its QDT RMM backup.", a["hostname"])
				if a["what"] != "" {
					prefix += " Wanted: " + a["what"] + "."
				}
			case "fleet_health":
				prefix = "Summarise what needs attention across all clients in QDT RMM."
				if a["client_name"] != "" {
					prefix = fmt.Sprintf("Summarise what needs attention for the client '%s' in QDT RMM.", a["client_name"])
					body = "Start with list_clients to resolve the name to a client_id.\n" + body
				}
			}
			return &mcp.GetPromptResult{Description: prompt.Description, Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: prefix + "\n\n" + body}}}}, nil
		})
	}
}
