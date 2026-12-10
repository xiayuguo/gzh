<p align="center"><img src="assets/icon.svg" width="88" alt="gzh icon"></p>

# gzh

[![Go](https://img.shields.io/badge/Go-1.26%2B-00ADD8?logo=go)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)

单文件、零运行时依赖的**微信公众号 CLI & MCP Server**（Go 实现）。

面向 AI Agent（Claude Code / Codex / Cursor）与极客创作者：一个 ~7 MB 二进制，覆盖微信公众号**草稿箱、素材管理、已发布文章、数据统计、留言互动、权限体检与配额查询**，内置原生零依赖 stdio MCP 服务与固定出口中转支持。

## 核心亮点

- **单文件二进制，开箱即用**：交叉编译支持 macOS / Linux / Windows，不依赖 Node.js 或 Python，MCP 冷启动毫秒级。
- **6 大模块全覆盖**：
  - `gzh draft`：草稿箱预览、列表、读取、拉取、新建/原位更新、标题核对防误删；
  - `gzh material`：永久素材统计、列表、上传、正文图上传（`mmbiz.qpic.cn`）、删除；
  - `gzh publish`：已发布文章列表、读取、提交发布、状态查询、删除；
  - `gzh stats`：粉丝增减与累计、图文阅读与分享统计（`datacube`）；
  - `gzh comment`：文章留言列表、回复、精选/取消精选、删除；
  - `gzh doctor` & `gzh quota`：一键体检 Token、IP 白名单、各模块只读权限与接口剩余配额。
- **三种写作输入模式**：
  - **Markdown 直出模式**：`--md post.md` 内置 3 套干净微信排版主题（`clean` 极简 / `geek` 极客蓝 / `warm` 暖色阅读），支持 YAML Frontmatter、GFM 表格/代码块与 `--css` 自定义样式（兼容 `doocs/md`、`mdnice` 样式表）；
  - **独立 HTML 模式**：`--html post.html --cover cover.png --title "标题"`；
  - **目录同步模式**（兼容 `geek-wechat-article`）：`--dir` 配合 `.wechat-draft.json` 身份绑定 + 原子锁 + 远端冲突检测 + 写后回读核对。
- **多账号 `--profile` 管理**：支持 `~/.config/gzh/profiles.json`（`0600` 权限）保存多个公众号矩阵，命令行随时 `--profile <名>` 切换，MCP 也支持跨账号调用；目录同步自带防串号拦截。
- **原生解决 IP 白名单痛点**：支持 `WECHAT_TOKEN_URL`（仅中转不到 1KB 的 `stable_token` 请求，大图与正文直连微信）、`WECHAT_API_BASE` 和 `WECHAT_HTTP_PROXY` / `HTTPS_PROXY`。

## ⚠️ 未验证功能提示

> [!WARNING]
> 本项目目前只在一个**未认证个人订阅号**上做过真实联调。`publish`、`stats`、`comment` 尚未在真实认证号上验证；`draft push/delete`、`material upload/delete` 等写操作也主要以 Mock 单元测试覆盖。以上功能均按微信官方文档实现，但线上接口可能存在文档外差异。正式使用前，请先在测试号或认证号上小范围验证。

| 状态 | 模块 / 命令 |
|---|---|
| ✅ 真实账号已验证 | `doctor`、`quota`、`draft list/get`、`material count`、`profile` 管理 |
| ⚠️ 尚未真实联调 | `publish` 全部（当前未认证账号返回 `48001`）、`stats` 全部（返回 `48001`）、`comment` 全部（账号未开通留言功能） |
| ⚠️ 仅单测 / Mock 覆盖 | `draft push` / `draft delete`、`material upload` / `material delete` 等写操作 |

## 安装

### 下载二进制（推荐）

前往 [GitHub Releases](https://github.com/xiayuguo/gzh/releases) 下载对应平台的压缩包（macOS / Linux 为 `.tar.gz`，Windows 为 `.zip`），解压后放入 `PATH`：

```sh
tar -xzf gzh_<版本>_darwin_arm64.tar.gz
sudo mv gzh /usr/local/bin/
gzh version
```

> macOS 首次运行未签名的下载二进制，如被 Gatekeeper 拦截，执行 `xattr -d com.apple.quarantine ./gzh`。

### 使用 Go 安装

```sh
go install github.com/xiayuguo/gzh/cmd/gzh@latest
```

### 从源码构建

```sh
git clone https://github.com/xiayuguo/gzh.git
cd gzh
make build        # 生成 ./gzh
make install      # 安装到 $GOPATH/bin
```

## 配置

在当前工作目录或 `gzh` 同级目录创建 `.env`（启动时自动加载，已有进程环境变量优先）：

```env
WECHAT_APP_ID=你的AppID
WECHAT_APP_SECRET=你的AppSecret
```

先跑一条只读体检，确认凭据、IP 白名单以及当前账号开通了哪些模块权限：

```sh
gzh doctor
```

### 多账号管理（`--profile`）

管理多个公众号时，可用 `gzh profile` 将凭据安全保存到 `~/.config/gzh/profiles.json`（`0600` 权限，可用 `GZH_CONFIG` 自定义路径）：

```sh
# 添加账号（首个账号自动设为默认）
gzh profile set --name main --app-id wx111 --app-secret sec111 --default
gzh profile set --name tech --app-id wx222 --app-secret sec222 --token-url https://your-vps/token

# 查看已配置账号（脱敏，绝不打印 secret）
gzh profile list

# 切换默认账号或临时指定账号
gzh profile use --name tech
gzh --profile main draft list --count 5
gzh draft list --profile tech --count 5
```

凭据解析优先级：显式 `--profile` / `GZH_PROFILE` > 环境变量或 `.env` > `profiles.json` 中的默认账号。

安全边界：命名 profile 只读取 `profiles.json` 中保存的凭据与中转地址，不会继承当前目录 `.env` 里的 `WECHAT_TOKEN_URL` / `WECHAT_API_BASE` / `WECHAT_HTTP_PROXY`，避免从不同项目目录运行时把 AppSecret 发往非预期端点；`.env` 仅用于单账号模式（未配置 profile 时）。

### 固定出口 / 代理配置（解决 IP 白名单，可选）

```env
# 方式 1（最省带宽）：仅将 /cgi-bin/stable_token 指向固定 IP 中转，草稿与大图本机直连
WECHAT_TOKEN_URL=https://your-vps.example.com/wechat/stable_token
WECHAT_PROXY_TOKEN=自定义防刷密钥

# 方式 2：整站反代 api.weixin.qq.com
WECHAT_API_BASE=https://wx-proxy.example.com
WECHAT_PROXY_TOKEN=自定义防刷密钥

# 方式 3：走固定出口的 HTTP/SOCKS 代理（未设置时自动读取 HTTPS_PROXY / HTTP_PROXY）
WECHAT_HTTP_PROXY=http://127.0.0.1:7890
```

> `X-Proxy-Token` 仅在请求自定义 `WECHAT_TOKEN_URL` / `WECHAT_API_BASE` 时发送，绝不会发给官方 `api.weixin.qq.com`。

## CLI 命令速查

所有命令输出标准 JSON：

```sh
# 账号体检 & 配额
gzh doctor
gzh quota --path /cgi-bin/draft/add

# 草稿箱（支持 --dir 目录同步、--md Markdown 直出、--html 独立文件）
gzh draft preview --dir ./posts/my-article
gzh draft preview --md ./post.md --theme geek --cover ./cover.png
gzh draft render --md ./post.md --theme clean --out ./preview.html
gzh draft list --count 10 --query "AI"
gzh draft get --id "<media_id>" --index 0
gzh draft pull --id "<media_id>" --index 0 --dir ./posts/pulled
gzh draft push --dir ./posts/my-article
gzh draft push --md ./post.md --theme geek --cover ./cover.png
gzh draft push --md ./post.md --css ./my-theme.css --cover ./cover.png
gzh draft push --html ./post.html --cover ./cover.png --title "标题" --author "作者"
gzh draft delete --id "<media_id>" --title "草稿首篇完整标题"

# 素材管理
gzh material count
gzh material list --type image --count 20
gzh material upload --type image --file ./cover.png
gzh material upload-img --file ./inline.png
gzh material delete --id "<media_id>"

# 已发布文章
gzh publish list --count 10
gzh publish get --id "<article_id>"
gzh publish submit --id "<draft_media_id>"
gzh publish status --id "<publish_id>"
gzh publish delete --id "<article_id>" --index 0   # index 与 publish list 返回的 0-based index 一致
gzh publish delete --id "<article_id>" --all       # 删除整组已发布记录

# 数据统计（YYYY-MM-DD）
gzh stats user-summary --begin 2026-12-01 --end 2026-12-07
gzh stats article-summary --begin 2026-12-07 --end 2026-12-07
gzh stats user-read --begin 2026-12-01 --end 2026-12-03

# 留言互动
gzh comment list --msg-id 123456 --index 0 --count 20
gzh comment reply --msg-id 123456 --comment-id 789 --content "感谢阅读！"
gzh comment markelect --msg-id 123456 --comment-id 789
gzh comment delete --msg-id 123456 --comment-id 789
```

> `publish` / `stats` / `comment` 的部分接口需要认证公众号权限。先运行 `gzh doctor`，确认当前账号实际开通的接口范围。

## 同步机制与异常恢复（`--dir` 目录模式）

首次 `gzh draft push --dir <文章目录>` 或 `gzh draft pull ... --dir <文章目录>` 会在目录内写入 `.wechat-draft.json`，记录：

- `account`：绑定的公众号 AppID，防止串号；
- `id` / `index`：远端草稿的 `media_id` 与篇内序号；
- `version`：远端草稿内容哈希，用于检测后台手改；
- `local` / `coverHash`：本地正文、图片与封面的哈希，用于跳过无变化写入。

异常处理规则：

1. **无变化跳过**：远端与本地都未变化时，`push` 直接跳过；封面未变时不会重复上传封面素材。
2. **冲突中止**：若微信后台的草稿已变化，`push` 会中止并提示先 `pull` 到新目录合并修改。
3. **`pending` 待核实**：网络超时或响应异常时，目录会保留 `pending` 状态，防止重试建出重复稿件。先用 `gzh draft list` / `gzh draft get` 核对：若草稿已存在，从该草稿 `pull` 到新目录继续；若确认未创建，移走 `.wechat-draft.json` 后重新 `push`。
4. **同步锁**：`.wechat-draft.lock` 防止同一目录并发写入；仅在确认没有正在运行的同步进程时，才手动清理残留锁文件。
5. **编辑约定**：目录模式下 `push` 只读取排版好的 HTML（优先 `article_wechat.html`，其次 `article-wechat.html`、`article.html`）。修改时请同步维护 `article.md` 与 HTML，避免两份内容不一致。

## 常见问题排查

| 现象 / 错误码 | 含义与处理 |
|---|---|
| `40164` | 当前出口 IP 不在公众号 IP 白名单。把调用机器的公网 IP 加入后台白名单，或配置 `WECHAT_TOKEN_URL` / `WECHAT_HTTP_PROXY` 使用固定出口。 |
| `40125` | AppSecret 不正确，检查 `.env` 或 `gzh profile set` 保存的值。 |
| `48001` | 当前公众号没有该接口权限。先跑 `gzh doctor` 查看实际开通范围；`publish` / `stats` / `comment` 通常需要认证号。 |
| 正文图片上传失败 | 微信 API 的正文图片只接受 JPG/PNG 且小于 1 MiB；其他格式请先转换。 |
| 新建草稿缺封面 | 新建图文必须提供封面图（`cover.png` / `cover_900x383.png` / `--cover`），或传入已有 `thumb_media_id`。 |
| 特殊元素丢失 | 当前面向普通图文草稿；含音视频、投票、小程序卡片等元素的稿件请在公众号后台核对。 |

> 正文图片除目录内本地文件外，也支持内嵌 Base64 栅格图（JPG/PNG）与已有的微信 CDN 地址（`mmbiz.qpic.cn` / `mmbiz.qlogo.cn` / `mmbiz.qcloudimg.com`）。

微信官方文档：[新增草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_add.html) · [读取草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_getdraft.html) · [更新草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_update.html) · [删除草稿](https://developers.weixin.qq.com/doc/subscription/api/draftbox/draftmanage/api_draft_delete.html) · [上传正文图片](https://developers.weixin.qq.com/doc/subscription/api/material/permanent/api_uploadimage.html)

## MCP 接入（内置零依赖）

`gzh mcp` 内置原生 stdio JSON-RPC 2.0 MCP 服务，暴露 **21 个工具**（`profile_list`、`account_doctor`、`account_quota`、`draft_*`、`material_*`、`publish_*`、`stats_query`、`comment_*`），所有接口工具均支持可选 `profile` 参数切换公众号。

### Claude Code

```sh
# 基础接入
claude mcp add --scope user gzh -- /usr/local/bin/gzh mcp

# 固定默认账号（可选）
claude mcp add --scope user -e GZH_PROFILE=main gzh -- /usr/local/bin/gzh mcp
```

### 通用配置（Claude Desktop / Cursor 等）

```json
{
  "mcpServers": {
    "gzh": {
      "command": "/usr/local/bin/gzh",
      "args": ["mcp"],
      "env": {
        "GZH_PROFILE": "main"
      }
    }
  }
}
```

> 使用项目 `.env` 单账号模式时可省略 `env`；多账号推荐设置 `GZH_PROFILE`，或由 Agent 在工具调用时传 `profile` 参数切换。

### Codex

`~/.codex/config.toml`：

```toml
[mcp_servers.gzh]
command = "/usr/local/bin/gzh"
args = ["mcp"]
```

### Agent Skill（可选）

```sh
mkdir -p ~/.claude/skills
cp -R skills/gzh ~/.claude/skills/gzh
```

安装后，Claude Code 会在草稿、素材、发布等场景参考 `SKILL.md` 中的调用约定。

## 发布（维护者）

仓库内置 [`.goreleaser.yaml`](.goreleaser.yaml) 与 [`.github/workflows/release.yml`](.github/workflows/release.yml)。推送 `v*` Tag 会自动构建并创建 GitHub Release：

```sh
git tag v0.1.0
git push origin main --tags
```

产物包括 macOS / Linux / Windows × amd64 / arm64 的 `.tar.gz` / `.zip`，以及 `checksums.txt`。

## 开发与测试

```sh
make test
make build
```

## 许可

[MIT](LICENSE)
