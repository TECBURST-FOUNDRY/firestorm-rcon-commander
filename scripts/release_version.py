#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
"""The number of the next release, from the titles of the commits since the last one (Conventional Commits, SemVer).

  release_version.py next          what the commits since the newest release ask for (make next-version)
  release_version.py check         exit 0 when VERSION is the newest release, or a number the next one may have
                                   (with PR_TITLE: as if the pull request checked out here were merged)
  release_version.py --self-test   the rules below against examples

A `feat` raises the middle number, everything else the last one. A breaking change (`!` or a BREAKING CHANGE footer)
raises the first number, before 1.0.0 the middle one. VERSION may be higher than that, never lower.
"""
import os
import re
import subprocess
import sys

NUMBER = re.compile(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(?!0\d+(?:\.|$))[0-9A-Za-z-]+(?:\.(?!0\d+(?:\.|$))[0-9A-Za-z-]+)*)?")
TITLE = re.compile(r"(\w+)(\([^)]*\))?(!)?: ")


def level(message):
    """2 breaking, 1 feature, 0 everything else."""
    title = TITLE.match(message)
    if (title and title[3]) or re.search(r"^BREAKING[ -]CHANGE: ", message, re.M):
        return 2
    return 1 if title and title[1] == "feat" else 0


def following(last, messages):
    major, minor, patch = last
    top = max(map(level, messages), default=0)
    if top == 2 and major:
        return major + 1, 0, 0
    return (major, minor + 1, 0) if top else (major, minor, patch + 1)


def numbers(text):
    """The three numbers, and whether it is a pre-release. None: no version."""
    m = NUMBER.fullmatch(text)
    return m and (tuple(int(n) for n in m.groups()[:3]), bool(m[4]))


def problem(version, last, messages, newest=(0, 0, 0), tagged=False, here=False):
    """What is wrong with this VERSION, or None. `newest` is the highest release anywhere, `last` the one below this commit;
    `tagged`: VERSION has its tag already, `here`: on this commit."""
    parsed = numbers(version)
    if not parsed:
        return f"{version} is not a SemVer number"
    if here or tagged and (parsed[0] > newest or parsed in ((newest, False), (last, False))):
        return None   # the newest release (also as it was at an older commit), until the next one is prepared
    if parsed[0] <= newest:
        return f"VERSION says {version}, but {'.'.join(map(str, newest))} is released already"
    want = following(last, messages)
    if parsed[0] < want:
        return f"VERSION says {version}, the commits since {'.'.join(map(str, last))} ask for {'.'.join(map(str, want))}"
    return None


def out(*cmd):
    return subprocess.run(cmd, check=True, stdout=subprocess.PIPE, text=True).stdout


def log(commits):
    return [m.strip() for m in out("git", "log", "-z", "--no-merges", "--format=%B", commits).split("\0") if m.strip()]


def releases(*args):
    """The final releases, as (numbers, tag)."""
    return [(n[0], t) for t in out("git", "tag", "--list", "v*", *args).split() if (n := numbers(t[1:])) and not n[1]]


def history(head="HEAD"):
    """The newest final release below this commit and the commit messages since then."""
    tags = releases("--merged", head)
    if not tags:
        return (0, 0, 0), ["feat: first release"]
    last, tag = max(tags)
    return last, log(f"{tag}..{head}")


def squashed(title, commits):
    """The messages a pull request can leave on dev. GitHub takes the title of a single commit instead of its own, and
    the footers of all of them come along."""
    return [title] + (commits if len(commits) == 1 else [f"x: y\n\n{c.partition(chr(10))[2]}" for c in commits])


def self_test():
    examples = [
        ((0, 3, 1), ["fix: a", "docs: b"], (0, 3, 2)),
        ((0, 3, 1), ["fix: a", "feat: b"], (0, 4, 0)),
        ((0, 3, 1), ["feat(ui)!: b"], (0, 4, 0)),
        ((1, 2, 3), ["feat(ui): b"], (1, 3, 0)),
        ((1, 2, 3), ["fix!: b"], (2, 0, 0)),
        ((1, 2, 3), ["fix: b\n\nBREAKING CHANGE: c"], (2, 0, 0)),
        ((1, 2, 3), ["features are not feat: x", "fix: no BREAKING CHANGE: here"], (1, 2, 4)),
        ((1, 2, 3), [], (1, 2, 4)),
    ]
    bad = [f"{last} {msgs}: {got}, want {want}" for last, msgs, want in examples if (got := following(last, msgs)) != want]
    for version, fine in [("0.4.0", True), ("0.4.0-rc.1", True), ("1.0.0", True), ("0.3.2", False), ("0.3.1", False), ("0.4", False), ("v0.4.0", False), ("0.04.0", False), ("", False), ("0.4.0\r", False), (" 0.4.0", False), ("0.4.0-rc..1", False), ("0.4.0-rc.01", False), ("0.4.0-rc.10", True), ("0.4.0-0a", True)]:
        if (problem(version, (0, 3, 1), ["feat: a"]) is None) != fine:
            bad.append(f"VERSION {version}: {'refused' if fine else 'accepted'}")
    if problem("0.4.0", (0, 3, 1), ["feat: a"], (0, 5, 0)) is None or problem("0.6.0", (0, 3, 1), ["feat: a"], (0, 5, 0)):
        bad.append("a number below the newest release is refused, one above it is not")
    for version, here, fine in [("0.5.0", False, True), ("0.4.0", False, False), ("0.4.0", True, True), ("0.6.0-rc.1", False, True), ("0.5.0-rc.1", False, False)]:
        if (problem(version, (0, 3, 1), ["feat: a"], (0, 5, 0), True, here) is None) != fine:
            bad.append(f"VERSION {version}, tagged{' here' if here else ''}, newest 0.5.0: {'refused' if fine else 'accepted'}")
    if problem("0.3.1", (0, 3, 1), [], (0, 4, 0), True):
        bad.append("a run of an older commit is started again after the next release: its VERSION is still right")
    for commits, want in [(["feat: a"], 1), (["feat: a", "fix: b"], 0), (["fix: a\n\nBREAKING CHANGE: c", "fix: b"], 2)]:
        if (got := max(map(level, squashed("docs: t", commits)))) != want:
            bad.append(f"squashed {commits}: {got}, want {want}")
    print("\n".join(bad) or f"release_version: {len(examples)} numbers and the checks of VERSION ok")
    return 1 if bad else 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["--self-test"]:
        sys.exit(self_test())
    version = open("VERSION", encoding="utf-8", newline="").read().removesuffix("\n")   # as `cat` in a workflow reads it
    if args == ["next"]:
        print(".".join(map(str, following(*history()))))
    elif args == ["check"]:
        title = os.environ.get("PR_TITLE")
        last, messages = history("HEAD^1") if title else history()   # a pull request is checked out as its merge
        if title:
            messages += squashed(title, log("HEAD^1..HEAD^2"))
        tag = "v" + version
        wrong = problem(version, last, messages, max([n for n, _ in releases()], default=(0, 0, 0)),
                        tag in out("git", "tag").split(), tag in out("git", "tag", "--points-at", "HEAD").split())
        if wrong:
            sys.exit(f"::error::{wrong}")
    else:
        sys.exit(__doc__)
