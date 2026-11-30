#!/usr/bin/env bash
# Start Polypus via process-compose (standalone stack).
set -euo pipefail

POLYPUS_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$POLYPUS_DIR"

if ! command -v process-compose >/dev/null 2>&1; then
  echo "process-compose not found; install: https://f1bonacc1.github.io/process-compose/installation/" >&2
  echo "  macOS: brew install process-compose" >&2
  exit 1
fi

PARENT_MONOREPO_ROOT=""
# Nested as providers/polypus → ../..; standalone sibling stacks → ../cr-case or ../cr-case-intake.
for _polypus_parent_candidate in \
  "$(cd "$POLYPUS_DIR/../.." && pwd)" \
  "$(cd "$POLYPUS_DIR/../cr-case" 2>/dev/null && pwd)" \
  "$(cd "$POLYPUS_DIR/../cr-case-intake" 2>/dev/null && pwd)"; do
  if [[ -n "$_polypus_parent_candidate" && -f "$_polypus_parent_candidate/stack/.env.example" ]]; then
    PARENT_MONOREPO_ROOT="$_polypus_parent_candidate"
    break
  fi
done
unset _polypus_parent_candidate

if [[ -n "$PARENT_MONOREPO_ROOT" && -f "$PARENT_MONOREPO_ROOT/stack/.env" ]]; then
  set -a
  # shellcheck source=/dev/null
  source "$PARENT_MONOREPO_ROOT/stack/.env"
  set +a
elif [[ -f "$POLYPUS_DIR/.env" ]]; then
  set -a
  # shellcheck source=/dev/null
  source "$POLYPUS_DIR/.env"
  set +a
fi

# shellcheck source=/dev/null
source "$POLYPUS_DIR/ports.env"

if [[ -f "$POLYPUS_DIR/images.env" ]]; then
  set -a
  # shellcheck source=/dev/null
  source "$POLYPUS_DIR/images.env"
  set +a
fi

export POLYPUS_DIR
export POLYPUS_ROOT="$POLYPUS_DIR"
export PARENT_MONOREPO_ROOT
export POLYPUS_HOST="${POLYPUS_HOST:-127.0.0.1}"
export POLYPUS_PORT="${POLYPUS_PORT:-1320}"
export POLYPUS_MLX_HOST="${POLYPUS_MLX_HOST:-127.0.0.1}"
export POLYPUS_MLX_PORT="${POLYPUS_MLX_PORT:-1322}"
export POLYPUS_SWITCHYARD_HOST="${POLYPUS_SWITCHYARD_HOST:-127.0.0.1}"
export POLYPUS_SWITCHYARD_PORT="${POLYPUS_SWITCHYARD_PORT:-4000}"
export POLYPUS_CONFIG="${POLYPUS_CONFIG:-}"
export POLYPUS_BACKEND_URL="${POLYPUS_BACKEND_URL:-}"
export PHOENIX_PORT="${PHOENIX_PORT:-6006}"
# Phoenix default project retention (0 is infinite; Phoenix vendor default is 0).
export PHOENIX_DEFAULT_RETENTION_POLICY_DAYS="${PHOENIX_DEFAULT_RETENTION_POLICY_DAYS:-1}"
export HYPERDX_PORT="${HYPERDX_PORT:-8080}"
export OTELCOL_OTLP_GRPC_PORT="${OTELCOL_OTLP_GRPC_PORT:-4317}"
export OTELCOL_OTLP_HTTP_PORT="${OTELCOL_OTLP_HTTP_PORT:-4318}"
export OTELCOL_HEALTH_PORT="${OTELCOL_HEALTH_PORT:-13133}"
# ClickStack OTel table TTL (custom exporter yaml cannot override the built-in clickhouse exporter).
export HYPERDX_OTEL_EXPORTER_TABLES_TTL="${HYPERDX_OTEL_EXPORTER_TABLES_TTL:-1h}"
# false by default; set true once to rewrite existing otel_* table TTL metadata.
export HYPERDX_OTEL_EXPORTER_RECONCILE_TABLE_TTL="${HYPERDX_OTEL_EXPORTER_RECONCILE_TABLE_TTL:-false}"

# Machine-wide config: ~/.config/polypus/config.yaml (XDG_CONFIG_HOME when set).
if [[ -z "$POLYPUS_CONFIG" ]]; then
  if [[ -n "${XDG_CONFIG_HOME:-}" ]]; then
    _polypus_home_cfg="${XDG_CONFIG_HOME}/polypus/config.yaml"
  else
    _polypus_home_cfg="${HOME}/.config/polypus/config.yaml"
  fi
  if [[ -f "$_polypus_home_cfg" ]]; then
    export POLYPUS_CONFIG="$_polypus_home_cfg"
  elif [[ -f "$POLYPUS_DIR/config.yaml" ]]; then
    export POLYPUS_CONFIG="$POLYPUS_DIR/config.yaml"
  elif [[ -n "${CF_AI_API_KEY:-}" ]]; then
    if [[ -f "$POLYPUS_DIR/config.cloud.yaml" ]]; then
      export POLYPUS_CONFIG="$POLYPUS_DIR/config.cloud.yaml"
    else
      export POLYPUS_CONFIG="$POLYPUS_DIR/config.cloud.yaml.example"
    fi
  fi
  unset _polypus_home_cfg
fi

POLYPUS_BIN=""
if [[ -x "$POLYPUS_DIR/bin/polypus" ]]; then
  POLYPUS_BIN="$POLYPUS_DIR/bin/polypus"
elif [[ -n "$PARENT_MONOREPO_ROOT" && -x "$PARENT_MONOREPO_ROOT/bin/polypus" ]]; then
  POLYPUS_BIN="$PARENT_MONOREPO_ROOT/bin/polypus"
fi
if [[ -z "$POLYPUS_BIN" ]]; then
  echo "missing polypus binary; run: go tool task build" >&2
  exit 1
fi
export POLYPUS_BIN

NAMESPACES=(core)

ENABLE_SWITCHYARD="${POLYPUS_SWITCHYARD:-1}"
if [[ "$ENABLE_SWITCHYARD" == "1" ]]; then
  NAMESPACES+=(switchyard)
fi

ENABLE_MLX="${POLYPUS_ENABLE_MLX:-}"
if [[ -z "$ENABLE_MLX" ]]; then
  # Config processes.mlx is the source of truth. Only an explicit "on" starts
  # MLX: an unset key (exit 3) or a failed lookup leaves it off.
  _cfg_mlx=""
  _cfg_mlx_err="$(mktemp)"
  set +e
  _cfg_mlx="$("$POLYPUS_BIN" processes --print mlx 2>"$_cfg_mlx_err")"
  _cfg_mlx_rc=$?
  set -e
  if [[ "$_cfg_mlx_rc" -eq 0 && ( "$_cfg_mlx" == "0" || "$_cfg_mlx" == "1" ) ]]; then
    ENABLE_MLX="$_cfg_mlx"
  else
    ENABLE_MLX=0
    if [[ "$_cfg_mlx_rc" -ne 3 ]]; then
      echo "WARN: polypus processes --print mlx gave no 0/1 answer (exit ${_cfg_mlx_rc}); MLX stays off this run." >&2
      cat "$_cfg_mlx_err" >&2
    fi
  fi
  rm -f "$_cfg_mlx_err"
  unset _cfg_mlx _cfg_mlx_rc _cfg_mlx_err
fi

if [[ "$ENABLE_MLX" == "1" ]]; then
  if [[ ! -d "$POLYPUS_DIR/backends/mlx/.venv" ]]; then
    echo "missing MLX venv; run: go tool task mlx-sync" >&2
    exit 1
  fi
  NAMESPACES+=(mlx)
  if [[ -z "$POLYPUS_BACKEND_URL" ]]; then
    export POLYPUS_BACKEND_URL="http://${POLYPUS_MLX_HOST}:${POLYPUS_MLX_PORT}"
  fi
fi

# Timed Docker preflight (once). Bare `docker info` can hang for minutes when the
# CLI is installed but the daemon is stopped or still starting.
_polypus_docker_probe() {
  local timeout_s="${POLYPUS_DOCKER_PROBE_TIMEOUT:-3}"
  if command -v timeout >/dev/null 2>&1; then
    timeout "$timeout_s" docker info >/dev/null 2>&1
    return $?
  fi
  if command -v gtimeout >/dev/null 2>&1; then
    gtimeout "$timeout_s" docker info >/dev/null 2>&1
    return $?
  fi
  docker info >/dev/null 2>&1 &
  local pid=$!
  local end=$((SECONDS + timeout_s))
  while kill -0 "$pid" 2>/dev/null; do
    if (( SECONDS >= end )); then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
      return 124
    fi
    sleep 0.1
  done
  wait "$pid"
}

_polypus_docker_ok() {
  if [[ -n "${_POLYPUS_DOCKER_OK:-}" ]]; then
    [[ "$_POLYPUS_DOCKER_OK" == "1" ]]
    return
  fi
  _POLYPUS_DOCKER_OK=0
  if ! command -v docker >/dev/null 2>&1; then
    return 1
  fi
  local timeout_s="${POLYPUS_DOCKER_PROBE_TIMEOUT:-3}"
  local rc=0
  echo "Preflight: Docker probe (${timeout_s}s timeout)..." >&2
  set +e
  _polypus_docker_probe
  rc=$?
  set -e
  if [[ "$rc" -eq 0 ]]; then
    _POLYPUS_DOCKER_OK=1
    return 0
  fi
  if [[ "$rc" -eq 124 ]]; then
    echo "WARN: Docker probe timed out after ${timeout_s}s (daemon not ready?)." >&2
  fi
  return 1
}

_polypus_confirm_continue_without_docker() {
  local wanted=()
  [[ "${1:-}" == "1" ]] && wanted+=("Phoenix")
  [[ "${2:-}" == "1" ]] && wanted+=("HyperDX")
  local joined=""
  case "${#wanted[@]}" in
    1) joined="${wanted[0]}" ;;
    2) joined="${wanted[0]} and ${wanted[1]}" ;;
    *) joined="observability containers" ;;
  esac

  echo "" >&2
  echo "Docker is down (or not ready), so ${joined} cannot start." >&2
  echo "The gateway can still run without those observability containers." >&2

  if [[ "${POLYPUS_DOCKER_CONTINUE:-}" == "1" ]]; then
    echo "Continuing without ${joined} (POLYPUS_DOCKER_CONTINUE=1)." >&2
    return 0
  fi
  if ! [[ -t 0 ]]; then
    echo "No TTY for confirm. Start Docker, set POLYPUS_PHOENIX=0 / POLYPUS_HYPERDX=0, or POLYPUS_DOCKER_CONTINUE=1 to skip." >&2
    exit 1
  fi

  local ans=""
  read -r -p "Continue without ${joined}? [y/N] " ans
  case "${ans}" in
    y|Y|yes|YES)
      return 0
      ;;
    *)
      echo "Aborted. Start Docker Desktop, then rerun go tool task serve." >&2
      exit 1
      ;;
  esac
}

ENABLE_PHOENIX="${POLYPUS_PHOENIX:-1}"
ENABLE_HYPERDX="${POLYPUS_HYPERDX:-1}"
if [[ "$ENABLE_PHOENIX" == "1" || "$ENABLE_HYPERDX" == "1" ]]; then
  if _polypus_docker_ok; then
    [[ "$ENABLE_PHOENIX" == "1" ]] && NAMESPACES+=(obs)
    [[ "$ENABLE_HYPERDX" == "1" ]] && NAMESPACES+=(hyperdx)
    if [[ "$ENABLE_PHOENIX" == "1" && "$ENABLE_HYPERDX" == "1" ]]; then
      NAMESPACES+=(otelcol)
      export POLYPUS_OTLP_ENDPOINT="${POLYPUS_OTLP_ENDPOINT:-http://127.0.0.1:${OTELCOL_OTLP_GRPC_PORT}}"
    fi
    if [[ "$ENABLE_PHOENIX" == "1" ]]; then
      export PHOENIX_BASE_URL="${PHOENIX_BASE_URL:-http://127.0.0.1:${PHOENIX_PORT}}"
    fi
  else
    _polypus_confirm_continue_without_docker "$ENABLE_PHOENIX" "$ENABLE_HYPERDX"
    echo "Skipping observability containers this run." >&2
  fi
fi

chmod +x "$POLYPUS_DIR/scripts/"*.sh "$POLYPUS_DIR/backends/mlx/scripts/"*.sh 2>/dev/null || true

# Runtime state: ~/.local/state/polypus (XDG_STATE_HOME when set).
if [[ -z "${PROCESS_COMPOSE_POLYPUS_SOCK:-}" ]]; then
  if [[ -n "${XDG_STATE_HOME:-}" ]]; then
    _polypus_state="${XDG_STATE_HOME}/polypus"
  else
    _polypus_state="${HOME}/.local/state/polypus"
  fi
  mkdir -p "$_polypus_state"
  export PROCESS_COMPOSE_POLYPUS_SOCK="${_polypus_state}/process-compose.sock"
  unset _polypus_state
else
  mkdir -p "$(dirname "$PROCESS_COMPOSE_POLYPUS_SOCK")"
fi
SOCK="$PROCESS_COMPOSE_POLYPUS_SOCK"

NS_FLAGS=()
for ns in "${NAMESPACES[@]}"; do
  NS_FLAGS+=(-n "$ns")
done

echo "Polypus gateway: http://${POLYPUS_HOST}:${POLYPUS_PORT}/  namespaces: ${NAMESPACES[*]}"
if [[ " ${NAMESPACES[*]} " == *" obs "* ]]; then
  echo "Phoenix UI: http://127.0.0.1:${PHOENIX_PORT}/ (OpenInference via otelcol fan-out)"
fi
if [[ " ${NAMESPACES[*]} " == *" hyperdx "* ]]; then
  echo "HyperDX UI: http://127.0.0.1:${HYPERDX_PORT}/ (all traces via otelcol fan-out)"
fi
if [[ " ${NAMESPACES[*]} " == *" otelcol "* ]]; then
  echo "OTLP ingest: gRPC 127.0.0.1:${OTELCOL_OTLP_GRPC_PORT}  HTTP 127.0.0.1:${OTELCOL_OTLP_HTTP_PORT}"
fi
# TUI has no control API (--no-server). Detached -D must keep the unix-socket
# API so the ready check and serve-down can connect. Do not bind TCP 8080:
# that port is HyperDX. Strip a forwarded --no-server so -D cannot disable
# the socket. PC_NO_SERVER would also disable it.
DETACHED=0
PC_ARGS=()
for arg in "$@"; do
  case "$arg" in
    -D|--detached)
      DETACHED=1
      PC_ARGS+=("$arg")
      ;;
    --no-server)
      ;;
    *)
      PC_ARGS+=("$arg")
      ;;
  esac
done

UP=(
  process-compose up
  --config "$POLYPUS_DIR/process-compose.yaml"
  --shortcuts "$POLYPUS_DIR/process-compose-shortcuts.yaml"
)
if [[ "$DETACHED" -eq 1 ]]; then
  unset PC_NO_SERVER || true
  echo "process-compose detached (this project only); go tool task serve-down to stop."
else
  UP+=(--no-server)
  echo "process-compose TUI (this project only); 0 quit."
fi
UP+=(-U -u "$SOCK")
UP+=("${NS_FLAGS[@]}")
UP+=("${PC_ARGS[@]}")
exec "${UP[@]}"
