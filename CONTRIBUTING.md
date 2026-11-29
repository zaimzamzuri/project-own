# Contributing to Project OWN

Thank you for helping. Project OWN exists to help people host anything, as easily, efficiently and freely as possible. Every change is weighed against that.

## Before you start

- **Bugs:** open an issue with what you did, what you expected and what happened. Include your system (for example Debian 12, amd64) and the output of `sudo own status`.
- **Security problems:** don't open an issue. Follow [SECURITY.md](SECURITY.md).
- **New features:** open an issue first to talk it through, so your work fits the plan and doesn't get turned down at the end.

## Sign your work (DCO)

Every commit needs a `Signed-off-by` line. It says you agree to the [Developer Certificate of Origin](DCO): you wrote the change, or otherwise have the right to submit it under this project's licence.

Git adds the line for you with `-s`:

```sh
git commit -s -m "Fix the backup schedule picker"
```

That adds a line like this to the commit message:

```text
Signed-off-by: Your Name <you@example.com>
```

The name and email must match the commit's author. Forgot? Fix the last commit with `git commit --amend --signoff`, or several with `git rebase --signoff main`, then push again. A check on each pull request looks for the line.

There is no contributor licence agreement. You keep the copyright to your work, and it's licensed to everyone under the [AGPL-3.0](LICENSE), like the rest of the project.

## Making a change

You need Go (the version in `go.mod`) and a Linux machine or WSL for anything that touches the system.

```sh
gofmt -l .        # should print nothing
go vet ./...
go test ./...
```

Pull requests run these checks, plus a build for amd64 and arm64, the unit tests on arm64, shellcheck on the installer and a syntax check of the panel's script.

Changes to the helper (the part that runs as root) or the installer need a test on a real server: see [test/live](test/live). Use a throwaway machine or VM; those tests change the system they run on.

## How the code should feel

- **Plain words in the interface.** Write for someone hosting their first site. Say what will happen and what to do next. No jargon when a plain word works.
- **One step at a time.** Wizards over walls of settings. Sensible defaults; options only when someone needs them.
- **Small and lean.** Nothing runs unless someone picked it. Measure memory before adding a service.
- **Safe by default.** The panel never runs a shell. The helper only does its fixed list of actions and checks every argument. Anything that could lock someone out undoes itself.
- **No outside libraries in the panel's interface,** and as few as possible in Go. Each new dependency needs a good reason and goes in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
- **Standard files.** Generated configuration should be ordinary Debian or Ubuntu config that keeps working if Project OWN is removed.

## Licence

By contributing, you agree that your contributions are licensed under the [GNU Affero General Public License v3.0](LICENSE).
