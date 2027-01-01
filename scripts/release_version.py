#!/usr/bin/env python3
# SPDX-License-Identifier: AGPL-3.0-only
# Copyright (C) 2026 TECBURST and contributors
"""The number of the next release, from the titles of the commits since the last one (Conventional Commits, SemVer).

  release_version.py next          what the commits since the newest release ask for (make next-version)
  release_version.py check         exit 0 when VERSION is that number, or a pre-release of it (release.yml)
  release_version.py --self-test   the rules below against examples

A `feat` raises the middle number, everything else the last one. A breaking change (`!` or a BREAKING CHANGE footer)
raises the first number, before 1.0.0 the middle one. VERSION may be higher than that, never lower.
"""
import re
import subprocess
import sys

NUMBER = re.compile(r"v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?$")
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
    m = NUMBER.fullmatch(text.strip())
    return m and (tuple(int(n) for n in m.groups()[:3]), bool(m[4]))


def problem(version, last, messages):
    """What is wrong with this VERSION, or None."""
    parsed = numbers(version)
    if not parsed:
        return f"{version} is not a SemVer number"
    want = following(last, messages)
    if parsed[0] < want:
        return f"VERSION says {version}, the commits since {'.'.join(map(str, last))} ask for {'.'.join(map(str, want))}"
    return None


def out(*cmd):
    return subprocess.run(cmd, check=True, stdout=subprocess.PIPE, text=True).stdout


def history(skip):
    """The newest final release below this commit (not the tag `skip`) and the commit messages since then."""
    tags = [(n[0], t) for t in out("git", "tag", "--merged", "HEAD").split() if (n := numbers(t)) and not n[1] and t != skip]
    if not tags:
        return (0, 0, 0), ["feat: first release"]
    last, tag = max(tags)
    return last, [m.strip() for m in out("git", "log", "-z", "--format=%B", f"{tag}..HEAD").split("\0") if m.strip()]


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
    for version, fine in [("0.4.0", True), ("0.4.0-rc.1", True), ("1.0.0", True), ("0.3.2", False), ("0.3.1", False), ("0.4", False)]:
        if (problem(version, (0, 3, 1), ["feat: a"]) is None) != fine:
            bad.append(f"VERSION {version}: {'refused' if fine else 'accepted'}")
    print("\n".join(bad) or f"release_version: {len(examples) + 6} examples ok")
    return 1 if bad else 0


if __name__ == "__main__":
    args = sys.argv[1:]
    if args == ["--self-test"]:
        sys.exit(self_test())
    version = open("VERSION", encoding="utf-8").read().strip()
    if args == ["next"]:
        print(".".join(map(str, following(*history(None)))))
    elif args == ["check"]:
        wrong = problem(version, *history("v" + version))
        if wrong:
            sys.exit(f"::error::{wrong}")
    else:
        sys.exit(__doc__)
