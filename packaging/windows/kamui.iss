#define MyAppName "Kamui"
#ifndef KamuiVersion
  #define KamuiVersion "0.4.0"
#endif
#define MyAppPublisher "Saksham Gupta"
#define MyAppURL "https://github.com/Sakshamcozykun/Kamui"

[Setup]
AppId={{B27B53C4-7F05-4C5A-9D1A-8A7D1F6E4A21}
AppName={#MyAppName}
AppVersion={#KamuiVersion}
AppVerName={#MyAppName} {#KamuiVersion}
AppPublisher={#MyAppPublisher}
AppPublisherURL={#MyAppURL}
AppSupportURL={#MyAppURL}/issues
AppUpdatesURL={#MyAppURL}/releases
DefaultDirName={localappdata}\Programs\Kamui
DefaultGroupName=Kamui
DisableProgramGroupPage=yes
AllowNoIcons=yes
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\..\dist
OutputBaseFilename=kamui-windows-amd64-setup
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
ChangesEnvironment=yes
UninstallDisplayName={#MyAppName}
UninstallDisplayIcon={app}\kamui.exe

[Files]
Source: "..\..\dist\kamui-windows-amd64.exe"; DestDir: "{app}"; DestName: "kamui.exe"; Flags: ignoreversion

[Icons]
Name: "{group}\Kamui"; Filename: "{%COMSPEC}"; Parameters: "/k ""{app}\kamui.exe"""; WorkingDir: "{%USERPROFILE}"; Comment: "Open Kamui in a terminal"
Name: "{group}\Uninstall Kamui"; Filename: "{uninstallexe}"

[Run]
Filename: "{%COMSPEC}"; Parameters: "/k ""{app}\kamui.exe"""; WorkingDir: "{%USERPROFILE}"; Description: "Open Kamui now"; Flags: nowait postinstall skipifsilent

[Registry]
Root: HKCU; Subkey: "Environment"; ValueType: expandsz; ValueName: "Path"; ValueData: "{olddata};{app}"; Check: NeedsAddPath('{app}')

[Code]
function NeedsAddPath(Param: string): Boolean;
var
  OrigPath: string;
begin
  if not RegQueryStringValue(HKCU, 'Environment', 'Path', OrigPath) then
  begin
    Result := True;
    exit;
  end;
  Result := Pos(';' + Uppercase(Param) + ';', ';' + Uppercase(OrigPath) + ';') = 0;
end;

procedure RemoveFromPath(Param: string);
var
  OrigPath: string;
  NewPath: string;
begin
  if RegQueryStringValue(HKCU, 'Environment', 'Path', OrigPath) then
  begin
    NewPath := OrigPath;
    StringChangeEx(NewPath, ';' + Param, '', True);
    if Pos(Param + ';', NewPath) = 1 then
      Delete(NewPath, 1, Length(Param) + 1);
    if CompareText(NewPath, Param) = 0 then
      NewPath := '';
    RegWriteExpandStringValue(HKCU, 'Environment', 'Path', NewPath);
  end;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usPostUninstall then
    RemoveFromPath(ExpandConstant('{app}'));
end;
