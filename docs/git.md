# Share commits through a Git remote

A Git remote lets one computer push commits and another pull them later, even if the two are never online together. Each computer using these Git actions needs Git on its `PATH`, an existing checkout, and access to the remote through its configured SSH key or Git credential helper.

## Decide who creates commits

Suppose Min edits a dialog and Ara edits its tests. After file sync, Min can see both edits in the working tree. If the team designates Min to commit the batch, a commit made under Min's identity lists Min as the author of both changes. If the team wants individual credit, Min stages the dialog and Ara stages the tests in their own checkout. Either person can then push the resulting commits with both authors preserved.

Record the team's choice in the shared project's `AGENTS.md`. The setup guide includes text to copy and the staging commands for files that several people edited. [Commit policies and examples](../INSTALL.README.md#choose-what-goes-into-a-commit)

## Connect a checkout

1. Open the gear next to the project name. Under **Project settings → Project folders**, select **Git shared repository** beside the folder.
2. Select the **Local Git checkout**, choose a **Remote repository** already configured in that checkout, enter the **Remote branch**, and select **Save**.
3. Repeat on other computers that exchange commits. Select the same remote branch to exchange work directly, or select each contributor's own remote branch for later integration. Syncworking saves the connection separately for each folder on each computer.

Git operates on the checkout you selected. If it is also the Syncthing shared folder, both tools use the same working files. If you select another directory, Git updates the files in that checkout.

## Exchange commits

On the first computer, commit your changes with your usual Git tools, then select **Push commits**. Syncworking uses a regular push from the configured local branch to the selected remote branch.

On the receiving computer, **Pull commits** requires clean tracked files and allows fast-forward updates only. Pulling, switching branches, or stashing inside a synced checkout changes working files that can propagate to peers. Use a separate clean checkout outside the shared folder to integrate branches while teammates are editing. If the branches have diverged, reconcile them with your Git tools before trying again. [Git pull](https://git-scm.com/docs/git-pull) · [Git push](https://git-scm.com/docs/git-push)

To inspect a particular contribution, `git show --format=fuller <commit>` shows the author, committer, message, and patch. To count commits on the integrated branch including people credited by a `Co-authored-by` trailer, run `git shortlog -sne --group=author --group=trailer:co-authored-by HEAD`. A joint commit can count for several people. [Git shortlog](https://git-scm.com/docs/git-shortlog)
