# Share commits through a Git remote

A Git remote lets one computer push commits and another pull them later, even if the two are never online together. Each computer needs Git on its `PATH`, an existing checkout, and access to the remote through its configured SSH key or Git credential helper.

## Connect a checkout

1. Open the gear next to the project name. Under **Project settings → Project folders**, select **Git shared repository** beside the folder.
2. Select the **Local Git checkout**, choose a **Remote repository** already configured in that checkout, enter the **Remote branch**, and select **Save**.
3. Repeat on the other computer with its own checkout and the same remote branch. Syncworking saves the connection separately for each folder on each computer.

Git operates on the checkout you selected. If it is also the Syncthing shared folder, both tools use the same working files. If you select another directory, Git updates the files in that checkout.

## Exchange commits

On the first computer, commit your changes with your usual Git tools, then select **Push commits**. Syncworking uses a regular push from the configured local branch to the selected remote branch.

On the second computer, commit or stash any changes to tracked files, then select **Pull commits**. The pull allows fast-forward updates only. If the branches have diverged, reconcile them with your Git tools before trying again. [Git pull](https://git-scm.com/docs/git-pull) · [Git push](https://git-scm.com/docs/git-push)
