package desktop

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

// nativeLabels holds the text that Windows shows outside the page, such as the
// tray menu, file pickers and consent dialogs.
type nativeLabels struct {
	chooseFolder, chooseBinary, chooseCopy string
	openApp, quit                          string
	startFailed, notResponding             string
	earlierVersion                         string // v1.0.13 calls the entry of its menu just "Quit".
	secret                                 secretLabels
	commands                               commandLabels
}

type secretLabels struct {
	title, send, receive              string
	variable, project, folder, device string
	deviceID, folderID                string
	consent                           string // Contains the time at which the dialog closes.
}

// commandLabels are the parts of the question whether another PC may run
// commands here. What it allows comes first, and what the other PC wrote comes
// last and is quoted.
type commandLabels struct {
	title, ask, effect, advice                        string // advice contains the time at which the window closes.
	device, computer, sharedName, id, project, folder string
	command, more                                     string
}

var nativeTranslations = map[string]nativeLabels{
	"ko": {
		chooseFolder: "프로젝트에 넣을 폴더 선택", chooseBinary: "Syncthing 실행 파일 선택", chooseCopy: "연결 해제한 프로젝트의 폴더 선택",
		openApp: "Syncworking 열기", quit: "종료하고 동기화 중지",
		startFailed:    "Syncworking을 시작할 수 없습니다.",
		notResponding:  "Syncworking이 이미 실행 중이지만 응답하지 않습니다. 작업 관리자에서 Syncworking을 끝낸 뒤 다시 실행하세요.",
		earlierVersion: "이전 버전의 Syncworking이 아직 실행 중입니다. 트레이 아이콘의 메뉴에서 ‘종료’를 선택한 뒤 다시 실행하세요.",
		secret: secretLabels{
			title:    "Syncworking · 비밀값 전송",
			send:     "이 PC의 환경변수 값을 상대 PC에 보낼까요? 상대 사용자가 값을 읽을 수 있습니다.",
			receive:  "받아서 이 Windows 계정으로 암호화해 저장할까요?",
			variable: "변수", project: "프로젝트", folder: "폴더", device: "상대 PC", deviceID: "기기 ID", folderID: "폴더 ID",
			consent: "직접 요청한 전송만 승인하세요. 이 창은 %s에 닫힙니다.",
		},
		commands: commandLabels{
			title: "Syncworking · 명령 실행 허용", ask: "다른 PC가 이 PC에서 명령을 실행하도록 허용할까요?",
			effect: "[확인]을 누르면 허용을 해제할 때까지, 그 PC와 그 PC의 AI 에이전트가 이 프로젝트를 통해 모든 명령을 이 Windows 계정으로 실행할 수 있습니다. 이 PC의 파일을 읽거나 바꿀 수 있고, 프로젝트 멤버가 수정한 파일도 실행할 수 있습니다.",
			advice: "직접 요청한 경우에만 허용하세요. 이 창은 %s에 닫힙니다.",
			device: "상대 PC", computer: "컴퓨터 이름", sharedName: "같은 이름을 쓰는 다른 멤버가 있습니다. 기기 ID를 확인하세요.",
			id: "기기 ID", project: "프로젝트", folder: "폴더", command: "첫 명령", more: "외 %d자",
		},
	},
	"en": {
		chooseFolder: "Choose a project folder", chooseBinary: "Choose the Syncthing executable", chooseCopy: "Choose a disconnected project folder",
		openApp: "Open Syncworking", quit: "Quit and stop sync",
		startFailed:    "Syncworking could not start.",
		notResponding:  "Syncworking is already running but is not responding. End Syncworking in Task Manager, then open it again.",
		earlierVersion: "An earlier version of Syncworking is still running. Select Quit in the menu of its tray icon, then open Syncworking again.",
		secret: secretLabels{
			title:    "Syncworking · Secret transfer",
			send:     "Send this PC’s environment variable value to the other PC? Its user can read the value.",
			receive:  "Receive this value and store it encrypted for this Windows account?",
			variable: "Variable", project: "Project", folder: "Folder", device: "Other PC", deviceID: "Device ID", folderID: "Folder ID",
			consent: "Approve only a transfer that you requested. This window closes at %s.",
		},
		commands: commandLabels{
			title: "Syncworking · Allow commands", ask: "Allow another PC to run commands on this PC?",
			effect: "If you choose OK, that PC and its AI agents can run any command with this Windows account through this project until you withdraw it. They can read and change files on this PC and run files that project members have edited.",
			advice: "Allow this only if you asked for it. This window closes at %s.",
			device: "Other PC", computer: "Computer name", sharedName: "Another member uses the same name. Check the device ID.",
			id: "Device ID", project: "Project", folder: "Folder", command: "First command", more: "%d more characters",
		},
	},
	"ja": {
		chooseFolder: "プロジェクトフォルダーを選択", chooseBinary: "Syncthing の実行ファイルを選択", chooseCopy: "接続を解除したプロジェクトフォルダーを選択",
		openApp: "Syncworking を開く", quit: "終了して同期を停止",
		startFailed:    "Syncworking を起動できませんでした。",
		notResponding:  "Syncworking はすでに起動していますが、応答がありません。タスク マネージャーで Syncworking を終了してから、もう一度起動してください。",
		earlierVersion: "以前のバージョンの Syncworking がまだ起動しています。トレイアイコンのメニューで「終了」を選択してから、もう一度起動してください。",
		secret: secretLabels{
			title:    "Syncworking · シークレットの転送",
			send:     "この PC の環境変数の値を相手の PC に送りますか？ 相手のユーザーは値を読み取れます。",
			receive:  "値を受け取り、この Windows アカウント用に暗号化して保存しますか？",
			variable: "変数", project: "プロジェクト", folder: "フォルダー", device: "相手の PC", deviceID: "デバイス ID", folderID: "フォルダー ID",
			consent: "自分で依頼した転送だけを承認してください。このウィンドウは %s に閉じます。",
		},
		commands: commandLabels{
			title: "Syncworking · コマンド実行の許可", ask: "他の PC がこの PC でコマンドを実行することを許可しますか？",
			effect: "[OK] を選ぶと、許可を取り消すまで、その PC とその PC の AI エージェントが、このプロジェクトを通じてこの Windows アカウントですべてのコマンドを実行できます。この PC のファイルの読み取りや変更、プロジェクトのメンバーが編集したファイルの実行もできます。",
			advice: "自分で依頼した場合にだけ許可してください。このウィンドウは %s に閉じます。",
			device: "相手の PC", computer: "コンピューター名", sharedName: "同じ名前のメンバーがほかにもいます。デバイス ID を確認してください。",
			id: "デバイス ID", project: "プロジェクト", folder: "フォルダー", command: "最初のコマンド", more: "ほか %d 文字",
		},
	},
	"zh-Hans": {
		chooseFolder: "选择项目文件夹", chooseBinary: "选择 Syncthing 可执行文件", chooseCopy: "选择已断开连接的项目文件夹",
		openApp: "打开 Syncworking", quit: "退出并停止同步",
		startFailed:    "无法启动 Syncworking。",
		notResponding:  "Syncworking 已在运行，但没有响应。请在任务管理器中结束 Syncworking，然后重新打开。",
		earlierVersion: "旧版本的 Syncworking 仍在运行。请在托盘图标的菜单中选择“退出”，然后重新打开。",
		secret: secretLabels{
			title:    "Syncworking · 传输密钥值",
			send:     "要将本机的环境变量值发送到对方电脑吗？对方用户可以读取该值。",
			receive:  "要接收该值并以此 Windows 账户加密保存吗？",
			variable: "变量", project: "项目", folder: "文件夹", device: "对方电脑", deviceID: "设备 ID", folderID: "文件夹 ID",
			consent: "请仅批准你本人请求的传输。此窗口将于 %s 关闭。",
		},
		commands: commandLabels{
			title: "Syncworking · 允许运行命令", ask: "允许其他电脑在本机上运行命令吗？",
			effect: "选择“确定”后，在你撤销之前，那台电脑及其 AI 智能体可以通过此项目，用这个 Windows 账户运行任何命令。它们可以读取和更改本机上的文件，也可以运行项目成员修改过的文件。",
			advice: "仅在你本人提出请求时才允许。此窗口将于 %s 关闭。",
			device: "对方电脑", computer: "计算机名", sharedName: "还有其他成员使用相同的名称，请核对设备 ID。",
			id: "设备 ID", project: "项目", folder: "文件夹", command: "第一条命令", more: "另有 %d 个字符",
		},
	},
}

func labelsForLanguage(language string) nativeLabels {
	if labels, ok := nativeTranslations[language]; ok {
		return labels
	}
	return nativeTranslations[matchLanguage(systemLanguages())]
}

func languageFile(root string) string { return filepath.Join(root, "language.json") }

// storedLanguage is the choice that the page made in an earlier run. Without
// one, native text follows the operating system.
func storedLanguage(root string) (language string) {
	if data, err := os.ReadFile(languageFile(root)); err == nil {
		_ = json.Unmarshal(data, &language)
	}
	return language
}

func (d *Desktop) labels() nativeLabels {
	d.mu.Lock()
	defer d.mu.Unlock()
	return labelsForLanguage(d.language)
}

// setLanguage follows the page and keeps its choice for the tray menu and
// messages that appear before the page loads.
func (d *Desktop) setLanguage(language string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.language == language {
		return
	}
	d.language = language
	if d.languagePath != "" {
		if err := atomicfile.WriteJSON(d.languagePath, language); err != nil {
			log.Printf("storing the language: %v", err)
		}
	}
}

// matchLanguage picks the first OS language that the app supports, or English.
func matchLanguage(tags []string) string {
	supported := map[string]string{"ko": "ko", "en": "en", "ja": "ja", "zh": "zh-Hans"}
	for _, tag := range tags {
		language, _, _ := strings.Cut(strings.ReplaceAll(strings.ToLower(tag), "_", "-"), "-")
		if code, ok := supported[language]; ok {
			return code
		}
	}
	return "en"
}
