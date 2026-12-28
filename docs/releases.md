# Releases

Use PowerShell 7 on Windows x64 with Go 1.25+, Node.js 22.18+, Git, GitHub CLI and web-ext 10. Run `gh auth login` with write access to misapprehending/Draft. Configure Mozilla signing with `WEB_EXT_API_KEY` and `WEB_EXT_API_SECRET`, or create an ignored `.env.firefox.local` at the repository root with `API_KEY=...` and `API_SECRET=...` on separate lines. Use credentials for the owner of `draft@local.dev`.

Start on a clean main branch. Choose one command.

```powershell
.\build.ps1                       # Local build at current version
.\build.ps1 -Version 1.3.0        # Set both manifests and build locally
.\build.ps1 -Publish              # Increment patch, build, sign and publish
.\build.ps1 -Publish -Version 1.3.0 # Publish a specific higher version
```

Publishing runs tests, builds the Windows service and native messaging shim, packages the browser extensions, lints Firefox, commits the manifest versions, requests unlisted Mozilla signing, pushes main and creates a GitHub release tagged vX.Y.Z. The store ZIP and unsigned Firefox ZIP stay local. The website and bootstrap require a public repository.

If a build fails before the version commit, review the manifest edits and either revert those two edits to retry or commit the version and resume. After a version commit, use `.\build.ps1 -Publish -Resume` on the same clean revision. It reuses the versioned XPI if present. If signing timed out, check Mozilla first and save the approved file as `dist\Draft-Firefox-X.Y.Z.xpi` before resuming. For an existing GitHub draft or tag, inspect it and finish uploading the three matching assets manually before publishing. Never reuse an XPI after changing extension source.

## Website

Connect this repository to Cloudflare Pages using branch `main`, root directory `site`, no framework, build command `exit 0` and output directory `public`. Add `draft.apprehend.dev` under Custom domains. Use Git integration so Pages deploys the sibling `functions` directory too. Preview locally from `site` with `npx wrangler pages dev public`.

Publish a public GitHub release marked latest with a version tag and matching assets.

- `Draft-Chrome.zip` from `dist` after running `build.ps1`. Keep the store ZIP separate.
- One signed Firefox `.xpi`.
- `Draft-Windows-x64.zip` with the service binaries and installer.

The Pages Function at `/release` caches public GitHub metadata for five minutes. Visible tabs poll every five minutes. Missing files link to GitHub releases. No token or website rebuild is needed for new releases.

Chrome, Firefox Browser, Windows and GitHub icons are from Font Awesome Free by Fonticons, Inc., recolored under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). See [license](../site/public/fontawesome-license.txt).
