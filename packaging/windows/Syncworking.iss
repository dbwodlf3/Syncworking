[Setup]
AppId=Syncworking
AppName=Syncworking
AppVersion={#AppVersion}
DefaultDirName={localappdata}\Programs\Syncworking
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
DisableProgramGroupPage=yes
UninstallDisplayIcon={app}\Syncworking.exe
OutputBaseFilename={#PackageName}-setup
WizardStyle=modern

[Files]
Source: "{#PackageDir}\Syncworking.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PackageDir}\README.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PackageDir}\INSTALL.README.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PackageDir}\LICENSE"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PackageDir}\LICENSES.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PackageDir}\THIRD_PARTY_NOTICES.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PackageDir}\syncthing\*"; DestDir: "{app}\syncthing"; Flags: ignoreversion recursesubdirs

[Icons]
Name: "{autoprograms}\Syncworking"; Filename: "{app}\Syncworking.exe"; WorkingDir: "{app}"

[Tasks]
Name: "moonlight"; Description: "View other PCs' screens (install Moonlight)"; GroupDescription: "Optional remote access tools for this PC:"; Flags: unchecked
Name: "sunshine"; Description: "Share this PC's screen (set up Sunshine)"; GroupDescription: "Optional remote access tools for this PC:"; Flags: unchecked
Name: "sshserver"; Description: "Allow SSH sign-in to this PC (set up Windows OpenSSH Server)"; GroupDescription: "Optional remote access tools for this PC:"; Flags: unchecked

[Run]
Filename: "{app}\Syncworking.exe"; Parameters: "{code:RemoteSetupArgs}"; WorkingDir: "{app}"; Check: RemoteToolsSelected; Flags: nowait skipifsilent

[Code]
function RemoteToolsSelected: Boolean;
begin
  Result := WizardIsTaskSelected('moonlight') or WizardIsTaskSelected('sunshine') or WizardIsTaskSelected('sshserver');
end;

function RemoteSetupArgs(Param: String): String;
begin
  Result := '';
  if WizardIsTaskSelected('moonlight') then Result := '--install-Moonlight=1';
  if WizardIsTaskSelected('sunshine') then Result := Trim(Result + ' --install-Sunshine=1');
  if WizardIsTaskSelected('sshserver') then Result := Trim(Result + ' --setup-ssh-server=1');
end;
