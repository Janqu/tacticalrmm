package httpapi

import (
	"fmt"
	"net/url"
)

func executeMCPArticle(name string, a map[string]any, call mcpAPICall) (any, error) {
	collection := "/service_desk/articles/"
	article := collection
	if a["article_id"] != nil {
		article += url.PathEscape(fmt.Sprint(a["article_id"])) + "/"
	}
	switch name {
	case "list_articles":
		query := url.Values{}
		for arg, key := range map[string]string{"search": "search", "client_id": "client", "site_id": "site", "category": "category", "tag": "tag", "uncategorized": "uncategorized", "sort": "sort", "page": "page"} {
			if value := a[arg]; value != nil {
				query.Set(key, fmt.Sprint(value))
			}
		}
		return call("GET", collection, query, nil)
	case "get_article":
		return call("GET", article, nil, nil)
	case "list_article_revisions":
		query := url.Values{}
		if a["page"] != nil {
			query.Set("page", fmt.Sprint(a["page"]))
		}
		return call("GET", article+"revisions/", query, nil)
	case "get_article_revision":
		return call("GET", article+"revisions/"+url.PathEscape(fmt.Sprint(a["revision"]))+"/", nil, nil)
	case "create_article":
		body := mcpFields(a, "site_id title body body_format category tags portal_visible portal_client_ids portal_site_ids portal_agent_ids article_software_name")
		body["status"], body["priority"] = "open", "normal"
		return call("POST", collection, nil, body)
	case "update_article":
		current, err := call("GET", article, nil, nil)
		if err != nil {
			return nil, err
		}
		response, ok := current.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid article response")
		}
		record, ok := response["record"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Invalid article response")
		}
		body := mcpFields(record, "site_id title body body_format category tags portal_visible portal_client_ids portal_site_ids portal_agent_ids article_software_name status priority")
		for key, value := range a["changes"].(map[string]any) {
			body[key] = value
		}
		body["expected_version"] = a["expected_version"]
		return call("PUT", article, nil, body)
	default:
		return nil, fmt.Errorf("Unknown MCP article tool")
	}
}
