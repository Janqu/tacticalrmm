package httpapi

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
)

func executeMCPFloorplan(name string, a map[string]any, call mcpAPICall) (any, error) {
	const collection = "/qdt_inventory/plans/"
	plan := collection + url.PathEscape(fmt.Sprint(a["plan_id"])) + "/"
	switch name {
	case "list_inventory_floorplans":
		return call("GET", collection, url.Values{"site": {fmt.Sprint(a["site_id"])}}, nil)
	case "get_inventory_floorplan":
		return call("GET", plan, nil, nil)
	case "create_inventory_floorplan":
		body := mcpFields(a, "name building width height")
		body["site"] = a["site_id"]
		return call("POST", collection, nil, body)
	case "update_inventory_floorplan", "create_inventory_room", "update_inventory_room":
		current, err := call("GET", plan, nil, nil)
		if err != nil {
			return nil, err
		}
		body, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid floor plan response")
		}
		body["expected_version"] = a["expected_version"]
		if name == "update_inventory_floorplan" {
			maps.Copy(body, a["changes"].(map[string]any))
		} else {
			rooms, ok := body["rooms"].([]any)
			if !ok && body["rooms"] != nil {
				return nil, fmt.Errorf("Invalid floor plan rooms")
			}
			index := slices.IndexFunc(rooms, func(item any) bool {
				room, _ := item.(map[string]any)
				return room["id"] == a["room_id"]
			})
			if name == "create_inventory_room" {
				if index >= 0 {
					return nil, fmt.Errorf("Room ID already exists in this floor plan")
				}
				room := mcpFields(a, "name number x y width height")
				room["id"] = a["room_id"]
				body["rooms"] = append(rooms, room)
			} else {
				if index < 0 {
					return nil, fmt.Errorf("Room not found in this floor plan")
				}
				maps.Copy(rooms[index].(map[string]any), a["changes"].(map[string]any))
			}
		}
		return call("PUT", plan, nil, body)
	default:
		return nil, fmt.Errorf("Unknown MCP floor plan tool")
	}
}
