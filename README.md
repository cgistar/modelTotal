# modeltotal

快速统计本地 Google Antigravity（桌面端 `antigravity` + CLI `antigravity-cli` + IDE `antigravity-ide`）模型调用耗时、输出速度、Token 消耗、缓存命中率与估算费用。

直接以只读方式（支持 WAL 实时读取）解析 `~/.gemini/antigravity*/conversations/*.db` 中的 `gen_metadata` 与 `steps` 原生 Protobuf 数据，默认查询最近 10 条仅需约 10ms，全量扫描 100+ 会话库不到 0.5s。

## 编译与安装

```bash
go build -o modeltotal .
# 可选：安装到 PATH 中随手调用
cp modeltotal /usr/local/bin/modeltotal
```

## 常用命令

```bash
# 1. 默认查看今日各模型精简统计 + 最近 10 条调用 + 合计（合并 antigravity 与 antigravity-cli，极速快扫）
./modeltotal

# 2. 查看全量历史各模型精简统计 + 最近 10 条
./modeltotal --since all

# 3. 跳过顶部模型汇总，仅查最近 10 条
./modeltotal --no-summary

# 4. 附加按模型(含思考挡位)分组的详细表格（含 P50/P95 延迟）
./modeltotal -n 20 --by-model

# 5. 实时监控刷新（每 2 秒刷新一次）
./modeltotal --watch 2s

# 6. 按时间或模型筛选
./modeltotal --since today --by-model
./modeltotal --since 7d --model claude -n 20
./modeltotal --source cli -n 10

# 7. 显示思考/正文 Token 拆分与来源标签
./modeltotal --verbose --show-source

# 8. 导出 JSON / CSV
./modeltotal --since today --format json
./modeltotal --since 7d -n 0 --format csv > usage.csv

# 9. 生成并自定义模型单价配置 (~/.config/modeltotal/pricing.json)
./modeltotal --init-pricing
```

## 指标口径说明

- **首字**：首字延迟 TTFT（Time To First Token）。
- **速度/延迟**：`流式输出 tok/s / 总延迟`（遇到服务端单帧打包吐出导致 `StreamDuration < 100ms` 的情况，自动回退为有效端到端吞吐 `OutputTokens / TotalLatency`；汇总速度采用加权吞吐 `ΣOutputTokens / Σ有效耗时`）。
- **输入**：未命中缓存的新增输入 Token（`input_tokens`），与右侧「缓存读取」相加等于总 Prompt。
- **缓存命中率**：`cache_read_tokens / (input_tokens + cache_read_tokens) × 100%`。
- **费用**：本地数据库不保存美元账单，默认按内置参考单价估算，可通过 `--init-pricing` 生成 `~/.config/modeltotal/pricing.json` 自由调整。
