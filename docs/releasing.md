# 构建、分发与签名

> 返回 [README](../README.md) · 相关：[贡献指南](../CONTRIBUTING.md) · [English](en/releasing.md)

项目通过 MyGo CLI 编译打包，应用元数据来自根目录的 `mygo.json`：

```json
{
  "name": "desktop-agent",
  "identifier": "io.github.minhyannv.desktop-agent",
  "version": "0.2.1",
  "out": "build",
  "updates": {
    "publicKey": "<mygo-update.pub 内容>",
    "github": "minhyannv/desktop-agent"
  }
}
```

`identifier` 是全局唯一的反向域名，系统按它保存偏好、钥匙串、单实例锁和安装/卸载信息，开发模式会自动使用 `<identifier>.dev`。改动它等同于换了一个新应用，已有用户的数据不会自动迁移。

#### 构建正式版

```sh
mygo build
```

产物按平台输出到 `build/<os>-<arch>/`（对应 `mygo.json` 的 `out`）：

| 平台 | 产物 |
|------|------|
| Windows | `desktop-agent.exe`、同目录 `icon.png` 等资源，以及安装包 `desktop-agent-setup-0.1.0-amd64.exe`（由 NSIS 制作，未安装时自动下载；`-skip-installer` 跳过） |
| macOS | `desktop-agent.app` 与磁盘镜像 `desktop-agent-0.1.0-arm64.dmg`（`darwin/universal` 为 `desktop-agent-0.1.0.dmg`）；默认 ad hoc 签名，仅供本机运行，正式分发需按[签名与公证](#签名与公证)换成 Developer ID 签名并公证；DMG 与签名公证只能在 macOS 上完成，其他平台自动跳过 |
| Linux | 可执行文件 `desktop-agent`、`.desktop` 启动器、图标与 MIME 定义、`desktop-agent-0.1.0-linux-amd64.tar.gz`（含 `install.sh`），以及 `.deb`、`.rpm` 与 Arch `PKGBUILD` |

MyGo 默认关闭 cgo（`CGO_ENABLED=0`），项目本身无 cgo 依赖，因此可在任意平台直接交叉编译所有目标：

```sh
# 一次构建多平台（darwin/universal 合并 arm64 与 amd64）
mygo build -platform darwin/universal,windows/amd64,linux/amd64,linux/arm64
```

常用参数：

- `-platform <GOOS/GOARCH,...>`：目标平台列表，默认当前平台；
- `-o <dir>`：输出目录，默认 `mygo.json` 的 `out`（`build`）；
- `-debug`：保留开发特性（如原生 UI 检查器）；
- `-skip-installer` / `-skip-dmg` / `-skip-notarize`：跳过对应打包步骤；
- `-upload`：配合 `updates` 配置发布安装包与更新包。

#### 版本号

- 版本号唯一来源是 `mygo.json` 的 `version`：打包元数据（窗口/安装包/系统标识）和 `mygo.App.Version()` 都由 `mygo build` 写入。
- 设置页「系统与维护」展示的 `backend.Version` 取自 `mygo.App.Version()`，开发运行（`go run .`）时为 `dev`，不需要再通过 `MYGO_LDFLAGS` 注入。
- 发版前先改 `mygo.json` 的 `version` 并提交，再打同名 tag（如 `version` 为 `0.2.1` 时打 `v0.2.1`）；Release workflow 会校验 tag 与 `version` 一致。

开发调试也可直接用 `go run .` 启动，但产物打包、图标/元数据嵌入与安装包均以 `mygo build` 为准。

#### 自动更新（MyGo 签名更新）

应用使用 MyGo 标准签名更新通道：`mygo build` 生成并签名各平台的归档和 `update-<target>.json` 清单（同时生成从旧版本到新版本的增量更新），App 通过 `mygo.Updater.Check/Install` 下载校验签名并替换安装，完成后自动重启。

一次性准备：

1. 生成签名密钥（输出到配置目录，`-o` 可指定目录）：
   ```sh
   mygo keygen
   ```
2. 把 `mygo-update.pub` 的内容写进 `mygo.json` 的 `updates.publicKey`（仓库里已有公钥），`updates.github` 填 `minhyannv/desktop-agent`。
3. 把 `mygo-update.key` 的内容加入仓库 Secrets：
   ```sh
   gh secret set MYGO_UPDATER_PRIVATE_KEY < path/to/mygo-update.key
   ```
   私钥只保存在密码管理器和 CI Secrets 中，不能提交进仓库。
4. 维护 `CHANGELOG.md`，每个版本要有 `## <version>` 小节，作为更新弹窗里的版本说明。

发版：改 `mygo.json` 的 `version` → 提交 → 打 tag `v<version>` 并推送。`.github/workflows/release.yml` 会先校验 tag 与 `mygo.json` 版本一致，创建 draft Release，三个平台分别执行 `mygo build -platform ... -upload` 上传安装包、签名更新包与清单，最后发布 Release。

注意：

- 只有可写的安装目录支持应用内更新（Windows 安装器默认的 per-user 目录、macOS 应用目录、Linux 解压目录）；debian/rpm 等包管理器安装的版本由包管理器更新，界面会提示当前构建不支持应用内更新。
- 应用内更新依赖 `updates.publicKey` 对应的私钥签名；之前没有更新清单的旧版本需要手动安装一次带 MyGo 更新的版本。

#### 签名与公证

默认构建只做 **ad hoc 签名**（macOS 的 `-`、Windows 不签名）：产物能在本机运行，但别人下载后会被 macOS Gatekeeper 拦下、在 Windows 上触发 SmartScreen 警告。正式分发需要按平台签名；macOS 还要把 DMG 提交给 Apple 公证（notarization）。本节全部通过命令行完成，**不改动 `mygo.json`**，因此密钥、账号等信息不会进仓库。

##### macOS：Developer ID 签名 + 公证

一次性准备：

1. 加入 Apple Developer Program（$99/年），申请 **Developer ID Application** 证书并安装到构建 Mac 的钥匙串。证书（含公钥）和私钥是一对，签名时二者缺一不可：
   - **生成私钥**：打开「钥匙串访问」→ 证书助理 → 从证书颁发机构请求证书 → 填邮箱和名称 → 选「存储到磁盘」。这一步在 Mac 上生成私钥（自动留在登录钥匙串）并产出 `.certSigningRequest`（CSR）文件。
   - **申请并下载证书**：在开发者后台上传该 CSR，签发后下载 `.cer`。
   - **导入钥匙串**：双击 `.cer` 即导入登录钥匙串，并与上一步的私钥自动配对。命令行等价写法：`security import DeveloperIDApplication.cer -k ~/Library/Keychains/login.keychain-db -T /usr/bin/codesign`。
   - **验证配对**：`security find-identity -v -p codesigning`，能看到 `Developer ID Application: ...` 即成功（第 4 步会用它的完整名称）。

   > 私钥是在生成 CSR 时创建的，Apple 不会给你；只需把签发的证书导回来配对，不存在"单独上传公钥"这一步。
2. 在 appleid.apple.com 生成 **App 专用密码**。
3. 把公证服务的**账号凭证**存进钥匙串，起一个 profile 名（下文用 `AC_PROFILE`）。注意这里存的是 Apple ID + 密码，不是第 1 步的签名证书，两者用途不同：
   ```sh
   xcrun notarytool store-credentials "AC_PROFILE" \
     --apple-id <AppleID> --team-id <TEAMID> --password <App专用密码>
   ```
   三个值的含义：
   - `<AppleID>`：登录 Apple 开发者账号的邮箱；
   - `<TEAMID>`：**团队 ID**，10 位字母数字，在 [developer.apple.com](https://developer.apple.com) → 账户 → Membership 页面查看，也就是下面签名身份括号里那串；公证服务靠它确定提交到哪个团队，须与签名证书一致；
   - `<App专用密码>`：在 [appleid.apple.com](https://appleid.apple.com) 生成的专用密码，不是 Apple ID 的登录密码。
4. 查出签名身份的准确名称，形如 `Developer ID Application: Your Name (ABCDE12345)`——括号里的 10 位就是 Team ID：
   ```sh
   security find-identity -v -p codesigning
   ```

用真实身份签名并构建（**必须在 Mac 上**，`-sign` 覆盖默认的 ad hoc 签名；mygo 会签 app（带 hardened runtime 与安全时间戳）和 DMG（带安全时间戳），公证要求的两项都已具备）：

```sh
mygo build -platform darwin/universal \
  -sign "Developer ID Application: Your Name (ABCDE12345)"
```

把示例里的名字和括号里的 Team ID 换成你自己的——就是第 4 步 `security find-identity` 查到的那串完整名称，需与钥匙串中的证书完全一致。

提交公证并盖章（mygo 未配 `macos.notarize` 时手动执行这两步）：

```sh
DMG=build/darwin-universal/desktop-agent-0.1.0.dmg
APP=build/darwin-universal/desktop-agent.app

xcrun notarytool submit "$DMG" --keychain-profile "AC_PROFILE" --wait
xcrun stapler staple "$DMG"
xcrun stapler staple "$APP"     # 票据也盖到 app，供更新器安装裸 app 时用
```

验证（Gatekeeper 显示 `source=Notarized Developer ID` 即成功）：

```sh
spctl -a -vvv -t install "$APP"
xcrun stapler validate "$DMG"
codesign --verify --deep --strict --verbose=2 "$APP"
```

> 公证要求 hardened runtime 和安全时间戳，mygo 用真实身份签名时会自动带上，无需手写 `codesign`。若这段 Go 代码调用了 JIT 等受限能力，才需要额外的 entitlements（通过 `macos.entitlements` 配置）；本项目是纯 Go、无 cgo，一般无需。上传被拒时，`notarytool submit` 会打印一个 submission ID，用它查具体原因：`xcrun notarytool log <submission-id> --keychain-profile "AC_PROFILE"`。

##### Windows：代码签名

准备一张代码签名证书（`.pfx`，OV 或 EV），在装有 Windows SDK 的机器上用 `signtool` 给 exe 和安装包签名，消除 SmartScreen 警告。先把证书密码设进环境变量（只在当前会话生效，不写进命令历史）：

```powershell
$env:MYGO_WINDOWS_CERTIFICATE_PASSWORD = "<证书密码>"
```

然后签名：

```powershell
$pfx  = "C:\path\to\code-sign.pfx"
$cert = $env:MYGO_WINDOWS_CERTIFICATE_PASSWORD
$ts   = "http://timestamp.digicert.com"

signtool sign /f $pfx /p $cert /fd sha256 /tr $ts /td sha256 `
  build\windows-amd64\desktop-agent.exe
signtool sign /f $pfx /p $cert /fd sha256 /tr $ts /td sha256 `
  build\windows-amd64\desktop-agent-setup-0.1.0-amd64.exe
```

- `/tr` + `/td` 是 RFC 3161 安全时间戳，务必保留：证书过期后已签名的文件仍然有效。
- 卸载程序也需签名时要 NSIS 3.08+；未签名安装器会触发 SmartScreen，EV 证书可立即建立声誉、OV 证书需逐步累积下载量。
- 非 Windows 机器上可用 `osslsigncode` 达到同样效果。
- 验证：`signtool verify /pa /v build\windows-amd64\desktop-agent.exe`。

> 若希望 mygo 在 `mygo build` 时自动完成签名/公证，可改用 `mygo.json` 的 `macos.signingIdentity` + `macos.notarize.keychainProfile`、`windows.certificate`（密码走 `MYGO_WINDOWS_CERTIFICATE_PASSWORD`）或 `windows.signCommand`。这些是发布者私有信息，建议只放在构建机或 CI 的私有配置里，不要提交进仓库。

##### Linux

无需签名或公证，`mygo build` 产出的 tar.gz / deb / rpm / PKGBUILD 可直接分发。
