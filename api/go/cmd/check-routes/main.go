// Command check-routes checks the local proxy without credentials or device operations.
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

func main() {
	if len(os.Args) != 1 {
		fmt.Fprintln(os.Stderr, "Usage: check-routes (checks http://localhost:8088)")
		os.Exit(2)
	}
	if err := checkRoutes("http://localhost:8088", os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func checkRoutes(base string, out io.Writer) error {
	// Do not let proxy environment settings or redirects mask broken routing.
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport:     transport,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for _, route := range []struct {
		path   string
		status int
	}{
		{"/api/", 200},
		{"/api/core/dashinfo/", 401},
		{"/api/v3/winupdates/", 401},
		{"/api/v3/superseded/", 401},
		{"/api/v3/1/routing-test/histresult/", 401},
		{"/api/v4/routing-test/1/chocoresult/", 401},
	} {
		response, err := client.Get(base + route.path)
		if err != nil {
			return fmt.Errorf("%s: request failed; check the local proxy and API", route.path)
		}
		response.Body.Close()
		if response.StatusCode != route.status {
			return fmt.Errorf("%s: expected %d, received %d", route.path, route.status, response.StatusCode)
		}
		if _, err := fmt.Fprintf(out, "%d %s\n", response.StatusCode, route.path); err != nil {
			return err
		}
	}
	return nil
}
