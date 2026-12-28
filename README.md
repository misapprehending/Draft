# Draft

Draft is a download manager for Windows 11 x64, Chrome and Firefox. The browser extension hands large downloads to a Windows service, which can fetch file ranges over several connections. A multi-WAN router can distribute those connections across links. Actual throughput depends on the server and router.

[Website](https://draft.apprehend.dev) · [Latest release](https://github.com/misapprehending/Draft/releases/latest) · [Developer guide](docs/development.md)

## Install

1. Download the extension from the [latest release](https://github.com/misapprehending/Draft/releases/latest).
   - **Chrome** — Extract `Draft-Chrome.zip` to a permanent folder. Enable Developer mode at `chrome://extensions`, choose **Load unpacked** and select that folder.
   - **Firefox** — Open the signed `.xpi` in Firefox and approve installation.
2. Make sure your Downloads folder exists. Open 64-bit PowerShell as administrator under the same Windows account as your browser. Review the [installer](site/public/install.ps1) before running this command.

   ```powershell
   irm https://draft.apprehend.dev/install.ps1 | iex
   ```

3. Pin Draft and open the popup to confirm the service is connected.

To upgrade, finish outstanding jobs (including private downloads), close the browser and rerun the same command. It preserves settings and history and saves previous files under `%ProgramFiles%\Draft-backup-<id>`. Update the browser extension separately. The manual ZIP installer is for fresh installs only.

For manual installation, extract `Draft-Windows-x64.zip` and run `.\installer\install.ps1` from the extracted folder in elevated PowerShell. To remove the service, finish active jobs, disable the extensions and run `.\installer\uninstall.ps1` from the same package. [Review retained files before reinstalling](docs/development.md#remove).

## Privacy and permissions

Draft can read request headers including cookies and authorization tokens to resume authenticated downloads. It sends eligible download details to the local service, which runs as LocalSystem. Regular browser windows share a queue. Private jobs are scoped to their browser profile. [Read about permissions and storage](docs/development.md#controls-and-privacy).

## Development

Build on Windows with 64-bit PowerShell and Go 1.25 or newer. Install Node.js 22.18+ for browser and website tests.

```powershell
.\build.ps1
```

Outputs go to `dist\`. See the [developer guide](docs/development.md) for local installation, configuration and troubleshooting, and the [release guide](docs/releases.md) for signing and publishing.

[Third-party notices](THIRD-PARTY-NOTICES.txt)
