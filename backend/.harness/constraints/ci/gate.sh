#!/usr/bin/env bash
# Harness CI 门禁（Bash 版，Linux/macOS/CI）
# 规范见 .harness/specs/conventions/README.md 的「门禁规则索引」：
# 单一门禁入口（Bash/PowerShell 包装只负责启动与透传退出码）、结果状态语义（SKIP 不等于 PASS）、门禁自测。
# 本脚本是后端唯一门禁实现；Makefile 的 verify/verify-strict 只是调用它的薄包装。
# 约束输出原则：只输出错误，全部通过时输出一行确认。
# 优雅降级：可选工具未安装时跳过并告警，不阻塞；
# 设 GATE_STRICT=1 后改为阻断（CI/发布流水线必须设，否则「没有运行」会被记成「通过」）。
#
# 用法：
#   .harness/constraints/ci/gate.sh            # 默认全跑 checks + integration + clinical
#   .harness/constraints/ci/gate.sh p0         # 仅跑 P0
#   .harness/constraints/ci/gate.sh p1         # 仅跑 P1
#   .harness/constraints/ci/gate.sh p2         # 仅跑 P2
#   .harness/constraints/ci/gate.sh selftest   # 门禁自身验证（注入违规样例，必须被检出）
#   GATE_STRICT=1 .harness/constraints/ci/gate.sh   # CI 模式：缺工具/被跳过即失败
set -uo pipefail

# Windows PowerShell 兼容：从 PowerShell 调用时 stdout fd 可能被劫持导致内建 echo 写入失败。
# 重新打开 stdout/stderr 到控制台，确保 echo/printf 正常工作。
if [ -t 0 ] && ! [ -t 1 ]; then
  exec 1>/dev/tty 2>/dev/tty
fi

# 切换到仓库根（go.mod 所在目录）
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
cd "$REPO_ROOT"

TIER="${1:-all}"
TIER="$(echo "$TIER" | tr '[:upper:]' '[:lower:]')"
FAILURES=0
WARNINGS=0

# has_tool 判断工具是否可用。
has_tool() { command -v "$1" >/dev/null 2>&1; }

# fail 记录一条门禁失败。
fail() {
  echo "✗ $1"
  [ -n "${2:-}" ] && echo "  FIX: $2"
  [ -n "${3:-}" ] && echo "  See: $3"
  FAILURES=$((FAILURES + 1))
}

# warn 记录一条降级告警（不阻塞）。
warn() {
  echo "⚠ $1"
  WARNINGS=$((WARNINGS + 1))
}

# CI/发布模式：GATE_STRICT=1 时，「被跳过」视为失败——没有运行的检查不得记成通过。
STRICT="${GATE_STRICT:-}"

# skipped 记录一条被跳过的检查：严格模式失败，本地降级为告警。
skipped() {
  if [ -n "$STRICT" ]; then
    fail "$1" "${2:-在 CI 环境安装齐全部工具后重试}"
  else
    warn "$1"
  fi
}

# require_tool 检查必需工具；缺失时按 skipped 处理并返回 1，调用方据此跳过检查。
require_tool() {
  has_tool "$1" && return 0
  skipped "$1 不可用，已跳过 $2" "${3:-安装 $1}"
  return 1
}

# capture_fail 跑一条命令，失败则记录并把 stderr 摘要写入失败条目。
# 用法: capture_fail "<检查名>" "<修复建议>" "<文档引用>" -- <cmd...>
capture_fail() {
  local name="$1" fix="$2" see="$3"; shift 3
  shift  # 跳过 "--"
  local out rc
  out="$("$@" 2>&1)"
  rc=$?
  if [ $rc -ne 0 ]; then
    fail "$name" "$fix" "$see"
    # 输出工具自身错误（只保留错误原则的例外：让 AI 看到 why）
    # 过滤：通过项、空行、go build cache 路径噪音（长串哈希路径）
    echo "$out" | grep -v -E '^(ok|PASS|\s*$)' | \
      grep -v -E '(golangci-lint[/\\][0-9a-f]{2}[/\\][0-9a-f]+-[ad]$|Sandbox Error|hit restricted|Hint: You can configure)' | \
      head -n 40 | sed 's/^/    /'
  fi
}

# ============================================================================
# P0 — 架构不变量 + 测试质量 + 静态分析（阻塞主干）
# ============================================================================
run_p0() {
  echo "==> P0: 架构不变量 / 测试质量 / 静态分析"

  capture_fail "BE-FILE-LINES 单文件行数检查失败" "按职责拆分超限文件" \
    "../scripts/check_file_lines.py" -- python3 ../scripts/check_file_lines.py backend

  # P0-1 构建必须通过
  capture_fail \
    "go build ./... 失败" \
    "修复编译错误后重试" \
    "AGENTS.md" \
    -- go build ./...

  # P0-2 go vet
  capture_fail \
    "go vet ./... 失败" \
    "修复 vet 报告的可疑构造" \
    ".golangci.yml govet" \
    -- go vet ./...

  # 单次执行架构、API 契约、单元与离线评测，同时收集覆盖率。
  local race=()
  if [ -n "${GATE_SKIP_RACE:-}" ] || [ "$(go env CGO_ENABLED)" != 1 ]; then
    skipped "未运行 race 检测" "清除 GATE_SKIP_RACE 并启用 CGO"
  else
    race=(-race)
  fi
  run_tests checks "${race[@]}" -cover ./internal/... ./tests ./tests/eval

  # P0-7 golangci-lint（含 AC-ARCH-06/08/10 + AC-SEC 安全规则）
  # 检测项：死代码（unused/staticcheck U1000）、魔法值（mnd）、
  #         错误未处理（errcheck）、过长函数（funlen）、安全漏洞（gosec）、
  #         禁用依赖（depguard）、import 排序（goimports）等
  if require_tool golangci-lint "P0-7 lint（含死代码/魔法值/安全规则）" \
    "运行 make tools"; then
    capture_fail "golangci-lint 失败" "修复 lint 报告" ".golangci.yml" -- golangci-lint run ./...
  fi
  if require_tool deadcode "全程序死代码扫描" "运行 make tools"; then
    local unused
    if ! unused="$(deadcode -test ./...)"; then
      fail "deadcode 执行失败"
    elif [ -n "$unused" ]; then
      fail "deadcode 发现不可达代码"
      printf '%s\n' "$unused"
    fi
  fi

  # P0-8 数据库结构/种子单一事实来源（schema.sql + seed.sql，内嵌，内容哈希幂等）
  # 保证新方案下文件存在且命名约定正确；不再使用 goose 编号迁移。
  local db_src=internal/di
  local ok=0
  if [ ! -f "$db_src/schema.sql" ]; then
    fail "缺少 schema.sql（数据库结构单一事实来源）" "新建 $db_src/schema.sql" "internal/di/"
    ok=1
  fi
  if [ ! -f "$db_src/seed.sql" ]; then
    fail "缺少 seed.sql（数据库种子单一事实来源）" "新建 $db_src/seed.sql" "internal/di/"
    ok=1
  fi
  if [ "$ok" -eq 0 ]; then
    # 幂等性抽查：schema.sql 必须包含可安全重放的幂等关键字，违反应视为书写缺陷。
    local name="${db_src}/schema.sql"
    if ! grep -qE 'IF NOT EXISTS|OR REPLACE|ON CONFLICT' "$name"; then
      fail "$name 未使用幂等 DDL（缺 IF NOT EXISTS/OR REPLACE/ON CONFLICT）" \
        "全部 DDL 需写成可安全重放形式" "$name"
    fi
    if [ -d migrations ]; then
      warn "migrations/（旧 goose 编号迁移）已弃用，迁移内容应并入 internal/di/schema.sql"
    fi
  fi
}

# ============================================================================
# P1 — 安全 + 规范（阻塞主干）
# ============================================================================
run_p1() {
  echo "==> P1: 安全 / 规范"

  # P1-1 govulncheck（依赖漏洞扫描）
  if require_tool govulncheck "P1-1 依赖漏洞扫描" \
    "运行 make tools"; then
    capture_fail \
      "govulncheck 漏洞检查未通过" \
      "检查漏洞库连接或升级报告中的受影响依赖" \
      "https://pkg.go.dev/golang.org/x/vuln/cmd/govulncheck" \
      -- govulncheck ./...
  fi

  if require_tool gofmt "格式检查"; then
    local fmt_out
    if ! fmt_out="$(gofmt -l .)"; then
      fail "gofmt 执行失败"
    elif [ -n "$fmt_out" ]; then
      fail "gofmt 发现未格式化文件" "运行 gofmt -w ."
      printf '%s\n' "$fmt_out"
    fi
  fi
}

run_tests() {
  local suite="$1"; shift
  require_tool python3 "Go 测试报告检查" || return
  go test -json -count=1 "$@" | python3 "$SCRIPT_DIR/check-tests.py" "$suite"
  local status=("${PIPESTATUS[@]}")
  if [ "${status[0]}" -ne 0 ]; then
    fail "$suite 测试执行失败"
  elif [ "${status[1]}" -eq 3 ]; then
    skipped "$suite 有用例跳过"
  elif [ "${status[1]}" -ne 0 ]; then
    fail "$suite 测试报告校验失败"
  fi
}

run_integration() {
  if [ -z "${SCHEMA_TEST_DSN:-}" ]; then
    skipped "数据库集成测试缺少 SCHEMA_TEST_DSN" "指定已初始化的独立测试库"
    return
  fi
  INTEGRATION_TEST_DSN="$SCHEMA_TEST_DSN" run_tests integration -tags=integration -race \
    ./internal/platform/postgres ./tests/integration ./tests/schema
  if require_tool redis-server "本机问答测试专属 Redis" "安装 redis-server"; then
    run_tests local-api -race -tags=e2e ./tests/e2e_api
  fi
}

run_clinical() {
  if [ -z "${HEALTH_EDU_RAG_LLM_API_KEY:-}" ] || [ -z "${HEALTH_EDU_RAG_LLM_BASE_URL:-}" ] ||
     [ -z "${HEALTH_EDU_RAG_LLM_CHAT_MODEL:-}" ]; then
    skipped "临床评测缺少模型密钥、地址或模型名" "按 README 配置 clinical 环境"
    return
  fi
  run_tests clinical -timeout=40m -tags=eval -run '^TestClinicalEvaluation$' ./tests/eval
}

run_p2() {
  echo "==> P2: 工程债 / 卫生"

  # P2-2 禁 TODO/FIXME 进生产代码（卫生）
  local todo_out
  todo_out="$(grep -rnE '(TODO|FIXME|XXX|HACK)' --include='*.go' --exclude='*_test.go' \
    --exclude-dir=testdata --exclude-dir=vendor internal/ cmd/)"
  if [ "$?" -gt 1 ]; then fail "生产代码卫生扫描失败"; fi
  todo_out="$(grep -v 'ponytail:' <<< "$todo_out")"
  if [ -n "$todo_out" ]; then
    warn "生产代码中存在 TODO/FIXME（P2 卫生，建议清理或转工单）"
    echo "$todo_out" | head -n 10 | sed 's/^/    /'
  fi

  # P2-3 禁外网 CDN / 硬编码内网绕过（卫生，仅扫描非测试 go 文件）
  # 必须排除 _test.go：测试夹具常用 cdn.example.com 之类的占位 URL 构造样例 HTML，
  # 不是生产代码的 CDN 依赖（与 P2-2 的 TODO 检查保持一致的排除口径）。
  local cdn_out
  cdn_out="$(grep -rnE 'https?://(cdn\.|unpkg\.|cdnjs\.)' --include='*.go' --exclude='*_test.go' \
    --exclude-dir=testdata --exclude-dir=vendor internal/ cmd/)"
  if [ "$?" -gt 1 ]; then fail "外网 CDN 扫描失败"; fi
  if [ -n "$cdn_out" ]; then
    fail "生产代码引用外网 CDN（P2 卫生）" "改为本地资源或经审核的白名单域名" "AGENTS.md"
    echo "$cdn_out" | head -n 10 | sed 's/^/    /'
  fi

  # P2-4 Doc Freshness（设计文档是否过期）
  if [ -d .harness/specs/design ]; then
    local stale_days=60 stale_files
    stale_files="$(find .harness/specs/design -name '*.md' -mtime +$stale_days)" || fail "文档扫描失败"
    if [ -n "$stale_files" ]; then
      warn "设计文档超过 ${stale_days} 天未更新，可能已与实现脱节（P2 卫生）"
      echo "$stale_files" | head -n 10 | sed 's/^/    /'
    fi
  fi

  # P2-5 git 卫生：禁止敏感文件入库（.env / 密钥 / 本地配置）
  # 必须经 require_tool：P2-5 是阻断项，git 缺失时静默跳过等于这道阻断从未执行。
  if require_tool git "P2-5/6 git 卫生检查（敏感文件 / 大文件）" "安装 git"; then
    # 从仓库根（而非 backend/）扫描：否则仓库根的 .env / docker-compose.yml 等不在扫描范围。
    local git_root
    git_root="$(git rev-parse --show-toplevel)" || { fail "无法定位 Git 仓库"; return; }
    local sensitive tracked
    tracked="$(git -C "$git_root" ls-files)" || { fail "读取 Git 索引失败"; return; }
    sensitive="$(grep -E '(^|/)(\.env[a-z0-9._-]*|.*\.pem|.*\.key|config\.local\.yaml|.*\.p12|.*\.pfx)$' <<< "$tracked" |
      grep -vE '(^|/)\.env\.(example|sample|template|dist)$')"
    if [ -n "$sensitive" ]; then
      fail "git 追踪了敏感文件（.env/密钥/本地配置）" "从索引移除（git rm --cached）并确保在 .gitignore" ".gitignore"
      echo "$sensitive" | head -n 10 | sed 's/^/    /'
    fi
    # P2-6 git 卫生：大文件（>5MB）入库警告
    local big
    big="$(git -C "$git_root" ls-files --stage | awk '{print $2, substr($0,index($0,"\t")+1)}' |
      git cat-file --batch-check='%(objectsize) %(rest)' | awk '$1 > 5242880 {print}')" || fail "检查 Git 文件大小失败"
    if [ -n "$big" ]; then
      warn "git 追踪了大文件（>5MB），建议改存对象存储或压缩"
      echo "$big" | head -n 10 | sed 's/^/    /'
    fi
  fi

}

# ============================================================================
# selftest — 门禁自身验证（注入违规样例，必须被检出且最终返回失败）
# 自检不接受降级：探针工具不可用即失败，否则「自检通过」本身会变成假绿灯。
# ============================================================================
run_selftest() {
  echo "==> selftest: 门禁自身验证"

  capture_fail "selftest: 单文件行数检查未通过" "核对扫描范围、阈值与豁免" \
    "../scripts/test_check_file_lines.py" -- python3 ../scripts/test_check_file_lines.py

  probe_tool() {
    has_tool "$1" && return 0
    fail "selftest 无法验证：$1 不可用" "安装 $1 后重跑；自检不接受降级"
    return 1
  }

  # pf / probe_fail：探针断言的独立计数器。
  # 多处探针会「记录后还原」主计数器（丢弃探针故意制造的内部失败）；若断言失败也用 fail()，
  # 就会被同一次还原吞掉——自检会在 GATE_STRICT=1 下打印 ✗ 却仍报通过（自检自身的假绿灯）。
  # 断言失败单独累计，全部还原完成后再一次性计入 FAILURES。
  local pf=0
  probe_fail() { fail "$1" "${2:-}"; pf=$((pf + 1)); }

  # 探针路径不用 local：EXIT trap 在函数返回后才执行，local 变量此时已出作用域，
  # cleanup 会拿到空值而删不掉故意违规的样例文件。
  probe_dir='internal/__gate_selftest__'
  probe_arch='internal/domain/auth/handler/__gate_selftest__.go'
  cleanup() { rm -rf "$probe_dir"; rm -f "$probe_arch"; }
  trap cleanup EXIT

  # S1 失败管道探针：子命令失败必须被记为门禁失败（防止 `|| true` 类假绿灯复活）
  local before="$FAILURES"
  { capture_fail "probe" "" "" -- false ; } >/dev/null 2>&1
  if [ "$FAILURES" -eq "$before" ]; then
    probe_fail "selftest: 失败退出码未被记为门禁失败" "检查 gate.sh 的 capture_fail 与管道写法"
  fi
  FAILURES="$before"

  probe_tool go || return 1

  # S2 go vet 探针：注入 printf 类型错误（vet 是 P0-2 的实际检查器）
  mkdir -p "$probe_dir"
  printf 'package gateselftest\n\nimport "fmt"\n\nfunc probe() { fmt.Printf("%%d", "not-a-number") }\n' > "$probe_dir/probe.go"
  local probe_output
  if probe_output="$(go vet "./$probe_dir/" 2>&1)" || [[ "$probe_output" != *"probe.go:"* ]]; then
    fail "selftest: go vet 未检出注入的 printf 类型错误" "检查 P0-2 go vet 是否被执行"
  fi
  rm -rf "$probe_dir"

  # S3 架构测试探针：注入 handler → repository 反向依赖（AC-ARCH-01）
  printf 'package handler\n\nimport _ "health-edu-rag/internal/domain/auth/repository"\n' > "$probe_arch"
  if probe_output="$(go test ./internal/harness/arch/ -run TestArch_HandlerMustNotDependOnRepository -count=1 2>&1)" ||
      [[ "$probe_output" != *"__gate_selftest__.go"* ]]; then
    fail "selftest: 架构测试未检出 handler → repository 反向依赖" "检查 internal/harness/arch/arch_test.go 的 AC-ARCH-01"
  fi

  # 即使包级 pass，单项 skip 也必须可见，空报告必须失败。
  probe_tool python3 || return 1
  local checker="$SCRIPT_DIR/check-tests.py"
  printf '%s\n' '{"Action":"skip","Test":"TestClinicalEvaluation"}' '{"Action":"pass"}' |
    python3 "$checker" clinical >/dev/null
  [ "$?" -eq 3 ] || fail "selftest: 未检测到用例跳过"
  if python3 "$checker" clinical </dev/null >/dev/null; then
    fail "selftest: 空测试报告被记为通过"
  fi

  # S4 降级语义探针：同一个「被跳过」在本地只能告警，在 GATE_STRICT 下必须失败。
  # 直接断言 skipped()/require_tool() 的分支，不嵌套跑整层——避免依赖服务是否已启动。
  # 「非严格→告警」的断言必须显式把 STRICT 置空：直接用外层 GATE_STRICT=1 会让 skipped()
  # 走严格分支，该断言必然失败（且会暴露为自检假绿灯）。
  local f0 w0
  f0="$FAILURES"; w0="$WARNINGS"
  STRICT=""
  skipped "selftest 降级探针" >/dev/null 2>&1
  if [ "$FAILURES" -ne "$f0" ] || [ "$WARNINGS" -ne $((w0 + 1)) ]; then
    probe_fail "selftest: 非严格模式下被跳过的检查未按告警处理" "检查 skipped() 的非严格分支"
  fi
  FAILURES="$f0"; WARNINGS="$w0"

  STRICT=1
  f0="$FAILURES"
  skipped "selftest 严格探针" >/dev/null 2>&1
  if [ "$FAILURES" -ne $((f0 + 1)) ]; then
    probe_fail "selftest: 严格模式下被跳过的检查未记为失败" "检查 skipped() 的 GATE_STRICT 分支"
  fi
  FAILURES="$f0"; WARNINGS="$w0"

  STRICT=""
  f0="$FAILURES"; w0="$WARNINGS"
  if require_tool '__gate_selftest_missing_tool__' "探针" >/dev/null 2>&1; then
    probe_fail "selftest: require_tool 对不存在的工具返回成功" "检查 require_tool 的 has_tool 分支"
  fi
  if [ "$WARNINGS" -ne $((w0 + 1)) ]; then
    probe_fail "selftest: require_tool 在工具缺失时未记告警" "检查 require_tool 的 skipped 分支"
  fi
  FAILURES="$f0"; WARNINGS="$w0"; STRICT="${GATE_STRICT:-}"

  FAILURES=$((FAILURES + pf))
}

# ============================================================================
# 主流程
# ============================================================================
case "$TIER" in
  p0) run_p0 ;;
  p1) run_p1 ;;
  p2) run_p2 ;;
  selftest) run_selftest ;;
  integration) run_integration ;;
  clinical) run_clinical ;;
  checks|all)
    run_p0
    run_p1
    run_p2
    if [ "$TIER" = all ]; then
      run_integration
      run_clinical
    fi
    ;;
  *)
    echo "用法: $0 [p0|p1|p2|checks|integration|clinical|selftest|all]" >&2
    exit 2
    ;;
esac

echo ""
if [ "$FAILURES" -gt 0 ]; then
  echo "✗ Harness 门禁失败：$FAILURES 项失败，$WARNINGS 项告警"
  exit 1
fi
if [ "$WARNINGS" -gt 0 ]; then
  echo "⚠ Harness 门禁通过（含 $WARNINGS 项非阻塞告警）"
  exit 0
fi
echo "All checks passed"
exit 0
