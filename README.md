# Draft

Draft moves large Chrome and Firefox downloads to a Windows 11 service. Independent connections give an Omada ER605 several flows to distribute. The router chooses the WAN for each flow. Combined throughput is not guaranteed.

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

Use **64-bit elevated PowerShell under the same Windows account that runs Chrome or Firefox**. The installer records that account's SID and registers HKCU. Build from trusted source first. Downloads must exist. Use fixed local NTFS directories without junctions or mapped drives. Run one of these commands.

```powershell
.\installer\install.ps1
# Alternative for a suitable second fixed NTFS drive and explicit Downloads path
.\installer\install.ps1 -StagingDir 'D:\Draft\staging' -DownloadsDir 'C:\Users\Example\Downloads'
```

The installer copies the binaries into Program Files, creates the automatic LocalSystem service DraftService, and registers the absolute native manifest path as the default value of `HKCU\Software\Mozilla\NativeMessagingHosts\draft_host`. The Firefox manifest allows only `draft@local.dev`. Chrome uses a separate manifest at `chrome_host.json` and a separate HKCU registration under Google\Chrome\NativeMessagingHosts\draft_host. The .reg template is illustrative. The script creates the key itself. It refuses existing directories or registrations.

Check `Get-Service DraftService`, `sc.exe qc DraftService` and `(Get-Item HKCU:\Software\Mozilla\NativeMessagingHosts\draft_host).GetValue('')`.

### Google Chrome

1. Run `build.ps1` and install the matching Windows service. If upgrading, finish active jobs first and follow the removal instructions below. Keep the retained data backed up. Update Firefox too, since older extensions cannot control scoped private jobs.
2. Open `chrome://extensions`, enable **Developer mode**, choose **Load unpacked** and select `dist\chrome`. Keep the folder in place. After rebuilding, click **Reload** on the extension card.
3. Verify the local ID is `fmpjgcbhlkpcfgdfmjhmnllhppjnhikn`. Pin Draft and open the popup. A connection failure leaves downloads in Chrome. To use Incognito, enable **Allow in Incognito** under **Details**.
4. Leave site access enabled for the downloads you want Draft to handle. Only install a trusted build. Draft observes outgoing requests, including cookies and authorization headers, and sends eligible download details to the local Windows service. It keeps the recent request cache in memory only.

**Store distribution.** Upload `dist\draft-chrome-store.zip` through the Chrome Web Store developer dashboard. The archive omits the public key used for the unpacked build. Once the dashboard assigns the extension ID, pass `-ChromeStoreId <id>` to the installer or run `.\installer\chrome-host.ps1 -ChromeStoreId <id>` as the installing administrator on a matching installation. Use only the ID of your verified listing. This registers both exact origins. Use one build per profile to avoid competing handoffs. The ZIP does not include the Windows service. Publishing requires a separate listing, privacy disclosures and review.

### Firefox

Visit `about:debugging#/runtime/this-firefox`, choose **Load Temporary Add-on**, and select `extension\manifest.json`. Pin Draft. Grant private-window access in about:addons if desired. Only grant access if you trust this build. It reads sensitive request headers and cookies.

A [temporary installation](https://extensionworkshop.com/documentation/develop/temporary-installation-in-firefox/) lasts until removal or Firefox restart. For persistent installation in standard Firefox use a Mozilla-signed package. Check [Mozilla's signing guidance](https://support.mozilla.org/en-US/kb/add-on-signing-in-firefox) and applicable policies before using Developer Edition or an eligible ESR build. A deployment policy alone may not allow unsigned extensions.

### Controls and privacy

Regular windows share the Windows account's queue and history across browsers. Private windows can only list and control private jobs for the same browser and extension profile. The service checks the profile even for recent completion replies. A private job keeps running after its last window closes. Reopen a private window in the same profile to manage it. Clearing extension storage or switching builds can reset the profile identity. This separation applies to Draft controls, not access to files on disk or other software running as the same Windows user.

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

- Chrome uses split Incognito workers. Each worker matches the original HTTP(S) GET by URL within its own context and uses observed headers only. Missing request records, conflicting headers, unsafe downloads, inaccessible private profiles and failed probes stay in Chrome. A worker restart can discard the request record. Chrome may hide some credentials. Draft waits for the filename, probes before pausing, checks that Chrome can resume and confirms acceptance before canceling the browser copy.
- Firefox matches HTTP(S) GETs by exact URL, cookie store and private status. It keeps recent Cookie, Authorization, Referer and User-Agent headers in memory for about 30 seconds, with the active attachment exception described below. Cookie lookup uses the same origin and store. Ambiguous requests, POSTs, blobs and missing context stay in Firefox.
- Firefox can turn an early pause into an unrecoverable interruption. Draft keeps the browser stream alive during probing, rechecks its state and only pauses if Firefox reports it can resume. It commits using a job ID and cancels and erases Firefox's entry after acceptance. A rejected probe leaves Firefox in control. Pending reservations expire after one minute. Single-use links may reject additional requests.
- HEAD checks size and range support. If needed a one-byte GET reads the total from Content-Range. Unknown or under-threshold files stay in Firefox. Eligible downloads use sequential GET if ranges are ignored, return 416 or 501 or omit length. Draft checks offsets, response lengths, known strong ETags and total coverage. Verify trusted publisher checksums separately.
- Draft uses direct HTTP(S) connections. Avoid it where a browser-only VPN or proxy is required. It rejects HTTPS downgrades and drops credentials across origins. Raw URLs, cookies and authorization headers stay out of journals and logs.
- Regular jobs use data.part and progress.json in separate job folders. Checkpoints flush file data first. Transfer responses 401, 403 and 410 trigger needs_reauth. Sign in and start the download again in the same profile and container. A fresh handoff can reuse validated chunks after a restart if resource identity, scope, length and strong ETag match. Common changing signature fields are excluded from identity. Sequential jobs and files without strong validators can restart from zero. The service does not replay authenticated requests on startup.
- Private progress stays in memory. File bytes still touch disk. Abandoned private staging is removed on cancellation, failure and shutdown, with a startup sweep for crash leftovers. Closing a private window does not stop an accepted service job. Completed files remain in Downloads. This is not secure erasure.
- Windows MoveFileEx without replacement retries conflicts as name (1).ext. On ERROR_NOT_SAME_DEVICE the service copies to a unique .part in Downloads, checks byte count, flushes, closes and renames there before removing staging. A power failure during copying can leave an orphan .draft-*.part in Downloads.
- Files get an Internet Zone 3 marker. Defender and Controlled Folder Access may scan, delay or block unsigned binaries or completed files. Check Windows Security protection history and folder permissions. Keep protection enabled and avoid broad exclusions.

## Diagnose a missed or failed download

Install the updated service and extension. Open **Draft → Open dashboard → Advanced view → Download diagnostics**.
Click **Refresh log** after reproducing the problem. Search by the eight-character job code,
browser download number, stage or reason. Times display in local time. The browser log
works even if the service is offline. Older service builds cannot return service diagnostics.

- The extension keeps the last 500 events in profile-local storage under `diagnostics`.
  The service keeps its last 500 in `diagnostics.json` under the configured staging directory.
  These logs include timestamps, IDs, sizes, stages and sanitized outcomes. They exclude
  private downloads, addresses, filenames, credentials and raw exceptions.
- An observed download followed by a skip stayed with the browser. Check the reason,
  including the request method, cookie context, size threshold or probe result.
  If there is no observation, check extension access and whether the browser emitted
  a download event. Clearing extension data or reaching the retention limit removes old evidence.
- For an accepted download, follow the same code through preparation, range workers,
  any single-stream fallback and publication. A worker HTTP status identifies the
  response from the server. A connection closing early does not establish why it closed.
- Both browsers retain up to 32 unambiguous active GET attachment records in memory for
  up to two minutes from request start, even if the normal 30-second or 512-request cache
  rolls over. Completion, error, a newer matching request or a background restart removes
  the extended record. A delayed filename gets up to two seconds to appear.
  A blob URL points to browser-managed data. Draft cannot reconstruct a replayable GET
  from it or from the completed file's Windows zone marker. Use a direct HTTP(S) download
  link if the site offers one. Draft never guesses a source from unrelated network activity.

For live debugging, inspect Draft in Firefox at `about:debugging#/runtime/this-firefox`
or click its service worker in Chrome at `chrome://extensions`. Filter the console
for `Draft handoff`. Run `node --test tests/background.test.js` for simulated browser checks.

## Acceptance checks and ER605

1. In Chrome and Firefox, check that regular windows share jobs. Start a long Incognito download and check that another Chrome profile and Firefox private windows cannot see it. Close and reopen Incognito in the original profile and check that the job remains controllable.
2. With the service stopped confirm each browser keeps a download. Start DraftService. Try a small file, a large static file, an unknown-length stream and an authenticated container download. Verify private jobs never appear in regular history.
3. Test pause, resume, cancel and retry. Download twice under the same name and compare both with a trusted checksum using `Get-FileHash`. Repeat across volumes. Restart mid-transfer and reselect the same validated file in Firefox.
4. Confirm both WANs are online and load balancing is enabled. Check Omada routing policies, weights and session affinity. Record each WAN's idle traffic.
5. Compare an ordinary Firefox transfer with the same large range-capable file in Draft. Watch both WAN byte counters over the same interval and compare four versus eight workers. Keep other network traffic quiet. Only router counters establish WAN distribution.
6. If only one WAN moves, check session affinity, CDN limits and range support. Servers that bind a session to one public IP can reject mixed paths. Stop DraftService to keep those transfers in Firefox or use a suitable routing policy.

## Remove

Disable both extensions first. In the same elevated account run `.\installer\uninstall.ps1`. It deregisters the host, stops and deletes DraftService, and removes the installed executables. It retains configuration, history, staging and Downloads. Review retained Draft directories and move them aside before reinstalling. Remove the extensions separately in Firefox and Chrome.
