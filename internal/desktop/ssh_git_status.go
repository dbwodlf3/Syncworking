package desktop

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/process"
)

// The request selects one registered folder. Only its host supplies the path.
// Encode the literal as data so quotes, newlines and shell metacharacters cannot
// change the command. The login shell receives one ASCII line with LF endings.
func gitStatusInput(registration, folderID, marker string) string {
	target, _ := json.Marshal(struct{ Record, Folder string }{registration, folderID})
	script := `$ErrorActionPreference = 'Stop'
$target = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('` + base64.StdEncoding.EncodeToString(target) + `')) | ConvertFrom-Json
$text = [Text.StringBuilder]::new()
$truncated = $false
$code = 1
try {
    $entry = [IO.File]::ReadAllText($target.Record) | ConvertFrom-Json
    $folder = @($entry.Project.Folders | Where-Object { $_.ID -ceq $target.Folder })
    $path = if ($folder.Count -eq 1) { $folder[0].Path }
    if (!$path -or !(Test-Path -LiteralPath $path -PathType Container)) {
        [void]$text.Append('The registered folder is unavailable on this PC.')
        $code = 2
    } elseif (!(Test-Path -LiteralPath ([IO.Path]::Combine($path, '.git')))) {
        [void]$text.Append('No Git checkout in this shared folder (.git is local to each PC).')
        $code = 128
    } else {
        $git = (Get-Command git.exe -CommandType Application | Select-Object -First 1).Source
        [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
        foreach ($name in 'GIT_DIR','GIT_WORK_TREE','GIT_COMMON_DIR','GIT_INDEX_FILE','GIT_OBJECT_DIRECTORY','GIT_ALTERNATE_OBJECT_DIRECTORIES','GIT_NAMESPACE','GIT_CONFIG_COUNT','GIT_CONFIG_PARAMETERS') {
            [Environment]::SetEnvironmentVariable($name, $null, 'Process')
        }
        $env:GIT_TERMINAL_PROMPT = '0'
        $ErrorActionPreference = 'Continue'
        & $git --no-optional-locks -C $path -c core.fsmonitor=false -c core.hooksPath=NUL -c core.quotepath=false status --short --branch --ignore-submodules=all 2>&1 | ForEach-Object {
            $line = $_.ToString() + [char]10
            $take = [Math]::Min(4096 - $text.Length, $line.Length)
            if ($take -gt 0) { [void]$text.Append($line, 0, $take) }
            if ($take -lt $line.Length) { $truncated = $true }
        }
        $code = $LASTEXITCODE
    }
} catch { [void]$text.Append($_.Exception.Message) }
$json = ConvertTo-Json -Compress -InputObject @{exit_code=$code; output=$text.ToString().TrimEnd(); truncated=$truncated}
[Console]::WriteLine('` + marker + `' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($json)))`
	data, _ := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(script)))
	return "powershell.exe -NoLogo -NoProfile -NonInteractive -EncodedCommand " + base64.StdEncoding.EncodeToString(data) + "\nexit\n"
}

func (d *Desktop) peerGitStatus(ctx context.Context, projectID, folderID, deviceID string) (agentapi.GitStatusResult, error) {
	var result agentapi.GitStatusResult
	if folderID == "" {
		return result, errors.New("Git 상태를 확인할 프로젝트 폴더를 선택하세요")
	}
	host, err := d.sshPeer(projectID, folderID, deviceID)
	if err != nil {
		return result, err
	}
	args, g, err := host.pairedArgs(false, false)
	if err != nil {
		return result, err
	}
	if g.Folders[folderID] == "" || !filepath.IsAbs(g.Registration) {
		return result, errors.New("상대 PC에서 이 폴더의 SSH 연결 정보를 갱신하세요")
	}
	client, err := nativeSSHClient()
	if err != nil {
		return result, err
	}
	return runSSHGitStatus(ctx, client, args, g.Registration, folderID, "SyncworkingGit-"+rand.Text()+"=")
}

func runSSHGitStatus(ctx context.Context, client string, args []string, registration, folderID, marker string) (agentapi.GitStatusResult, error) {
	var result agentapi.GitStatusResult
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, client, args...)
	cmd.Dir = filepath.Dir(client)
	cmd.Stdin = strings.NewReader(gitStatusInput(registration, folderID, marker))
	var out sshOutput
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	process.HideWindow(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if err == nil {
		for line := range strings.SplitSeq(out.data.String(), "\n") {
			payload, ok := strings.CutPrefix(strings.TrimSpace(line), marker)
			if ok {
				data, err := base64.StdEncoding.DecodeString(payload)
				if err == nil && json.Unmarshal(data, &result) == nil {
					return result, nil
				}
			}
		}
	}
	return result, errors.New("SSH에서 Git 실행 결과를 받지 못했습니다. 원격 셸의 로그인 상태를 확인하세요")
}
