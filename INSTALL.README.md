# Use Syncworking in your project

Use this guide to set up Syncworking for a team working on the same project from several computers. When an AI agent does the setup, give it the path to **the project the team wants to share**. That is where its project instructions belong.

## Install on each computer

Use a package available for your platform in the chosen release. [Syncworking releases](https://github.com/dbwodlf3/Syncworking/releases)

| Package | Install and launch |
| --- | --- |
| Windows x64 MSI | Run the MSI as the current user, or use `msiexec.exe /i "C:\path\to\downloaded.msi"` with the actual path. Open **Syncworking** from Start. The installer includes Syncthing. |
| Windows portable ZIP | Extract the whole archive and run `Syncworking.exe`. |
| macOS disk image | Open the image, copy `Syncworking.app` to Applications, and launch it there. |
| Ubuntu package or Linux portable archive | On Ubuntu, install the downloaded `.deb` with the package manager and launch Syncworking. For a portable archive, extract it and run `./syncworking` in a desktop session with the `syncthing/` directory beside it. |

For a source build on macOS or Linux, install the Go and Wails dependencies and supply Syncthing 2.x. [Build instructions](https://github.com/dbwodlf3/Syncworking/blob/main/docs/build-and-release.md#build-from-source)

## Connect the shared folder

1. Open Syncworking on the same IPv4 LAN. On the first computer, choose **New project → Add folder → Link existing folder**, select the team's working folder, create the project, and select **Start sync**. If the project already exists, use its Manager for the invitation.
2. On the Manager, choose **Project settings → Project devices → Invite PC → Create connection code**. On the joining computer, select **Join with a code**, enter the code, and choose **Request to join**. The Manager checks the joining device ID and selects **Approve editing access**. [Invitation guide](https://github.com/dbwodlf3/Syncworking/blob/main/docs/sharing.md)
3. With sync running, check that the devices are connected and the expected files have arrived. Point each agent at that computer's local project folder. Later saves and deletions propagate to peers. If two devices edit the same file offline, open the project's conflict count and select **Compare** to review both versions. An agent can also list projects and compare conflict copies through the [local conflict API](https://github.com/dbwodlf3/Syncworking/blob/main/docs/agent-api.md).

## Add Syncworking to your project's AGENTS.md

During setup, read `AGENTS.md` in the target project's root. Create it if missing. On one computer, add or update a single **Syncworking** section, preserving the project's other instructions, and let the file sync to peers. Codex reads project `AGENTS.md` files at startup. For an agent with a different instruction-file convention, point it to the same guide in its setup prompt. [Codex project instructions](https://developers.openai.com/codex/guides/agents-md/)

Record the team's choice of commit policy. If it is undecided, ask who should create commits. For a team that wants each person's work recorded separately, use this block.

```markdown
## Syncworking

This project shares working files across computers through Syncworking. Check for existing edits before starting a task. Compare both versions of a sync conflict before resolving it.

Each contributor commits their own changes. Use the contributor's Git identity, stage only the files or hunks they changed for the task, and review the entire staged diff before committing.

[Syncworking setup and Git guide](https://github.com/dbwodlf3/Syncworking/blob/main/INSTALL.README.md)
```

For a team using one committer, replace the policy paragraph with the following and fill in the agreed name.

> [Name] creates the team's combined commits. Other contributors leave their edits in the shared folder and send [Name] the changed paths and a short summary. [Name] reviews the agreed changes and commits them under their own Git identity.

## Choose what goes into a commit

The default sync rules exclude `.git`. Saved files travel between computers, while each checkout keeps its own branch, history and staging area. An edit arriving from a teammate can appear in your local `git diff` alongside your own edits.

On a computer that creates commits, check `git var GIT_AUTHOR_IDENT` for the name and email Git will record. If needed, set `git config --local user.name "Your Name"` and `git config --local user.email "your-email@example.com"` in the checkout using the contributor's actual details.

### One person commits the team's changes

Wait for the agreed edits to arrive on the designated committer's computer. That person checks the handoff summaries against `git status --short` and `git diff`, stages the agreed batch, reviews `git diff --cached`, and commits it. Git then lists that person as the primary author of the whole batch. For joint work, the commit body can describe who did what. To credit co-authors, add a blank line followed by a `Co-authored-by: Name <email>` line for each contributor using their chosen details. [Co-authored commits](https://docs.github.com/en/pull-requests/how-tos/commit-changes/creating-a-commit-with-multiple-authors)

### Each person commits their own edits

1. Use a local Git checkout based on the team's agreed commit. If the received folder has no `.git`, clone the project remote outside the synced folder and carry only your own edits into that checkout. A separate checkout also lets you switch branches without changing the working files on other computers.
2. Before editing, run `git status --short --branch`, `git diff`, and `git diff --cached` to see what was already there. If someone else has staged work in this checkout, leave their index intact and use a separate clean checkout for your commit.
3. For a file whose changes are entirely yours, use `git add -- path/to/file`. For a tracked text file you both edited, use `git add -p -- path/to/file`. Accept your hunks with `y`, skip your teammate's with `n`, and use `s` to split a hunk when possible. Leave overlapping edits unstaged until you agree on attribution. In a live shared folder, `git add .`, `git add -A`, and `git commit -a` can pick up a peer's changes. [Git patch staging](https://git-scm.com/docs/git-add)
4. Review `git diff --cached` **without a path filter**. Once the full staged diff matches your task, use `git commit -m "Describe your change"`. Push your branch and integrate it with a fast-forward or merge to preserve the individual commits. One person can push everyone's existing commits with their original authors intact.

Syncworking's **Push commits** and **Pull commits** operate on a checkout and remote branch selected under **Project settings → Project folders → Git shared repository**. Install Git on the computers using these actions and configure access to the remote there. [Connect a Git checkout](https://github.com/dbwodlf3/Syncworking/blob/main/docs/git.md)

To review contributions later, run `git shortlog -sne HEAD` on the integrated branch for counts by primary author and `git show <commit>` to read the actual changes. Syncworking's **File activity** counts changed files by device. Several people or agents using the same device appear together there. [Git shortlog](https://git-scm.com/docs/git-shortlog)
