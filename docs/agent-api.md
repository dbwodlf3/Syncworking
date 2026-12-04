# Local file conflict API

While Syncworking is running, tools on the same computer can list projects, find conflict copies, and compare them through the JSON API at `http://127.0.0.1:22255/api/v1`.

## Authentication

Send `Authorization: Bearer <token>` with every request. Syncworking creates the `agent-api-token` file in the current user's app configuration directory.

| Platform | Token file |
| --- | --- |
| Windows | `%APPDATA%\Syncworking\agent-api-token` |
| macOS | `~/Library/Application Support/Syncworking/agent-api-token` |
| Linux | `$XDG_CONFIG_HOME/Syncworking/agent-api-token` or, when unset, `~/.config/Syncworking/agent-api-token` |

## Requests

Paths in the table are relative to the API base URL. Use a project's `id` from the first response for the two conflict requests.

| Request | Response |
| --- | --- |
| `GET /projects` | `projects` lists each project's `id`, `name`, and `space_id`. `project_spaces` lists each space's `id` and `name`. |
| `GET /projects/{id}/conflicts` | `project_id` and a `conflicts` array. Each entry has an `original` local path and a `copies` array of local paths. |
| `POST /projects/{id}/conflicts/compare` | Send a JSON object with `original` and `copy`, using the paths exactly as returned for the same conflict. The response contains `mode` and `hunks`. |

The comparison uses the same text and size limits as **Compare** in the app.

| Mode | Meaning |
| --- | --- |
| `diff` | `hunks` contains groups of changed lines and their surrounding context. |
| `same` | The files have the same displayed text. |
| `binary` | At least one file cannot be read as text. |
| `large` | The files exceed the size or line limit for a comparison. |

Each line in a diff hunk has `text`, `kind` (`context`, `original`, or `copy`), `original_line`, and `copy_line`. Line numbers start at 1. A zero means that line is absent from that version.

An invalid token returns HTTP 401. An unknown project or a conflict pair that is no longer available returns 404. During the initial folder scan, either conflict request can return 503. Retry after the scan finishes.

## Windows PowerShell example

Read the token and list the projects on this computer.

```powershell
$base = 'http://127.0.0.1:22255/api/v1'
$tokenFile = Join-Path $env:APPDATA 'Syncworking\agent-api-token'
$token = (Get-Content -LiteralPath $tokenFile -Raw).Trim()
$headers = @{ Authorization = "Bearer $token" }
(Invoke-RestMethod "$base/projects" -Headers $headers).projects
```

In the same session, replace `<project-id>` with an ID from the list. This compares the first available conflict pair.

```powershell
$projectId = '<project-id>'
$conflictUrl = "$base/projects/$projectId/conflicts"
$conflicts = (Invoke-RestMethod $conflictUrl -Headers $headers).conflicts
if ($conflicts.Count -gt 0) {
    $first = $conflicts[0]
    $pair = @{
        original = $first.original
        copy = $first.copies[0]
    }
    $request = @{
        Uri = "$conflictUrl/compare"
        Method = 'Post'
        Headers = $headers
        ContentType = 'application/json; charset=utf-8'
        Body = ($pair | ConvertTo-Json)
    }
    Invoke-RestMethod @request
}
```
