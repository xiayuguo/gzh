---
name: gzh
description: 通过 gzh 单文件 CLI 操作微信公众号官方 API，支持草稿箱读写删、素材管理、已发布文章、数据统计、留言互动与权限体检。
---

使用已安装的 `gzh`（自动读取 `.env` 或 `~/.config/gzh/profiles.json`；多账号场景可用 `gzh profile list` 查看并通过 `--profile <name>` 切换）：

1. 首次接入先运行 `gzh doctor` 核对当前账号已开通的模块权限。
2. 草稿操作：`gzh draft preview|render|list|get|pull|push|delete`（支持 `--dir` 目录同步、`--md` 内置 `clean|geek|warm` 主题与 `--css` 自定义样式，以及 `--html` 独立文件；`delete` 需精确 `--title`，仅在用户明确要求时执行）。
3. 素材管理：`gzh material count|list|upload|upload-img|delete`。
4. 已发布文章：`gzh publish list|get|submit|status|delete`。
5. 数据统计：`gzh stats <user-summary|user-cumulate|article-summary|article-total|user-read|user-share> --begin YYYY-MM-DD --end YYYY-MM-DD`。
6. 留言互动：`gzh comment list|reply|markelect|unmarkelect|delete|delete-reply`。

工作流约束：

- 首次接入或更换账号后，先 `gzh doctor` 确认权限；`publish` / `stats` / `comment` 可能因账号未认证而返回 `48001`。
- 推送前先 `gzh draft preview --dir <目录>` 检查标题、正文与封面；目录模式下 `push` 只读取排版好的 HTML，编辑时保持 `article.md` 与 HTML 内容一致。
- 新稿用 `gzh draft push --dir <目录>`；后续修改沿用同一目录，工具会依据 `.wechat-draft.json` 原位更新。
- 处理远端已有文章时先 `gzh draft list`，再按返回的 `id` / `index` 用 `gzh draft pull ... --dir <新目录>` 拉取到新目录编辑，不要直接覆盖原目录。
- 删除草稿仅在用户明确要求时执行，必须传 `--title <首篇完整标题>`；多图文草稿需用户再次确认后加 `--all`。删除已发布文章必须显式指定 `--index` 或 `--all`。
- 遇到 `pending`（写入结果待核实）：先用 `gzh draft list` / `gzh draft get` 核对草稿箱。若草稿已存在，从该草稿 `pull` 到新目录继续；若确认未创建，移走 `.wechat-draft.json` 后重新 `push`，避免重复建稿。
- 微信端草稿被后台手改时，`push` 会报冲突并中止；先 `pull` 到新目录合并，不要强行重复推送。
