# Releases tab

The **Releases** tab does what [release-please](https://github.com/googleapis/release-please)
does, from Pitlane's UI and with its rules stored in Pitlane instead of in files
you commit. For a repository it:

1. lists the commits since the latest GitHub release;
2. reads them as [Conventional Commits](https://www.conventionalcommits.org)
   (`feat:`, `fix(scope):`, `feat!:`, a `BREAKING CHANGE:` footer);
3. works out the next version and the changelog;
4. on request, opens (and keeps up to date) a **release pull request** that
   changes the changelog and, if you want, a version file;
5. once you merged that pull request, **publishes** the release: it creates the
   tag and the GitHub release, with the changelog as release notes.

Everyone who can sign in sees steps 1 to 3. Opening the pull request and
publishing need the **admin** role. Releases are per repository (not per
organization) and only for repositories enabled in **Repositories**.

Pitlane never merges anything and does not build your artifacts: the tag and
the release it creates start your own workflows (on `push` of tags or on
`release`), as a tag made by hand would.

## How a release goes

1. Merge your work with Conventional Commit messages (a squash merge uses the
   pull request title, so write it as one).
2. Open the tab, pick the repository, check the **next release** and the
   **changelog preview**.
3. **Open the release pull request.** Pitlane rebuilds the branch
   `pitlane/release` from the head of the released branch, commits the
   changelog (and the version file), and opens the pull request. When more
   commits land, press **Update the release pull request**: the same pull
   request is rewritten. Do not push to that branch; Pitlane overwrites it.
4. Review and merge the pull request as usual (your CI runs on it).
5. Press **Publish**. Pitlane finds the merged pull request, creates the tag on
   its merge commit and publishes the release. Until then, no new release pull
   request can be opened.

## What the version is

The bump is the highest of what the commits ask for:

| Commit | Default bump |
| --- | --- |
| `feat:` | minor |
| `fix:` | patch |
| `!` after the type, or a `BREAKING CHANGE:` footer | major |
| any other type (`docs:`, `chore:`, …), or a message that is not a Conventional Commit | no release |

No commit asking for a release means **nothing to release**. A
`Release-As: 2.0.0` footer in a commit message sets the version outright (when
it is higher than the current one). A repository with no release gets the
configured first version (0.1.0 by default).

The current version is read from the tag of the latest published GitHub release
(prereleases and drafts are ignored) through the tag template. If that tag does
not match the template, the tab says so and nothing is computed until you fix
the template.

At most the 500 oldest commits since the last release are read; the tab warns
when there are more.

## Configuration

Admins edit it at the bottom of the tab, per repository. It is stored by Pitlane
(nothing is committed to the repository); a repository without configuration
uses the defaults, which are release-please's with the sections Pitlane's own
changelog uses.

| Setting | Default | What it does |
| --- | --- | --- |
| Tag template | `v{version}` | Builds the tag from the version. It holds `{version}` once, e.g. `app-{version}`. |
| First version | `0.1.0` | Version of a repository with no release. |
| Released branch | the default branch | Branch the commits are read from and the pull request targets. |
| Release branch | `pitlane/release` | Branch of the release pull request. Rebuilt on each update. |
| Changelog file | `CHANGELOG.md` | File the release pull request prepends the new section to. Empty: none. |
| Version file | none | A plain text file the release pull request sets to the version. |
| Pull request title | `chore: release {version}` | Title of the pull request and its commit; `{version}` and `{tag}` are replaced. |
| 0.x breaking changes | off | While the major version is 0, a breaking change bumps the minor version. |
| Commit types | see below | For each type: its changelog section, whether the section is hidden, and the bump it asks for. |

Default commit types: `feat` (Features, minor), `fix` (Bug Fixes, patch),
`perf`, `refactor`, `docs` (sections, no bump), and `test`, `style`, `build`,
`ci`, `chore` (hidden sections, no bump). Add your own types, give `perf` a
patch bump, or hide `docs`: a type without a section never appears in the
changelog, and a breaking change always does.

The release pull request needs a changelog file or a version file to change.
With both empty, the tab still previews but cannot open the pull request.

## Permissions

The tab uses the repository's GitHub App installation, like the rest of
Pitlane, with two more permissions:

| Permission | Why |
| --- | --- |
| Contents: read & write | read commits, releases and files; commit the changelog; create the tag |
| Pull requests: read & write | find, open and update the release pull request |

A GitHub App created by Pitlane now asks for them. An App created **before**
the Releases tab does not have them, and GitHub does not add them by itself:

1. On GitHub, open the App's settings (*Settings → Developer settings → GitHub
   Apps → your App → Permissions & events*), set **Contents** and **Pull
   requests** to *Read and write*, and save.
2. On each account or organization where the App is installed, open the
   installation and accept the new permissions (GitHub sends an email and shows
   a banner).

Until then the tab answers that GitHub refused the request. Without a GitHub App
(a personal access token), the token needs `repo`.

The permissions are the whole price: Pitlane can then write to the repositories
it has runners for, which it could not before (it only managed runners). If you
do not want that, leave the two permissions off: the tab then cannot read your
repositories and stays empty, nothing else changes.

### Rulesets and protected branches

- A **tag ruleset** (for example one that restricts `v*` tags to admins) refuses
  the tag Pitlane creates. Add the GitHub App as a *bypass actor* of the ruleset.
- The release pull request is opened by the App and merged by you; branch
  protection on the released branch applies to it like to any pull request.
  Pitlane never merges anything.
- GitHub does not start workflows from events caused by a workflow's
  `GITHUB_TOKEN`, but a tag created with the App's installation token does start
  them, which is why Pitlane's release can trigger your release workflow.

## Differences with release-please

Pitlane implements the common path: one package per repository, plain
`MAJOR.MINOR.PATCH` versions, the changelog format of release-please. It does not
handle monorepos with several packages, pre-release versions, language specific
version files (`package.json`, `Cargo.toml`, …; use workflows or the version
file), or the `autorelease` labels. You can use both tools on different
repositories. On one repository, use only one: they would each open a pull
request for the same release.

## API

| Route | Role | What it does |
| --- | --- | --- |
| `GET /api/releases/{id}` | viewer | State, commits, changelog and configuration of a repository target |
| `PUT /api/releases/{id}/config` | admin | Saves the configuration |
| `POST /api/releases/{id}/pr` | admin | Opens or updates the release pull request |
| `POST /api/releases/{id}/publish` | admin | Publishes the merged release |

Opening a pull request, publishing and saving the configuration are in the
[audit log](security.md).
