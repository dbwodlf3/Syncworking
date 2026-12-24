# Share commits through a Git remote

A Git remote lets one computer push commits and another pull them later, even if the two are never online together. Each computer using these Git actions needs Git on its `PATH`, an existing checkout, and access to the remote through its configured SSH key or Git credential helper. Install the Git executable outside the synchronized folders.

## Why each PC keeps its own `.git`

The default sync rules exclude `.git`. Git writes commit objects before moving branch references and keeps a staging index for each checkout. File sync could deliver a reference before its object or overwrite another PC's staging index. For example, when you save a file on PC A, the edit can arrive on PC B through Syncworking. Once A commits and pushes the change, B can also fetch that commit from the remote.

A PC used only for editing can work with the files as they arrive. If it also needs Git history, use its existing checkout of the team repository. If it only has the received files, clone the agreed remote into a new directory outside the shared folder. Use that checkout for Git and bring over only the edits you intend to commit. The Windows peer command `ssh git-status` checks the registered shared folder on the other PC. If Git returns exit code 128, read its diagnostic and check whether that folder belongs to a checkout. [Peer Git status](installation.md#connect-to-a-peer-over-ssh)

## Decide who creates commits

Suppose Min edits a dialog and Ara edits its tests. After file sync, Min can see both edits in the working tree. If the team designates Min to commit the batch, a commit made under Min's identity lists Min as the author of both changes. If the team wants individual credit, Min stages the dialog and Ara stages the tests in their own checkout. Either person can then push the resulting commits with both authors preserved.

Record the team's choice in the shared project's `AGENTS.md`. The setup guide includes text to copy and the staging commands for files that several people edited. [Commit policies and examples](../INSTALL.README.md#choose-what-goes-into-a-commit)

## Connect a checkout

1. Open the project, select **Manage** beside the folder and then **Git shared repository**.
2. Select the **Local Git checkout**, choose a **Remote repository** already configured in that checkout, enter the **Remote branch**, and select **Save**.
3. Repeat on other computers that exchange commits. Select the same remote branch to exchange work directly, or select each contributor's own remote branch for later integration. Syncworking saves the connection separately for each folder on each computer, and the folder list shows the remote branch.

Git operates on the checkout you selected. If it is also the Syncthing shared folder, both tools use the same working files. If you select another directory, Git updates the files in that checkout.

The checkout needs its own `.git`, which sync leaves out, so the settings of the repository come from this PC. Syncworking does not use a bare repository. Git itself does, also one in a shared folder. To have it refuse those too, run `git config --global safe.bareRepository explicit` on each PC that uses Git.

## Exchange commits

On the first computer, commit your changes with your usual Git tools, then select **Push commits**. Syncworking uses a regular push from the configured local branch to the selected remote branch.

On the receiving PC, check the checkout root with `git rev-parse --show-toplevel` and the branch and local edits with `git status --short --branch`. To inspect new commits while keeping the working files intact, run `git fetch <remote> <branch>` using the configured names. Then `git rev-list --left-right --count HEAD...FETCH_HEAD` shows how many commits are unique to the local branch (first count) and to the fetched branch (second count).

If only the fetched branch has new commits, **Pull commits** can fast-forward the checkout when its tracked files are clean. It stops if a commit would replace a local file that Git ignores. In a clean checkout you can also run `git pull --ff-only <remote> <branch>`, which replaces such a file without asking. If the second count is zero, the local branch already contains the fetched commits. With uncommitted edits, you can review incoming commits using `git log HEAD..FETCH_HEAD`. If both branches have unique commits or applying them would disturb shared work, integrate in a separate checkout. Pulling, switching branches or stashing in a shared checkout can change working files on every connected PC. If another PC has edited the same files and has not sent them yet, these edits can end up as [conflict copies](file-activity-and-conflicts.md#compare-conflicting-files), so let all PCs sync first. [Git pull](https://git-scm.com/docs/git-pull) · [Git push](https://git-scm.com/docs/git-push)

A transfer can take up to 30 minutes, and an automatic app update waits for it. **Cancel** ends it, and so does quitting Syncworking. Your files and your branch then stay as they were. Once a pull has begun to update the files, Git finishes that step in either case. A push that is cancelled in its last moment can still have reached the remote.

To inspect a particular contribution, `git show --format=fuller <commit>` shows the author, committer, message, and patch. To count commits on the integrated branch including people credited by a `Co-authored-by` trailer, run `git shortlog -sne --group=author --group=trailer:co-authored-by HEAD`. A joint commit can count for several people. [Git shortlog](https://git-scm.com/docs/git-shortlog)
