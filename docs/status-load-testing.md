# 状态接口压测

测试 `/api/status` 的缓存读路径。`--staging` 使用 4 台模拟设备和与正常模式相同的查询 handler；它不代表真实设备规模、生产公网延迟或最大容量。压测不需要真实配置、Cookie 或 Redis。

## 在独立测试机复现

准备包含本项目 `charger` 二进制的本地 Docker 镜像，以及与镜像架构一致的 k6 可执行文件（历史测试使用 Linux amd64、k6 v0.57.0）。`K6_BIN` 必须是绝对路径。**不要在承载生产流量的宿主机运行耐久或短时高负载档位。**

```bash
# 先修改为实际路径；从项目根目录执行。
export K6_BIN=/absolute/path/to/k6
export IMAGE=gzu-charger:docker-v6
export TEST_PROFILE=smoke  # 先做冒烟，再指定 endurance 或 burst

bash <<'SH'
set -euo pipefail
case "$K6_BIN" in /*) ;; *) echo 'K6_BIN 必须是绝对路径' >&2; exit 1 ;; esac
test -f "$K6_BIN" && test -x "$K6_BIN"
test -f docs/status-load-test.js
case "${TEST_PROFILE:-smoke}" in
  smoke|endurance|burst) ;;
  *) echo '无效的 TEST_PROFILE' >&2; exit 1 ;;
esac
cid=$(docker run -d --rm --pull never --network none \
  --cpus 1 --memory 1g --memory-swap 1g --pids-limit 64 \
  --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp:rw,nosuid,nodev,size=16m,mode=1777 \
  -e XDG_CONFIG_HOME=/tmp -e GOMAXPROCS=1 -e CHARGER_REDIS_URL= \
  --mount "type=bind,src=$K6_BIN,dst=/usr/local/bin/k6,readonly" \
  --entrypoint /bin/sh "$IMAGE" \
  -c 'exec timeout -k 5 330 /usr/local/bin/charger --staging')
trap 'docker rm -f "$cid" >/dev/null 2>&1 || true' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

docker exec "$cid" sh -c 'for i in 1 2 3; do
  wget -q -T 2 -O - --header="X-Local-Query: 1" http://127.0.0.1:18767/api/status && exit 0
  sleep 1
done; exit 1' >/dev/null

docker exec -i -e K6_NO_USAGE_REPORT=true -e "TEST_PROFILE=${TEST_PROFILE:-smoke}" \
  "$cid" /usr/local/bin/k6 run --quiet - < docs/status-load-test.js
SH
```

容器不发布端口，并禁用外部网络。服务和 k6 **共享** 1 核 / 1 GiB，通信仅走容器内回环；如需测服务上限，请在独立测试环境分离发压端与被测服务，分别监控资源。

| 档位 | 目标速率 | 时长 | 用途 |
|---|---:|---:|---|
| `smoke` | 5 RPS | 10 秒 | 验证脚本和接口可用 |
| `endurance` | 300 RPS | 5 分钟 | 核对持续吞吐及每分钟 P95/P99 |
| `burst` | 400 RPS | 35 秒 | 验证短时吞吐 |

通过条件：P95 < 50 ms、HTTP 错误率为 0、响应校验全部通过、丢弃迭代为 0。脚本通过 `X-Status-Cache` 记录本地缓存命中率；未发出的迭代是发压侧指标，不算 HTTP 请求失败，但会使测试不通过。

## 已记录结果

下表来自归档前的手动 k6 测试，配置与上述口径相同：Linux amd64，4 台模拟设备，Redis 禁用，容器回环且共用 1 核 / 1 GiB。它们不是将脚本入库后重新运行所得的结果。

| 场景 | 实际速率 | 请求数 | P95 / P99 | HTTP 失败 / 丢弃 | 结果 |
|---|---:|---:|---:|---:|---|
| 300 RPS，5 分钟 | 300.00 RPS | 90,001 | 1.11 / 4.80 ms | 0 / 0 | 通过，缓存命中率 99.98% |
| 400 RPS，35 秒 | 399.94 RPS | 14,002 | 1.12 / 6.42 ms | 0 / 0 | 通过，缓存命中率 99.99% |
| 400 RPS，尝试 5 分钟 | 399.91 RPS | 22,392 | 1.32 / 7.77 ms | 0 / 4 | 约 56 秒后因丢弃阈值停测 |

400 RPS 短测通过不等于耐久通过；共享配额下的丢弃也不足以定位服务端瓶颈。100 台模拟设备的缓存命中与快照序列化对照是[独立 Go 微基准](status-cache-benchmark.txt)，不与本表的 HTTP 压测混用。

## 离线故障回归

吞吐测试只覆盖模拟数据的读路径，不能证明上游故障处理正确。以下 Go 用例使用本机模拟上游或内存数据；它们不读取生产配置，也不请求真实平台。

```bash
go test -run '^(TestRateLimitStopsOtherSlotsButKeepsInFlightRead|TestRoundDeadlinePreservesPartialReadAndFailureStreak|TestReliabilityFreshnessBoundaryAndUniqueCoverage)$' -count=1 ./internal/monitor
```

- **上游限流（429）**：一条请求返回 `Retry-After`，另一条已发出的请求仍可完成。验证不再追加采集请求；`/api/status` 返回只包含有效设备的汇总，重复查询命中本地缓存；`/livez` 返回 200，而 `/readyz` 因只有 1/4 设备有新鲜数据返回 503。查询和探针不会再次请求上游。
- **采集超时**：分别模拟上游未返回响应头和只返回部分响应体，验证已完成的结果仍能发布，超时设备与未发出请求的设备分别标记为失败和延后。
- **数据过期**：验证设备在新鲜度边界准时失效，过期数据不计入实时汇总，且重叠分组不会重复计入就绪覆盖率。
