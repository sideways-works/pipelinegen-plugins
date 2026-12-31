// Package generate writes piperun's piperun.yaml, format 2, for a pipelinegen config: one pipeline per
// run, in which pipelinegen plans the commit and deals each suite's selected slices into batches,
// ci-build builds the repository's CI program once, each suite's batches run that program in a matrix,
// and each suite's last job reports the suite's end.
package generate

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sideways-works/pipelinegen/plugin"
	"github.com/sideways-works/plugkit/semver"
)

// ErrSpec is a config this runner can't run on piperun.
var ErrSpec = errors.New("piperun-runner")

// The jobs every pipeline has, and the suffix of a suite's batches; a suite's last job is the suite's
// own name.
const (
	jobPlan       = "plan"
	jobBuild      = "ci-build"
	batchesSuffix = "-batches"
)

// An image of the registry service runs through an image node, imageNodePrefix and the image's name;
// the pipeline names the registry serviceRegistry, as its plugin is named.
const (
	serviceRegistry = "registry"
	imageNodePrefix = "image_"
)

// A pull request's run plans in two jobs, as the Concourse runner's planning job does in two tasks: plan
// runs the change's code (Bazel reads its build files) and holds only secrets that don't write; write,
// a pinned job, writes that plan and deals the suites, from the change it fetches itself, as a pinned
// job has no checkout. The plan job hands write the plan and the config, outPlan.
const (
	jobWrite    = "write"
	triggerPull = "change"
	outPlan     = "plan"
)

// The job that builds the CI program, its output and the directory the output is in, which every
// suite's batches take as their input of the same name.
const (
	outProgram = "ci"
	dirProgram = "ci-bin"
	program    = "./" + dirProgram + "/" + outProgram
)

// A batch step's outputs, under batchDir: what its end, a hook, reads back in a task of its own.
const (
	outResult   = "result"
	outCoverage = "coverage"
)

// The program's task directory in a batch's step, and its cache inside it: a cache per image for the
// batches, Bazel's own for ci-build alone. Each stays on the worker that filled it rather than going
// to the blob store, as build caches are large and cheap to fill again where they are missing.
const (
	taskDir    = "/ci"
	cacheDir   = taskDir + "/cache"
	cacheBazel = "ci-bazel"
	cacheImage = "ci-"
)

// The plan's cache, shared by the planning builds of the repository.
const (
	planCache = "planner"
	planPath  = "/cache"
)

// Where pipelinegen's steps keep their files in the work directory: the plan's hand-off gate, each
// suite's dealing (its gate and its batches, the plan job's output of the suite's name, which the
// suite's jobs take as the input dealtInput), the suites' trees, and a batch's result for its end.
const (
	ownDir     = ".pipelinegen"
	handoffDir = ownDir + "/handoff"
	dealtDir   = ownDir + "/dealt"
	dealtInput = "pipelinegen"
	planDir    = ownDir + "/plan"
	changeDir  = ownDir + "/change"
	writeCache = ownDir + "/cache"
	batchDir   = ownDir + "/batch"
)

// A train run's two pipelines: the run's own, which builds each candidate the train proposes as a
// proposed change with the candidate's hand-off attached, and the train's, whose pinned job moves the
// train every sweep and proposes the candidates. A candidate's job takes the hand-off as the input
// candidate, from piperun's proposal node.
const (
	trainSuffix    = "-train"
	trainTick      = "tick"
	jobSource      = "source"
	jobTrain       = "train"
	jobProposal    = "proposal"
	candidateDir   = "candidate"
	candidateFrom  = jobProposal + "/files"
	sourceTree     = "tree"
	trainOut       = "out"
	trainRoot      = "root"
	proposalLabel  = "pipelinegen-train"
	candidateHeads = "pipelinegen/train-*"
	proposeFile    = "$PIPERUN_EMIT/propose.json"
	envLandToken   = "PIPELINEGEN_LAND_TOKEN"
)

// The batches: a suite runs in as many as its parallel, four when it gives none; piperun runs a
// matrix of at most 64.
const (
	matrixKey       = "batch"
	defaultParallel = 4
	maxMatrix       = 64
)

// Limits in minutes for a spec that leaves them out, as the Concourse runner's.
const (
	defaultPlanMinutes = 60
	defaultStepMinutes = 20
)

const (
	toolPipelinegen = plugin.ToolPipelinegen
	toolBazelisk    = plugin.ToolBazelisk
	tools           = "/piperun/tools/"
	pipelinegenRepo = "sideways-works/pipelinegen"
	bazeliskRepo    = "bazelbuild/bazelisk"
)

// The environment of pipelinegen's steps.
const (
	envStep     = plugin.EnvPipelineStep
	envTrusted  = plugin.EnvTrusted
	envRun      = "PIPELINEGEN_RUN"
	envSuite    = "PIPELINEGEN_SUITE"
	envTrigger  = "PIPELINEGEN_TRIGGER"
	envBazelisk = "PIPELINEGEN_BAZELISK"
	envRecord   = "PIPELINEGEN_RECORD"
	envRunFile  = "PIPELINEGEN_RUN_FILE"
	runFile     = "run.json"
	envBatch    = "PIPELINEGEN_BATCH"
	envFrom     = "PIPELINEGEN_BATCH_FROM"
	envMatrix   = "PIPERUN_MATRIX_BATCH"
	envOneToken = "GITHUB_TOKEN" //nolint:gosec // a variable's name, not a credential
)

const (
	trustPinned = "pinned"
	// rerunSafe marks a step of pipelinegen's a worker taking the job over may run again: each
	// writes what it would write the first time.
	rerunSafe = "safe"
	whenEnded = "ended"
)

// valueName is a piperun value's name.
var valueName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// pipelineNames are the pipelines' names by run: the run's own, or the one the runner's config's
// pipelines gives it. Each names one pipeline, and a name the config gives names a run of this
// runner.
func pipelineNames(runs []plugin.SpecRun, given map[string]string) (map[string]string, error) {
	var errs []error

	out := map[string]string{}
	by := map[string]string{}

	for _, r := range runs {
		n := cmp.Or(given[r.Name], r.Name)
		if other, ok := by[n]; ok {
			errs = append(errs, fmt.Errorf("%w: runs %s and %s both write pipeline %s", ErrSpec, other, r.Name, n))
		}

		out[r.Name], by[n] = n, r.Name
	}

	for _, run := range sortedKeys(given) {
		if _, ok := out[run]; !ok {
			errs = append(errs, fmt.Errorf("%w: pipelines.%s names no run this runner writes", ErrSpec, run))
		}
	}

	return out, errors.Join(errs...)
}

// Generate is the piperun.yaml of the spec with the runner's settings, and the notices of what a
// person should know of it.
func Generate(s plugin.Spec, set Settings) (File, []string, error) {
	g := &gen{s: s, set: set, secrets: map[string]Secret{}, writers: map[string]bool{}, caches: map[string]Cache{}, suites: map[string]plugin.SpecSuite{}}

	for _, su := range s.Suites {
		g.suites[su.Name] = su
	}

	var errs []error

	pg, err := g.pipelinegen()
	errs = append(errs, err)

	bz, err := g.bazelisk()
	errs = append(errs, err)

	errs = append(errs, g.knownSuites("devices", slices.Collect(maps.Keys(set.Devices))), g.knownSuites("batches", slices.Collect(maps.Keys(set.Batches))))

	names, err := pipelineNames(s.Runs, set.Pipelines)
	errs = append(errs, err)

	if err := errors.Join(errs...); err != nil {
		return File{}, nil, err
	}

	f := File{
		Version:   2,
		Images:    map[string]Image{},
		Tools:     map[string]Tool{toolPipelinegen: pg, toolBazelisk: bz},
		Resources: map[string]Res{set.Resource.Name: g.resource()},
		Pipelines: map[string]Pipeline{},
	}

	for _, r := range s.Runs {
		p, err := g.pipeline(r)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		f.Pipelines[names[r.Name]] = p

		if train(r) {
			errs = append(errs, g.addTrain(f, r, names))
		}
	}

	if err := errors.Join(errs...); err != nil {
		return File{}, nil, err
	}

	for _, n := range g.images {
		if set.Images[n].inRegistry() {
			continue
		}

		f.Images[n] = set.Images[n]

		if err := g.pullCredential(n); err != nil {
			return File{}, nil, err
		}
	}

	f.Caches = g.caches

	if err := g.declared(); err != nil {
		return File{}, nil, err
	}

	if len(g.secrets) > 0 {
		f.Secrets = g.secrets
	}

	return f, nil, nil
}

type gen struct {
	s plugin.Spec
	// fetchesCorrelators is whether the pinned pipelinegen's batch end fetches the suite's correlators.
	fetchesCorrelators bool
	// proposesTrains is whether the pinned pipelinegen's train proposes its candidates to piperun.
	proposesTrains bool
	set            Settings
	suites         map[string]plugin.SpecSuite
	secrets        map[string]Secret
	// writers are the secrets a step of the pipeline writes with.
	writers map[string]bool
	caches  map[string]Cache
	images  []string
}

// release is a tool of a GitHub release, fetched by its URL and checked by the sha256 of its
// linux-amd64 file: piperun mounts a tool by URL or from a file:// repository only.
func release(repo, version, file, sum string) Tool {
	return Tool{URL: "https://github.com/" + repo + "/releases/download/" + version + "/" + file, SHA256: sum}
}

// minPipelinegen is the first pipelinegen with the commands the pipeline's steps call.
const minPipelinegenTag = "v0.13.0-rc.30"

// minRecordingTag is the first pipelinegen whose batch end fetches the suite's correlators, which a
// recording run's end needs: its task has no tools/plugins of its own.
const minRecordingTag = "v0.13.0-rc.42"

// minTrainTag is the first pipelinegen whose train proposes its candidates to piperun.
const minTrainTag = "v0.13.0-rc.43"

var minPipelinegen, minRecording, minTrain = mustParse(minPipelinegenTag), mustParse(minRecordingTag), mustParse(minTrainTag)

func mustParse(tag string) semver.Version {
	v, err := semver.Parse(tag)
	if err != nil {
		panic(err)
	}

	return v
}

// pipelinegen is the spec's pin of pipelinegen, mounted into every step of its own.
func (g *gen) pipelinegen() (Tool, error) {
	for _, t := range g.s.Tools {
		if t.Name != toolPipelinegen {
			continue
		}

		if t.Version == "" || !sha256.MatchString(t.SHA256) {
			return Tool{}, fmt.Errorf("%w: piperun fetches pipelinegen by the sha256 of its pipelinegen-linux-amd64: pin its release by sha256, not by sums, commit or zip", ErrSpec)
		}

		v, err := semver.Parse(t.Version)
		if err != nil || v.Compare(minPipelinegen) < 0 {
			return Tool{}, fmt.Errorf("%w: the pipeline's steps call pipelinegen deal, tested and end --trigger, which pipelinegen %s brings: pin it or a later release, not %s", ErrSpec, minPipelinegenTag, t.Version)
		}

		g.fetchesCorrelators = v.Compare(minRecording) >= 0
		g.proposesTrains = v.Compare(minTrain) >= 0

		return release(cmp.Or(t.Repository, pipelinegenRepo), t.Version, toolPipelinegen+"-linux-amd64", t.SHA256), nil
	}

	return Tool{}, fmt.Errorf("%w: the spec pins no pipelinegen to run", ErrSpec)
}

// bazelisk is the Bazelisk the program is built and the plan runs Bazel with: the config's pin, else
// the spec's.
func (g *gen) bazelisk() (Tool, error) {
	if b := g.set.Program.Bazelisk; b != nil {
		return release(bazeliskRepo, b.Version, "bazelisk-linux-amd64", b.SHA256), nil
	}

	for _, t := range g.s.Tools {
		if t.Name != toolBazelisk {
			continue
		}

		if !version.MatchString(t.Version) || !sha256.MatchString(t.SHA256) {
			return Tool{}, fmt.Errorf("%w: piperun fetches Bazelisk by its binary's sha256: pin it in the runner config's program.bazelisk, its version and the sha256 of bazelisk-linux-amd64", ErrSpec)
		}

		return release(cmp.Or(t.Repository, bazeliskRepo), t.Version, "bazelisk-linux-amd64", t.SHA256), nil
	}

	return Tool{}, fmt.Errorf("%w: no Bazelisk to build the CI program with: pin it in the runner config's program.bazelisk", ErrSpec)
}

func (g *gen) resource() Res {
	with := map[string]any{"remote": g.set.Resource.Remote}
	if c := g.set.Resource.Credential; c != "" {
		with["credential"] = c
		g.secret(c, false)
	}

	return Res{Uses: "git", With: with}
}

// secret declares a secret by its var's name; one that writes anywhere stays writing.
func (g *gen) secret(name string, writes bool) {
	g.writers[name] = g.writers[name] || writes
	s := Secret{From: g.set.Secrets.From, Key: name, Writes: g.writers[name]}

	if d, ok := g.set.Secrets.Declare[name]; ok {
		s.declared, s.Writes = d, s.Writes || declaredWrites(d)
	}

	g.secrets[name] = s
}

// declared refuses a declaration no step holds, which only the include could mean and declares
// itself, and one that only reads where a step writes with it.
func (g *gen) declared() error {
	var errs []error

	for _, n := range sortedKeys(g.set.Secrets.Declare) {
		if _, ok := g.secrets[n]; !ok {
			errs = append(errs, fmt.Errorf("%w: secrets.declare.%s: no step of the pipeline holds it; a secret only the include uses is declared there", ErrSpec, n))
		} else if g.writers[n] && !declaredWrites(g.set.Secrets.Declare[n]) {
			errs = append(errs, fmt.Errorf("%w: secrets.declare.%s: pipelinegen's steps write with it, but its declaration only reads", ErrSpec, n))
		}
	}

	return errors.Join(errs...)
}

// tokens are the secrets of the given purposes, by the variable each fills, as the Concourse runner
// hands them: one token for every purpose as GITHUB_TOKEN, else each purpose's own; each purpose's ssh
// key; and with the store purpose, a store plugin's writing key. Only the read purpose's don't write.
func (g *gen) tokens(purposes ...string) map[string]string {
	out := map[string]string{}
	gh := g.s.GitHub

	for _, p := range purposes {
		writes := p != plugin.PurposeRead

		switch v := gh.Tokens[p]; {
		case len(gh.Tokens) == 0 && gh.TokenVar != "":
			out[envOneToken] = gh.TokenVar
			g.secret(gh.TokenVar, true)
		case v != "":
			out["PIPELINEGEN_"+strings.ToUpper(p)+"_TOKEN"] = v
			g.secret(v, writes)
		}

		if v := g.s.SSHKeys[p]; v != "" {
			out["PIPELINEGEN_SSH_KEY_"+strings.ToUpper(p)] = v
			g.secret(v, writes)
		}

		if st := g.s.Store; st != nil && p == plugin.PurposeStore {
			out[plugin.EnvStoreAccessKeyID] = st.Write.AccessKeyID
			out[plugin.EnvStoreSecretAccessKey] = st.Write.SecretAccessKey
			g.secret(st.Write.AccessKeyID, true)
			g.secret(st.Write.SecretAccessKey, true)
		}
	}

	return out
}

// writingVars are the vars that write when a step of pipelinegen's holds them, which no step of the
// repository's may hold.
func (g *gen) writingVars() []string {
	var out []string

	gh := g.s.GitHub
	if len(gh.Tokens) == 0 && gh.TokenVar != "" {
		out = append(out, gh.TokenVar)
	}

	for p, v := range gh.Tokens {
		if p != plugin.PurposeRead {
			out = append(out, v)
		}
	}

	for p, v := range g.s.SSHKeys {
		if p != plugin.PurposeRead {
			out = append(out, v)
		}
	}

	if st := g.s.Store; st != nil {
		out = append(out, st.Write.AccessKeyID, st.Write.SecretAccessKey)
	}

	if pl := g.s.Plans; pl != nil {
		out = append(out, pl.AccessKeyID, pl.SecretAccessKey)
	}

	return out
}

func (g *gen) image(name string) error {
	if _, ok := g.set.Images[name]; !ok {
		return fmt.Errorf("%w: image %q is none of the runner config's images", ErrSpec, name)
	}

	if !slices.Contains(g.images, name) {
		g.images = append(g.images, name)
		slices.Sort(g.images)
	}

	return nil
}

// pullCredential declares the secret piperun pulls the image with, from a private registry: one that
// only reads, as a pull needs no more.
func (g *gen) pullCredential(image string) error {
	c := g.set.Images[image].Credential
	if c == "" {
		return nil
	}

	if d, ok := g.set.Secrets.Declare[c]; g.writers[c] || slices.Contains(g.writingVars(), c) || ok && declaredWrites(d) {
		return fmt.Errorf("%w: images.%s: credential %s writes; a pull needs a secret that only reads", ErrSpec, image, c)
	}

	g.secret(c, false)

	return nil
}

// cache declares a cache that stays on its worker.
func (g *gen) cache(name string) {
	kept := false
	g.caches[name] = Cache{Shared: &kept}
}

func (g *gen) planMinutes() int { return cmp.Or(g.s.Limits.Plan, defaultPlanMinutes) }

func (g *gen) stepMinutes() int { return cmp.Or(g.s.Limits.Steps, defaultStepMinutes) }

// handsOff is whether the run's plan hands each commit on only when its build wrote the commit's plan:
// a branch's, a continuous or a pull request's run, so a commit planned before starts no suite again.
func handsOff(r plugin.SpecRun) bool {
	return r.Trigger.Kind == "branch" || r.Trigger.Kind == plugin.TriggerContinuous || proposed(r)
}

// proposed is whether the run builds proposed changes, whose code is never trusted: a pull request's,
// or a train's candidate.
func proposed(r plugin.SpecRun) bool {
	return r.Trigger.Kind == plugin.TriggerPullRequests || train(r)
}

// train is whether the run is a train's, whose builds are its candidates.
func train(r plugin.SpecRun) bool { return r.Trigger.Kind == plugin.TriggerTrain }

// changeArgs name a proposed change's trigger to pipelinegen in a step without a checkout: a pull
// request's head fetched from the run's remote, or a candidate's hand-off, which pipelinegen checks
// out from the remote it names.
func (g *gen) changeArgs(r plugin.SpecRun) []string {
	if train(r) {
		return []string{"--trigger", candidateDir, "--root", candidateDir}
	}

	return []string{"--trigger", changeDir, "--fetch", g.set.Resource.Remote}
}

// candidateInputs are the inputs of a candidate's job that reads its hand-off.
func candidateInputs(r plugin.SpecRun, in map[string]Input) map[string]Input {
	if !train(r) {
		return in
	}

	out := maps.Clone(in)
	if out == nil {
		out = map[string]Input{}
	}

	out[candidateDir] = Input{Artifact: candidateFrom}

	return out
}

// trustedRun is whether every build of the run is trusted: a branch's, a continuous, a timer's or a
// manual run builds the trusted branch, never a proposed change, so piperun may give its steps a
// secret that writes on a trusted worker.
func trustedRun(r plugin.SpecRun) bool {
	switch r.Trigger.Kind {
	case "branch", plugin.TriggerContinuous, "timer", "manual":
		return true
	}

	return false
}

// dealer is the job that deals the run's suites: the plan job, or a proposed change's write job.
func dealer(r plugin.SpecRun) string {
	if proposed(r) {
		return jobWrite
	}

	return jobPlan
}

func (g *gen) pipeline(r plugin.SpecRun) (Pipeline, error) {
	if !name.MatchString(r.Name) {
		return Pipeline{}, fmt.Errorf("%w: run %q is no piperun pipeline's name", ErrSpec, r.Name)
	}

	trigName, trig, err := g.trigger(r)
	if err != nil {
		return Pipeline{}, err
	}

	if err := errors.Join(g.image(g.set.Planner.Image), g.image(g.set.Planner.Pinned)); err != nil {
		return Pipeline{}, fmt.Errorf("planner: %w", err)
	}

	build, err := g.build(r, trigName)
	if err != nil {
		return Pipeline{}, err
	}

	p := Pipeline{Triggers: map[string]Trigger{trigName: trig}, Jobs: map[string]Job{jobBuild: build}}

	taken := takenNames(r, trigName)
	values := map[string]string{"handoff": "the hand-off"}

	var (
		errs   []error
		deals  []Step
		suites []string
	)

	for _, rs := range r.Suites {
		su, ok := g.suites[rs.Suite]
		if !ok {
			errs = append(errs, fmt.Errorf("%w: run %s: no suite %s in the spec", ErrSpec, r.Name, rs.Suite))

			continue
		}

		if err := claim(taken, values, r.Name, su.Name); err != nil {
			errs = append(errs, err)

			continue
		}

		deal, batches, end, err := g.suite(r, rs, su, trigName)
		if err != nil {
			errs = append(errs, err)

			continue
		}

		deals = append(deals, deal)
		suites = append(suites, su.Name)
		p.Jobs[su.Name+batchesSuffix] = batches
		p.Jobs[su.Name] = end
	}

	if err := errors.Join(errs...); err != nil {
		return Pipeline{}, err
	}

	p.Hooks = g.stopped(r)

	if proposed(r) {
		p.Jobs[jobPlan] = g.proposedPlan(r, trigName, suites)
		p.Jobs[jobWrite] = g.write(r, trigName, deals, suites)

		return p, errors.Join(g.readOnly(r), g.imageNodes(r.Name, &p))
	}

	p.Jobs[jobPlan] = g.plan(r, trigName, deals, suites)

	return p, g.imageNodes(r.Name, &p)
}

// takenNames are the nodes of a run's pipeline before its suites': its trigger and its own jobs, and in a
// train's candidates the proposal node piperun adds.
func takenNames(r plugin.SpecRun, trigger string) map[string]string {
	taken := map[string]string{trigger: "trigger", jobBuild: "job", jobPlan: "job", dealer(r): "job"}
	if train(r) {
		taken[jobProposal] = "proposal"
	}

	return taken
}

// imageNodes gives each image of the registry service that the pipeline's steps run in an image node
// of its own, which every job of those steps waits for, and has the steps run in the node's image: a
// worker pulls the registry only through such a node, by the digest it resolved. A pinned step runs
// only in an image pinned by its digest, so it can't run in one.
func (g *gen) imageNodes(run string, p *Pipeline) error {
	nodes := map[string]Job{}

	for _, jn := range sortedKeys(p.Jobs) {
		job := p.Jobs[jn]
		uses := map[string]bool{}

		lists := []*[]Step{&job.Steps}
		if job.Hooks != nil {
			lists = append(lists, &job.Hooks.Failed, &job.Hooks.Stopped, &job.Hooks.Always)
		}

		for _, list := range lists {
			for i := range *list {
				st := &(*list)[i]
				if !g.set.Images[st.Image].inRegistry() {
					continue
				}

				if st.Trust == trustPinned || job.Trust == trustPinned {
					return fmt.Errorf("%w: run %s, job %s: a pinned step runs only in an image pinned by its digest, not image %s of the registry", ErrSpec, run, jn, st.Image)
				}

				node := imageNode(st.Image)
				if !name.MatchString(node) {
					return fmt.Errorf("%w: run %s: image %s gives no piperun job's name for its image node", ErrSpec, run, st.Image)
				}

				n := nodes[node]
				im := g.set.Images[st.Image]
				n.Image = &ImageNode{Service: serviceRegistry, Name: im.Name, Digest: im.Digest}
				nodes[node] = n
				uses[node] = true
				st.Image = "${values." + node + ".image}"
			}
		}

		for _, node := range sortedKeys(uses) {
			job.After = append(job.After, After{Job: node})
			n := nodes[node]
			n.On = union(n.On, job.On)
			nodes[node] = n
		}

		p.Jobs[jn] = job
	}

	for _, node := range sortedKeys(nodes) {
		if _, ok := p.Jobs[node]; ok {
			return fmt.Errorf("%w: run %s: the image node %s would take a job's name", ErrSpec, run, node)
		}

		if _, ok := p.Triggers[node]; ok {
			return fmt.Errorf("%w: run %s: the image node %s would take a trigger's name", ErrSpec, run, node)
		}

		p.Jobs[node] = nodes[node]
	}

	if len(nodes) > 0 {
		p.Services = map[string]map[string]string{serviceRegistry: {serviceRegistry: g.set.Registry}}
	}

	return nil
}

// imageNode is the name of the image node of an image of the registry, which a value's path names.
func imageNode(image string) string { return imageNodePrefix + strings.ReplaceAll(image, "-", "_") }

// union is a and those of b it lacks, in order.
func union(a, b []string) []string {
	for _, v := range b {
		if !slices.Contains(a, v) {
			a = append(a, v)
		}
	}

	return a
}

// stopped is the pipeline's stopped hook: a build a person stopped, or a newer head of its change
// superseded, ends its run with pipelinegen end, so the statuses its plan left pending end with the
// reason and a continuous run's next build no longer waits for the round. A stop never starts the
// suites' last jobs, which would have ended them. piperun runs the hook once the build's other work
// ended, in a task of its own: on a branch with the commit checked out again, as the plan job checks
// it out; for a pull request a pinned tool that fetches the change itself, as deal does, never reading
// the change's code. A build stopped before it recorded anything has nothing to end.
func (g *gen) stopped(r plugin.SpecRun) *BuildHooks {
	// the build's own stopped task takes no input, so it can't read a candidate's hand-off: the train
	// counts a stopped candidate's build lost once its beat goes silent
	if train(r) {
		return nil
	}

	st := g.own(r.Name, "")
	st.Name = "end the run"
	st.Run = []string{tools + toolPipelinegen, "end", "--run", r.Name}

	if proposed(r) {
		st.Run = append(st.Run, g.changeArgs(r)...)
	} else {
		st.Run = append(st.Run, "--trigger", ".")
	}

	st.Trust = trustPinned

	return &BuildHooks{Stopped: []Step{st}}
}

// claim takes a suite's two jobs' names and its gate value's for the pipeline, refusing a name
// another node has.
func claim(taken, values map[string]string, run, suite string) error {
	if !name.MatchString(suite) || !name.MatchString(suite+batchesSuffix) {
		return fmt.Errorf("%w: run %s: suite %q gives no piperun job's name", ErrSpec, run, suite)
	}

	for _, n := range []string{suite, suite + batchesSuffix} {
		if what, ok := taken[n]; ok {
			return fmt.Errorf("%w: run %s: suite %s's job %s would take the name of the pipeline's %s %s", ErrSpec, run, suite, n, what, n)
		}

		taken[n] = "job"
	}

	v := gateValue(suite)
	if other, ok := values[v]; ok || !valueName.MatchString(v) {
		return fmt.Errorf("%w: run %s: suite %s's gate value %s is no piperun value's name or is %s's", ErrSpec, run, suite, v, other)
	}

	values[v] = suite

	return nil
}

// gateValue is the plan job's value that says whether the suite runs anything: its gate, as
// pipelinegen's tree writes it.
func gateValue(suite string) string { return "gate_" + strings.ReplaceAll(suite, "-", "_") }

// trustedEnv is the trusted keys of the config the pipeline was written from, which pipelinegen reads a
// proposed change's config with: no secret, so every step that calls pipelinegen gets them.
func (g *gen) trustedEnv() map[string]string {
	if g.s.Trusted == "" {
		return nil
	}

	return map[string]string{envTrusted: g.s.Trusted}
}

// own is a step of pipelinegen's own: the tool in the planner's pinned image, with the run's tokens, the
// trusted keys and pipelinegen's variables.
func (g *gen) own(run, suite string) Step {
	env := map[string]string{envStep: "1", envRun: run, envTrigger: "."}
	if g.s.Trusted != "" {
		env[envTrusted] = g.s.Trusted
	}

	if suite != "" {
		env[envSuite] = suite
	}

	return Step{
		Image: g.set.Planner.Pinned, Tools: []string{toolPipelinegen}, Env: env,
		Secrets: g.tokens(plugin.Purposes...), Rerun: rerunSafe,
	}
}

// plan is the run's planning job: the commit planned in one step, as the Concourse runner plans a
// branch's, then each suite's gate and batches dealt once, so every batch of the suite runs the same
// share whenever it starts.
//
// A plan job that failed or was stopped ends each suite of the run, as the Concourse runner's
// report-error does for a suite job that broke or was aborted: report suite closes the statuses the
// plan left pending with the reason, here that the suite's start never finished, as no suite job of
// the run starts after it.
func (g *gen) plan(r plugin.SpecRun, trigger string, deals []Step, suites []string) Job {
	g.cachePlan()

	st := g.own(r.Name, "")
	st.Name = "plan"
	st.Run = []string{tools + toolPipelinegen, "plan", "--run", r.Name, "--trigger", ".", "--root", ".", "--cache", planPath}
	st.Tools = []string{toolPipelinegen, toolBazelisk}
	st.Env[envBazelisk] = tools + toolBazelisk
	st.Caches = map[string]string{planCache: planPath}
	st.Image, st.Trust = g.set.Planner.Image, trustPinned

	// the plan in an image of the registry runs unpinned: a pinned step runs only in an image pinned by
	// its digest, and a branch's build, trusted, may give a step that isn't pinned a secret that writes
	if g.set.Images[st.Image].inRegistry() {
		st.Trust = ""
	}

	g.withPlans(st)

	if handsOff(r) {
		st.Run = append(st.Run, "--gate", handoffDir)
		st.Values = map[string]Value{"handoff": {Type: "list", From: "file", Path: handoffDir + "/gate.json"}}
	}

	return Job{
		On: []string{trigger}, Needs: g.set.Planner.Needs,
		Timeout: duration(g.planMinutes() + g.stepMinutes()),
		Steps:   append([]Step{{Uses: "git"}, st}, deals...),
		Hooks:   g.endsOnFailure(r, ".", suites),
	}
}

// endsOnFailure are a planning job's hooks: a job that failed or was stopped ends each suite of the run,
// reading the config from root.
func (g *gen) endsOnFailure(r plugin.SpecRun, root string, suites []string) *Hooks {
	ends := make([]Step, 0, len(suites))
	for _, suite := range suites {
		ends = append(ends, g.reportSuite(r.Name, suite, root, dealtDir+"/"+suite+"/batches"))
	}

	return &Hooks{Failed: ends, Stopped: ends}
}

// proposedPlan is a pull request's plan job: the change planned where its code runs, with only the
// secrets that read, into the plan it hands the write job with the config beside it. It writes no
// record and no status; a plan job that failed or was stopped still ends the suites, in pinned hooks.
func (g *gen) proposedPlan(r plugin.SpecRun, trigger string, suites []string) Job {
	g.cachePlan()

	pg := tools + toolPipelinegen
	env := map[string]string{envStep: "1", envRun: r.Name, envTrigger: ".", envBazelisk: tools + toolBazelisk}

	if g.s.Trusted != "" {
		env[envTrusted] = g.s.Trusted
	}

	st := Step{
		Name: "plan", Image: g.set.Planner.Image, Tools: []string{toolPipelinegen, toolBazelisk}, Env: env,
		Secrets: g.readSecrets(), Caches: map[string]string{planCache: planPath}, Rerun: rerunSafe,
		Outputs: map[string]string{outPlan: planDir},
		Shell: lines(
			pg+" plan --run "+r.Name+" --trigger "+planTrigger(r)+" --root . --cache "+planPath+" --out "+planDir,
			"cp pipelinegen.yaml "+planDir+"/",
		),
	}

	return Job{
		On: []string{trigger}, Needs: g.set.Planner.Needs,
		Inputs:  candidateInputs(r, nil),
		Timeout: duration(g.planMinutes()),
		Steps:   []Step{{Uses: "git"}, st},
		Hooks:   g.endsOnFailure(r, ".", suites),
	}
}

// planTrigger is the proposed plan's trigger: the change's checkout, or a candidate's hand-off beside
// the candidate's checkout.
func planTrigger(r plugin.SpecRun) string {
	if train(r) {
		return candidateDir
	}

	return "."
}

// write is a pull request's write job, pinned: the plan job's plan written, as the Concourse runner's
// write task does, and each suite dealt, from the change it fetches from the run's remote. The change's
// identity is piperun's (PIPERUN_COMMIT, PIPERUN_CHANGE_*), never the plan job's, which ran its code.
func (g *gen) write(r plugin.SpecRun, trigger string, deals []Step, suites []string) Job {
	st := g.own(r.Name, "")
	st.Name = "write the plan"
	st.Run = slices.Concat([]string{tools + toolPipelinegen, "plan", "--run", r.Name}, g.changeArgs(r),
		[]string{"--from", outPlan, "--gate", handoffDir, "--cache", writeCache})
	st.Trust = trustPinned
	st.Values = map[string]Value{"handoff": {Type: "list", From: "file", Path: handoffDir + "/gate.json"}}
	g.withPlans(st)

	return Job{
		On: []string{trigger}, After: []After{{Job: jobPlan}}, Needs: g.set.Planner.Needs,
		Inputs:  candidateInputs(r, map[string]Input{outPlan: {Artifact: jobPlan + "/" + outPlan}}),
		Timeout: duration(g.planMinutes()),
		Steps:   append([]Step{st}, deals...),
		Hooks:   g.endsOnFailure(r, outPlan, suites),
		Trust:   trustPinned,
	}
}

// withPlans gives a step that writes the run's plan the plans' bucket key, when the config names one.
func (g *gen) withPlans(st Step) {
	if pl := g.s.Plans; pl != nil {
		st.Secrets[plugin.EnvPlansAccessKeyID] = pl.AccessKeyID
		st.Secrets[plugin.EnvPlansSecretAccessKey] = pl.SecretAccessKey
		g.secret(pl.AccessKeyID, true)
		g.secret(pl.SecretAccessKey, true)
	}
}

// readSecrets are a step's that runs a proposed change's code: the read purpose's token and ssh key,
// and a store plugin's reading key.
func (g *gen) readSecrets() map[string]string {
	out := g.tokens(plugin.PurposeRead)

	if st := g.s.Store; st != nil && st.Read != nil {
		out[plugin.EnvStoreAccessKeyID] = st.Read.AccessKeyID
		out[plugin.EnvStoreSecretAccessKey] = st.Read.SecretAccessKey
		g.secret(st.Read.AccessKeyID, false)
		g.secret(st.Read.SecretAccessKey, false)
	}

	return out
}

// readOnly refuses a pull request's run whose plan job would hold a secret that writes: piperun gives
// such a secret to no step that runs a change's code, so the plan would fail on every change.
func (g *gen) readOnly(r plugin.SpecRun) error {
	var errs []error

	for _, env := range sortedKeys(g.readSecrets()) {
		if v := g.readSecrets()[env]; g.secrets[v].Writes {
			errs = append(errs, fmt.Errorf("%w: run %s: its plan runs the change's code and reads with %s, which is %s, a secret that writes: give github.tokens.read a token that only reads", ErrSpec, r.Name, env, v))
		}
	}

	return errors.Join(errs...)
}

// reportSuite is pipelinegen's report suite: the suite's end and status from the batches dir dealt it,
// with the config read from root.
func (g *gen) reportSuite(run, suite, root, batches string) Step {
	st := g.own(run, suite)
	st.Name = "end of " + suite
	st.Run = []string{tools + toolPipelinegen, "report", "suite", "--root", root, "--batches", batches}
	st.Trust = trustPinned

	return st
}

func (g *gen) cachePlan() {
	if _, ok := g.caches[planCache]; !ok {
		g.caches[planCache] = Cache{}
	}
}

// build is the ci-build job: the CI program built once a build with the pinned Bazelisk, in Bazel's
// own cache, and handed on as an artifact, which reaches a batch on any worker in any image.
func (g *gen) build(r plugin.SpecRun, trigger string) (Job, error) {
	pr := g.set.Program
	if err := g.image(pr.Image); err != nil {
		return Job{}, fmt.Errorf("program: %w", err)
	}

	g.cache(cacheBazel)

	sh := make([]string, 0, 7)
	buildTools := []string{toolBazelisk}

	var env map[string]string

	// a pull request's program is built from the commit its run tests, the head merged into its base,
	// read with the trusted keys as deal reads them
	if proposed(r) && !train(r) {
		sh = append(sh, tools+toolPipelinegen+" tested --run "+r.Name+" --trigger .")
		buildTools = []string{toolPipelinegen, toolBazelisk}
		env = g.trustedEnv()
	}

	shell := lines(append(sh,
		"export BAZELISK_HOME="+cacheDir+"/bazelisk",
		`bazel() { `+tools+toolBazelisk+` --output_user_root=`+cacheDir+`/bazel "$@"; }`,
		"trap 'bazel shutdown' EXIT",
		"bazel build "+pr.Target,
		"mkdir -p "+dirProgram,
		`cp -L "$(bazel info execution_root)/$(bazel cquery --output=files `+pr.Target+`)" `+dirProgram+"/"+outProgram,
	)...)

	return Job{
		On: []string{trigger}, Needs: pr.Needs, Timeout: duration(cmp.Or(pr.Minutes, g.planMinutes())),
		Steps: []Step{
			{Uses: "git"},
			{
				Name: "build " + pr.Target, Image: pr.Image, Env: env,
				Caches:  map[string]string{cacheBazel: cacheDir},
				Tools:   buildTools,
				Outputs: map[string]string{outProgram: dirProgram},
				Shell:   shell,
			},
		},
	}, nil
}

// trigger is the run's trigger in piperun's words, by the name its jobs start on: push for a
// branch, the run's own name for a timer, manual by hand. A pull request's or a forge's run can't
// run on piperun yet.
func (g *gen) trigger(r plugin.SpecRun) (string, Trigger, error) {
	t := r.Trigger
	res := g.set.Resource.Name

	switch t.Kind {
	case "branch":
		return "push", Trigger{Uses: "git", With: map[string]any{"resource": res, "branch": t.Branch}}, nil
	case plugin.TriggerContinuous:
		return "push", Trigger{Uses: "git", With: map[string]any{"resource": res, "branch": t.Branch, "mode": "continuous"}}, nil
	case "timer":
		trig, err := g.cron(r)

		return r.Name, trig, err
	case "manual":
		trig := Trigger{Uses: "manual"}
		if t.Branch != "" {
			trig.With = map[string]any{"branch": t.Branch}
		}

		return "manual", trig, nil
	case plugin.TriggerPullRequests:
		if t.Forge != "" {
			return "", Trigger{}, fmt.Errorf("%w: run %s: changes from the forge %s can't run on piperun yet", ErrSpec, r.Name, t.Forge)
		}

		if g.set.Integration != "" {
			with, err := integrationPR(r)

			return triggerPull, Trigger{Uses: g.set.Integration, With: with}, err
		}

		return triggerPull, Trigger{Uses: "change", With: change(t)}, nil
	case plugin.TriggerTrain:
		base, err := g.trainBase(r)
		if err != nil {
			return "", Trigger{}, err
		}

		return triggerPull, Trigger{Uses: "change", With: map[string]any{"base": base, "head": candidateHeads, "labels": []string{proposalLabel}}}, nil
	}

	return "", Trigger{}, fmt.Errorf("%w: run %s: a %s trigger can't run on piperun yet", ErrSpec, r.Name, t.Kind)
}

// change is a pull request run's change trigger: its filters, no fork's change, whose build gets no
// secret to plan it with, and every open change built again when its base moves, as the Concourse
// runner's sweep hands a stalled head on.
func change(t plugin.SpecTrigger) map[string]any {
	with := map[string]any{"base": t.Base, "forks": false, "rebuild_on_base": true}

	if t.Draft != nil {
		with["draft"] = *t.Draft
	}

	if len(t.Labels) > 0 {
		with["labels"] = t.Labels
	}

	if len(t.LabelsWithout) > 0 {
		with["labels_without"] = t.LabelsWithout
	}

	if t.Head != "" {
		with["head"] = t.Head
	}

	return with
}

// integrationPR is a pull request run's trigger on a repository an integration imported: the
// integration's pr event, into the run's base, with the same fork and base rules as change. The event
// filters by one label and by drafts left out; a filter it can't say is refused rather than dropped.
func integrationPR(r plugin.SpecRun) (map[string]any, error) {
	t := r.Trigger
	with := map[string]any{"event": "pr", "branches": []string{t.Base}, "forks": false, "rebuild_on_base": true}

	var cant []string

	switch {
	case t.Draft == nil:
	case !*t.Draft:
		with["drafts"] = false
	default:
		cant = append(cant, "draft: true (drafts alone)")
	}

	switch len(t.Labels) {
	case 0:
	case 1:
		with["labels"] = t.Labels
	default:
		cant = append(cant, "more than one label (the event matches any one of them)")
	}

	if len(t.LabelsWithout) > 0 {
		cant = append(cant, "labels_without")
	}

	if t.Head != "" {
		cant = append(cant, "head")
	}

	if len(cant) > 0 {
		return nil, fmt.Errorf("%w: run %s: the integration's pr event can't filter by %s", ErrSpec, r.Name, strings.Join(cant, ", "))
	}

	return with, nil
}

// cron is a timer run's trigger: its start each day it names, late by up to its window; piperun
// builds a commit only once, as a timer run that skips an unchanged commit does.
func (g *gen) cron(r plugin.SpecRun) (Trigger, error) {
	tm := r.Trigger.Timer
	if tm == nil {
		return Trigger{}, fmt.Errorf("%w: run %s: a timer without its times", ErrSpec, r.Name)
	}

	start, err := clock(tm.Start)
	if err != nil {
		return Trigger{}, fmt.Errorf("%w: run %s: start: %w", ErrSpec, r.Name, err)
	}

	stop, err := clock(tm.Stop)
	if err != nil {
		return Trigger{}, fmt.Errorf("%w: run %s: stop: %w", ErrSpec, r.Name, err)
	}

	window := (stop - start + 24*60) % (24 * 60)
	if window == 0 {
		window = 24 * 60
	}

	days := "*"
	if len(tm.Days) > 0 {
		days = strings.ToLower(strings.Join(tm.Days, ","))
	}

	with := map[string]any{
		"schedule": fmt.Sprintf("%d %d * * %s", start%60, start/60, days),
		"window":   strconv.Itoa(window) + "m",
		"branch":   r.Trigger.Branch,
	}

	if tm.Location != "" {
		with["location"] = tm.Location
	}

	return Trigger{Uses: "cron", With: with}, nil
}

// clock reads "H:MM" as minutes since midnight.
func clock(s string) (int, error) {
	h, m, ok := strings.Cut(s, ":")

	hh, errH := strconv.Atoi(h)
	mm, errM := strconv.Atoi(m)

	if !ok || errH != nil || errM != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("%w: %q is no H:MM", ErrSpec, s)
	}

	return hh*60 + mm, nil
}

// suite is a suite's step of the plan job that deals it, its batches' job and its last job.
func (g *gen) suite(r plugin.SpecRun, rs plugin.SpecRunSuite, su plugin.SpecSuite, trigger string) (Step, Job, Job, error) {
	where := "run " + r.Name + ", suite " + su.Name

	switch {
	case su.Steps == nil && su.RunSlice == "":
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s has neither steps nor a run_slice for the CI program to run", ErrSpec, where)
	case len(su.WholeSuite) > 0:
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s: its whole-suite checks are Concourse tasks, which piperun can't run yet", ErrSpec, where)
	case su.Image == "":
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s has no image", ErrSpec, where)
	case su.Steps != nil && su.Steps.PrepareImage != "" && su.Steps.PrepareImage != su.Image:
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s prepares in image %s and runs its slices in %s; on piperun a batch prepares and runs in one step's container, so in one image", ErrSpec, where, su.Steps.PrepareImage, su.Image)
	case rs.Minutes <= 0:
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s has no time limit", ErrSpec, where)
	case rs.Records && trustedRun(r) && !g.fetchesCorrelators:
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s records, and its batches' end fetches the suite's correlators from pipelinegen %s on: pin it or a later release", ErrSpec, where, minRecordingTag)
	case proposed(r) && rs.Records:
		return Step{}, Job{}, Job{}, fmt.Errorf("%w: %s records, which a pull request's run can't on piperun: its batch's end observes the head's checkout, not the merge the slices ran on", ErrSpec, where)
	}

	if err := g.image(su.Image); err != nil {
		return Step{}, Job{}, Job{}, fmt.Errorf("%s: %w", where, err)
	}

	batches, err := g.batches(r, rs, su, trigger)
	if err != nil {
		return Step{}, Job{}, Job{}, fmt.Errorf("%s: %w", where, err)
	}

	return g.deal(r, su.Name, len(batches.Matrix[matrixKey])), batches, g.end(r, su.Name, trigger), nil
}

// deal is the step that deals the suite, as the Concourse runner's start task does, in one pinned run of
// pipelinegen deal: a build that handed nothing on deals nothing; otherwise the suite's gate is written,
// open when the plan selected some of its slices, and when it opens, the start recorded, the tested
// commit checked and the batches dealt, once for every batch. pipelinegen deals as many batches as the
// suite's batches or batch_minutes say, which the spec doesn't carry: more than the matrix runs fail
// the step, as their slices would never run. A pull request's write job has no checkout: deal fetches
// the change into a directory of its own, as the plan's write did.
func (g *gen) deal(r plugin.SpecRun, suite string, n int) Step {
	dir := dealtDir + "/" + suite

	st := g.own(r.Name, suite)
	st.Name = "deal " + suite
	st.Run = []string{tools + toolPipelinegen, "deal", "--run", r.Name, "--suite", suite}

	if proposed(r) {
		st.Run = append(st.Run, g.changeArgs(r)...)
	} else {
		st.Run = append(st.Run, "--trigger", ".")
	}

	st.Run = append(st.Run, "--out", dir)

	if handsOff(r) {
		st.Run = append(st.Run, "--handoff", handoffDir+"/gate.json")
	}

	st.Run = append(st.Run, "--most", strconv.Itoa(max(n, 1)))
	st.Trust = trustPinned
	st.Outputs = map[string]string{suite: dir}
	st.Values = map[string]Value{gateValue(suite): {Type: "list", From: "file", Path: dir + "/gate/gate.json"}}

	return st
}

// batches is the suite's batches' job: once the plan dealt the suite something and ci-build passed, a
// matrix of its batches, each a step that runs its dealt batch through the CI program and a hook, the
// batch's end. Each piperun step is a container of its own, with only the work directory and the caches kept
// between steps, so the prepare and the slices run in one.
func (g *gen) batches(r plugin.SpecRun, rs plugin.SpecRunSuite, su plugin.SpecSuite, trigger string) (Job, error) {
	n := g.width(su)
	if n < 1 || n > maxMatrix {
		return Job{}, fmt.Errorf("%w: %d batches; piperun runs a matrix of 1 to %d, so set the runner config's batches.%s within it", ErrSpec, n, maxMatrix, su.Name)
	}

	run, err := g.batchStep(r, rs, su)
	if err != nil {
		return Job{}, err
	}

	job := Job{
		On: []string{trigger}, After: []After{{Job: dealer(r)}, {Job: jobBuild}},
		If:    "values." + dealer(r) + "." + gateValue(su.Name) + ".length > 0",
		Needs: g.set.needs(su.Name),
		Inputs: map[string]Input{
			dirProgram: {Artifact: jobBuild + "/" + outProgram},
			dealtInput: {Artifact: dealer(r) + "/" + su.Name},
		},
		Timeout: duration(rs.Minutes + g.stepMinutes()),
		Steps:   []Step{{Uses: "git"}, run},
		Hooks:   &Hooks{Always: []Step{g.batchEnd(r, rs, su.Name, n > 1)}},
	}

	// the matrix numbers the batches as pipelinegen does, from 0
	if n > 1 {
		job.Matrix = map[string][]string{matrixKey: {}}
		for i := range n {
			job.Matrix[matrixKey] = append(job.Matrix[matrixKey], strconv.Itoa(i))
		}
	}

	return job, nil
}

// width is how many batches the suite's matrix runs, fixed when the file is written: the runner config's
// batches for the suite, else the batches the spec says pipelinegen deals it.
func (g *gen) width(su plugin.SpecSuite) int {
	if n, ok := g.set.Batches[su.Name]; ok {
		return n
	}

	n := cmp.Or(su.Batches, su.Parallel, defaultParallel)

	// a batch limit deals more batches where the slices' times need them, as many again at most here:
	// the runner's batches setting says how many a suite really needs
	if su.BatchLimit > 0 && n <= maxMatrix {
		n = min(2*n, maxMatrix)
	}

	return n
}

// batchIndex is pipelinegen's number of the step's batch, its matrix value, 0 without a matrix. A
// batch past those pipelinegen dealt has nothing to run: it still leaves its outputs, empty, as piperun
// fails a step that passes without writing them, and its end has nothing to read in them.
var batchIndex = []string{
	`b=${` + envMatrix + `:-0}`,
	`if [ ! -f ` + dealtInput + `/batches/"$b"/slices.json ]; then`,
	`  mkdir -p ` + batchDir + `/` + outResult + ` ` + batchDir + `/` + outCoverage,
	`  echo "pipelinegen dealt no batch $b: nothing to run"`,
	`  exit 0`,
	`fi`,
}

// batchStep runs the step's batch through the CI program, as a Concourse task file's batch runs: the
// program finds pipelinegen at <task dir>/tools/pipelinegen, the dealt batches at batches/ and the
// tree at source/ (its own link to the checkout), and calls pipelinegen's slice setup-end, list, start
// and end. The task directory's result and coverage are links into the work directory, the step's
// outputs, which the batch's end, a hook of the job, reads. The step runs the commit's code, so it
// holds no token.
func (g *gen) batchStep(r plugin.SpecRun, rs plugin.SpecRunSuite, su plugin.SpecSuite) (Step, error) {
	env := map[string]string{}

	for k, v := range rs.Params {
		if strings.HasPrefix(k, "PIPELINEGEN_") {
			return Step{}, fmt.Errorf("%w: param %s is pipelinegen's own", ErrSpec, k)
		}

		// {cache} is the batch's cache, as pipelinegen's drivers read it
		env[k] = strings.ReplaceAll(v, "{cache}", cacheDir)
	}

	env[envRun] = r.Name
	env[envSuite] = su.Name
	env[envRecord] = strconv.FormatBool(rs.Records)
	env[envRunFile] = "batches/run.json"
	maps.Copy(env, g.trustedEnv())

	secrets, err := g.stepSecrets(r, rs)
	if err != nil {
		return Step{}, err
	}

	cache := cacheImage + su.Image
	if !name.MatchString(cache) {
		return Step{}, fmt.Errorf("%w: its cache's name %s is too long for piperun", ErrSpec, cache)
	}

	g.cache(cache)

	// a pull request's batch runs on the commit its run tests, the one deal dealt it for
	var tested []string
	if proposed(r) && !train(r) {
		tested = []string{tools + toolPipelinegen + " tested --run " + r.Name + " --trigger . --expect " + dealtInput + "/tested"}
	}

	sh := slices.Concat(batchIndex, tested, []string{
		"mkdir -p " + taskDir + "/tools " + batchDir + "/result " + batchDir + "/coverage",
		"cp " + tools + toolPipelinegen + " " + taskDir + "/tools/" + toolPipelinegen,
		"cp -R " + dealtInput + "/batches " + taskDir + "/batches",
		`ln -s "$PWD"/` + batchDir + "/result " + taskDir + "/result",
		`ln -s "$PWD"/` + batchDir + "/coverage " + taskDir + "/coverage",
		`export ` + envBatch + `="$b"`,
		program + " batch " + su.Name + " " + taskDir,
	})

	return Step{
		Name: su.Name, Image: su.Image, Env: env, Secrets: secrets,
		Caches: map[string]string{cache: cacheDir},
		Tools:  []string{toolPipelinegen},
		// a suite that runs containers of its own nests them, never privileged
		Nested:  su.Privileged,
		Devices: g.set.Devices[su.Name],
		Outputs: map[string]string{outResult: batchDir + "/" + outResult, outCoverage: batchDir + "/" + outCoverage},
		Shell:   lines(sh...),
	}, nil
}

// batchEnd is pipelinegen's report batch-end for the job's batch, as the Concourse runner's batch's
// ensure, and a hook that runs however the batch's step ended. piperun runs a hook that holds a
// writing token as a task of its own, with a fresh checkout, the job's inputs and the batch's outputs
// where the step had them, and in a pull request's build only a pinned tool: so the end names the
// batch by the variable that holds it and the tree the slices ran on, where the batch's journal
// names the task directory's. It writes how each slice ended, says a batch pipelinegen didn't deal
// has nothing to end, and fails when a slice didn't pass.
//
// A recording run's end observes, with the suite's correlators, each slice the batch left unobserved
// (a task file's batch observes none itself), so it runs in the planner's image, which holds what the
// correlators need, and fetches them into tools/plugins by their pins. Only a trusted run records; in
// an image of the registry the end runs unpinned, as a trusted build allows.
func (g *gen) batchEnd(r plugin.SpecRun, rs plugin.SpecRunSuite, suite string, matrix bool) Step {
	st := g.own(r.Name, suite)
	st.Name = "end of the batch"
	st.Run = []string{
		tools + toolPipelinegen, "report", "batch-end", "--batches", dealtInput + "/batches",
		"--result", batchDir + "/" + outResult, "--source", ".",
	}
	st.Trust = trustPinned

	if rs.Records && trustedRun(r) {
		st.Image = g.set.Planner.Image
		st.Run = append(st.Run, "--tools", "tools")

		if g.set.Images[st.Image].inRegistry() {
			st.Trust = ""
		}
	}

	if matrix {
		st.Env[envFrom] = envMatrix
	} else {
		st.Env[envBatch] = "0"
	}

	return st
}

// end is the suite's last job, named after the suite: pipelinegen's report suite, as the Concourse
// runner's end task, once the batches ended however they did, so their failures are reported. It
// fails when the suite didn't pass, so a job after the suite waits for its pass. A run that hands
// commits on ends a suite only when the plan handed this one on.
//
// A pull request's end is a pinned job, the only kind that holds a secret that writes in a change's
// build: with no checkout, it reads the config deal copied and the run from deal's run file, which the
// pinned write job wrote, never the change's code.
func (g *gen) end(r plugin.SpecRun, suite, trigger string) Job {
	job := Job{
		On: []string{trigger}, After: []After{{Job: dealer(r)}, {Job: suite + batchesSuffix, When: whenEnded}},
		Needs:   g.set.Planner.Needs,
		Inputs:  map[string]Input{dealtInput: {Artifact: dealer(r) + "/" + suite}},
		Timeout: duration(g.stepMinutes()),
		// exit 4: the store refused a write that may go through on a later attempt
		Retry: &Retry{On: []string{"crash", "exit:4"}, Attempts: 5},
	}

	if handsOff(r) {
		job.If = "values." + dealer(r) + ".handoff.length > 0"
	}

	if proposed(r) {
		st := g.reportSuite(r.Name, suite, dealtInput, dealtInput+"/batches")
		st.Env[envRunFile] = dealtInput + "/gate/" + runFile
		job.Steps, job.Trust = []Step{st}, trustPinned

		return job
	}

	job.Steps = []Step{{Uses: "git"}, g.reportSuite(r.Name, suite, ".", dealtInput+"/batches")}

	return job
}

// stepSecrets are the secrets of the suite's prepare and its batches, which share one step: a
// variable both name must be filled by the same var. A var that writes is given only in a run whose
// every build is trusted, where piperun opens it on a trusted worker alone; a run that may build a
// proposed change, whose batch runs the change's code, holds none.
func (g *gen) stepSecrets(r plugin.SpecRun, rs plugin.SpecRunSuite) (map[string]string, error) {
	out := map[string]string{}
	writing := g.writingVars()

	for _, kind := range []map[string]string{rs.Secrets.Prepare, rs.Secrets.Batch} {
		for env, v := range kind {
			if have, ok := out[env]; ok && have != v {
				return nil, fmt.Errorf("%w: secret %s is %s for the prepare and %s for the batches, which run in one step", ErrSpec, env, have, v)
			}

			if g.writes(v, writing) && !trustedRun(r) {
				return nil, fmt.Errorf("%w: secret %s is %s, which writes: a batch of a run that may build a proposed change runs its code and holds no secret that writes", ErrSpec, env, v)
			}

			out[env] = v
		}
	}

	for _, v := range out {
		g.secret(v, slices.Contains(writing, v))
	}

	return out, nil
}

// writes is whether the var writes: one of pipelinegen's writing tokens and keys, or declared writing.
func (g *gen) writes(v string, writing []string) bool {
	d, ok := g.set.Secrets.Declare[v]

	return slices.Contains(writing, v) || ok && declaredWrites(d)
}

// duration is a time limit in piperun's words: whole hours as hours, else minutes.
func duration(minutes int) string {
	if minutes%60 == 0 {
		return strconv.Itoa(minutes/60) + "h"
	}

	return strconv.Itoa(minutes) + "m"
}

// lines is a shell step's script, a line each.
func lines(l ...string) string { return strings.Join(l, "\n") + "\n" }

func sortedKeys[V any](m map[string]V) []string {
	out := slices.Collect(maps.Keys(m))
	slices.Sort(out)

	return out
}

// knownSuites refuses a setting by suite that names a suite the config lacks.
func (g *gen) knownSuites(key string, suites []string) error {
	slices.Sort(suites)

	var errs []error

	for _, suite := range suites {
		if _, ok := g.suites[suite]; !ok {
			errs = append(errs, fmt.Errorf("%w: %s.%s names no suite of the config", ErrSpec, key, suite))
		}
	}

	return errors.Join(errs...)
}

// addTrain adds a train run's own pipeline to f, beside the run's.
func (g *gen) addTrain(f File, r plugin.SpecRun, names map[string]string) error {
	name := names[r.Name] + trainSuffix
	if slices.Contains(slices.Collect(maps.Values(names)), name) {
		return fmt.Errorf("%w: run %s: its train's pipeline %s would take another run's name", ErrSpec, r.Name, name)
	}

	tp, err := g.trainPipeline(r, names[r.Name])
	if err != nil {
		return err
	}

	f.Pipelines[name] = tp

	return nil
}

// trainBase is the branch a train run lands on: the branch of the run it lands for.
func (g *gen) trainBase(r plugin.SpecRun) (string, error) {
	if !g.proposesTrains {
		return "", fmt.Errorf("%w: run %s is a train, whose step proposes its candidates to piperun from pipelinegen %s on: pin it or a later release", ErrSpec, r.Name, minTrainTag)
	}

	if r.Trigger.Train == nil {
		return "", fmt.Errorf("%w: run %s is a train that names no run it lands for", ErrSpec, r.Name)
	}

	for _, o := range g.s.Runs {
		if o.Name == r.Trigger.Train.Run && o.Trigger.Branch != "" {
			return o.Trigger.Branch, nil
		}
	}

	return "", fmt.Errorf("%w: run %s lands for run %s, which builds no branch", ErrSpec, r.Name, r.Trigger.Train.Run)
}

// trainPipeline is a train run's own pipeline: every sweep, a trusted build of the branch's tip whose
// source job hands the tree on and whose pinned train job moves the train with the land token, pushing
// each candidate's branch and proposing it to the run's pipeline, candidates, with its hand-off. A
// pinned job has no checkout, so the tree comes as an artifact; the train fetches and pushes on its own.
func (g *gen) trainPipeline(r plugin.SpecRun, candidates string) (Pipeline, error) {
	base, err := g.trainBase(r)
	if err != nil {
		return Pipeline{}, err
	}

	every, err := everyMinutes(r.Trigger.SweepEvery)
	if err != nil {
		return Pipeline{}, fmt.Errorf("%w: run %s: sweep_every: %w", ErrSpec, r.Name, err)
	}

	tick := Trigger{Uses: "cron", With: map[string]any{"schedule": every, "branch": base, "always": true}}

	source := Job{
		On: []string{trainTick}, Needs: g.set.Planner.Needs, Timeout: duration(g.stepMinutes()),
		Steps: []Step{
			{Uses: "git"},
			{
				Name: "the tree", Image: g.set.Planner.Image, Outputs: map[string]string{sourceTree: sourceTree},
				Shell: lines("mkdir -p "+sourceTree, "git archive HEAD | tar -x -C "+sourceTree),
			},
		},
	}

	st := g.own(r.Name, "")
	st.Name = "move the train"
	st.Run = []string{tools + toolPipelinegen, "train", "--run", r.Name, "--root", trainRoot, "--out", trainOut, "--propose", proposeFile}
	st.Outputs = map[string]string{trainOut: trainOut}
	st.Trust = trustPinned

	if land := r.Trigger.Train.LandToken; land != "" && len(g.s.GitHub.Tokens) > 0 {
		st.Secrets[envLandToken] = land
		g.secret(land, true)
	}

	move := Job{
		On: []string{trainTick}, After: []After{{Job: jobSource}}, Needs: g.set.Planner.Needs,
		Inputs:   map[string]Input{trainRoot: {Artifact: jobSource + "/" + sourceTree}},
		Timeout:  duration(g.planMinutes()),
		Steps:    []Step{st},
		Trust:    trustPinned,
		Proposes: []string{candidates},
	}

	p := Pipeline{Triggers: map[string]Trigger{trainTick: tick}, Jobs: map[string]Job{jobSource: source, jobTrain: move}}

	return p, g.imageNodes(r.Name, &p)
}

var errPeriod = errors.New("no cron schedule")

// everyMinutes is a sweep's period as a cron schedule of whole minutes: every minute when unset.
func everyMinutes(every string) (string, error) {
	if every == "" {
		return "* * * * *", nil
	}

	d, err := time.ParseDuration(every)
	if err != nil || d < time.Minute || d%time.Minute != 0 {
		return "", fmt.Errorf("%w: %q is no period of whole minutes", errPeriod, every)
	}

	switch m := int(d / time.Minute); {
	case m == 1:
		return "* * * * *", nil
	case m < 60 && 60%m == 0:
		return fmt.Sprintf("*/%d * * * *", m), nil
	case m%60 == 0 && 24%(m/60) == 0:
		return fmt.Sprintf("0 */%d * * *", m/60), nil
	default:
		return "", fmt.Errorf("%w: %q divides no hour or day evenly, as a cron schedule must", errPeriod, every)
	}
}
