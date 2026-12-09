package concourse

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/sideways-works/pipelinegen/plugin"
)

type settings struct {
	URL        string         `json:"url"`
	Team       string         `json:"team"`
	Repository map[string]any `json:"repository"`
	Planner    struct {
		Image  map[string]any `json:"image"`
		Digest string         `json:"digest"`
		// Prepare fills the plugins' shared caches before planning.
		Prepare string `json:"prepare"`
		// Params and Secrets are the prepare command's alone.
		Params   map[string]string `json:"params"`
		Secrets  map[string]string `json:"secrets"`
		GitToken string            `json:"git_token"`
		// PrepareImage is a resource of the root file the plan task runs in.
		PrepareImage string `json:"prepare_image"`
	} `json:"planner"`
	Include      string         `json:"include"`
	PullRequests map[string]any `json:"pull_requests"`
	// PullRequestsBase names a base resource type the workers carry for pull requests: the pipeline
	// then declares no type of its own, and no image is fetched for one.
	PullRequestsBase string `json:"pull_requests_base"`
	SelfSet          bool   `json:"self_set"`
	// SerialGroups says which groups are one per run.
	SerialGroups map[string]struct {
		PerRun bool `json:"per_run"`
	} `json:"serial_groups"`
}

// ErrSettings is a ci settings block the runner can't follow.
var ErrSettings = errors.New("ci settings")

func readSettings(ci map[string]any) (settings, error) {
	var s settings

	data, err := json.Marshal(ci)
	if err != nil {
		return s, fmt.Errorf("ci settings: %w", err)
	}

	if err := json.Unmarshal(data, &s); err != nil {
		return s, fmt.Errorf("ci settings: %w", err)
	}

	if s.Team == "" {
		s.Team = "main"
	}

	if s.PullRequestsBase != "" && len(s.PullRequests) > 0 {
		return s, fmt.Errorf("%w: pull_requests_base %q and pull_requests both name the pull request type: set one", ErrSettings, s.PullRequestsBase)
	}

	return s, nil
}

// atLeast tells whether version, vMAJOR.MINOR.PATCH with a prerelease or not, is least or later; a
// prerelease of least is not.
func atLeast(version, least string) bool {
	v, vok := versionParts(version)
	m, mok := versionParts(least)

	if !vok || !mok {
		return false
	}

	for i := range v {
		if v[i] != m[i] {
			return v[i] > m[i]
		}
	}

	return !strings.Contains(version, "-")
}

// atLeastRC tells whether version is least, a prerelease vMAJOR.MINOR.PATCH-rc.N, or later: a later
// rc.N of the same core, its final release, or a later core.
func atLeastRC(version, least string) bool {
	core, rc, ok := strings.Cut(least, "-rc.")
	if !ok {
		return atLeast(version, least)
	}

	v, vok := versionParts(version)
	m, mok := versionParts(core)

	if !vok || !mok {
		return false
	}

	if v != m {
		return atLeast(version, core)
	}

	_, pre, isPre := strings.Cut(version, "-rc.")
	if !strings.Contains(version, "-") {
		return true
	}

	n, err := strconv.Atoi(pre)
	want, werr := strconv.Atoi(rc)

	return isPre && err == nil && werr == nil && n >= want
}

func versionParts(version string) ([3]int, bool) {
	var out [3]int

	core, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), "-")

	parts := strings.Split(core, ".")
	if len(parts) != 3 || !strings.HasPrefix(version, "v") {
		return out, false
	}

	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}

		out[i] = n
	}

	return out, true
}

func tool(spec plugin.Spec, kind string) plugin.SpecTool {
	for _, t := range spec.Tools {
		if t.Kind == kind {
			return t
		}
	}

	return plugin.SpecTool{}
}

// ownRunner is the runner's own pin: the one the spec names, with several
// runners, else the only one.
func ownRunner(spec plugin.Spec) plugin.SpecTool {
	for _, t := range spec.Tools {
		if t.Kind == plugin.KindRunner && (spec.Runner == "" || t.Name == spec.Runner) {
			return t
		}
	}

	return plugin.SpecTool{}
}
