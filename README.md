# Syncworking

Windows, macOS, Linux용 LAN 프로젝트 공유 앱. Go와 Wails v3로 만든 앱이며 Syncthing 2.x가 저장된 파일을 양방향으로 동기화한다.

**설정 → 일반 → 언어**에서 한국어, English, 日本語, 简体中文을 선택할 수 있다. 선택은 다음 실행에도 적용된다. 설정 화면의 검색창에서 기기 이름이나 Syncthing 같은 항목을 찾을 수 있다.

## 프로젝트 스페이스

사이드바의 **프로젝트 스페이스** 옆 `+`로 스페이스를 추가한다. 스페이스 이름은 이 PC에서 고유하고, 프로젝트 이름은 소속 스페이스 안에서 고유하다. 이름을 비교할 때 앞뒤 공백과 대소문자는 구분하지 않는다.

기존 프로젝트와 새 직접 초대는 **Default** 스페이스에 표시된다. 기존 프로젝트나 초대받은 프로젝트의 이름이 겹치면 이 PC에 표시되는 이름에 번호가 붙는다. 스페이스는 PC별로 관리하며, **프로젝트 설정 → 프로젝트 스페이스**에서 프로젝트를 옮길 수 있다.

앱에서 새로 만들거나 받은 공유 폴더는 홈 폴더 아래 `Syncworking/프로젝트 스페이스/프로젝트/`에 저장된다. **폴더 추가**에서 프로젝트의 저장 경로를 확인하고 새 폴더 이름을 지정할 수 있다. 이미 작업 중인 폴더는 **기존 폴더 연결**로 현재 위치에서 공유한다. 프로젝트나 스페이스 이름을 바꾸거나 목록에서 프로젝트를 옮긴 후에도 이미 지정한 저장 경로를 계속 사용한다.

## 프로젝트 만들기

1. 스페이스를 선택하고 프로젝트 이름을 입력한다. **공유할 폴더** 옆의 폴더 아이콘을 눌러 프로젝트 경로에 새 폴더를 만들거나 기존 폴더를 연결한다. 공유 폴더를 하나 이상 추가한다. 프로젝트마다 최대 12개를 담을 수 있다.
2. 오른쪽 아래의 **만들기**를 누른 PC에 **Manager**가 표시된다. Manager는 연결 코드를 참여할 상대에게 전달한다. LAN 주소가 여러 개라면 상대 PC가 접속할 주소를 선택해 새 코드를 만든다.
3. 참여할 PC에서 코드를 붙여넣고 **참여 요청**을 누른다. Manager 화면에 컴퓨터 이름, LAN 주소, Syncthing Device ID가 표시된다. 상대 PC 화면의 장치 ID와 비교한 뒤 **편집 권한 승인** 또는 **거절**을 누른다.
4. 승인되면 참여한 PC의 `Syncworking/프로젝트 스페이스/프로젝트/`에 공유 폴더가 만들어진다. 모든 기기는 각자의 로컬 폴더에서 작업한다.

코드는 한 장치가 참여 요청에 사용할 수 있으며 10분 뒤 만료된다. 승인 전에는 프로젝트 폴더 목록과 파일을 보내지 않는다. 연결 코드로 임시 HTTPS 서버를 확인하고, 승인된 Syncthing 장치 인증서로 동기화 연결을 인증한다. 별도의 사용자 계정이나 암호 입력은 필요 없다.

기존 단일 폴더 공유를 옮길 때는 같은 작업 폴더를 새 프로젝트에 넣고 참여 기기를 다시 승인한다.

## PC 한 대에서 작업하기

처음 참여를 승인하고 파일을 받아 두면, 어느 PC에서든 상대 PC가 꺼진 동안 각자의 로컬 폴더를 열어 작업할 수 있다. 두 PC의 동기화가 켜져 있고 같은 LAN에서 다시 연결되면 그동안 저장한 변경 사항이 양방향으로 전달된다. 두 PC가 오랫동안 동시에 연결되지 않으면 각 PC에는 마지막으로 받은 파일과 이후 그 PC에서 저장한 변경 사항이 남는다.

## 파일 활동

프로젝트 상단의 **파일 활동**에서 최근 7일, 30일 또는 전체 기간을 선택한다. 각 기기에서 바뀐 파일의 상대 경로와 마지막 감지 시각을 확인하고 CSV로 복사할 수 있다. 같은 기기가 같은 공유 폴더의 파일을 여러 번 바꿔도 선택한 기간에는 한 번으로 집계된다.

SyncWorking은 프로젝트를 시작할 때 각 PC의 Syncthing 감사 로그를 자동으로 켠다. 원본 로그는 이 PC의 프로젝트 프로필에 저장된다. 최초 스캔 이후 해당 PC에서 감지한 파일 추가와 수정의 경로, 감지 시각, 기기 이름과 ID를 프로젝트 참여자에게 동기화한다. 연결이 끊겼을 때 감지한 기록은 연결이 돌아오면 전달된다.

기기 이름은 **내 기기** 설정에서 정하고, 집계는 기기 ID를 기준으로 한다. 한 PC를 여러 사람이 쓰면 한 기기로 나타난다. 집계 숫자는 감지한 파일 수이며, 같은 파일 안에서 바뀐 내용의 양은 표시하지 않는다.

## 폴더별 Git 공동 저장소

두 PC가 켜지는 시간이 달라도 Git 원격 저장소를 통해 커밋을 전달할 수 있다. 각 PC에서 Git이 설치되어 있고 해당 원격 저장소에 접근할 수 있어야 한다.

1. 프로젝트 이름 옆 톱니바퀴를 눌러 **프로젝트 설정 → 프로젝트 폴더**에서 연결할 폴더 옆의 **Git 공동 저장소**를 연다.
2. 이 PC의 기존 Git 작업 폴더를 선택하고, 그 작업 폴더에 등록된 원격 저장소와 원격 브랜치를 지정한다. 연결 설정은 이 PC에 폴더별로 저장된다.
3. A에서 변경 사항을 커밋한 다음 **커밋 보내기**를 누른다. B에서는 같은 원격 브랜치를 지정하고 **커밋 가져오기**를 누른다. A가 꺼져 있어도 B에서 가져올 수 있다.

Git 작업은 선택한 Git 작업 폴더에 적용된다. Syncthing의 공유 폴더와 같은 경로를 쓰면 같은 작업 파일을 사용한다. 다른 경로를 지정하면 Git 작업은 그 경로에 적용된다. Git 인증은 해당 PC에 설정된 SSH 키나 Git 자격 증명 도구를 사용한다.

보내기는 선택한 브랜치의 커밋만 일반 푸시로 전송한다. 가져오기는 추적 중인 파일에 커밋되지 않은 변경 사항이 없을 때 fast-forward만 허용한다. 브랜치가 갈라지면 Git에서 먼저 합쳐야 한다. [Git pull 문서](https://git-scm.com/docs/git-pull) · [Git push 문서](https://git-scm.com/docs/git-push)

## 프로젝트 폴더 변경

최신 버전을 실행하는 프로젝트 구성원은 프로젝트 이름 옆 톱니바퀴를 눌러 **프로젝트 설정**에서 이름을 수정하거나 폴더를 추가할 수 있다. 동기화가 꺼져 있을 때 추가한 폴더는 이 PC에 바로 등록되고, **동기화 시작**을 누르면 공유된다. 이미 공유된 폴더를 **공유에서 빼기**는 동기화가 실행 중일 때 할 수 있다. 다른 PC가 꺼져 있어도 변경 사항을 저장할 수 있으며, 다시 연결되면 전달된다. 공유에서 뺀 폴더의 파일은 각 PC에 남는다.

Manager는 **프로젝트 설정 → 참여 기기**에서 초대 발송, 참여 승인, 접근 해제를 관리한다.

## 주변 기기

**설정 → 기기 → 주변 기기**에서 같은 IPv4 LAN에서 Syncworking을 실행 중인 PC의 표시 이름과 기기 ID를 볼 수 있다. **내 이름 설정**에서 표시 이름을 저장할 수 있으며, 이름을 비우고 저장하면 컴퓨터 이름을 사용한다. 검색은 mDNS 멀티캐스트(UDP 5353)를 이용한다. 프로젝트에 참여하려면 Manager의 승인이 필요하다.

기기 ID는 로컬 앱 설정에 저장된 서명 키에서 나온다. 같은 이름을 서로 다른 기기 ID로 발견하면 이전 기기가 오프라인이어도 경고한다. 설정 폴더를 지워 새 키를 만들거나 두 PC에 같은 컴퓨터 이름을 설정해도 같은 경고가 표시될 수 있다.

양쪽에서 두 자리 승인 코드를 지원하는 최신 Syncworking을 실행한다. Manager는 동기화를 시작하고 **프로젝트 설정 → 참여 기기 → PC 초대**를 연다. **주변 기기에 직접 초대**에서 상대 PC의 **초대 보내기**를 누른다. 상대가 알림 팝업 또는 **받은 프로젝트 초대**에서 수락하면 상대 PC 화면에 두 자리 승인 코드가 나타난다. Manager가 해당 요청에 코드를 입력하고 승인하면 동기화가 시작된다. 직접 초대 전달에는 LAN의 TCP 22256을 사용한다.

## 접근 관리

- Manager는 참여 기기 목록에서 **접근 해제**로 해당 기기의 이후 동기화를 차단할 수 있다. 이미 받은 로컬 파일은 해당 기기에 남는다.
- 권한 범위는 선택한 프로젝트의 양방향 편집이다. 같은 PC에 다른 프로젝트도 공유하려면 해당 프로젝트의 코드로 별도 승인한다. 각 프로젝트의 승인 기록은 PC에 저장된다. 같은 파일을 동시에 수정하면 충돌 사본이 생길 수 있으며, 삭제도 동기화된다.
- 사이드바에서 프로젝트를 전환한다. 각 프로젝트에서 **동기화 시작**을 누르면 여러 프로젝트를 동시에 실행할 수 있다. 화면을 전환해도 이미 시작한 프로젝트는 계속 동기화된다.
- 프로젝트에 충돌 사본이 생기면 사이드바와 프로젝트 화면에 충돌 파일 수가 표시된다. 표시를 누르면 원본과 사본을 열 수 있으며, 텍스트 파일은 각 사본 옆의 **비교**에서 줄 단위 차이를 볼 수 있다. 충돌 사본을 공유 폴더 밖으로 옮기거나 정리하면 표시가 갱신된다.
- 파일 동기화에 TCP 22001–22128, 참여 요청 수신에 TCP 22257–22384 범위의 프로젝트별 포트를 쓴다. 로컬 방화벽이 차단한다면 해당 범위를 LAN에 허용한다. Syncthing 관리 API는 PC 내부에서만 열린다.
- 동기화 전 각 폴더에 기본 `.stignore`가 적용된다. `.git`, Godot 캐시, 환경 설정과 키, BlueBird의 내부 라이선스 에셋은 공유에서 제외된다. 이미 `.stignore`가 있다면 `stignore.template` 내용을 파일 맨 앞에 추가한다.

## 에이전트용 파일 충돌 API

SyncWorking이 실행 중이면 같은 PC의 `http://127.0.0.1:22255/api/v1`에서 JSON API를 사용할 수 있다. 각 요청에 `Authorization: Bearer <token>` 헤더를 보낸다. 토큰은 앱이 설정 폴더에 생성하는 `agent-api-token` 파일에 있다. Windows 설정 폴더는 `%APPDATA%\Syncworking`, macOS는 `~/Library/Application Support/Syncworking`, Linux는 `$XDG_CONFIG_HOME/Syncworking` 또는 `~/.config/Syncworking`이다.

| 요청 | 응답 |
| --- | --- |
| `GET /api/v1/projects` | `projects` 항목은 `id`, `name`, `space_id`를 포함한다. `project_spaces` 항목은 스페이스의 `id`와 `name`을 포함한다. |
| `GET /api/v1/projects/{id}/conflicts` | `project_id`와 `conflicts` 배열. 각 항목은 원본의 로컬 경로 `original`과 사본 경로 배열 `copies`를 포함한다. |
| `POST /api/v1/projects/{id}/conflicts/compare` | 본문으로 `{"original":"…","copy":"…"}`를 보내면 `mode`와 `hunks`를 반환한다. 경로는 충돌 목록에서 그대로 가져온다. |

비교 `mode`는 `diff`, `same`, `binary`, `large` 중 하나다. `diff`의 각 줄에는 `original_line`, `copy_line`, `kind`(`context`, `original`, `copy`), `text`가 있다. 줄 번호는 1부터 시작하며 해당 버전에 없는 줄은 0이다. 비교는 앱의 텍스트 비교와 같은 크기 제한을 사용한다. 토큰이 틀리면 HTTP 401, 프로젝트나 충돌 쌍이 사라졌으면 404를 반환한다. 첫 폴더 검사가 진행 중이면 충돌 목록이나 비교 요청이 503을 반환할 수 있다.

Windows PowerShell에서 프로젝트를 조회한 뒤, 확인할 프로젝트 ID를 지정한다.

```powershell
$base = 'http://127.0.0.1:22255/api/v1'
$token = (Get-Content -Raw (Join-Path $env:APPDATA 'Syncworking\agent-api-token')).Trim()
$headers = @{ Authorization = "Bearer $token" }
(Invoke-RestMethod "$base/projects" -Headers $headers).projects

$projectId = '<프로젝트 ID>'
$conflictUrl = "$base/projects/$projectId/conflicts"
$conflicts = (Invoke-RestMethod $conflictUrl -Headers $headers).conflicts
if ($conflicts.Count) {
    $conflict = $conflicts[0]
    $pair = @{ original = $conflict.original; copy = $conflict.copies[0] } | ConvertTo-Json
    Invoke-RestMethod "$conflictUrl/compare" -Method Post -Headers $headers -ContentType 'application/json; charset=utf-8' -Body $pair
}
```

## 실행과 빌드

Windows x64에서는 릴리스의 `.msi`를 열면 현재 사용자 계정에 Syncworking과 Syncthing 2.x가 함께 설치된다. 관리자 권한 없이 설치할 수 있다. 설치 마법사의 **Launch Syncworking**을 선택하거나 시작 메뉴에서 **Syncworking**을 실행한다. 제거는 Windows **설정 → 앱 → 설치된 앱**에서 할 수 있다. ZIP을 사용하는 경우에는 압축을 풀고 `Syncworking.exe`를 실행한다.

### GitHub에서 Windows 배포

Windows x64에서 **설정 → 일반 → 업데이트 확인**을 누르면 공식 GitHub의 최신 정식 릴리스를 조회한다. 새 버전이 있으면 현재 버전과 새 버전을 확인한 뒤 **다운로드 확인**을 눌러 기본 브라우저에서 MSI를 받는다. 다운로드가 끝나면 트레이 메뉴에서 SyncWorking을 종료하고 MSI를 직접 실행한다. 업데이트 조회는 버튼을 눌렀을 때만 수행한다.

워크플로가 포함된 배포 커밋에 `v1.0.0` 형식의 태그를 붙여 GitHub에 푸시한다. 아래 명령은 GitHub 원격 이름이 `origin`인 경우의 예시다.

```sh
git tag -a v1.0.0 -m "Release v1.0.0"
git push origin v1.0.0
```

GitHub Actions가 Windows x64 빌드를 만들고 Syncthing을 포함한 `Syncworking-v1.0.0-windows-amd64.msi`를 해당 태그의 GitHub 릴리스에 첨부한다. 진행 상황은 **Actions**, 다운로드는 **Releases**에서 볼 수 있다.

### 로컬 Windows 설치 파일 만들기

Windows x64용 앱을 아래 표대로 빌드한다. 빌드 폴더에 `Syncworking.exe`와 이 `README.md`를 두고, `syncthing/`에 Windows x64용 Syncthing의 실행 파일과 `AUTHORS.txt`, `LICENSE.txt`, `README.txt`를 넣는다. `syncthing/SOURCE.txt`에는 사용한 Syncthing 릴리스 주소를 적는다. [WiX Toolset 3.14.1](https://github.com/wixtoolset/wix3/releases/tag/wix3141rtm)의 빌드 도구 폴더를 지정하면 `dist/`에 MSI가 생성된다.

```powershell
.\packaging\windows\Build-Msi.ps1 -Version 1.0.0 -PackageDir .\bin -WixBin "C:\Program Files (x86)\WiX Toolset v3.14\bin"
```

### 로컬 빌드

Go 1.26+와 각 OS의 Wails 빌드 의존성이 필요하다. 프런트엔드는 Go 바이너리에 포함된다. [Wails 설치 문서](https://v3.wails.io/getting-started/installation/)

직접 빌드할 때는 [Syncthing 2.x](https://github.com/syncthing/syncthing/releases/latest)를 앱 옆 `syncthing/` 폴더에 풀거나 PATH에 설치한다. 앱의 **설정 → 동기화**에서도 실행 파일을 선택할 수 있다.

| 플랫폼 | 빌드 |
| --- | --- |
| Windows | `go build -tags production -ldflags="-H windowsgui -X main.releaseVersion=v1.0.0" -o bin/Syncworking.exe .` |
| macOS | `go build -tags production -o bin/Syncworking .` |
| Linux | `go build -tags production -o bin/Syncworking .` |

Linux에서 WebKitGTK 4.1을 사용하는 경우 `-tags production,gtk3`로 빌드한다. macOS 앱 번들에서는 Syncthing을 `Syncworking.app/Contents/Resources/syncthing/`에 넣을 수 있다. Syncthing 통합 테스트는 `SYNCWORKING_TEST_SYNCTHING`에 실행 파일 절대 경로를 지정하고 `go test -v .`로 실행한다.

Windows 설치 파일을 만들 때는 `main.releaseVersion`의 태그를 `Build-Msi.ps1 -Version`에 전달하는 버전과 맞춘다. 예를 들어 `v1.0.0` 빌드에는 `-Version 1.0.0`을 사용한다.

[Syncworking 저장소](https://github.com/dbwodlf3/Syncworking)
