package pigcodewhale

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Pi-in-Go/PiG/extensions/sdk"
)

// isProjectExplicitlyTrusted queries PiG's project trust API
// (sdk.Context.IsProjectTrusted) and returns true only when the host
// explicitly reports trusted == true.
//
// Untrusted projects or any host/transport error (including older hosts that do
// not implement isProjectTrusted) are treated as not trusted.
func isProjectExplicitlyTrusted(ctx sdk.Context) bool {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil {
		return false
	}
	return trusted
}

func canonicalProjectPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func projectPathKey(p string) string {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}
