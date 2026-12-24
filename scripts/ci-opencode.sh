#!/usr/bin/env bash
set -euo pipefail

state="${RUNNER_TEMP:?RUNNER_TEMP is required}/ethos-opencode"
root=$(git rev-parse --show-toplevel)
workspace=$(dirname "$root")
export HOME="$state/home"
export XDG_CONFIG_HOME="$HOME/.config" XDG_CACHE_HOME="$HOME/.cache"
export XDG_DATA_HOME="$HOME/.local/share" XDG_STATE_HOME="$HOME/.local/state"
export XDG_RUNTIME_DIR="$state/runtime" TMPDIR="$state/tmp"
export PATH="$state/bin:$HOME/.local/bin:$PATH"
export UV_PYTHON=3.13.12

fetch_sibling() {
  local repo=$1 revision=$2 dir="$workspace/$1"
  git init --quiet "$dir"
  git -C "$dir" fetch --quiet --depth=1 "https://github.com/punt-labs/$repo.git" "$revision"
  git -C "$dir" checkout --quiet --detach FETCH_HEAD
}

install_nightly() {
  install -d -m 700 "$state/bin" "$HOME" "$XDG_RUNTIME_DIR" "$TMPDIR"
  sudo apt-get update -qq
  sudo apt-get install -y --no-install-recommends bison build-essential direnv espeak-ng ffmpeg flex libgl1 libgl1-mesa-dri mpv xauth xvfb

  local archive="$state/opencode-linux-x64.tar.gz"
  curl -fsSL --retry 3 -o "$archive" https://github.com/anomalyco/opencode/releases/download/v2.2.5/opencode-linux-x64.tar.gz
  printf '%s  %s\n' 09f44302c10fd036912f59c81fd1aef5df45dd06f649197f9dfc9bbe2a79614e "$archive" | sha256sum --check
  tar -xzf "$archive" -C "$state/bin" opencode
  opencode --version

  fetch_sibling prfaq 85fa8e3b009c2fecfb9859ace7d8bb0bca0ce708
  fetch_sibling z-spec dc3fec3d94ba7d6706b2626f38f447dcc6e7c5e7
  fetch_sibling punt-kit 0c901753e73eab5b340ea01d3b584adfe86988f6
  fetch_sibling beadle 02c64874215a1cbd9c091d38093e0478de237f6b

  uv python install "$UV_PYTHON"
  # punt-kit 0.20.0 builds typer's private TypeDescriptor, whose constructor
  # gained a required argument in typer 0.29.5; with it every punt command
  # crashes on import. Drop this pin once punt-kit releases its own (PL-2368).
  uv tool install --no-build 'punt-kit==0.20.0' --with 'typer==0.29.4'
  uv tool install 'punt-vox==5.1.0'
  uv tool install 'punt-lux[display]==0.33.1'
  # tokenizers 1.0 removed Tokenizer.enable_padding, which quarry 3.9.1 calls
  # at startup, so quarryd dies and quarry.status has no index/store rows.
  # quarry's install.sh pins 0.23.3 too; no quarry release caps it yet.
  uv tool install --no-build 'punt-quarry==3.9.1' --with 'tokenizers==0.23.3'
  sh "$workspace/z-spec/install.sh" --no-plugin

  GOBIN="$state/bin" go install golang.org/x/tools/gopls@v0.21.1
  (
    cd "$workspace/beadle"
    go build -o "$state/bin/beadle-email" ./cmd/beadle-email
    install -D "$root/scripts/testdata/opencode-nightly-imap/imap_test.go" internal/nightlyimap/imap_test.go
    go test -c -o "$state/bin/nightly-imap" ./internal/nightlyimap
  )

  direnv allow "$root"
}

# await_ready polls "$@" every 0.1 s, up to $attempts times, until it succeeds.
# It gives up at once when $pid (the daemon being waited for) has exited.
await_ready() {
  local message=$1 pid=$2 attempts=$3
  shift 3
  local attempt
  for ((attempt = 0; attempt < attempts; attempt++)); do
    "$@" && return 0
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.1
  done
  echo "::error::$message" >&2
  return 1
}

address_ready() { [[ -s "$1" ]]; }

await_address() {
  local address_file=$1 pid=$2
  await_ready "Could not start the local Nightly IMAP fixture" "$pid" 100 address_ready "$address_file"
}

# OpenCode marks a remote MCP server `failed` if it connects before the daemon
# binds, and opencode_live.py does not retry that state, so the port must be
# open before `opencode service start`.
port_open() { (exec 3<>"/dev/tcp/$1/$2") 2>/dev/null; }

# await_port HOST PORT PID NAME LOG... waits up to 30 s; on timeout it prints
# the daemon logs, then fails with an ::error:: line naming NAME.
await_port() {
  local host=$1 port=$2 pid=$3 name=$4 log
  shift 4
  await_ready "Timed out waiting for $name to listen on $host:$port" "$pid" "${AWAIT_PORT_ATTEMPTS:-300}" port_open "$host" "$port" && return 0
  for log in "$@"; do
    echo "::group::$name log: $log" >&2
    cat "$log" >&2 || true
    echo "::endgroup::" >&2
  done
  return 1
}

run_smoke() {
  : "${OPENAI_API_KEY:?Set the OPENAI_API_KEY Actions secret}"
  : "${CONTEXT7_API_KEY:?Set the CONTEXT7_API_KEY Actions secret}"
  umask 077
  python3 -B scripts/opencode.py prepare-nightly
  export NIGHTLY_IMAP_ADDR_FILE="$state/imap-address"
  export BEADLE_IMAP_PASSWORD=nightly-fixture

  export NIGHTLY_VOX_DIR="$state/vox"
  export NIGHTLY_VOX_BIN
  NIGHTLY_VOX_BIN=$(command -v vox)
  mkdir -p "$NIGHTLY_VOX_DIR/.punt-labs/vox" "$state/wrappers"
  printf '%s\n' '---' 'provider: espeak' 'notify: "n"' 'speak: "n"' '---' >"$NIGHTLY_VOX_DIR/.punt-labs/vox/vox.md"
  cat >"$state/wrappers/vox" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
cd "$NIGHTLY_VOX_DIR"
exec "$NIGHTLY_VOX_BIN" "$@"
EOF
  chmod +x "$state/wrappers/vox"
  export PATH="$state/wrappers:$PATH"
  trap 'opencode service stop >/dev/null 2>&1 || true; jobs -pr | xargs -r kill' EXIT

  # Do not pass the live credentials to local daemons.
  local -a local_env=(env -u OPENAI_API_KEY -u CONTEXT7_API_KEY)
  "${local_env[@]}" nightly-imap -test.run '^TestServeNightlyIMAP$' -test.timeout=0 >"$state/imap.log" 2>&1 &
  await_address "$NIGHTLY_IMAP_ADDR_FILE" "$!"
  local address
  address=$(<"$NIGHTLY_IMAP_ADDR_FILE")
  [[ "$address" =~ ^127\.0\.0\.1:([0-9]+)$ ]]
  mkdir -p "$HOME/.punt-labs/ethos/identities" "$HOME/.punt-labs/beadle"
  printf 'handle: claude\nname: Nightly Fixture\nemail: nightly@example.com\n' >"$HOME/.punt-labs/ethos/identities/claude.yaml"
  jq -n --argjson port "${BASH_REMATCH[1]}" '{
    imap_host: "127.0.0.1", imap_port: $port, imap_user: "nightly@example.com",
    from_address: "nightly@example.com", poll_interval: "1m", telemetry_disabled: true
  }' >"$HOME/.punt-labs/beadle/email.json"

  export VOXD_PORT=18421
  "${local_env[@]}" voxd --port "$VOXD_PORT" >"$state/vox.log" 2>&1 &
  "${local_env[@]}" quarryd --port 0 >"$state/quarry.log" 2>&1 &
  "${local_env[@]}" luxd-hub >"$state/lux.log" 2>&1 &
  local lux_pid=$!
  "${local_env[@]}" env LIBGL_ALWAYS_SOFTWARE=1 xvfb-run -a luxd-display >"$state/lux-display.log" 2>&1 &
  await_port 127.0.0.1 8430 "$lux_pid" lux "$state/lux.log" "$state/lux-display.log"

  opencode service start
  python3 -B scripts/opencode.py smoke --nightly
}

case "${1:-}" in
  install) install_nightly ;;
  smoke) run_smoke ;;
  *) echo "usage: $0 {install|smoke}" >&2; exit 2 ;;
esac
