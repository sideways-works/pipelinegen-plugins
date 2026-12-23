package concourse

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/sideways-works/pipelinegen/plugin"
)

// From pipelinegen v0.5.0 on, a plugin pinned by a zip is fetched and one pinned by a commit is
// refused; a pipelinegen before it keeps both as they were.
func TestZipAndCommitPinsFollowThePinnedPipelinegen(t *testing.T) {
	const url = "https://plugins.example.com/hello.zip"

	sum := strings.Repeat("e", 64)
	zipped := plugin.SpecTool{Name: "hello", Kind: "driver", Zip: &plugin.SpecZip{URL: url, SHA256: sum}}
	committed := plugin.SpecTool{Name: "go-sbom", Kind: "sbom", Repository: "o/go-sbom", Commit: strings.Repeat("c", 40)}
	runner := plugin.SpecTool{Name: "concourse", Kind: plugin.KindRunner, Repository: "o/plugins", Path: "runner/concourse", Version: "v1", SHA256: "abc"}
	zippedRunner := plugin.SpecTool{Name: "concourse", Kind: plugin.KindRunner, Zip: &plugin.SpecZip{URL: url, SHA256: sum}}

	release := func(v string) plugin.SpecTool {
		return plugin.SpecTool{Name: "pipelinegen", Kind: plugin.ToolPipelinegen, Repository: "o/pipelinegen", Version: v, SHA256: "aaa"}
	}
	commit := plugin.SpecTool{Name: "pipelinegen", Kind: plugin.ToolPipelinegen, Repository: "o/pipelinegen", Commit: strings.Repeat("0", 40)}

	for _, c := range []struct {
		name  string
		pg    plugin.SpecTool
		tools []plugin.SpecTool
		says  string
		lines string
	}{
		{name: "a zip from v0.5.0", pg: release("v0.5.0"), tools: []plugin.SpecTool{runner, zipped},
			lines: "concourse o/plugins v1 abc - runner/concourse\nhello - - - - - - " + url + " " + sum + "\n"},
		{name: "a zip before v0.5.0", pg: release("v0.4.2"), tools: []plugin.SpecTool{runner, zipped}, says: "which pipelinegen reads from v0.5.0 on"},
		{name: "a commit before v0.5.0", pg: release("v0.4.2"), tools: []plugin.SpecTool{runner, committed},
			lines: "concourse o/plugins v1 abc - runner/concourse\ngo-sbom o/go-sbom - - " + committed.Commit + "\n"},
		{name: "a commit from v0.5.0", pg: release("v0.5.1"), tools: []plugin.SpecTool{runner, committed},
			says: "build it into a zip (pipelinegen plugin build <dir> --zip <out.zip>)"},
		{name: "a runner by commit from v0.5.0", pg: release("v0.5.0"), tools: []plugin.SpecTool{{Name: "concourse", Kind: plugin.KindRunner, Repository: "o/plugins", Path: "runner/concourse", Commit: committed.Commit}},
			says: "plugins.concourse is pinned by commit"},
		{name: "a runner by zip", pg: release("v0.5.0"), tools: []plugin.SpecTool{zippedRunner}, says: "pin the runner by its release"},
		{name: "both with pipelinegen by commit", pg: commit, tools: []plugin.SpecTool{runner, zipped, committed},
			lines: "concourse o/plugins v1 abc - runner/concourse\nhello - - - - - - " + url + " " + sum + "\ngo-sbom o/go-sbom - - " + committed.Commit + "\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec, root := fixture(t)
			spec.Tools[0] = c.pg
			spec.Tools = append(spec.Tools, c.tools...)

			p, err := Generate(spec, root)
			if c.says != "" {
				if !errors.Is(err, ErrPin) || !strings.Contains(err.Error(), c.says) {
					t.Fatalf("got %v, want %q", err, c.says)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			seen := 0

			walkTasks(p, func(task M) {
				params := asMap(asMap(task["config"])["params"])
				if got, ok := params["PIPELINEGEN_PLUGINS"]; ok && got == c.lines {
					seen++
				}
			})

			if seen == 0 {
				t.Errorf("no task fetches the plugins as\n%s", c.lines)
			}
		})
	}
}

// From pipelinegen v0.13.0-rc.13 on, a suite job's start gives `tree` its batches directory.
func TestTheStartClaimsTheSuiteFromThePipelinegenThatCan(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.12.5": false, "v0.13.0-rc.12": false, "v0.13.0-rc.13": true, "v0.13.0-rc.14": true,
		"v0.13.0": true, "v0.14.0-rc.1": true, "": true,
	} {
		spec, root := fixture(t)

		pg := plugin.SpecTool{Name: "pipelinegen", Kind: plugin.ToolPipelinegen, Repository: "o/pipelinegen", Version: v, SHA256: "aaa"}
		if v == "" {
			pg = plugin.SpecTool{Name: "pipelinegen", Kind: plugin.ToolPipelinegen, Repository: "o/pipelinegen", Commit: strings.Repeat("0", 40)}
		}

		spec.Tools[0] = pg

		p, err := Generate(spec, root)
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}

		if got := strings.Contains(fmt.Sprint(p), envClaims); got != want {
			t.Errorf("pipelinegen %q: %s %v, want %v", v, envClaims, got, want)
		}
	}
}

// A suite job beats beside its work where the pinned pipelinegen has a beat: the beat never fails the
// build, work that fails stops it, and it has the suite's limit and a margin.
func TestASuiteJobBeatsWhereThePipelinegenCan(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.13.0-rc.38": false, "v0.13.0-rc.39": true, "v0.13.0-rc.40": true, "v0.13.0": true, "v0.14.0-rc.1": true, "": true,
	} {
		spec, root := fixture(t)

		pg := plugin.SpecTool{Name: "pipelinegen", Kind: plugin.ToolPipelinegen, Repository: "o/pipelinegen", Version: v, SHA256: "aaa"}
		if v == "" {
			pg = plugin.SpecTool{Name: "pipelinegen", Kind: plugin.ToolPipelinegen, Repository: "o/pipelinegen", Commit: strings.Repeat("0", 40)}
		}

		spec.Tools[0] = pg

		p, err := Generate(spec, root)
		if err != nil {
			t.Fatalf("%q: %v", v, err)
		}

		got := fmt.Sprint(p)
		if beats := strings.Contains(got, "task:beat"); beats != want {
			t.Errorf("pipelinegen %q: beats %v, want %v", v, beats, want)
		}

		if want && (!strings.Contains(got, "fail_fast:true") || !strings.Contains(got, "[beat --run")) {
			t.Errorf("pipelinegen %q: the beat isn't beside the work, stopped by its failure:\n%s", v, got)
		}
	}
}
