package httpapi

import "github.com/gofiber/fiber/v3"

func ticketReadPermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.AgentID == nil && !p.User.IsInstallerUser && p.Can("can_manage_tickets") {
		return c.Next()
	}
	return serviceReadPermission(c)
}

func ticketWritePermission(c fiber.Ctx) error {
	p := principal(c)
	if p.User.AgentID == nil && !p.User.IsInstallerUser && p.Can("can_manage_tickets") {
		return c.Next()
	}
	return inventoryWritePermission(c)
}

func serviceRecordReadPermission(c fiber.Ctx) error {
	if c.Params("kind") == "tickets" {
		return ticketReadPermission(c)
	}
	return serviceReadPermission(c)
}

func serviceRecordWritePermission(c fiber.Ctx) error {
	if c.Params("kind") == "tickets" {
		return ticketWritePermission(c)
	}
	return inventoryWritePermission(c)
}
