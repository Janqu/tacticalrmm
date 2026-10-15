package httpapi

import (
	"encoding/json"
	"strings"

	"github.com/gofiber/fiber/v3"
)

// core.views.TestRunServerScript: guard only. Django executes the script inside
// its own container with a copy of its full process environment. The Go API
// image ships no script interpreters and holds different secrets, so the same
// semantics cannot be reproduced safely here: after Django's permission,
// feature and shebang checks the request is rejected without running anything.

func (s *Server) registerServerScriptTest(app *fiber.App) {
	// Django only routes this path when server scripts are not disabled globally.
	if envTrue("HOSTED") || envTrue("TRMM_DISABLE_SERVER_SCRIPTS") || envTrue("DEMO") {
		return
	}
	app.Post("/core/serverscript/test/", s.authenticate, require("can_run_server_scripts"), s.testServerScript)
}

func (s *Server) testServerScript(c fiber.Ctx) error {
	row, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	if row["enable_server_scripts"] != true {
		return c.Status(400).JSON("This feature is disabled. It can be enabled in Global Settings.")
	}
	input, err := jsonObject(c)
	if err != nil {
		return coreError(c, err)
	}
	var code string
	if json.Unmarshal(input["code"], &code) != nil || !strings.HasPrefix(code, "#!") {
		return c.Status(400).JSON("Missing shebang!")
	}
	return c.Status(501).JSON("Server-side script execution is not available in the native API.")
}
