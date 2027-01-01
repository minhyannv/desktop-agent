# Building, Distribution & Signing

> [简体中文](../releasing.md) | **English** · Back to [README](../../README.en.md) · See also: [Contributing](../../CONTRIBUTING.en.md)

The project is compiled and packaged through the MyGo CLI; app metadata comes from `mygo.json` in the repository root:

```json
{
  "name": "desktop-agent",
  "identifier": "io.github.minhyannv.desktop-agent",
  "version": "0.2.1",
  "out": "build",
  "updates": {
    "publicKey": "<contents of mygo-update.pub>",
    "github": "minhyannv/desktop-agent"
  }
}
```

`identifier` is a globally unique reverse-domain name; the OS uses it to store preferences, keychain entries, single-instance locks and install/uninstall records. Development mode automatically uses `<identifier>.dev`. Changing it is equivalent to shipping a new app — existing user data is not migrated automatically.

## Production build

```sh
mygo build
```

Outputs go to `build/<os>-<arch>/` per platform (the `out` directory in `mygo.json`):

| Platform | Outputs |
|----------|---------|
| Windows | `desktop-agent.exe`, resources such as `icon.png` in the same directory, and the installer `desktop-agent-setup-0.1.0-amd64.exe` (built by NSIS, downloaded automatically if missing; `-skip-installer` skips it) |
| macOS | `desktop-agent.app` and disk image `desktop-agent-0.1.0-arm64.dmg` (`desktop-agent-0.1.0.dmg` for `darwin/universal`); ad hoc signed by default for local use only — official distribution needs Developer ID signing and notarization per [Signing and notarization](#signing-and-notarization); DMG creation, signing and notarization only happen on macOS and are skipped automatically elsewhere |
| Linux | Executable `desktop-agent`, `.desktop` launcher, icons and MIME definitions, `desktop-agent-0.1.0-linux-amd64.tar.gz` (with `install.sh`), plus `.deb`, `.rpm` and an Arch `PKGBUILD` |

MyGo disables cgo by default (`CGO_ENABLED=0`) and the project itself has no cgo dependencies, so all targets can be cross-compiled from any platform:

```sh
# Build multiple platforms at once (darwin/universal merges arm64 and amd64)
mygo build -platform darwin/universal,windows/amd64,linux/amd64,linux/arm64
```

Common flags:

- `-platform <GOOS/GOARCH,...>`: target platform list, defaults to the current platform;
- `-o <dir>`: output directory, defaults to `out` in `mygo.json` (`build`);
- `-debug`: keep development features (such as the native UI inspector);
- `-skip-installer` / `-skip-dmg` / `-skip-notarize`: skip the corresponding packaging step;
- `-upload`: together with the `updates` config, publish installers and update packages.

## Version number

- The single source of the version is `version` in `mygo.json`: packaging metadata (window/installer/system identifier) and `mygo.App.Version()` are both written by `mygo build`.
- `backend.Version`, shown in settings under "System & maintenance", reads `mygo.App.Version()`; it is `dev` for development runs (`go run .`). No `MYGO_LDFLAGS` injection is needed.
- Before a release, bump `mygo.json`'s `version`, commit it, and push the matching tag (e.g. tag `v0.2.1` for version `0.2.1`); the Release workflow verifies the tag matches `version`.

For development you can also launch with `go run .`, but packaging, icon/metadata embedding and installers all rely on `mygo build`.

## Auto-updates (MyGo signed updates)

The app uses MyGo's standard signed-update channel: `mygo build` writes signed archives and `update-<target>.json` manifests for each platform (plus delta updates from earlier versions), and the app calls `mygo.Updater.Check/Install` to download, verify the signature, replace the installation and then relaunch.

One-time setup:

1. Generate the signing key pair (written to the config directory; `-o` picks another dir):
   ```sh
   mygo keygen
   ```
2. Put the contents of `mygo-update.pub` in `mygo.json`'s `updates.publicKey` (the repository already contains the public key) and set `updates.github` to `minhyannv/desktop-agent`.
3. Add the contents of `mygo-update.key` as a repository secret:
   ```sh
   gh secret set MYGO_UPDATER_PRIVATE_KEY < path/to/mygo-update.key
   ```
   Keep the secret key in a password manager and CI secrets only; never commit it.
4. Maintain `CHANGELOG.md` with a `## <version>` section for every release; it becomes the release notes shown by the updater.

Releasing: bump `version` in `mygo.json` → commit → push tag `v<version>`. `.github/workflows/release.yml` checks the tag matches `version` in `mygo.json`, creates a draft release, runs `mygo build -platform ... -upload` on each platform to upload installers, signed update archives and manifests, and finally publishes the release.

Notes:

- In-app updates work only where the install directory is writable (the per-user directory of the Windows installer, the macOS app bundle, or an extracted Linux directory); deb/rpm installs are updated by the package manager, and the settings panel tells users that this build does not support in-app updates.
- The updater trusts only archives signed by the private key matching `updates.publicKey`; older versions without MyGo update manifests must manually install a build that has MyGo updates once.

## Signing and notarization

Default builds are only **ad hoc signed** (macOS `-`, nothing on Windows): the output runs locally, but other people will be blocked by macOS Gatekeeper or warned by Windows SmartScreen. Official distribution requires per-platform signing; macOS additionally requires submitting the DMG to Apple for notarization. Everything in this section is done from the command line and **does not modify `mygo.json`**, so keys and accounts never enter the repository.

### macOS: Developer ID signing + notarization

One-time setup:

1. Join the Apple Developer Program ($99/year), request a **Developer ID Application** certificate and install it into the keychain of the build Mac. Certificate (with public key) and private key are a pair; signing needs both:
   - **Generate the private key**: open Keychain Access → Certificate Assistant → Request a Certificate From a Certificate Authority → fill in email and name → choose "Saved to disk". This generates the private key on the Mac (kept automatically in the login keychain) and produces a `.certSigningRequest` (CSR) file.
   - **Request and download the certificate**: upload that CSR in the developer portal, then download the issued `.cer`.
   - **Import into the keychain**: double-click the `.cer` to import it into the login keychain; it pairs automatically with the private key from the previous step. Command-line equivalent: `security import DeveloperIDApplication.cer -k ~/Library/Keychains/login.keychain-db -T /usr/bin/codesign`.
   - **Verify pairing**: `security find-identity -v -p codesigning`; seeing `Developer ID Application: ...` means success (step 4 uses its full name).

   > The private key was created when generating the CSR — Apple never gives it to you; you only import the issued certificate to pair with it, there is no separate "upload the public key" step.
2. Generate an **app-specific password** at appleid.apple.com.
3. Store the notarization service **account credentials** in the keychain under a profile name (`AC_PROFILE` below). Note this stores your Apple ID + password, not the signing certificate from step 1 — they serve different purposes:
   ```sh
   xcrun notarytool store-credentials "AC_PROFILE" \
     --apple-id <AppleID> --team-id <TEAMID> --password <app-specific-password>
   ```
   Meaning of the three values:
   - `<AppleID>`: the email of the Apple developer account;
   - `<TEAMID>`: the **Team ID**, 10 alphanumeric characters, found at [developer.apple.com](https://developer.apple.com) → Account → Membership — the same string in the parentheses of the signing identity below; the notarization service uses it to decide which team to submit to, and it must match the signing certificate;
   - `<app-specific-password>`: the app-specific password generated at [appleid.apple.com](https://appleid.apple.com), not the Apple ID login password.
4. Find the exact signing identity name, shaped like `Developer ID Application: Your Name (ABCDE12345)` — the 10 characters in parentheses are the Team ID:
   ```sh
   security find-identity -v -p codesigning
   ```

Sign with the real identity and build (**must be on a Mac**; `-sign` overrides the default ad hoc signature; mygo signs the app — with hardened runtime and secure timestamp — and the DMG — with secure timestamp — covering both notarization requirements):

```sh
mygo build -platform darwin/universal \
  -sign "Developer ID Application: Your Name (ABCDE12345)"
```

Replace the name and Team ID in the example with your own — the exact full name found by step 4 `security find-identity`, which must match the certificate in the keychain.

Submit for notarization and staple (run these two steps manually when mygo has no `macos.notarize` config):

```sh
DMG=build/darwin-universal/desktop-agent-0.1.0.dmg
APP=build/darwin-universal/desktop-agent.app

xcrun notarytool submit "$DMG" --keychain-profile "AC_PROFILE" --wait
xcrun stapler staple "$DMG"
xcrun stapler staple "$APP"     # also staple the ticket to the app, for the updater installing a bare app
```

Verify (Gatekeeper showing `source=Notarized Developer ID` means success):

```sh
spctl -a -vvv -t install "$APP"
xcrun stapler validate "$DMG"
codesign --verify --deep --strict --verbose=2 "$APP"
```

> Notarization requires hardened runtime and a secure timestamp; mygo adds them automatically when signing with a real identity, so no hand-written `codesign` is needed. Only if the Go code uses restricted capabilities such as JIT do you need extra entitlements (via `macos.entitlements`); this project is pure Go without cgo, so generally not needed. If upload is rejected, `notarytool submit` prints a submission ID; use it to look up the reason: `xcrun notarytool log <submission-id> --keychain-profile "AC_PROFILE"`.

### Windows: code signing

Prepare a code-signing certificate (`.pfx`, OV or EV) and sign the exe and installer with `signtool` on a machine with the Windows SDK to remove SmartScreen warnings. Put the certificate password into an environment variable first (current session only, not in command history):

```powershell
$env:MYGO_WINDOWS_CERTIFICATE_PASSWORD = "<certificate password>"
```

Then sign:

```powershell
$pfx  = "C:\path\to\code-sign.pfx"
$cert = $env:MYGO_WINDOWS_CERTIFICATE_PASSWORD
$ts   = "http://timestamp.digicert.com"

signtool sign /f $pfx /p $cert /fd sha256 /tr $ts /td sha256 `
  build\windows-amd64\desktop-agent.exe
signtool sign /f $pfx /p $cert /fd sha256 /tr $ts /td sha256 `
  build\windows-amd64\desktop-agent-setup-0.1.0-amd64.exe
```

- `/tr` + `/td` are an RFC 3161 secure timestamp — keep them: signed files remain valid after the certificate expires.
- Signing the uninstaller needs NSIS 3.08+; an unsigned installer triggers SmartScreen; EV certificates build reputation immediately, OV certificates accumulate downloads gradually.
- On non-Windows machines, `osslsigncode` achieves the same effect.
- Verify: `signtool verify /pa /v build\windows-amd64\desktop-agent.exe`.

> To have mygo sign/notarize automatically during `mygo build`, switch to `macos.signingIdentity` + `macos.notarize.keychainProfile`, `windows.certificate` (password from `MYGO_WINDOWS_CERTIFICATE_PASSWORD`) or `windows.signCommand` in `mygo.json`. These are publisher-private details — keep them only in the build machine or private CI config, never commit them to the repository.

### Linux

No signing or notarization needed; the tar.gz / deb / rpm / PKGBUILD produced by `mygo build` can be distributed directly.
