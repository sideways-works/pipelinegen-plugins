package concourse

import (
	"strings"
	"testing"
)

// With a base type the workers carry, the pipeline declares no pull request type and its pull request
// resources take the base type by name; naming an image too is refused.
func TestAPullRequestBaseTypeIsUsedAndNoneDeclared(t *testing.T) {
	spec, root := fixture(t)
	spec.CI["pull_requests_base"] = "github-pr-ours"

	p, err := Generate(spec, root)
	if err != nil {
		t.Fatal(err)
	}

	if types := asSlice(p["resource_types"]); len(types) != 0 {
		t.Errorf("resource types declared beside the base type: %v", types)
	}

	for _, name := range []string{"trigger-pr", "planned-pr"} {
		if r := resourceNamed(t, p, name); r["type"] != "github-pr-ours" {
			t.Errorf("%s: type %v, want the base type", name, r["type"])
		}
	}

	spec.CI["pull_requests"] = map[string]any{"repository": "example/pr", "tag": "1"}

	if _, err := Generate(spec, root); err == nil || !strings.Contains(err.Error(), "set one") {
		t.Errorf("a base type and an image: %v", err)
	}
}
