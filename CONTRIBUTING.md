# Contributing to Diphy Labs

Thank you for helping. Labs is built by volunteers, and every report, fix and field test makes it better.

Everyone taking part is expected to follow the [Code of Conduct](CODE_OF_CONDUCT.md). To report a vulnerability, see [SECURITY.md](SECURITY.md), not an issue.

Questions and chat: [Discord](https://discord.gg/Tjb8PrbCw5).

## Ways to help

- **Field reports.** Run a tool on a real radio and an antenna, then tell us what it heard and what it missed. Aircraft, Vessels, Sensors, the Receiver and the Observatory need these most, and the tools marked *Experimental* lose that label after their first real test. The Observatory loses it once its detection and identification are measured against known signals.
- **Bug reports.** Open an issue with the version, how the station is installed, the radios, and what you saw. The issue form asks for each of these.
- **Fixes and features.** For anything bigger than a small fix, open an issue first and say what you plan to do. That way nobody spends a weekend on something that won't be merged, or that someone else is already doing.
- **Docs and the Handbook.** Corrections to [docs/](docs/) and to the in-app Handbook are as welcome as code.

## Setting up

You need Go (the version in the Dockerfile's `golang:` stages) and Docker with the Compose plugin.

```bash
go build ./... && go vet ./... && go test ./...
```

Tests that need PostgreSQL are skipped unless `DIPHY_TEST_DATABASE_URL` points at one.

To run the whole station without radios, use the simulator:

```bash
RADIO_HOSTS="Simulator=radios-sim:55132" docker compose --profile all --profile sim up -d --build
```

[Architecture](docs/architecture.md) lists the services and where each one's code lives. [Simulator](docs/simulator.md) lists what the simulated radios transmit.

## Making a change

- Keep a pull request to one change. Two small ones are reviewed faster than one big one.
- Add or update tests for what you change, and the docs and the Handbook when the change shows up for users.
- Each new source file starts with `SPDX-License-Identifier: AGPL-3.0-or-later` in a comment.
- When the Dockerfile copies something new into an image, add it to [.github/images.yaml](.github/images.yaml). CI fails until you do.
- When you add a program from another project to an image, check that its license lets us pass it on, and list it in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).

Commit messages follow the style in the history: `type(scope): what changed`, for example `fix(labs): send any page opened without a session to the sign-in page`. The types used are `feat`, `fix`, `docs`, `test`, `ci`, `build`, `chore` and `security`.

## Sign off your commits (DCO)

Labs uses the [Developer Certificate of Origin](https://developercertificate.org/) (DCO) instead of a contributor license agreement. Signing off a commit means you certify the DCO for it: in short, that you wrote it or otherwise have the right to submit it under the project's license.

Sign off by adding a line with your real name and the email of the commit's author to the end of each commit message:

```
Signed-off-by: Ada Lovelace <ada@example.org>
```

`git commit -s` adds it for you. If you edit files in GitHub's web editor, it adds the line when you commit.

CI checks every commit a pull request adds, and fails if one is not signed off, or is signed off by someone other than its author. To sign off commits you have already made:

```bash
git rebase --signoff origin/main
git push --force-with-lease
```

## Pull requests

Every pull request runs the checks in [.security/README.md](.security/README.md): the DCO, secrets, static analysis, known vulnerabilities in the code, its dependencies and the images it changes, and `go build`, `go vet` and `go test`. A pull request with a high or critical finding is not merged. If a finding is a false positive, the same page says how to record it.

A maintainer reviews every pull request. Changes to `.github/` and `.security/` also need their code owner's approval ([CODEOWNERS](.github/CODEOWNERS)).

## License

Labs is licensed under the [GNU Affero General Public License, version 3 or later](LICENSE). By contributing, you agree that your contribution is licensed under it too. You keep the copyright to your work, and there is no agreement to sign beyond the DCO.

Code copied from another project must be under a license compatible with AGPL-3.0-or-later. Say in the pull request where it came from.
