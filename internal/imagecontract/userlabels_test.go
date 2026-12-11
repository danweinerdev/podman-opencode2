package imagecontract

import (
	"regexp"
	"strings"
	"testing"

	"github.com/danweinerdev/podman-opencode2/internal/policy"
)

// The launcher maps the host user onto the image user from the image's uid
// and gid labels, so the sandbox stage must record exactly the ids it creates
// the user with: ${USER_UID} and ${USER_GID}, after those ARGs, once each. The
// sandbox stage is where they belong because `full` inherits them: it adds
// layers from the builder stages, which see no build args of its own.
func TestImageUserLabels(t *testing.T) {
	source := readFile(t, "Containerfile")
	final := stageNamed(t, source, "sandbox")
	for _, c := range []struct{ label, arg string }{
		{policy.ImageUIDLabel, "USER_UID"},
		{policy.ImageGIDLabel, "USER_GID"},
	} {
		if count := strings.Count(source, c.label); count != 1 {
			t.Errorf("Containerfile names %s %d times, want exactly once", c.label, count)
			continue
		}
		argAt := regexp.MustCompile(`(?m)^ARG ` + c.arg + `=`).FindStringIndex(final)
		if argAt == nil {
			t.Errorf("the final stage does not declare ARG %s", c.arg)
			continue
		}
		labelAt := regexp.MustCompile(`(?m)^LABEL .*` + regexp.QuoteMeta(c.label) + `=`).FindStringIndex(final)
		if labelAt == nil {
			t.Errorf("the final stage has no LABEL %s", c.label)
			continue
		}
		if labelAt[0] < argAt[0] {
			t.Errorf("LABEL %s comes before ARG %s in the final stage", c.label, c.arg)
		}
		want := c.label + `="${` + c.arg + `}"`
		if !regexp.MustCompile(`(?m)^LABEL .*` + regexp.QuoteMeta(want) + `(\s|$)`).MatchString(final) {
			t.Errorf("the final stage's LABEL must set %s", want)
		}
	}
}
