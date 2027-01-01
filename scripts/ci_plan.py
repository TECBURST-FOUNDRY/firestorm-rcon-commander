#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
"""Decides what a CI run has to check: only what a change can break, and nothing twice.

  ci_plan.py plan                    the jobs of this run, as job outputs (.github/workflows/ci.yml, job `changes`)
  ci_plan.py packages [--database]   the Go packages whose tests the change can break (--database: only those with a database)
  ci_plan.py full-run SHA            exit 0 when a run has tested everything at SHA (release.yml)
  ci_plan.py runners                 every job runs on our own runners, or says why not
  ci_plan.py --self-test             the rules below against examples and against the files the tests really read

The three promises:
  1. A pull request runs the jobs whose inputs it changes (INPUTS). A path no rule knows runs everything.
  2. A push to dev whose content is exactly what the pull request tested is not tested again.
     If dev had moved on meanwhile, the jobs of the changed paths run on the merged result.
     After a commit without a green run everything runs, so a failure is never hidden by the next push.
  3. Nothing is released that was not tested completely: the push to main runs everything unless a push run of
     that commit already did. release.yml asks for the same proof.
"""
import fnmatch
import json
import os
import re
import subprocess
import sys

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
    "web-test": ["web/*"] + READ_BY_WEB,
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
# the jobs a draft leaves out (its fast lane); they run when the pull request is marked ready
NOT_ON_DRAFTS = ["build", "image", "stack-test", "browser-test", "k8s-test"]
# the jobs a pull request from a fork leaves out: they need our image builder. dev runs them after the merge.
NOT_ON_FORKS = ["image", "stack-test", "browser-test"]
# checks of the workflow files are steps of lint
WORKFLOWS = [".github/workflows/*", ".github/actionlint.yaml"]
# shared inputs: the pipeline itself, the build entry points, the number of the next release
EVERYTHING = [".github/workflows/ci.yml", ".github/actions/*", "scripts/ci_plan.py", "Makefile", "VERSION"]
# inputs of no job (unless a rule above names the file)
NOTHING = ["docs/*", "*.md", "LICENSE", ".gitignore", ".github/CODEOWNERS", ".github/dependabot.yml",
           ".github/ISSUE_TEMPLATE/*", ".github/release.yml", "deploy/*"]


# files that are in no program and no image
TEST_FILES = ["*_test.go", "*/testdata/*"]
BUILT = ["build", "image", "stack-test", "browser-test", "deploy-check"]


def matches(path, patterns):
    return any(fnmatch.fnmatchcase(path, p) for p in patterns)


def jobs_for(files):
    """The jobs the changed files need, and whether the workflow files are checked. No files: everything."""
    if not files:
        return set(JOBS), True
    jobs, workflows = set(), False
    for f in files:
        hit = {j for j, patterns in INPUTS.items() if matches(f, patterns)}
        if matches(f, TEST_FILES) and not f.startswith("scripts/stacktest/"):
            hit -= set(BUILT)
        if matches(f, EVERYTHING):
            return set(JOBS), True
        if matches(f, WORKFLOWS):
            workflows = True
            hit.add("lint")
        if not hit and not matches(f, NOTHING):
            print(f"unknown path, running everything: {f}", file=sys.stderr)
            return set(JOBS), True
        jobs |= hit
    # the containers of these run the image that the job `image` built
    if jobs & {"stack-test", "browser-test"}:
        jobs.add("image")
    # every job planned means a complete run: the names of its jobs are the proof a release asks for
    return jobs, workflows or jobs == set(JOBS)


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
    """Whether the push of this commit ended without a green run (failed, cancelled, or never started). A run that is
    still going does not count as that: it reports for itself."""
    runs = api(f"repos/{repo}/actions/workflows/ci.yml/runs?head_sha={sha}&event=push",
               '.workflow_runs[]|if .status=="completed" then .conclusion else "going" end')
    return not {"success", "going"} & set(runs)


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

def plan():
    event, ref, repo, sha = (os.environ[k] for k in ("EVENT", "REF", "REPO", "SHA"))
    draft = False
    if event == "push" and ref == "refs/heads/main":
        if tested_completely(green_jobs(repo, sha, "push")):
            mode, jobs, workflows, image = "promoted", set(), False, False
        else:
            mode, jobs, workflows, image = "full", set(JOBS), True, True
    else:
        files = changed_files()
        if event == "push" and files and left_untested(repo, out("git", "rev-parse", "HEAD^1").strip()):
            print("::notice::the commit before this one has no green run: everything runs")
            files = None
        jobs, workflows = jobs_for(files)
        image = "image" in jobs
        mode = "full" if jobs == set(JOBS) and workflows else "filtered"
        if event == "pull_request":
            # asked now, not taken from the event: a push and "ready for review" at the same moment start two runs,
            # and the one that survives may carry the older state
            draft = api(f"repos/{repo}/pulls/{os.environ['PR']}", ".draft") == ["true"]
            if draft:
                mode, jobs = "filtered", jobs - set(NOT_ON_DRAFTS)
            if os.environ.get("FORK") == "true" and jobs & set(NOT_ON_FORKS):
                mode, jobs = "filtered", jobs - set(NOT_ON_FORKS)
        elif event == "push" and (jobs or workflows):
            pr = tested_in_pull_request(repo, sha, jobs)
            if pr:
                print(f"::notice::pull request {pr} tested exactly this content: nothing is tested twice")
                mode, jobs, workflows = "reused", set(), False
                if image:
                    jobs = {"image"}   # built again for its version number, then published
    result = {"mode": mode, "draft": draft, "workflows": workflows, "warm": event == "push" and ref == "refs/heads/dev",
              "publish": event == "push" and image and mode != "promoted"}
    result.update({j: j in jobs for j in JOBS})
    lines = [f"{k}={str(v).lower()}" for k, v in result.items()]
    print("\n".join(lines))
    if os.environ.get("GITHUB_OUTPUT"):
        with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as fh:
            fh.write("\n".join(lines) + "\n")


def packages(database):
    files = changed_files() if os.environ.get("MODE") != "full" else None
    root = os.getcwd()
    dirs = dict(l.split("|") for l in out("go", "list", "-f", "{{.Dir}}|{{.ImportPath}}", "./...").splitlines())
    dirs = {os.path.relpath(d, root): p for d, p in dirs.items()}
    deps = {}   # package -> everything its test program is made of
    for line in out("go", "list", "-test", "-f", '{{.ImportPath}}|{{join .Deps ","}}', "./...").splitlines():
        name, _, rest = line.partition("|")
        if name.endswith(".test"):
            deps[name[:-5]] = {d.split(" ")[0] for d in rest.split(",")} | {name[:-5]}
    wanted = set(deps)
    if files is not None and not any(matches(f, EVERYTHING + ["go.mod", "go.sum"]) for f in files):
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
    if database:
        wanted = {p for p in wanted if any(d.endswith("/internal/store/storetest") for d in deps[p])}
    print("\n".join(sorted(wanted)))
    print(f"{len(wanted)} of {len(deps)} packages with tests", file=sys.stderr)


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

def self_test():
    everything = set(JOBS)
    go = {"lint", "go-test", "go-test-postgres"}
    cases = [
        ([], everything),
        (["new-folder/x.txt"], everything),
        (["Makefile"], everything),
        (["VERSION"], everything),
        (["README.md", "docs/design.md"], set()),
        (["docs/options.md"], {"go-test", "go-test-postgres"}),
        (["docs/server-setup.md"], {"stack-test", "image"}),
        (["web/src/App.vue"], {"web-test", "build", "image", "browser-test"}),
        (["internal/rcon/client.go"], go | {"build", "image", "browser-test"}),
        (["internal/store/store.go"], go | {"build", "image", "stack-test", "browser-test"}),
        (["scripts/dist/main.go"], go),
        (["scripts/browsertest/panel.spec.js"], {"browser-test", "image"}),
        (["scripts/browsertest/gameserver/main.go"], go | {"browser-test", "image"}),
        (["internal/privacy/testdata/redact.json"], go | {"web-test"}),
        (["internal/store/store_test.go"], go),
        (["packaging/START-HERE.txt"], {"go-test"}),
        (["deploy/kubernetes/base/deployment.yaml"], {"deploy-check", "k8s-test"}),
        (["deploy/README.md"], {"deploy-check"}),
        (["deploy/wine-update/firestorm-wine-update"], {"deploy-check", "go-test"}),
        ([".github/workflows/release.yml"], {"lint"}),
        (["web/public/manifest.webmanifest"], {"web-test", "build", "image", "browser-test", "go-test"}),
        (["internal/config/file.go"], go | {"build", "image", "stack-test", "browser-test", "deploy-check"}),
        (["Dockerfile"], {"deploy-check", "image", "stack-test", "browser-test", "k8s-test"}),
    ]
    bad = [f"{files}: {sorted(got)}, want {sorted(want)}" for files, want in cases if (got := jobs_for(files)[0]) != want]
    if jobs_for(["Dockerfile", "internal/api/x.go", "web/src/App.vue"]) != (everything, True):
        bad.append("a run with every job must be a complete one")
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
    print("\n".join(bad) or f"ci_plan: {len(cases)} examples and every tracked file ok")
    return 1 if bad else 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["plan"]:
        plan()
    elif args[:1] == ["packages"] and args[1:] in ([], ["--database"]):
        packages("--database" in args)
    elif args[:1] == ["full-run"] and len(args) == 2:
        if not tested_completely(green_jobs(os.environ["REPO"], args[1], "push")):
            sys.exit(f"::error::no run has tested everything at {args[1]}")
    elif args == ["runners"]:
        sys.exit(runners())
    elif args == ["--self-test"]:
        sys.exit(self_test())
    else:
        sys.exit(__doc__)
