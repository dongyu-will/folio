# 发布与签名配置（Release & Signing）

`.github/workflows/release.yml` 负责构建 macOS、Windows 与 Android 发布产物并发布至 GitHub Releases。所有正式发布（`v*` 标签推送或 `workflow_dispatch` 且 `draft=false`）均采用 **fail-closed** 策略：任一签名凭据或校验配置缺失时立即中止，避免发布未签名或使用错误证书签名的安装包。

## 必需的仓库配置

在 GitHub 仓库的 **Settings → Secrets and variables → Actions** 中配置以下项：

| 名称 | 类型 | 平台 | 说明 |
| --- | --- | --- | --- |
| `MYGO_UPDATER_PRIVATE_KEY` | Secret | macOS | 与 `mygo.json` 中 `updates.publicKey` 配对的签名私钥，用于生成已签名的 `update-darwin-arm64.json` 与更新归档。 |
| `ANDROID_KEYSTORE_BASE64` | Secret | Android | 发布用 Android keystore（`.jks` / `.keystore`）的 Base64 编码内容。 |
| `MYGO_ANDROID_KEYSTORE_PASSWORD` | Secret | Android | Android keystore 密码。 |
| `MYGO_ANDROID_KEY_PASSWORD` | Secret | Android | Android 签名密钥密码。 |
| `ANDROID_KEY_ALIAS` | Secret（可选） | Android | Keystore 中的密钥别名（若不使用默认值时配置）。 |
| `ANDROID_RELEASE_CERT_SHA256` | Variable（推荐）或 Secret | Android | 受信任的 Android 发布签名证书 SHA-256 指纹（64 位十六进制，可带或不带冒号分隔）。工作流会在发布前通过 `apksigner verify --print-certs` 严格校验最终 APK 的唯一签名者与此指纹完全一致。 |

> 提示：`ANDROID_RELEASE_CERT_SHA256` 是公钥证书指纹而非私钥，优先配置为仓库 Variable（`vars.ANDROID_RELEASE_CERT_SHA256`），也兼容配置为 Secret（`secrets.ANDROID_RELEASE_CERT_SHA256`）。切勿将私钥、keystore 内容或密码写入代码仓库。

### 如何获取 `ANDROID_RELEASE_CERT_SHA256`

从本地受信任的发布 keystore 读取（将 `<keystore-path>` 与 `<alias>` 替换为实际值）：

```sh
keytool -list -v -keystore <keystore-path> -alias <alias> | grep 'SHA256:'
```

或从已用正式发布证书签名的 APK 读取：

```sh
apksigner verify --print-certs <signed-release.apk>
```

将输出中的 `Signer #1 certificate SHA-256 digest`（或 `SHA256:` 对应的 64 位十六进制指纹）填入 `ANDROID_RELEASE_CERT_SHA256`。

## 触发模式与隔离规则

1. **正式发布（`push` `v*` 标签，或 `workflow_dispatch` 且 `draft=false`）**
   - 严格 fail-closed：必须配置完整的 macOS 与 Android 签名凭据以及合法的 `ANDROID_RELEASE_CERT_SHA256`。
   - 校验 macOS `update-darwin-arm64.json`（版本号、非空签名与归档）以及 Android APK 的唯一签名者 SHA-256 指纹。
   - 按「二进制载荷先于 `update-*.json`」的顺序上传至 GitHub Release 并公开发布。

2. **带签名凭据的手动草稿（`workflow_dispatch` 且 `draft=true`，已配置签名凭据）**
   - 执行与正式发布相同的签名构建与严格证书/清单校验。
   - 若目标 tag 尚不存在或仍为草稿，则创建/更新草稿 GitHub Release（保持 `draft=true`）；若目标 tag 已经是**已公开发布**的 Release，工作流会直接拒绝覆盖并失败退出。

3. **无签名凭据的手动打包演练（`workflow_dispatch` 且 `draft=true`，未配置签名凭据）**
   - 仅在 `workflow_dispatch` 且 `draft=true` 时允许以 rehearsal 模式完成无密钥打包演练（例如在无发布密钥的 fork 或预演环境中验证构建流程）。
   - **完全隔离**：演练模式不生成也不保留任何 `update-*.json` 更新清单，绝不调用 `gh release create/upload/edit`，即使请求的 tag 已经存在也绝不会修改或覆盖已发布资产；演练产物仅以独立的 GitHub Actions workflow artifact（`rehearsal-unsigned-<tag>-<run_id>`）形式保留。
   - 若仅配置了部分 Android 签名凭据（例如设置了 keystore 但缺少密码或 `ANDROID_RELEASE_CERT_SHA256`），仍会 fail-closed 报错，防止误将半配置当作无密钥演练。
