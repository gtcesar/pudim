package process

import (
	"context"
	"fmt"
	"net/url"
	"runtime"
)

// Browse shows an http or https address in the user's browser. Nothing
// else is handed to the system's opener: it would run whatever is
// registered for the address's kind.
func Browse(ctx context.Context, address string) error {
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("process: not an http or https address")
	}
	spec := Spec{Name: "xdg-open", Args: []string{u.String()}}
	switch runtime.GOOS {
	case "darwin":
		spec.Name = "open"
	case "windows":
		spec = Spec{Name: "rundll32", Args: []string{"url.dll,FileProtocolHandler", u.String()}}
	}
	res, err := Run(ctx, spec, nil)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("process: %s exited with status %d", spec.Name, res.ExitCode)
	}
	return nil
}
