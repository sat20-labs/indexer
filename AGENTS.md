# BTC L1 索引器

跨项目联调遵循 `~/github/AGENTS.md`。架构入口见 `docs/indexer-understanding.md`。

- 生产服务从根目录 `main.go` 启动，`cmd/main.go` 用于工具或测试。
- UTXO、sat range 分配、连续扫块、持久化及 reorg 查 `indexer/base/`。Ordinals、ORDX、BRC-20、Runes 和稀有聪等协议处理从 `indexer/handle.go` 跟踪，Gin HTTP 查询接口查 `rpcserver/`。
