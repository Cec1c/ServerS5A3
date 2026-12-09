---
category: 功能修复
---

# README 文末补充 ServerS5A9 参考链接

## 变更

- 在根目录 `README.md` 文末追加一行低调的 DNF 95 服务端参考仓库链接（`Cec1c/ServerS5A9`），与 `ServerS5A9` 首页文末互链保持对称。

## 验证

- 运行 `python scripts/ci/changelog_fragments.py check --scope public --base origin/master` 与 `git diff --check` 通过；纯文档改动交由 GitHub `Verify` 工作流核验。
