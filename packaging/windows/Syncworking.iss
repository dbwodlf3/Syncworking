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
