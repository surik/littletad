<!-- SPDX-FileCopyrightText: 2026 Yury Gargay -->
<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
# Contributing

Bug reports, questions and patches are welcome. For anything larger than a
fix, please open an issue first, so that we agree on the way before you spend
time on it.

In a report, say which phone, router or SIP provider is involved and add the
node's log. **Take passwords and phone numbers out of it first**: the log names
who called whom.

## Sign your commits

Contributions are under the license of the project, GPL-3.0-or-later (examples:
MIT-0, see [README.md](README.md#license)). You keep
the copyright to your work; there is no agreement to sign. Instead, every
commit carries a line that says you have the right to submit it, as the
[Developer Certificate of Origin](https://developercertificate.org/) puts it:

```
Signed-off-by: Your Name <you@example.com>
```

`git commit -s` adds it. The address has to be the one of the commit's author.
If you forgot it:

```bash
git rebase --signoff origin/main
git push --force-with-lease
```

A check on the pull request looks for the line (`tests/dco.sh`).

Please read the certificate: code written for an employer often belongs to the
employer, and then you need their permission. Third-party code comes in only
under the licenses [README.md](README.md#third-party-code) allows, with a row
in the table there.

## Changes

* One topic per pull request. The commit message says what changes for the
  user, and why.
* A change in behaviour comes with a test, and with its line in
  [docs/SPEC.md](docs/SPEC.md). Scenario blocks are described in
  [docs/scenario.md](docs/scenario.md), the control protocol in
  [docs/protocol.md](docs/protocol.md).
* `tests/run-all.sh` runs all checks; [README.md](README.md#tests) shows how
  to run a part of them. CI runs the same on the pull request.
* A new source file begins with the two SPDX lines the others have.
* No real phone numbers, account names or passwords, in tests and examples
  either.
