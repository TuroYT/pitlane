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

1. Merge your work with Conventional Commit messages. Pitlane reads the
   messages of the commits on the branch, as they are: with squash merges the
   pull request title is the message, so write it as one. With merge commits or
   rebases, each commit counts and the "Merge pull request #N" commit is
   ignored: a pull request titled `feat: x` whose commits are `wip` releases
   nothing here, where release-please would use the title.
2. Open the tab, pick the repository, check the **next release** and the
   **changelog preview**.
3. **Open the release pull request.** Pitlane rebuilds the branch
   `pitlane/release` from the head of the released branch, commits the
   changelog (and the version file), and opens the pull request. The branch
   always starts with `pitlane/` and is force-pushed on every update: never
   push to it.
4. **Pitlane does not watch your repository** (no webhook): the pull request
   shows the commits of the moment you pressed the button. When more commits
   land, press **Update the release pull request** again (the tab marks it
   *outdated* when the version changed, but not when only the changelog did).
   Merging a stale pull request tags a release whose version and notes miss the
   newer commits, which then belong to no changelog.
5. Review and merge the pull request as usual (your CI runs on it).
6. Press **Publish**. Pitlane finds the merged pull request (it must target
   the released branch), creates the tag on its merge commit and publishes the
   release with the changelog as notes. If a previous publish left a tag without
   release, publishing creates the release on that tag. Until the release is
   published, no new release pull request can be opened.

## What the version is

The bump is the highest of what the commits ask for:

| Commit | Default bump |
| --- | --- |
| `feat:` | minor |
| `fix:` | patch |
| `!` after the type, or a `BREAKING CHANGE:` footer | major |
| any other type (`docs:`, `chore:`, …), or a message that is not a Conventional Commit | no release |

No commit asking for a release means **nothing to release**. This differs from
release-please, which also releases a patch when a visible section (such as
`docs` or `refactor` in your config) has entries. Give those types a `patch`
bump in the configuration to get the same.

A `BREAKING CHANGE:` footer is read in the message body outside code blocks and
quotes; `Release-As:` only in the last paragraph. Commit text is escaped in the
changelog (links, HTML and `@mentions` are shown as text). A
`Release-As: 2.0.0` footer in a commit message sets the version outright (when
it is higher than the current one). A repository with no release gets the
configured first version (0.1.0 by default).

The current version is read from the tag of the latest published GitHub release
(prereleases and drafts are ignored) through the tag template. If that tag does
not match the template, the tab says so and nothing is computed until you fix
the template.

At most 500 commits since the last release are read (the oldest ones when the
repository has a release; the newest when it has none). The tab warns when there
are more, and refuses to open a pull request then, as the version and changelog
would be wrong.

"Latest release" is what GitHub's `releases/latest` answers: by commit date, not
by version, excluding drafts and prereleases. Commits are compared with the tag
and the released branch (`tag...branch`): if the tag is not on that branch,
other commits are listed.

## Configuration

Admins edit it at the bottom of the tab, per repository. It is stored by Pitlane
(nothing is committed to the repository); a repository without configuration
uses the defaults, which are release-please's with the sections Pitlane's own
changelog uses.

| Setting | Default | What it does |
| --- | --- | --- |
| Tag template | `v{version}` | Builds the tag from the version. It holds `{version}` once, e.g. `app-{version}`. |
| First version | `0.1.0` | Version of a repository with no release (release-please uses 1.0.0). |
| Released branch | the default branch | Branch the commits are read from and the pull request targets. |
| Release branch | `pitlane/release` | Branch of the release pull request. Must start with `pitlane/`; rebuilt (force-pushed) on each update. |
| Changelog file | `CHANGELOG.md` | File the release pull request prepends the new section to. Empty: none. Nothing under `.github/`. |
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

Until then the tab answers that GitHub refused the request (403) or could not
find what was asked (404: GitHub answers "not found" for a private repository
the token cannot access, so also check that the repository is in the
installation's *Repository access*). The message quotes what GitHub said, for
example "Resource not accessible by integration, needs contents=read", which
names the missing permission; a 401 means the App key or installation token
itself is rejected. Without a GitHub App
(a personal access token), the token needs `repo`.

The permissions are the whole price: Pitlane can then write to the repositories
it has runners for, which it could not before (it only managed runners). If you
do not want that, leave the two permissions off: the tab then cannot read your
repositories and stays empty, nothing else changes.

Without a GitHub App (a personal access token), a fine-grained token needs
**Contents** and **Pull requests** read and write on the repository; a classic
token needs `repo`.

### Rulesets and protected branches

- Classic tag protection has no bypass for an App: use a **ruleset**.
- A branch ruleset on `pitlane/*` that forbids force pushes, requires signed
  commits or restricts creation blocks the release branch, since Pitlane
  force-pushes it. Allow the App on it, or exclude that name.

- A **tag ruleset** (for example one that restricts `v*` tags to admins) refuses
  the tag Pitlane creates. Add the GitHub App as a *bypass actor* of the ruleset.
- The release pull request is opened by the App and merged by you; branch
  protection on the released branch applies to it like to any pull request.
  Pitlane never merges anything.
- GitHub does not start workflows from events caused by a workflow's
  `GITHUB_TOKEN`, but a tag created with the App's installation token does start
  them, which is why Pitlane's release can trigger your release workflow.

## Differences with release-please

Pitlane implements the common path: one package per repository and plain
`MAJOR.MINOR.PATCH` versions. The changelog has release-please's structure
(heading with compare link and date, breaking changes, one list per section,
linked pull requests and short hashes) but is not byte for byte the same:
entries are newest first rather than sorted by scope, blank lines between
sections differ, and only the first line of a `BREAKING CHANGE:` note is kept.

Not handled: monorepos with several packages, pre-release versions,
`bump-patch-for-minor-pre-major`, language specific version files
(`package.json`, `Cargo.toml`, …; use a workflow or the version file), several
Conventional Commits in one message, the `autorelease` labels, and updating the
pull request by itself on every push.

You can use both tools on different repositories. On one repository, use only
one: they would each open a pull request for the same release.

### Moving a repository from release-please

1. Disable the release-please workflow (or its trigger on `push`).
2. Keep your tag format: `v{version}` matches `include-component-in-tag: false`.
3. Copy your `changelog-sections` into the configuration of the tab (the same
   types and titles; hidden ones are *hidden*), and give the types you want to
   release the `patch` bump.
4. Set the version file to your `version.txt` if you use the `simple` strategy.
   `.release-please-manifest.json` and `release-please-config.json` are no
   longer read; delete them when you are done.
5. Close the open release-please pull request, which would otherwise be merged
   with a version Pitlane does not know.

## API

| Route | Role | What it does |
| --- | --- | --- |
| `GET /api/releases/{id}` | viewer | State, commits, changelog and configuration of a repository target |
| `PUT /api/releases/{id}/config` | admin | Saves the configuration |
| `POST /api/releases/{id}/pr` | admin | Opens or updates the release pull request |
| `POST /api/releases/{id}/publish` | admin | Publishes the merged release |

Opening a pull request, publishing and saving the configuration are in the
[audit log](security.md).
