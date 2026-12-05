# Syncworking 라이선스 안내

| 적용 대상 | 라이선스 | 사용과 배포 |
| --- | --- | --- |
| **Syncworking 자체 코드와 문서** | [MIT](LICENSE) | 누구나 수정하고, 수정한 소스를 비공개로 유지한 채 제품을 판매할 수 있습니다. 원본의 전부나 상당 부분이 들어간 사본에는 기존 저작권 표시와 MIT 라이선스 문구를 함께 넣어야 합니다. |
| **Syncthing** (파일 동기화에 사용하는 별도 실행 파일) | [Mozilla Public License 2.0 (MPL-2.0)](https://github.com/syncthing/syncthing/blob/main/LICENSE) | 공식 실행 파일을 상용 제품에 포함할 수 있습니다. 원래 고지를 유지하고, 받는 사람이 해당 버전의 MPL 적용 소스를 구할 수 있도록 안내해야 합니다. Syncthing을 수정해 외부에 배포하면 제공하는 소스에도 그 수정 사항을 포함해야 합니다. |

Windows 설치 폴더에서 `syncthing/LICENSE.txt`를 열면 Syncthing의 라이선스 원문을, `syncthing/AUTHORS.txt`를 열면 저자 목록을 볼 수 있습니다. `syncthing/SOURCE.txt`에는 함께 배포한 버전의 소스 다운로드 주소가 있습니다.

## 그 밖의 구성 요소

| 라이선스 | 구성 요소 |
| --- | --- |
| MIT | Wails v3, Wails의 Go Common File Dialog, `adrg/xdg`, `go-ole/go-ole`, `mattn/go-colorable`, `mattn/go-isatty` |
| BSD-3-Clause | Go 런타임과 표준 라이브러리, `golang.org/x/sys`, `pmezard/go-difflib` |
| BSD-2-Clause | `godbus/dbus/v5` |
| ISC | `coder/websocket`, Wails의 WebView2 로더 |

각 구성 요소의 저작권 표시와 라이선스 원문, Go의 추가 특허 조항은 [제3자 고지](THIRD_PARTY_NOTICES.txt)에서 확인할 수 있습니다.
