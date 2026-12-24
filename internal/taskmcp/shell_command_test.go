package taskmcp

import "testing"

func TestOnlyReads(t *testing.T) {
	for _, command := range []string{
		"ls", "ls -la docs", "pwd && ls", "cat README.md | head -20; wc -l docs/guide.md", "ls 문서/안내.md",
		`grep -rn "foo\|bar" src 2>/dev/null`, `rg -n 'a > b; rm x' src`, "rg --files | sort | uniq -c", "sort -t, -k2,2nr a.csv",
		"sed -n '1,200p' src/main.go", "sed -n 10p a.txt", `sed -n "5,$p" a.txt`,
		"find . -name '*.go' -not -path './node_modules/*'", "ls missing 2>&1 || echo none", "ls > /dev/null", "[ -f a.txt ] && cat a.txt",
		"# What's in here?\nls docs # the guide's folder\ncat docs/guide.md",
		"git status --short", "git -C src log --oneline -5", "git --no-pager diff HEAD~1 -- docs", "git branch -vv", "git remote -v", "git stash list",
		`Get-ChildItem -Recurse docs\guide.md | Select-Object -First 5`, `Get-Content "docs\guide.md" -TotalCount 20`,
		"Select-String -Path src/*.js -Pattern water 2>$null", "git.exe status\r\nls",
	} {
		if !onlyReads(command) {
			t.Errorf("%q counts as a change", command)
		}
	}
	for _, command := range []string{
		"", " ", "# nothing", "npm test", "node build.mjs", "./ls", "/tmp/ls", "sudo ls", "X=1 ls", "bash -c ls", ". ./ls",
		"echo done > notes.md", "echo done >> notes.md", "ls >/dev/null2", "cat a.txt>b.txt", "ls 2> errors.txt", "ls &> all.txt", "ls > NUL", "ls | tee list.txt",
		"ls; rm a.txt", "ls && touch b", "ls || touch b", "ls | xargs rm", "ls & rm a.txt", "ls\nrm a.txt", "ls\rrm a.txt", "& 'C:\\tool.exe'",
		"echo $(rm a.txt)", `echo "$(rm a.txt)"`, `echo "${ rm a.txt; }"`, "echo `rm a.txt`", "echo \"`rm a.txt`\"", "cat <(rm a.txt)", "cat <<EOF", "(rm a.txt)", "{ rm a.txt; }",
		"ls # it's here\nrm a.txt # don't keep it", `echo "a"#'` + "\nrm a.txt #'",
		`echo "a\" ; rm a.txt ; echo "b"`, `echo $'a\' ; rm a.txt ; echo 'b'`, "echo “a” ; echo 'b", "echo \"a” ; rm a.txt ; echo “b\"", `grep a\|rm b`, `echo 'a`, `echo \; rm a`,
		"find . -name '*.tmp' -delete", "find . -exec rm {} +", "find . -fprintf list.txt %p", `find . \-delete`, `find . -del"ete"`, "find .\u00a0-delete",
		"sed -i s/a/b/ a.txt", "sed -n 'w b.txt' a.txt", "sed -n 1p -i a.txt", "sed 1d a.txt",
		"sort -o a.txt a.txt", "sort -uo a.txt b.txt", "sort --output=a.txt b.txt", "sort.exe /O a.txt b.txt", "uniq a.txt b.txt", "uniq - b.txt",
		"tree -o list.txt", "tree -ao list.txt", "rg --pre ./run.sh a", "awk '{print}' a.txt",
		"git", "git commit -m x", "git checkout .", "git diff --output=a.patch", "git stash list --output=a.txt", "git branch new", "git branch -D old", "git stash", "git stash pop", "git tag v1",
		"git worktree add ../x", "git -c core.pager=x log", "git pull",
		"Get-Content a.txt | Set-Content b.txt", "Get-ChildItem | ForEach-Object { Remove-Item $_ }", "Get-Custom", "Format-Volume D", "Remove-Item a.txt", "$x = 1",
	} {
		if onlyReads(command) {
			t.Errorf("%q counts as reading", command)
		}
	}
}
