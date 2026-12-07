package pigcodewhale

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/MichaelKinsy/PiG/extensions/sdk"
)

// isProjectExplicitlyTrusted queries PiG's three-state project trust API
// (sdk.Context.ProjectTrustState, D668) and returns true only when the host
// explicitly reports ProjectTrustStateTrusted ("trusted").
//
// ProjectTrustStateRefused, ProjectTrustStateUndecided, any unknown state, or
// any host/transport error (including older hosts that do not implement
// projectTrustState) are treated as not trusted.
func isProjectExplicitlyTrusted(ctx sdk.Context) bool {
	state, err := ctx.ProjectTrustState()
	if err != nil {
		return false
	}
	return state == sdk.ProjectTrustStateTrusted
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
