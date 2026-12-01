package generate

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
}

type Res struct {
	Uses string         `yaml:"uses"`
	With map[string]any `yaml:"with"`
}

type Pipeline struct {
	// Triggers are by the name the jobs' on gives them.
	Triggers map[string]Trigger `yaml:"triggers"`
	Jobs     map[string]Job     `yaml:"jobs"`
}

type Trigger struct {
	Uses string         `yaml:"uses"`
	With map[string]any `yaml:"with,omitempty"`
}

// Job is a node of the pipeline: it starts on its triggers, once the jobs under After passed.
type Job struct {
	On      []string         `yaml:"on,omitempty"`
	After   []string         `yaml:"after,omitempty"`
	Needs   string           `yaml:"needs,omitempty"`
	Inputs  map[string]Input `yaml:"inputs,omitempty"`
	Timeout string           `yaml:"timeout"`
	// Matrix runs the job once per value; a step reads its value as PIPERUN_MATRIX_<KEY>.
	Matrix map[string][]string `yaml:"matrix,omitempty"`
	Steps  []Step              `yaml:"steps"`
}

type Input struct {
	Artifact string `yaml:"artifact,omitempty"`
}

type Step struct {
	Name    string            `yaml:"name,omitempty"`
	Uses    string            `yaml:"uses,omitempty"`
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
	Shell   string   `yaml:"shell,omitempty"`
}
