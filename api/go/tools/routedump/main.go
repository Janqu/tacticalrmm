// Command routedump prints every route registered by httpapi.New as "METHOD PATH".
package main

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/amidaware/tacticalrmm/api/go/internal/httpapi"
)

func main() {
	app := httpapi.New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), httpapi.Config{})
	for _, r := range app.GetRoutes(true) {
		fmt.Println(r.Method, r.Path)
	}
}
