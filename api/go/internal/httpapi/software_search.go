package httpapi

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

const softwareSearchLimit = 1000

type softwareMatch struct {
	AgentID     string     `json:"agent_id"`
	Hostname    string     `json:"hostname"`
	Client      string     `json:"client"`
	Site        string     `json:"site"`
	LastSeen    *time.Time `json:"last_seen"`
	Name        string     `json:"name"`
	Version     string     `json:"version"`
	Publisher   string     `json:"publisher"`
	InstallDate string     `json:"install_date"`
	Outdated    bool       `json:"outdated" gorm:"-"`
}

// readSoftwareSearch searches the stored software inventory of every agent in
// the caller's scope, so fleet questions need neither online agents nor shell access.
func (s *Server) readSoftwareSearch(c fiber.Ctx) error {
	name := strings.TrimSpace(c.Query("name"))
	if len([]rune(name)) < 2 || len(name) > 100 {
		return fiber.NewError(400, "Suchbegriff mit 2 bis 100 Zeichen angeben.")
	}
	pattern := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(name) + "%"
	query := s.DB.WithContext(c.Context()).
		Table("software_installedsoftware w CROSS JOIN LATERAL jsonb_array_elements(w.software) e").
		Joins("JOIN agents_agent a ON a.id=w.agent_id JOIN clients_site s ON s.id=a.site_id JOIN clients_client cl ON cl.id=s.client_id").
		Where(`e->>'name' ILIKE ?`, pattern)
	if client := strings.TrimSpace(c.Query("client")); client != "" {
		query = query.Where("cl.name ILIKE ?", client)
	}
	matches := []softwareMatch{}
	err := agentScope(query, c).Select(`a.agent_id, a.hostname, cl.name AS client, s.name AS site, a.last_seen,
 e->>'name' AS name, COALESCE(e->>'version','') AS version, COALESCE(e->>'publisher','') AS publisher, COALESCE(e->>'install_date','') AS install_date`).
		Order("e->>'name', a.hostname").Limit(softwareSearchLimit + 1).Scan(&matches).Error
	if err != nil {
		return err
	}
	truncated := len(matches) > softwareSearchLimit
	if truncated {
		matches = matches[:softwareSearchLimit]
	}
	return c.JSON(softwareSearchResult(name, matches, truncated))
}

func softwareSearchResult(query string, matches []softwareMatch, truncated bool) fiber.Map {
	newest := map[string]string{}
	installs := map[string]int{}
	for _, m := range matches {
		installs[m.Name]++
		if compareVersions(m.Version, newest[m.Name]) > 0 {
			newest[m.Name] = m.Version
		}
	}
	outdated := map[string]int{}
	for i := range matches {
		m := &matches[i]
		m.Outdated = compareVersions(m.Version, newest[m.Name]) < 0
		if m.Outdated {
			outdated[m.Name]++
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Name != matches[j].Name {
			return matches[i].Name < matches[j].Name
		}
		return compareVersions(matches[i].Version, matches[j].Version) < 0
	})
	products := []fiber.Map{}
	for name, n := range installs {
		products = append(products, fiber.Map{"name": name, "newest_version": newest[name], "installs": n, "outdated": outdated[name]})
	}
	sort.Slice(products, func(i, j int) bool { return products[i]["name"].(string) < products[j]["name"].(string) })
	return fiber.Map{"query": query, "count": len(matches), "truncated": truncated, "products": products, "matches": matches}
}

var versionPart = regexp.MustCompile(`\d+`)

// compareVersions orders dotted versions numerically ("15.9" < "15.10"); an
// empty version sorts lowest. Non-numeric suffixes are ignored.
func compareVersions(a, b string) int {
	pa, pb := versionPart.FindAllString(a, 8), versionPart.FindAllString(b, 8)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		} else {
			x = -1
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		} else {
			y = -1
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
