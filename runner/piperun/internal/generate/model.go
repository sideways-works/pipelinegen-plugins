package generate

import (
	"fmt"

	"go.yaml.in/yaml/v3"
)

// The parts of piperun.yaml format 2 this runner writes, in piperun's own words (docs/reference/config.md
// in the piperun repository). yaml.v3 writes maps sorted and struct fields in order, so a spec always
// gives the same bytes.

type File struct {
	Version   int                 `yaml:"version"`
	Images    map[string]Image    `yaml:"images,omitempty"`
	Caches    map[string]Cache    `yaml:"caches,omitempty"`
	Secrets   map[string]Secret   `yaml:"secrets,omitempty"`
	Tools     map[string]Tool     `yaml:"tools,omitempty"`
	Resources map[string]Res      `yaml:"resources,omitempty"`
	Pipelines map[string]Pipeline `yaml:"pipelines"`
}

// Tool is a program pinned by its URL and the sha256 of what the URL serves: each worker fetches it
// once and mounts it read-only at /piperun/tools/<name>.
type Tool struct {
	URL    string `yaml:"url"`
	SHA256 string `yaml:"sha256"`
}

type Cache struct {
	Shared *bool `yaml:"shared,omitempty"`
}

type Secret struct {
	From   string `yaml:"from"`
	Key    string `yaml:"key"`
	Writes bool   `yaml:"writes,omitempty"`
	// declared is the repository's own declaration of the secret, written as it is.
	declared map[string]any
}

func (s Secret) MarshalYAML() (any, error) {
	if s.declared != nil {
		return s.declared, nil
	}

	type plain Secret

	return plain(s), nil
}

type Res struct {
	Uses string         `yaml:"uses"`
	With map[string]any `yaml:"with"`
}

type Pipeline struct {
	// Triggers are by the name the jobs' on gives them.
	Triggers map[string]Trigger `yaml:"triggers"`
	Jobs     map[string]Job     `yaml:"jobs"`
	Hooks    *BuildHooks        `yaml:"hooks,omitempty"`
	// Services are the service instances the pipeline uses, by local name: the registry its image
	// nodes pull through.
	Services map[string]map[string]string `yaml:"services,omitempty"`
}

// BuildHooks are steps a build runs once as it ends without running all of its work: Stopped when a
// person stopped it or a newer head of its change skipped its queued work. piperun runs them as the
// build's own task once everything else ended, on a trusted worker, and they never change the build's
// outcome.
type BuildHooks struct {
	Stopped []Step `yaml:"stopped,omitempty"`
}

type Trigger struct {
	Uses string         `yaml:"uses"`
	With map[string]any `yaml:"with,omitempty"`
}

// Job is a node of the pipeline: it starts on its triggers, once the nodes under After allow, and
// only when If holds.
type Job struct {
	On    []string `yaml:"on,omitempty"`
	After []After  `yaml:"after,omitempty"`
	// If is a JavaScript condition; it may read the values of the nodes the job waits for.
	If      string           `yaml:"if,omitempty"`
	Needs   string           `yaml:"needs,omitempty"`
	Inputs  map[string]Input `yaml:"inputs,omitempty"`
	Timeout string           `yaml:"timeout,omitempty"`
	// Matrix runs the job once per value; a step reads its value as PIPERUN_MATRIX_<KEY>.
	Matrix map[string][]string `yaml:"matrix,omitempty"`
	Steps  []Step              `yaml:"steps,omitempty"`
	Hooks  *Hooks              `yaml:"hooks,omitempty"`
	Retry  *Retry              `yaml:"retry,omitempty"`
	// Trust "pinned" holds the whole job to pinned tools: no checkout, no shell, no cache, only artifacts
	// as inputs. In a change's build only such a job, or a pinned hook, gets a secret that writes.
	Trust string `yaml:"trust,omitempty"`
	// Proposes names the pipelines a pinned job of a trusted build may propose changes to, which its
	// step writes in $PIPERUN_EMIT/propose.json.
	Proposes []string `yaml:"proposes,omitempty"`
	// Image makes the job an image node: no steps, its one value an image of a registry service.
	Image *ImageNode `yaml:"image,omitempty"`
}

// ImageNode is an image node's image: a name in a registry service, which a trusted worker resolves
// to a digest once, as the node's decision.
type ImageNode struct {
	Service string `yaml:"service"`
	Name    string `yaml:"name"`
	// Digest, when given, is the digest the name must resolve to: the node fails on any other.
	Digest string `yaml:"digest,omitempty"`
}

// Hooks are steps run as the job ends: Failed when a step failed or errored, Stopped when a person
// stopped the build while the job ran, Always however it ended. A failing hook turns a job that
// passed into a failed one.
type Hooks struct {
	Failed  []Step `yaml:"failed,omitempty"`
	Stopped []Step `yaml:"stopped,omitempty"`
	Always  []Step `yaml:"always,omitempty"`
}

// After is a node to wait for: by its name alone it must pass; with When "ended" it need only end,
// however it ended, skipped included.
type After struct {
	Job  string `yaml:"job"`
	When string `yaml:"when,omitempty"`
}

// MarshalYAML writes an entry that waits for a pass as the node's name alone.
func (a After) MarshalYAML() (any, error) {
	if a.When == "" {
		return a.Job, nil
	}

	type entry After

	return entry(a), nil
}

// UnmarshalYAML reads either form.
func (a *After) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*a = After{Job: n.Value}

		return nil
	}

	type entry After

	var e entry
	if err := n.Decode(&e); err != nil {
		return fmt.Errorf("after: %w", err)
	}

	*a = After(e)

	return nil
}

type Retry struct {
	On       []string `yaml:"on"`
	Attempts int      `yaml:"attempts"`
}

type Input struct {
	Artifact string `yaml:"artifact,omitempty"`
}

type Step struct {
	Name    string            `yaml:"name,omitempty"`
	Uses    string            `yaml:"uses,omitempty"`
	Run     []string          `yaml:"run,omitempty"`
	Image   string            `yaml:"image,omitempty"`
	Env     map[string]string `yaml:"env,omitempty"`
	Secrets map[string]string `yaml:"secrets,omitempty"`
	// Caches mount caches under the file's caches, by name, each at its absolute path.
	Caches  map[string]string `yaml:"caches,omitempty"`
	Tools   []string          `yaml:"tools,omitempty"`
	Outputs map[string]string `yaml:"outputs,omitempty"`
	// Nested lets the step run containers of its own (rootless podman, bubblewrap, cgroups)
	// without privilege.
	Nested  bool     `yaml:"nested,omitempty"`
	Devices []string `yaml:"devices,omitempty"`
	// Trust "pinned" holds the step to a pinned tool: a run that starts with /piperun/tools/.
	Trust string `yaml:"trust,omitempty"`
	// Rerun "safe" lets a worker taking the job over run the step again.
	Rerun  string           `yaml:"rerun,omitempty"`
	Values map[string]Value `yaml:"values,omitempty"`
	Shell  string           `yaml:"shell,omitempty"`
}

// Value is a fact a step hands to the nodes after it, read from a file of the work directory once
// the step ends.
type Value struct {
	Type string `yaml:"type,omitempty"`
	From string `yaml:"from"`
	Path string `yaml:"path,omitempty"`
}
