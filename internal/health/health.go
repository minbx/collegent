// Package health implements the `healthcheck` subcommand used by Docker
// healthchecks (the distroless runtime image has no curl).
package health

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

// RunIfRequested exits the process after probing url when the binary was
// invoked as `<bin> healthcheck`.
func RunIfRequested(url string) {
	if len(os.Args) < 2 || os.Args[1] != "healthcheck" {
		return
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "status", resp.StatusCode)
		os.Exit(1)
	}
	os.Exit(0)
}
