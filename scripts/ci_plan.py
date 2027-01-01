#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
"""Decides what a CI run has to check: only what a change can break, and nothing expensive twice.

  ci_plan.py plan                    the jobs of this run, as job outputs (.github/workflows/ci.yml, job `changes`)
  ci_plan.py packages [--database]   the Go packages whose tests the change can break (--database: only those with a database)
  ci_plan.py packages --since REF    the same for this working copy against REF (make check)
  ci_plan.py runners                 every job runs on our own runners, or says why not
  ci_plan.py --self-test             the rules below against examples and against the files the tests really read

The three promises:
  1. A pull request runs lint and the jobs whose inputs it changes (INPUTS). A path no rule knows runs everything.
  2. Every push to dev runs the quick jobs completely: two green branches can be red together. The expensive ones
     (EXPENSIVE) run when their inputs changed, and not again when the pull request tested exactly this content.
     While the commit before has no green run everything runs, so a failure is never hidden by the next push.
  3. Nothing is released that was not tested completely: the push to main runs everything unless a push run of
     that commit already did. Only then ci.yml calls release.yml.
"""
import contextlib
import fnmatch
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

# Every job with the paths it reads. `*` crosses folders. A job is the unit that is run or left out.
GO = ["*.go", "go.mod", "go.sum", "cmd/*", "internal/*"]
# files outside a Go package that its tests read -> the package (the self-test finds undeclared ones)
READ_BY_GO = {
    "docs/options.md": "cmd/rcon-commander",
    "docs/config.schema.json": "internal/config",
    "docs/player-data.md": "internal/store",
    "internal/textsafe/testdata/seen.json": "internal/history",
    "docs/getting-started.md": "scripts/dist",
    "deploy/systemd/rcon-commander.service": "scripts/dist",
    "deploy/wine-update/*": "deploy/wine-update",
    "packaging/*": "scripts/dist",
    "Makefile": "scripts/dist",
    "web/public/*": "internal/api",
    # the route scan reads every source file
    "cmd/*.go": "internal/api",
    "internal/*.go": "internal/api",
}
READ_BY_WEB = ["internal/announce/testdata/lines.json", "internal/audit/testdata/actions.json", "internal/privacy/testdata/redact.json",
               "internal/textsafe/testdata/seen.json"]
IMAGE = ["Dockerfile", ".dockerignore", "LICENSE", "THIRD_PARTY_LICENSES.md"]
GO_BUILD = ["cmd/*", "internal/*", "go.mod", "go.sum", "web/web.go"]   # what is compiled into the program
INPUTS = {
    "lint": GO,
    "go-test": GO + list(READ_BY_GO),
    "go-test-postgres": GO + ["docs/player-data.md", "docs/config.schema.json", "docs/options.md"],
    "web-test": ["web/*", "scripts/browsertest/*.js"] + READ_BY_WEB,   # Prettier checks the browser test, too
    "build": GO_BUILD + ["web/*", "scripts/licenses/*", "THIRD_PARTY_LICENSES.md"],
    # reads the example configuration with the program itself
    "deploy-check": ["Dockerfile", ".dockerignore", "deploy/*", "cmd/*", "internal/config/*", "scripts/stacktest/checkconfig/*", "scripts/stacktest/k8s/*"],
    "image": GO_BUILD + ["web/*"] + IMAGE,
    # the deployment files, the commands of the setup page, the test itself, and the parts of the program that meet
    # them: start, configuration, setup code and login, database. The rest of the API has its Go tests; the complete
    # run before a release covers it here, too.
    "stack-test": ["deploy/compose/*", "deploy/portainer/*", "Dockerfile", ".dockerignore", "docs/server-setup.md",
                   "scripts/stacktest/*", "internal/store/*", "internal/auth/*", "internal/config/*", "cmd/*"],
    # operates the UI of the image in a browser: whatever is in the program, and how the image puts it together
    "browser-test": GO_BUILD + ["web/*", "Dockerfile", ".dockerignore", "scripts/browsertest/*"],
    "k8s-test": ["deploy/kubernetes/*", "Dockerfile", ".dockerignore", "scripts/stacktest/*k8s*", "scripts/stacktest/helpers_test.go"],
}
JOBS = list(INPUTS)
# minutes of containers each: a push to dev leaves them out when the pull request had them green with the same content.
# All other jobs but `image` (built when there is something to publish) run on every push to dev.
EXPENSIVE = ["stack-test", "browser-test", "k8s-test"]
ON_EVERY_PUSH = [j for j in JOBS if j != "image" and j not in EXPENSIVE]
# the jobs a draft leaves out (its fast lane); they run when the pull request is marked ready
NOT_ON_DRAFTS = ["build", "image", "stack-test", "browser-test", "k8s-test"]
# the jobs a pull request from a fork leaves out: they need our image builder. dev runs them after the merge.
NOT_ON_FORKS = ["image", "stack-test", "browser-test"]
# checked by lint, which runs always
WORKFLOWS = [".github/workflows/*", ".github/actionlint.yaml", "scripts/ci-cleanup-guard.py", "scripts/release_version.py", ".golangci.yml", ".gitleaks.toml"]
# shared inputs: the pipeline itself, the build entry points, the number of the next release
EVERYTHING = [".github/workflows/ci.yml", ".github/actions/*", "scripts/ci_plan.py", "Makefile", "VERSION"]
# inputs of no job but lint (unless a rule above names the file)
NOTHING = ["docs/*", "*.md", "LICENSE", ".gitignore", ".git-blame-ignore-revs", ".github/CODEOWNERS", ".github/dependabot.yml",
           ".github/ISSUE_TEMPLATE/*", ".github/release.yml", "deploy/*"]


# files that are in no program and no image
TEST_FILES = ["*_test.go", "*/testdata/*"]
BUILT = ["build", "image", "stack-test", "browser-test", "deploy-check"]


def matches(path, patterns):
    return any(fnmatch.fnmatchcase(path, p) for p in patterns)


def jobs_for(files):
    """The jobs the changed files need. No files: everything."""
    if not files:
        return set(JOBS)
    jobs = {"lint"}   # seconds: format, vet, and everything about the workflow files
    for f in files:
        hit = {j for j, patterns in INPUTS.items() if matches(f, patterns)}
        if matches(f, TEST_FILES) and not f.startswith("scripts/stacktest/"):
            hit -= set(BUILT)
        if matches(f, EVERYTHING):
            return set(JOBS)
        if not hit and not matches(f, WORKFLOWS + NOTHING):
            print(f"unknown path, running everything: {f}", file=sys.stderr)
            return set(JOBS)
        jobs |= hit
    # the containers of these run the image that the job `image` built
    if jobs & {"stack-test", "browser-test"}:
        jobs.add("image")
    return jobs


# ---- git and GitHub ----

def out(*cmd):
    return subprocess.run(cmd, check=True, stdout=subprocess.PIPE, text=True).stdout


def api(path, jq):
    """One GitHub API call; every line of the answer. An error stops the run: it is never read as "no"."""
    return [l for l in out("gh", "api", "--paginate", path, "--jq", jq).splitlines() if l]


def changed_files():
    """What this checkout changes against its first parent (fetch-depth: 2). A pull request is checked out as its
    merge into the base, dev gets one squashed commit per pull request. None: unknown, so everything."""
    event = os.environ.get("EVENT", "")
    if event not in ("pull_request", "merge_group", "push"):
        return None
    if subprocess.run(["git", "rev-parse", "-q", "--verify", "HEAD^1"], stdout=subprocess.DEVNULL).returncode:
        return None
    if event == "push" and os.environ.get("BEFORE") != out("git", "rev-parse", "HEAD^1").strip():
        return None   # more than one commit, or a rewritten branch
    # a renamed file counts with both names
    return out("git", "diff", "--name-only", "--no-renames", "HEAD^1", "HEAD").splitlines() or None


def green_jobs(repo, sha, event=None):
    """The names of the jobs that succeeded at sha, one set per green run of ci.yml."""
    query = f"repos/{repo}/actions/workflows/ci.yml/runs?head_sha={sha}&status=success" + (f"&event={event}" if event else "")
    return [set(api(f"repos/{repo}/actions/runs/{run}/jobs", '.jobs[]|select(.conclusion=="success")|.name'))
            for run in api(query, ".workflow_runs[].id")]


def tested_completely(runs):
    """Whether one of these runs had every job. Ask with the runs of pushes only: a run by hand or of a pull request
    tests an image of its own, not the one that is published."""
    return any(set(JOBS) <= jobs for jobs in runs)


def left_untested(repo, sha):
    """Whether the push of this commit has no green run: failed, cancelled, never started, or still going. The next
    push only sees its own change, so it may leave out nothing before this one is known to be good."""
    return "success" not in api(f"repos/{repo}/actions/workflows/ci.yml/runs?head_sha={sha}&event=push", ".workflow_runs[].conclusion")


def tested_in_pull_request(repo, sha, need):
    """The pull request whose green run tested exactly this content with every job in need, else None."""
    if subprocess.run(["git", "rev-parse", "-q", "--verify", "HEAD^1"], stdout=subprocess.DEVNULL).returncode:
        return None   # the first commit
    tree, parent = out("git", "rev-parse", "HEAD^{tree}", "HEAD^1").split()
    for line in api(f"repos/{repo}/commits/{sha}/pulls", r'.[]|select(.merged_at!=null)|"\(.number) \(.head.sha)"'):
        number, head = line.split()
        # The run tested head merged into the base. When head contains the commit dev was on, that is head itself, and
        # the squashed result has the same content.
        if (api(f"repos/{repo}/git/commits/{head}", ".tree.sha") == [tree]
                and api(f"repos/{repo}/compare/{parent}...{head}", ".behind_by") == ["0"]):
            if any(need <= jobs for jobs in green_jobs(repo, head, "pull_request")):
                return number
    return None


# ---- the plan ----

def decide(event, ref, files, main_done=False, before_red=False, draft=False, fork=False, tested=lambda need: None):
    """The mode, the jobs and whether the image is published, from what is known about the run. `tested` answers whether
    the pull request of this push had the given jobs green with exactly this content."""
    push = event == "push"
    if push and ref == "refs/heads/main":
        return ("promoted", set(), False) if main_done else ("full", set(JOBS), True)
    jobs = jobs_for(None if before_red else files)
    publish = push and "image" in jobs
    mode = "filtered"
    if push:
        jobs |= set(ON_EVERY_PUSH)
        again = jobs & set(EXPENSIVE)
        if again and files and not before_red and tested(again):
            mode, jobs = "reused", jobs - again
    if draft:
        jobs -= set(NOT_ON_DRAFTS)
    if fork:
        jobs -= set(NOT_ON_FORKS)
    # Last, from the final set: a run with every job counts as the proof a release asks for (tested_completely), so it
    # has to be a complete one, with every package and the race detector.
    return "full" if jobs == set(JOBS) else mode, jobs, publish


def plan():
    event, ref, repo, sha = (os.environ[k] for k in ("EVENT", "REF", "REPO", "SHA"))
    main = event == "push" and ref == "refs/heads/main"
    known = {"main_done": main and tested_completely(green_jobs(repo, sha, "push"))}
    files = None if main else changed_files()
    if event == "push" and files and left_untested(repo, out("git", "rev-parse", "HEAD^1").strip()):
        print("::notice::the commit before this one has no green run: everything runs")
        known["before_red"] = True
    if event == "pull_request":
        # asked now, not taken from the event: a push and "ready for review" at the same moment start two runs,
        # and the one that survives may carry the older state
        known["draft"] = api(f"repos/{repo}/pulls/{os.environ['PR']}", ".draft") == ["true"]
        known["fork"] = os.environ.get("FORK") == "true"

    def tested(need):
        pr = tested_in_pull_request(repo, sha, need)
        if pr:
            print(f"::notice::pull request {pr} tested exactly this content: {', '.join(sorted(need))} not again")
        return pr

    mode, jobs, publish = decide(event, ref, files, tested=tested, **known)
    result = {"mode": mode, "draft": known.get("draft", False), "warm": event == "push" and ref == "refs/heads/dev", "publish": publish}
    result.update({j: j in jobs for j in JOBS})
    lines = [f"{k}={str(v).lower()}" for k, v in result.items()]
    print("\n".join(lines))
    if os.environ.get("GITHUB_OUTPUT"):
        with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as fh:
            fh.write("\n".join(lines) + "\n")


def every_package(mode, event):
    """A push tests the merged result with every package."""
    return mode == "full" or event == "push"


def packages(database, since=None):
    if since:   # committed, not committed and new files
        base = out("git", "merge-base", since, "HEAD").strip()
        files = (out("git", "diff", "--name-only", "--no-renames", base) + out("git", "ls-files", "-o", "--exclude-standard")).splitlines()
    else:
        files = None if every_package(os.environ.get("MODE"), os.environ.get("EVENT")) else changed_files()
    root = os.getcwd()
    dirs = dict(l.split("|") for l in out("go", "list", "-f", "{{.Dir}}|{{.ImportPath}}", "./...").splitlines())
    dirs = {os.path.relpath(d, root): p for d, p in dirs.items()}
    deps = {}   # package -> everything its test program is made of
    for line in out("go", "list", "-test", "-f", '{{.ImportPath}}|{{join .Deps ","}}', "./...").splitlines():
        name, _, rest = line.partition("|")
        if name.endswith(".test"):
            deps[name[:-5]] = {d.split(" ")[0] for d in rest.split(",")} | {name[:-5]}
    wanted = reached(files, dirs, deps, [] if since else EVERYTHING)   # a change to the pipeline runs every package in CI, but not before a push
    if database:
        wanted = {p for p in wanted if any(d.endswith("/internal/store/storetest") for d in deps[p])}
    print("\n".join(sorted(wanted)))
    print(f"{len(wanted)} of {len(deps)} packages with tests", file=sys.stderr)


def reached(files, dirs, deps, everything):
    """The packages whose tests the files can break: their own and everything that is built with them. dirs: folder ->
    package, deps: package -> all its test program is made of. None: unknown files, so all."""
    wanted = set(deps)
    if files is not None and not any(matches(f, everything + ["go.mod", "go.sum"]) for f in files):
        changed = set()
        for f in files:
            changed |= {dirs[d] for pattern, d in READ_BY_GO.items()
                        if fnmatch.fnmatchcase(f, pattern) and not f.endswith("_test.go")}
            d = os.path.dirname(f) or "."
            if f.startswith("web/") and f != "web/web.go":
                continue   # embedded only in a build, never in a test
            while d not in dirs and d != ".":   # testdata and embedded files belong to the package above them
                d = os.path.dirname(d) or "."
            if d in dirs:
                changed.add(dirs[d])
        wanted = {p for p, all_of_it in deps.items() if all_of_it & changed}
    return wanted


# ---- runners ----

FORK = "github.event.pull_request.head.repo.fork && 'ubuntu-24.04' || "   # a fork never gets our runners
OWN_RUNNER = re.compile(r"runs-on: \$\{\{ format\('\{0\}-(xs|s|m|l|xl|[sml]-build|[sm]-run)', "
                        r"vars\.CI_RUNNER \|\| 'tecburst-ci'\) \}\}( +#.*)?$")


def bad_runners(text):
    """The runs-on lines that neither name one of our runner classes nor say why they do not. In a workflow that pull
    requests start, a line without the rule for forks is wrong, too."""
    lines = [l.strip() for l in text.splitlines() if re.match(r" *runs-on:", l)]
    fork = FORK if re.search(r"^ +pull_request:", text, re.M) else ""
    return [l for l in lines if not (fork in l and OWN_RUNNER.match(l.replace(fork, ""))) and not re.search(r"# hosted: \S", l)]


def runners():
    folder, bad = ".github/workflows", 0
    for name in sorted(os.listdir(folder)):
        for line in bad_runners(open(os.path.join(folder, name), encoding="utf-8").read()):
            print(f"{folder}/{name}: not on our runners: {line}")
            bad = 1
    return bad


# ---- self-test ----

def block(text, job):
    """The lines of one job of ci.yml."""
    return re.search(rf"^  {job}:\n((?:    .*\n|\n|  *#.*\n)*)", text, re.M).group(1)


def needs_of(text, job):
    return set(re.search(r"^    needs: \[(.*)\]", block(text, job), re.M).group(1).split(", "))


def ci_ok_says(text, plan_, results):
    """Runs the script of the job ci-ok as it stands in ci.yml."""
    script = re.search(r"^        run: \|\n((?:          .*\n|\n)+)", block(text, "ci-ok"), re.M).group(1)
    with tempfile.TemporaryDirectory() as folder:
        env = dict(os.environ, PLAN=json.dumps(plan_), NEEDS=json.dumps({j: {"result": r} for j, r in results.items()}))
        return subprocess.run(["bash", "-eo", "pipefail", "-c", script], env=env, cwd=folder, stdout=subprocess.DEVNULL).returncode == 0


def ci_ok_examples(ci, planned, green):
    """Red for a failed job, for a planned one that was skipped, and without a plan."""
    examples = [
        ("all green", planned, green, True),
        ("left out by the plan", planned | {"k8s-test": "false"}, green | {"k8s-test": "skipped"}, True),
        ("a failed job", planned, green | {"go-test": "failure"}, False),
        ("a cancelled job", planned, green | {"go-test": "cancelled"}, False),
        ("planned but skipped", planned, green | {"k8s-test": "skipped"}, False),
        ("no plan", {}, {j: "skipped" for j in green} | {"changes": "failure"}, False),
    ]
    return [f"ci-ok, {what}: {'red' if want else 'green'}" for what, plan_, results, want in examples
            if ci_ok_says(ci, plan_, results) != want]


def github_examples():
    """The questions to GitHub, with pretended answers."""
    bad, answers = [], {}
    real = globals()["api"], globals()["out"], subprocess.run
    env = dict(os.environ)

    class Found:
        returncode = 0
    try:
        def pretend(path, jq):
            answer = next((a for part, a in answers.items() if part in path), [])
            return answer(jq) if callable(answer) else answer
        globals()["api"] = pretend
        globals()["out"] = lambda *cmd: "tree1\nparent1\n"
        subprocess.run = lambda *a, **k: Found
        for conclusions, want in [(["success"], False), (["failure"], True), ([], True), (["null"], True), (["failure", "success"], False)]:
            answers = {"head_sha=a&event=push": conclusions}
            if left_untested("o/r", "a") != want:
                bad.append(f"left_untested with the runs {conclusions} is {not want}")
        good = {"/commits/a/pulls": ["7 head1"], "git/commits/head1": ["tree1"], "compare/parent1...head1": ["0"],
                "head_sha=head1&status=success&event=pull_request": ["9"], "runs/9/jobs": ["image", "stack-test"]}
        for what, change, want in [
            ("the same content", {}, "7"),
            ("other content", {"git/commits/head1": ["tree2"]}, None),
            ("an older base", {"compare/parent1...head1": ["2"]}, None),
            ("no green run", {"head_sha=head1&status=success&event=pull_request": []}, None),
            ("the job did not run", {"runs/9/jobs": ["image"]}, None),
            ("the job failed in a green run", {"runs/9/jobs": lambda jq: ["image"] + ["stack-test"] * ('select(.conclusion=="success")' not in jq)}, None),
            ("no pull request", {"/commits/a/pulls": []}, None),
            ("a pull request that was not merged", {"/commits/a/pulls": lambda jq: ["7 head1"] * ("select(.merged_at!=null)" not in jq)}, None),
        ]:
            answers = good | change
            if (got := tested_in_pull_request("o/r", "a", {"stack-test"})) != want:
                bad.append(f"tested_in_pull_request, {what}: {got}")
        answers = good
        if tested_in_pull_request("o/r", "a", {"stack-test", "k8s-test"}):
            bad.append("tested_in_pull_request: one of two jobs is enough")

        # a push of documents to dev, from git to the outputs of the job
        globals()["out"] = lambda *cmd: "README.md\n" if "diff" in cmd else "parent1\n" if cmd[-1] == "HEAD^1" else "tree1\nparent1\n"
        push = {"EVENT": "push", "REF": "refs/heads/dev", "REPO": "o/r", "SHA": "a", "BEFORE": "parent1"}
        for what, change, conclusions, want in [
            ("one commit after a green one", {}, ["success"], "mode=filtered"),
            ("one commit after a red one", {}, ["failure"], "mode=full"),
            ("several commits at once", {"BEFORE": "older"}, ["success"], "mode=full"),
        ]:
            os.environ.update(push | change)
            os.environ.pop("GITHUB_OUTPUT", None)
            answers = {"head_sha=parent1&event=push": conclusions}
            said = io.StringIO()
            with contextlib.redirect_stdout(said):
                plan()
            if want not in said.getvalue().splitlines():
                bad.append(f"plan, {what}: not {want}")
    finally:
        globals()["api"], globals()["out"], subprocess.run = real
        os.environ.clear()
        os.environ.update(env)
    source = open(__file__, encoding="utf-8").read()
    asked = re.findall(r"tested_completely\(green_jobs\((.*?)\)\)", source)
    if not [a for a in asked if a.startswith(("repo", "os."))] or [a for a in asked if a.startswith(("repo", "os.")) and not a.endswith('"push"')]:
        bad.append("only runs of pushes prove that a commit was tested completely")
    return bad


def gate_lines(ci):
    """What ci-ok and image-publish need in ci.yml to stop a bad commit."""
    bad = []
    for gate, others in (("ci-ok", {"changes", "smoke", "image-publish"}), ("image-publish", {"smoke"})):
        if missing := (set(JOBS) | others) - needs_of(ci, gate):
            bad.append(f"{gate} does not wait for {sorted(missing)}")
    if not re.search(r"^    if: always\(\)$", block(ci, "ci-ok"), re.M):
        bad.append("ci-ok has to run always: GitHub takes a skipped required check for a green one")
    # word for word: a changed condition is changed here, too
    for job, want in {
        "image-publish": "!cancelled() && needs.changes.outputs.publish == 'true' && needs.smoke.result == 'success' "
                         "&& !contains(needs.*.result, 'failure') && !contains(needs.*.result, 'cancelled')",
        "release": "!cancelled() && github.event_name == 'push' && github.ref == 'refs/heads/main' && needs.ci-ok.result == 'success' "
                   "&& (needs.changes.outputs.mode == 'full' || needs.changes.outputs.mode == 'promoted')",
    }.items():
        found = re.search(r"^    if: >-\n((?:      .*\n)+)", block(ci, job), re.M)
        if not found or " ".join(found[1].split()) != want:
            bad.append(f"the condition of {job} is not the one that was tested")
    # without !cancelled() GitHub skips a job after a run whose checks were left out
    called = open(".github/workflows/release.yml", encoding="utf-8").read()
    jobs = re.findall(r"^  ([\w-]+):", called[called.index("\njobs:"):], re.M)
    for job, more in {"decide": "", "release": " && needs.decide.result == 'success' && needs.decide.outputs.tag != ''",
                      "image": " && needs.decide.outputs.tag != '' && needs.release.result == 'success'"}.items():
        if job not in jobs or f"    if: ${{{{ !cancelled(){more} }}}}" not in block(called, job).splitlines():
            bad.append(f"the condition of {job} in release.yml is not the one that was tested")
    if len(jobs) != 3:
        bad.append(f"release.yml has other jobs than the self-test knows: {jobs}")
    if not {"changes", "ci-ok"} <= needs_of(ci, "release"):
        bad.append("release does not wait for ci-ok")
    # an output that is not declared counts as not planned
    declared = set(re.findall(r"^      ([\w-]+): \$\{\{ steps\.plan\.outputs\.\1 \}\}$", block(ci, "changes"), re.M))
    if wrong := declared ^ (set(JOBS) | {"mode", "publish", "warm"}):
        bad.append(f"outputs of the job changes, missing or unknown: {sorted(wrong)}")
    return bad


def self_test():
    everything = set(JOBS)
    go = {"lint", "go-test", "go-test-postgres"}
    cases = [
        ([], everything),
        (["new-folder/x.txt"], everything),
        (["Makefile"], everything),
        (["VERSION"], everything),
        (["README.md", "docs/design.md"], {"lint"}),
        ([".golangci.yml", ".gitleaks.toml"], {"lint"}),
        (["docs/options.md"], {"lint", "go-test", "go-test-postgres"}),
        (["docs/server-setup.md"], {"lint", "stack-test", "image"}),
        (["web/src/App.vue"], {"lint", "web-test", "build", "image", "browser-test"}),
        (["internal/rcon/client.go"], go | {"build", "image", "browser-test"}),
        (["internal/store/store.go"], go | {"build", "image", "stack-test", "browser-test"}),
        (["scripts/dist/main.go"], go),
        (["scripts/browsertest/panel.spec.js"], {"lint", "web-test", "browser-test", "image"}),
        (["scripts/browsertest/gameserver/main.go"], go | {"browser-test", "image"}),
        (["internal/privacy/testdata/redact.json"], go | {"web-test"}),
        (["internal/store/store_test.go"], go),
        (["packaging/START-HERE.txt"], {"lint", "go-test"}),
        (["deploy/kubernetes/base/deployment.yaml"], {"lint", "deploy-check", "k8s-test"}),
        (["deploy/README.md"], {"lint", "deploy-check"}),
        (["deploy/wine-update/firestorm-wine-update"], {"lint", "deploy-check", "go-test"}),
        ([".github/workflows/release.yml"], {"lint"}),
        (["web/public/manifest.webmanifest"], {"lint", "web-test", "build", "image", "browser-test", "go-test"}),
        (["internal/config/file.go"], go | {"build", "image", "stack-test", "browser-test", "deploy-check"}),
        (["Dockerfile"], {"lint", "deploy-check", "image", "stack-test", "browser-test", "k8s-test"}),
    ]
    bad = [f"{files}: {sorted(got)}, want {sorted(want)}" for files, want in cases if (got := jobs_for(files)) != want]
    quick, dev, main, yes = set(ON_EVERY_PUSH), ("push", "refs/heads/dev"), ("push", "refs/heads/main"), lambda need: "1"
    if quick != everything - {"image", "stack-test", "browser-test", "k8s-test"}:
        bad.append(f"every push to dev runs the quick jobs, not {sorted(quick)}")
    ui = ["web/src/App.vue"]
    stack = ["docs/server-setup.md"]
    decisions = [   # what, the answer, mode, jobs, published
        ("dev: documents only", decide(*dev, ["README.md"]), "filtered", quick, False),
        ("dev: new content", decide(*dev, stack), "filtered", quick | {"image", "stack-test"}, True),
        ("dev: tested in the pull request", decide(*dev, stack, tested=yes), "reused", quick | {"image"}, True),
        ("dev: nothing expensive", decide(*dev, ["LICENSE"], tested=yes), "filtered", quick | {"image"}, True),
        ("dev: every job planned is a complete run", decide(*dev, ["Dockerfile"]), "full", everything, True),
        ("dev: the same, tested before", decide(*dev, ["Dockerfile"], tested=yes), "reused", quick | {"image"}, True),
        ("dev: the commit before is red", decide(*dev, ["README.md"], before_red=True, tested=yes), "full", everything, True),
        ("dev: unknown changes", decide(*dev, None, tested=yes), "full", everything, True),
        ("main: not tested yet", decide(*main, None), "full", everything, True),
        ("main: tested completely", decide(*main, None, main_done=True), "promoted", set(), False),
        ("by hand", decide("workflow_dispatch", "refs/heads/dev", None), "full", everything, False),
        ("pull request", decide("pull_request", "", ui), "filtered", {"lint", "web-test", "build", "image", "browser-test"}, False),
        ("draft", decide("pull_request", "", ui, draft=True), "filtered", {"lint", "web-test"}, False),
        ("draft of everything", decide("pull_request", "", None, draft=True), "filtered", {"lint", "go-test", "go-test-postgres", "web-test", "deploy-check"}, False),
        ("fork", decide("pull_request", "", None, fork=True), "filtered", everything - {"image", "stack-test", "browser-test"}, False),
    ]
    for what, (mode, jobs, publish), want_mode, want, want_publish in decisions:
        if (mode, jobs, publish) != (want_mode, want, want_publish):
            bad.append(f"{what}: {mode} {sorted(jobs)} publish={publish}, want {want_mode} {sorted(want)} publish={want_publish}")
    # nothing is published and no run is green without every job
    ci = open(".github/workflows/ci.yml", encoding="utf-8").read()
    bad += gate_lines(ci) + github_examples()
    # b is built with a, c with neither
    dirs = {d: d for d in READ_BY_GO.values()} | {"internal/a": "a", "internal/b": "b", "internal/c": "c"}
    deps = {"a": {"a"}, "b": {"a", "b"}, "c": {"c"}}
    for files, want in [(["internal/a/x.go"], {"a", "b"}), (["internal/b/testdata/x.json"], {"b"}), (["README.md"], set()),
                        (["go.sum"], {"a", "b", "c"}), (["Makefile"], {"a", "b", "c"}), (None, {"a", "b", "c"})]:
        if (got := reached(files, dirs, deps, EVERYTHING)) != want:
            bad.append(f"packages for {files}: {sorted(got)}, want {sorted(want)}")
    for part in ("store/x.go", "auth/x.go", "config/x.go"):
        if "stack-test" not in jobs_for([f"internal/{part}"]):
            bad.append(f"internal/{part} does not start stack-test")
    if [every_package(*a) for a in (("filtered", "push"), ("reused", "push"), ("full", "pull_request"), ("filtered", "pull_request"))] != [True, True, True, False]:
        bad.append("every_package: a push and a complete run test all packages")
    planned = {j: "true" for j in JOBS} | {"publish": "true", "mode": "full"}
    green = {j: "success" for j in needs_of(ci, "ci-ok")}
    if not shutil.which("jq") and not os.environ.get("CI"):
        print("jq is not installed: the examples for ci-ok run in CI only", file=sys.stderr)
    else:
        bad += ci_ok_examples(ci, planned, green)
    # every tracked file is known to a rule
    for f in out("git", "ls-files").splitlines():
        known = matches(f, EVERYTHING + WORKFLOWS + NOTHING) or any(matches(f, p) for p in INPUTS.values())
        if not known and not f.startswith("scripts/"):
            bad.append(f"{f}: no rule knows this file, so every change to it runs everything")
    # what the tests read outside their own folder is declared
    for f in out("git", "ls-files", "*_test.go", "web/src/*.test.ts").splitlines():
        text = open(f, encoding="utf-8").read()
        refs = re.findall(r"""["'`]((?:\.\./)+[\w./-]+)["'`]""", text)
        refs += ["/".join(re.findall(r'"([^"]*)"', args)) for args in re.findall(r'Join\(((?:"[^"]*"(?:, )?)+)', text) if args.startswith('".."')]
        for ref in refs:
            path = os.path.normpath(os.path.join(os.path.dirname(f), ref))
            if path == "." or not os.path.exists(path) or (f.startswith("web/") and path.startswith("web/")):
                continue   # "." is the route scan (declared above) and scripts/dist (its files are named there)
            probe = path + "/x.go" if os.path.isdir(path) else path
            job = "web-test" if f.startswith("web/") else "go-test"
            if not matches(probe, INPUTS[job]):
                bad.append(f"{f} reads {path}, which does not start {job}")
            if job == "go-test" and not any(fnmatch.fnmatchcase(probe, p) and f.startswith(d) for p, d in READ_BY_GO.items()):
                bad.append(f"{f} reads {path}: missing in READ_BY_GO")
    own = "    runs-on: ${{ format('{0}-m', vars.CI_RUNNER || 'tecburst-ci') }}"
    if bad_runners(own) or bad_runners(own + " # race detector") or bad_runners("    runs-on: ubuntu-24.04 # hosted: kind"):
        bad.append("runners: an allowed line is refused")
    if not all(bad_runners(l) for l in ("runs-on: ubuntu-24.04", own.replace("-m'", "-huge'"), own.replace("tecburst-ci", "ubuntu"))):
        bad.append("runners: a wrong line passes")
    if not bad_runners("  pull_request:\n" + own) or bad_runners("  pull_request:\n" + own.replace("format(", FORK + "format(")):
        bad.append("runners: a job of a pull request must keep forks off our runners")
    if not tested_completely([everything | {"ci-ok"}]) or tested_completely([everything - {"k8s-test"}, {"k8s-test"}]):
        bad.append("tested_completely: one run must have done all of it")
    print("\n".join(bad) or f"ci_plan: {len(cases) + len(decisions)} examples and every tracked file ok")
    return 1 if bad else 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["plan"]:
        plan()
    elif args[:1] == ["packages"] and args[1:] in ([], ["--database"]):
        packages("--database" in args)
    elif args[:2] == ["packages", "--since"] and len(args) == 3:
        packages(False, args[2])
    elif args == ["runners"]:
        sys.exit(runners())
    elif args == ["--self-test"]:
        sys.exit(self_test())
    else:
        sys.exit(__doc__)
