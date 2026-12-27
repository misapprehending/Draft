# Draft

Draft moves large Firefox downloads to a Windows 11 service. Independent connections give an Omada ER605 several flows to distribute. The router chooses the WAN for each flow. Combined throughput is not guaranteed.

## Build and test

Use 64-bit Windows, PowerShell and Go 1.25+ for the pinned x/sys dependency. The only other Go module is go-winio. From the repo root run

```powershell
.\build.ps1
go vet ./...
# Optional with Node 22+ and Python 3.10+. Stop DraftService before the smoke tests.
node --test installer/handoff.test.cjs
python installer/smoke.py
python installer/smoke.py --cross
```

The build runs `go test ./...` and produces `dist\daemon.exe` and `dist\shim.exe`. The smoke test passes real native frames through the shim and console daemon and compares the published bytes to a local HTTP fixture. The cross test puts output on the repository drive. Use a different NTFS volume from TEMP. The optional `go test -race ./...` needs a working MinGW-w64 compiler.

## Install

Use **64-bit elevated PowerShell under the same Windows account that runs Firefox**. The installer records that account's SID and registers HKCU. Build from trusted source first. Downloads must exist. Use fixed local NTFS directories without junctions or mapped drives. Run one of these commands.

```powershell
.\installer\install.ps1
# Alternative for a suitable second fixed NTFS drive and explicit Downloads path
.\installer\install.ps1 -StagingDir 'D:\Draft\staging' -DownloadsDir 'C:\Users\Example\Downloads'
```

The installer copies the binaries into Program Files, creates the automatic LocalSystem service DraftService, and registers the absolute native manifest path as the default value of `HKCU\Software\Mozilla\NativeMessagingHosts\draft_host`. Only `draft@local.dev` is listed in the manifest. The .reg template is illustrative. The script creates the key itself. It refuses existing directories or registrations.

Check `Get-Service DraftService`, `sc.exe qc DraftService` and `(Get-Item HKCU:\Software\Mozilla\NativeMessagingHosts\draft_host).GetValue('')`.

### Firefox

Visit `about:debugging#/runtime/this-firefox`, choose **Load Temporary Add-on**, and select `extension\manifest.json`. Pin Draft. Grant private-window access in about:addons if desired. Only grant access if you trust this build. It reads sensitive request headers and cookies.

A [temporary installation](https://extensionworkshop.com/documentation/develop/temporary-installation-in-firefox/) lasts until removal or Firefox restart. For persistent installation in standard Firefox use a Mozilla-signed package. Check [Mozilla's signing guidance](https://support.mozilla.org/en-US/kb/add-on-signing-in-firefox) and applicable policies before using Developer Edition or an eligible ESR build. A deployment policy alone may not allow unsigned extensions.

Use the popup for quick controls and **Open dashboard** for the minimal view. **Advanced view** adds a rolling speed plot, per-chunk bars, queue controls, retries, the last 100 regular completions and transfer settings. The dashboard samples while visible. Private windows show private jobs only. No local HTTP server is installed.

| Setting | Default | Range |
|---|---:|---:|
| Workers per file | 6 | 4–8 |
| Stagger in ms | 200 | 0–5000 |
| Intercept above MiB | 10 | 0–1048576 |
| Concurrent jobs | 2 | 1–8 |
| KiB/s per job | 0 (off) | 0–10000000 |

Worker, delay and rate changes apply on next start. Lowering concurrency lets active jobs finish. Settings apply across windows.

## Configuration and permissions

The service reads `C:\ProgramData\Draft\config.json` at startup. The installer fills in the real SID and paths. Example only

```json
{
  "owner_sid": "S-1-5-21-111111111-222222222-333333333-1001",
  "downloads_dir": "C:\\Users\\Example\\Downloads",
  "staging_dir": "C:\\ProgramData\\Draft\\staging"
}
```

Downloads never comes from LocalSystem's profile. Prefer `D:\Draft\staging` when D is a suitable second fixed NTFS disk. Cross-drive copies need free space on both drives. The installer restricts the dedicated data directories to SYSTEM and administrators. For custom paths stop the service, prepare equally protected staging, edit the JSON as administrator and restart. Keep binaries, configuration and staging outside user-writable locations. Keep Downloads separate and writable by the owner. Inspect permissions with `icacls C:\ProgramData\Draft` and `icacls "C:\Program Files\Draft"`.

The pipe `\\.\pipe\draft` grants SY and BA full access and IU limited read/write rights without creating server instances. The service checks the caller's SID and process token, then impersonates the user for publication. The shim verifies the service PID with SCM before sending credentials. Other programs running under the same account can issue pipe commands.

For console debugging stop the service first. Make a disposable config with your SID from `whoami /user` and two existing directories you own. Run `.\dist\daemon.exe -config C:\path\to\config.json`. Ctrl+C stops it. Only the explicit `shim.exe -console` test mode accepts a same-user console server. The registered Firefox host expects SCM.

## Handoff, storage and recovery

- Draft matches HTTP(S) GETs by exact URL, cookie store and private status. It keeps recent Cookie, Authorization, Referer and User-Agent headers in memory for about 30 seconds. Cookie lookup uses the same origin and store. Ambiguous requests, POSTs, blobs and missing context stay in Firefox.
- Firefox can turn an early pause into an unrecoverable interruption. Draft keeps the browser stream alive during probing, rechecks its state and only pauses if Firefox reports it can resume. It commits using a job ID and cancels and erases Firefox's entry after acceptance. A rejected probe leaves Firefox in control. Pending reservations expire after one minute. Single-use links may reject additional requests.
- HEAD checks size and range support. If needed a one-byte GET reads the total from Content-Range. Unknown or under-threshold files stay in Firefox. Eligible downloads use sequential GET if ranges are ignored, return 416 or 501 or omit length. Draft checks offsets, response lengths, known strong ETags and total coverage. Verify trusted publisher checksums separately.
- Draft uses direct HTTP(S) connections. Avoid it where a browser-only VPN or proxy is required. It rejects HTTPS downgrades and drops credentials across origins. Raw URLs, cookies and authorization headers stay out of journals and logs.
- Regular jobs use data.part and progress.json in separate job folders. Checkpoints flush file data first. Transfer responses 401, 403 and 410 trigger needs_reauth. Sign in and start the download again in the same profile and container. A fresh handoff can reuse validated chunks after a restart if resource identity, scope, length and strong ETag match. Common changing signature fields are excluded from identity. Sequential jobs and files without strong validators can restart from zero. The service does not replay authenticated requests on startup.
- Private progress stays in memory. File bytes still touch disk. Abandoned private staging is removed on cancellation, failure and shutdown, with a startup sweep for crash leftovers. Closing a private window does not stop an accepted service job. Completed files remain in Downloads. This is not secure erasure.
- Windows MoveFileEx without replacement retries conflicts as name (1).ext. On ERROR_NOT_SAME_DEVICE the service copies to a unique .part in Downloads, checks byte count, flushes, closes and renames there before removing staging. A power failure during copying can leave an orphan .draft-*.part in Downloads.
- Files get an Internet Zone 3 marker. Defender and Controlled Folder Access may scan, delay or block unsigned binaries or completed files. Check Windows Security protection history and folder permissions. Keep protection enabled and avoid broad exclusions.

## Acceptance checks and ER605

1. With the service stopped confirm Firefox keeps a download. Start DraftService. Try a small file, a large static file, an unknown-length stream and an authenticated container download. Verify private jobs never appear in regular history.
2. Test pause, resume, cancel and retry. Download twice under the same name and compare both with a trusted checksum using `Get-FileHash`. Repeat across volumes. Restart mid-transfer and reselect the same validated file in Firefox.
3. Confirm both WANs are online and load balancing is enabled. Check Omada routing policies, weights and session affinity. Record each WAN's idle traffic.
4. Compare an ordinary Firefox transfer with the same large range-capable file in Draft. Watch both WAN byte counters over the same interval and compare four versus eight workers. Keep other network traffic quiet. Only router counters establish WAN distribution.
5. If only one WAN moves, check session affinity, CDN limits and range support. Servers that bind a session to one public IP can reject mixed paths. Stop DraftService to keep those transfers in Firefox or use a suitable routing policy.

## Remove

Disable the extension first. In the same elevated account run `.\installer\uninstall.ps1`. It deregisters the host, stops and deletes DraftService, and removes the installed executables. It retains configuration, history, staging and Downloads. Review retained Draft directories and move them aside before reinstalling. Remove the add-on separately in Firefox.
