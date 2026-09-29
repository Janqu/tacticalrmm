package httpapi

import (
	"bytes"
	"strings"
	"unicode"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerInventoryTransfer(app *fiber.App) {
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, "/qdt_inventory/export/", s.authenticate, inventoryReadPermission, s.inventoryExport)
}

// Python csv.writer uses CRLF and quotes only delimiters, quotes and line breaks.
// encoding/csv also quotes leading whitespace and rewrites embedded CR with UseCRLF.
func inventoryCSVRow(output *bytes.Buffer, cells []string) {
	for i, cell := range cells {
		if i > 0 {
			output.WriteByte(';')
		}
		trimmed := strings.TrimLeftFunc(cell, func(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f })
		if strings.HasPrefix(cell, "\t") || strings.HasPrefix(cell, "\r") || strings.HasPrefix(cell, "\n") || len(trimmed) > 0 && strings.ContainsRune("=+-@", rune(trimmed[0])) {
			cell = "'" + cell
		}
		if strings.ContainsAny(cell, ";\r\n\"") {
			output.WriteByte('"')
			output.WriteString(strings.ReplaceAll(cell, `"`, `""`))
			output.WriteByte('"')
		} else {
			output.WriteString(cell)
		}
	}
	output.WriteString("\r\n")
}

func (s *Server) inventoryExport(c fiber.Ctx) error {
	db := s.DB.WithContext(c.Context())
	query := inventoryVisibleAssets(db, c).
		Joins("JOIN clients_site x ON x.id=a.site_id JOIN clients_client parent ON parent.id=x.client_id").
		Joins("LEFT JOIN qdt_inventory_deviceprofile p ON p.id=a.profile_id")
	query, invalid := inventoryAssetFilters(query, c)
	if invalid != "" {
		return c.Status(400).JSON(fiber.Map{invalid: "Eine numerische ID ist erforderlich."})
	}
	rows, err := query.Select(`a.inventory_number,a.name,parent.name,x.name,a.category,a.state,COALESCE(p.name,''),a.manufacturer,a.model_name,a.serial_number,a.location,a.assigned_to,COALESCE(a.purchase_date::text,''),COALESCE(a.warranty_until::text,''),COALESCE(a.maintenance_due::text,'')`).Order("a.inventory_number,a.id").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var output bytes.Buffer
	output.WriteString("\ufeff")
	inventoryCSVRow(&output, []string{"Inventarnummer", "Name", "Kunde", "Standort", "Kategorie", "Status", "Profil", "Hersteller", "Modell", "Seriennummer", "Raum", "Zuständig", "Kaufdatum", "Garantieende", "Wartung fällig"})
	cells := make([]string, 15)
	destinations := make([]any, len(cells))
	for i := range cells {
		destinations[i] = &cells[i]
	}
	for rows.Next() {
		if err := rows.Scan(destinations...); err != nil {
			return err
		}
		inventoryCSVRow(&output, cells)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	c.Set("Content-Type", "text/csv; charset=utf-8")
	c.Set("Content-Disposition", `attachment; filename="inventar.csv"`)
	return c.Send(output.Bytes())
}
