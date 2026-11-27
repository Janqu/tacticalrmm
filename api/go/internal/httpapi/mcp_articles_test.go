package httpapi

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"
)

func TestMCPArticleRoutes(t *testing.T) {
	args := map[string]any{"article_id": 7, "revision": 2, "page": 3, "search": "vpn", "site_id": 9, "client_id": 8, "sort": "title", "uncategorized": true, "title": "VPN", "body": "Anleitung", "expected_version": 4}
	for _, tc := range []struct{ name, method, path, query string }{
		{"list_articles", "GET", "/service_desk/articles/", "client=8&page=3&search=vpn&site=9&sort=title&uncategorized=true"},
		{"get_article", "GET", "/service_desk/articles/7/", ""},
		{"list_article_revisions", "GET", "/service_desk/articles/7/revisions/", "page=3"},
		{"get_article_revision", "GET", "/service_desk/articles/7/revisions/2/", ""},
		{"create_article", "POST", "/service_desk/articles/", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, err := executeMCPTool(tc.name, args, func(method, path string, query url.Values, body any) (any, error) {
				calls++
				if method != tc.method || path != tc.path || query.Encode() != tc.query {
					t.Fatalf("got %s %s %s", method, path, query.Encode())
				}
				if tc.name == "create_article" {
					payload := body.(map[string]any)
					if payload["title"] != "VPN" || payload["status"] != "open" || payload["priority"] != "normal" || payload["portal_visible"] != nil {
						t.Fatalf("unexpected create body: %#v", payload)
					}
				}
				return map[string]bool{"ok": true}, nil
			})
			if err != nil || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
	var got map[string]any
	args["changes"] = map[string]any{"title": "VPN neu"}
	_, err := executeMCPTool("update_article", args, func(method, path string, query url.Values, body any) (any, error) {
		if method == "GET" {
			return map[string]any{"record": map[string]any{"site_id": 9, "title": "VPN", "body": "Anleitung", "body_format": "markdown", "category": "Netz", "tags": []any{"vpn"}, "portal_visible": true, "portal_client_ids": []any{1}, "article_software_name": "VPN Client", "status": "open", "priority": "normal"}}, nil
		}
		if method != "PUT" || path != "/service_desk/articles/7/" {
			t.Fatalf("unexpected update %s %s", method, path)
		}
		got = body.(map[string]any)
		return map[string]bool{"ok": true}, nil
	})
	if err != nil || got["title"] != "VPN neu" || got["body"] != "Anleitung" || got["portal_visible"] != true || !reflect.DeepEqual(got["portal_client_ids"], []any{1}) || got["expected_version"] != 4 {
		t.Fatalf("partial update lost article fields: %#v, %v", got, err)
	}
	var definitions []mcpToolDefinition
	if err := json.Unmarshal(mcpCatalogJSON, &definitions); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, definition := range definitions {
		seen[definition.Name] = true
		if _, err := definition.InputSchema.Resolve(nil); err != nil {
			t.Fatalf("schema %s: %v", definition.Name, err)
		}
	}
	for _, name := range []string{"list_articles", "get_article", "list_article_revisions", "get_article_revision", "create_article", "update_article"} {
		if !seen[name] {
			t.Fatalf("missing MCP article tool %s", name)
		}
	}
}
