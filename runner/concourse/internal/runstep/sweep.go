package runstep

import (
	"flag"
	"path/filepath"
)

// sweep runs none of the changes' code. The planning job misses a head the
// pull requests' check orders behind ones already planned; the sweep plans
// it, and hands on planned heads whose suites never began after
// missed_after. The gate opens when the list wrote either directory.
func (t *Task) sweep([]string) int {
	run, ok := t.run()
	if !ok {
		return 2
	}

	if code := t.call(t.Env, tool, "unplanned", "--run", run, "--root", "config", "--out", "sweep", "--cache", "write-cache"); code != 0 {
		return code
	}

	gate := "[]\n"
	if t.exists("sweep/plan") || t.exists("sweep/handoff") {
		gate = `["1"]` + "\n"
	}

	return t.writeFile("gate/gate.json", gate)
}

// train moves a train run's train a step, running none of the pull requests' code: it builds, lands or
// tries again a candidate, and lists one to plan or to hand to its suites again, as the sweep lists a
// forge's change. The gate opens when it listed either.
func (t *Task) train([]string) int {
	run, ok := t.run()
	if !ok {
		return 2
	}

	if code := t.call(t.Env, tool, "train", "--run", run, "--root", "config", "--out", "sweep"); code != 0 {
		return code
	}

	gate := "[]\n"
	if t.exists("sweep/plan") || t.exists("sweep/handoff") {
		gate = `["1"]` + "\n"
	}

	return t.writeFile("gate/gate.json", gate)
}

// sweepPlan runs the changes' code, so it holds no credential that writes;
// the prepare command runs the base's scripts. A head that can't be planned
// leaves the others theirs; the next sweep tries it again.
func (t *Task) sweepPlan([]string) int {
	for _, pr := range t.dirs("sweep/plan") {
		if code := t.remove("sweep/head", "plans/head"); code != 0 {
			return code
		}

		if code := t.move(filepath.Join("sweep/plan", pr), "sweep/head"); code != 0 {
			return code
		}

		if t.planHead() {
			if code := t.move("plans/head", filepath.Join("plans", pr)); code != 0 {
				return code
			}

			continue
		}

		t.sayf("the sweep: pull request %s: not planned", pr)
	}

	return 0
}

func (t *Task) planHead() bool {
	if t.prepare(t.Env, "base") != 0 {
		return false
	}

	run, ok := t.run()

	return ok && t.call(t.withoutPlanner(t.Env), tool, planCmd, "--run", run, "--trigger", "sweep/head", "--root", "sweep/head",
		"--cache", "plan-cache", "--out", "plans/head") == 0
}

// again is where the write step stages the heads the sweep listed to hand on again, so pipelinegen
// judges them again in the step's own output.
const again = "handoffs/.again"

// stillToHandOn has pipelinegen judge again the heads the sweep listed to hand on again, by the
// records as they are now: a suite build may have begun while this step waited for a worker. A
// pipelinegen that can't leaves them as listed.
func (t *Task) stillToHandOn(handoff func(from, to string) int) int {
	if code := t.remove(again); code != 0 {
		return code
	}

	prs := t.dirs("sweep/handoff")
	if len(prs) == 0 {
		return 0
	}

	for _, pr := range prs {
		if code := handoff(filepath.Join("sweep/handoff", pr), filepath.Join(again, pr)); code != 0 {
			return code
		}
	}

	run, ok := t.run()
	if !ok {
		return 2
	}

	if code := t.call(t.Env, tool, "unplanned", "--run", run, "--root", "config", "--still", again, "--cache", "write-cache"); code != 0 {
		t.sayf("the sweep: the heads to hand on again weren't judged again (exit %d): handing them on as listed", code)
	}

	return 0
}

// sweepWriteFlags reads how the write step hands on: a forge's change as its run.json, a train's
// hand-offs as listed.
func (t *Task) sweepWriteFlags(args []string) (handoff func(from, to string) int, stage func(func(from, to string) int) int, ok bool) { //nolint:nonamedreturns // two steps, said apart
	fs := flag.NewFlagSet("sweep-write", flag.ContinueOnError)
	fs.SetOutput(t.Stderr)
	forge := fs.Bool("forge", false, "hand on a forge's run.json")
	train := fs.Bool("train", false, "a train's: pipelinegen train judged what it lists to hand on again")

	if err := fs.Parse(args); err != nil {
		return nil, nil, false
	}

	handoff, stage = t.handoff, t.stillToHandOn
	if *forge {
		handoff = t.handoffRun
	}

	if *train {
		stage = t.trainToHandOn
	}

	return handoff, stage, true
}

// trainToHandOn stages a train's candidates to hand on again as listed: pipelinegen train judged them
// by the records, and a train's run never takes a candidate up twice.
func (t *Task) trainToHandOn(handoff func(from, to string) int) int {
	if code := t.remove(again); code != 0 {
		return code
	}

	for _, c := range t.dirs("sweep/handoff") {
		if code := handoff(filepath.Join("sweep/handoff", c), filepath.Join(again, c)); code != 0 {
			return code
		}
	}

	return 0
}

// handOnAgain moves the heads still to hand on again among the hand-offs, adding each to list.
func (t *Task) handOnAgain(list []string) ([]string, int) {
	for _, pr := range t.dirs(again) {
		if code := t.move(filepath.Join(again, pr), filepath.Join("handoffs", pr)); code != 0 {
			return nil, code
		}

		list = append(list, pr)
	}

	return list, t.remove(again)
}

// sweepWrite runs none of the changes' code. It hands on each head whose
// plan it wrote, and each planned head whose suites never began; a shut
// gate means planned meanwhile by its planning job, or left out.
func (t *Task) sweepWrite(args []string) int {
	handoff, stage, ok := t.sweepWriteFlags(args)
	if !ok {
		return 2
	}

	if code := stage(handoff); code != 0 {
		return code
	}

	var list []string

	for _, pr := range t.dirs("plans") {
		if code := t.remove("sweep/head", "plans/head"); code != 0 {
			return code
		}

		if code := t.move(filepath.Join("sweep/plan", pr), "sweep/head"); code != 0 {
			return code
		}

		if code := t.move(filepath.Join("plans", pr), "plans/head"); code != 0 {
			return code
		}

		if code := t.remove("handoffs/.gate"); code != 0 {
			return code
		}

		run, ok := t.run()
		if !ok {
			return 2
		}

		switch {
		case t.call(t.Env, tool, planCmd, "--run", run, "--trigger", "sweep/head", "--root", "sweep/head",
			"--cache", "write-cache", "--from", "plans/head", "--gate", "handoffs/.gate") != 0:
			t.sayf("the sweep: pull request %s: its plan isn't written", pr)
		case t.holds("handoffs/.gate/gate.json", `"1"`):
			if code := handoff("sweep/head", filepath.Join("handoffs", pr)); code != 0 {
				return code
			}

			list = append(list, pr)
		}
	}

	if code := t.remove("handoffs/.gate"); code != 0 {
		return code
	}

	list, code := t.handOnAgain(list)
	if code != 0 {
		return code
	}

	if code := t.writeFile("handoffs/list.json", "["+quoted(list)+"]\n"); code != 0 {
		return code
	}

	t.outf("the sweep hands off [%s]", quoted(list))

	return 0
}
