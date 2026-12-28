# Working on Syncworking

## Git in a synchronized working folder

Syncworking shares saved edits and keeps `.git` local to each PC. A folder received through sync can be edited as it stands. When a task needs Git history, use this PC's checkout of the team repository or clone the agreed remote outside the shared folder. Check the branch and working tree before pulling into files that peers can also edit. [Git workflow](docs/git.md)

## Local builds and checks

Keep generated files on the PC running the job. Before building or capturing QA, check this checkout's `.stignore` and [folder setup](docs/projects.md#builds-tests-and-qa). Use `build/<run>/`, `outputs/checks/<run>/` or `outputs/qa/<run>/`. The packaging commands also write `/bin`, `/dist`, `/syncthing` and `/internal/desktop/engine-bundle.zip`. Exclude those exact paths on each PC. Keep source assets, test fixtures, documentation and committed resources shared.

Use `check_sync` to verify local outputs and shared inputs. Only copy finished files to `handoffs/manual-<id>/` when explicitly requested. Preserve declared paths for managed jobs and report which devices you verified.

For scan costs, call `check_sync` without paths at the registered root. Read the [cached local statistics](docs/agent-api.md#local-scan-statistics) before changing exclusions. Identify the tool writing the files, preserve shared inputs and compare two complete scheduled scans on the same PC. Leave stopped projects stopped.

## Before every commit

Run the [tests](docs/build-and-release.md#tests) that cover the change. Some need another program on this PC and skip themselves without it.

Review `git status --short`, `git diff --cached --name-status` and `git diff --cached` immediately before committing. Check every staged path and hunk against the requested Syncworking change, including new files and renames. Stage only the intended changes. Preserve other contributors' work if the index contains unrelated edits.

Check the proposed commit message, trailers, author and committer for personal details. Use an identity intended for publication. Git shows the effective identities with `git var GIT_AUTHOR_IDENT` and `git var GIT_COMMITTER_IDENT`.

## Before opening or updating a pull request

Use the PR's actual target branch as `<base>`. Review `git diff --name-status <base>...HEAD`, `git diff <base>...HEAD` and the messages and patches of every commit in `<base>..HEAD`. A file removed in a later commit is still visible in earlier commits. Also review the branch name, PR title and body, screenshots, attachments and pasted output before publishing them.

## Privacy and scope checks for both reviews

- Confirm each change serves the current task. Look for personal documents, editor or agent logs, credentials, runtime state and material copied from another project. Check filenames, examples and comments for usernames, home directories, device and share names, internal addresses and details that could identify a private project indirectly.
- Check visible content and embedded metadata in changed images and documents. Inspect archive entries and build paths in generated artifacts. Use placeholders or temporary directories for examples and fixtures.
- If a local term list exists at the path returned by `git rev-parse --git-path info/private-review-terms`, use its entries as case-insensitive literals. Run `git grep --cached -i -F -q -f <term-file>` on the staged snapshot and `git grep -i -F -q -f <term-file> <commit>` on each PR commit. Exit status 0 means a match, 1 means no match, and any other status means the check failed. Check filenames, messages and attachments separately. Keep one term per line in Git's local metadata and report findings privately with the value redacted.
- Resolve findings before committing or publishing the PR. If sensitive content is already in published history, alert the maintainer privately before changing that history.

## Automated PR checks

The PR privacy workflow runs Gitleaks on the PR commits, changed filenames, commit messages and identities, branch name, PR title and description. It runs again when the PR is edited. Findings report the rule and commit when available. Use the local term list and manual review above for project-specific names and embedded document or image metadata.
