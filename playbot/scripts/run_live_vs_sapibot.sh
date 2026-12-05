#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLAYBOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
REPO_ROOT="$(cd "$PLAYBOT_DIR/.." && pwd)"
SAPIBOT_BIN_DIR="$REPO_ROOT/bot/bin"
LOG_DIR="$PLAYBOT_DIR/live_eval_logs"
mkdir -p "$LOG_DIR" "$SAPIBOT_BIN_DIR"

BASE="${SERVER_URL:-http://localhost:8080}"
SECRET="${ADMIN_SECRET:-changeme-local}"
PLAYING_TICKS="${PLAYING_TICKS:-500}"
TICK_MS="${TICK_MS:-500}"
ROUND_SEC="${ROUND_SEC:-4}"
STARTING_BALANCE="${STARTING_BALANCE:-100000}"
MAP_IDS="${MAP_IDS:-2 18 10}"
LOBBY_TIMEOUT_SEC="${LOBBY_TIMEOUT_SEC:-25}"
CURL_OPTS=(--silent --show-error --fail --connect-timeout 5 --max-time 15)

echo "Building playbot and sapibot binaries inside project..."
(cd "$PLAYBOT_DIR" && go build -o "$PLAYBOT_DIR/bot" ./cmd/bot)
(cd "$REPO_ROOT/bot" && \
  go build -o "$SAPIBOT_BIN_DIR/bot" ./cmd/bot && \
  go build -o "$SAPIBOT_BIN_DIR/bot-greedy" ./cmd/bot-greedy && \
  go build -o "$SAPIBOT_BIN_DIR/bot-longterm" ./cmd/bot-longterm && \
  go build -o "$SAPIBOT_BIN_DIR/bot-monopolist" ./cmd/bot-monopolist && \
  go build -o "$SAPIBOT_BIN_DIR/bot-shortterm" ./cmd/bot-shortterm && \
  go build -o "$SAPIBOT_BIN_DIR/bot-sniper" ./cmd/bot-sniper)

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  PIDS=()
}
trap cleanup EXIT

run_one_map() {
  local map_id="$1"
  echo ""
  echo "=================================================================="
  echo "Running Map ID=$map_id | playingTicks=$PLAYING_TICKS | tickMs=$TICK_MS | roundSec=$ROUND_SEC | SEQUENTIAL"
  echo "=================================================================="

  # Cancel any active game and reset
  local active_id
  active_id=$(curl "${CURL_OPTS[@]}" "$BASE/admin/status" -H "X-Admin-Secret: $SECRET" | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('gameId') or '')")
  if [ -n "$active_id" ]; then
    curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/$active_id/cancel" -H "X-Admin-Secret: $SECRET" >/dev/null || true
    sleep 0.5
  fi
  curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/reset" -H "X-Admin-Secret: $SECRET" >/dev/null
  sleep 0.5

  # Select the 8 local seeded teams
  local team_ids
  team_ids=$(curl "${CURL_OPTS[@]}" "$BASE/admin/teams" -H "X-Admin-Secret: $SECRET" | python3 -c "
import sys, json
wanted = {'Team Alpha', 'Team Beta', 'Team Gamma', 'Team Delta', 'Team Epsilon', 'Team Zeta', 'Team Eta', 'Team Theta'}
teams = json.load(sys.stdin)
ids = [t['id'] for t in teams if t.get('name') in wanted]
print(json.dumps(ids))
")

  local init_resp
  init_resp=$(curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/init" \
    -H "X-Admin-Secret: $SECRET" \
    -H "Content-Type: application/json" \
    -d "{
      \"name\": \"LiveEval Map${map_id} ${PLAYING_TICKS}t\",
      \"mapId\": $map_id,
      \"tickIntervalMs\": $TICK_MS,
      \"playingTicks\": $PLAYING_TICKS,
      \"auctionRoundDurationSeconds\": $ROUND_SEC,
      \"auctionStrategy\": \"SEQUENTIAL\",
      \"startingBalance\": $STARTING_BALANCE,
      \"participatingTeamIds\": $team_ids
    }")
  local game_id
  game_id=$(echo "$init_resp" | python3 -c "import sys,json; print(json.load(sys.stdin)['gameId'])")
  echo "Created gameId=$game_id (mapId=$map_id); publishing..."
  curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/$game_id/publish" -H "X-Admin-Secret: $SECRET" >/dev/null
  sleep 0.5

  local round_log="$LOG_DIR/round_map${map_id}.jsonl"
  rm -f "$round_log"

  # 2x playbot (ExactStrategy): Alpha & Beta
  (cd "$PLAYBOT_DIR" && ./bot --server "$BASE" --api-key alpha-key-0000000100000000000000 --strategy exact --playing-ticks "$PLAYING_TICKS" --round-log "$round_log" --log-level info > "$LOG_DIR/alpha_map${map_id}.log" 2>&1) &
  PIDS+=($!)
  (cd "$PLAYBOT_DIR" && ./bot --server "$BASE" --api-key beta-key-00000000200000000000000 --strategy exact --playing-ticks "$PLAYING_TICKS" --log-level warn > "$LOG_DIR/beta_map${map_id}.log" 2>&1) &
  PIDS+=($!)

  # 6x sapibot archetypes: Gamma..Theta
  "$SAPIBOT_BIN_DIR/bot"            --server "$BASE" --api-key gamma-key-0000000300000000000000   --playing-ticks "$PLAYING_TICKS" --log-file none --log-level warn > /dev/null 2>&1 &
  PIDS+=($!)
  "$SAPIBOT_BIN_DIR/bot-greedy"     --server "$BASE" --api-key delta-key-0000000400000000000000   --playing-ticks "$PLAYING_TICKS" --log-file none --log-level warn > /dev/null 2>&1 &
  PIDS+=($!)
  "$SAPIBOT_BIN_DIR/bot-longterm"   --server "$BASE" --api-key epsilon-key-00000050000000000000   --playing-ticks "$PLAYING_TICKS" --log-file none --log-level warn > /dev/null 2>&1 &
  PIDS+=($!)
  "$SAPIBOT_BIN_DIR/bot-monopolist" --server "$BASE" --api-key zeta-key-0000000600000000000000    --playing-ticks "$PLAYING_TICKS" --log-file none --log-level warn > /dev/null 2>&1 &
  PIDS+=($!)
  "$SAPIBOT_BIN_DIR/bot-shortterm"  --server "$BASE" --api-key eta-key-000000007000000000000000   --playing-ticks "$PLAYING_TICKS" --log-file none --log-level warn > /dev/null 2>&1 &
  PIDS+=($!)
  "$SAPIBOT_BIN_DIR/bot-sniper"     --server "$BASE" --api-key theta-key-0000000800000000000000   --playing-ticks "$PLAYING_TICKS" --log-file none --log-level warn > /dev/null 2>&1 &
  PIDS+=($!)

  # Wait for all 8 bots to connect
  local conn=0
  local deadline=$(( $(date +%s) + LOBBY_TIMEOUT_SEC ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    conn=$(curl "${CURL_OPTS[@]}" "$BASE/admin/lobby" -H "X-Admin-Secret: $SECRET" | python3 -c "
import sys, json
d = json.load(sys.stdin)
teams = d if isinstance(d, list) else d.get('teams', d.get('lobby', []))
print(sum(1 for t in teams if t.get('connected') and t.get('active')))
")
    if [ "$conn" -ge 8 ]; then
      break
    fi
    sleep 0.5
  done
  echo "Lobby connected: $conn/8 — starting sequential auction!"
  curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/$game_id/start-auction" -H "X-Admin-Secret: $SECRET" >/dev/null

  # Poll /admin/status until FINISHED
  local match_timeout=$(( (PLAYING_TICKS * TICK_MS) / 1000 + ROUND_SEC * 50 + 90 ))
  local match_deadline=$(( $(date +%s) + match_timeout ))
  while [ "$(date +%s)" -lt "$match_deadline" ]; do
    local phase
    phase=$(curl "${CURL_OPTS[@]}" "$BASE/admin/status" -H "X-Admin-Secret: $SECRET" | python3 -c "import sys,json; print(json.load(sys.stdin).get('phase',''))")
    if [ "$phase" = "FINISHED" ]; then
      break
    fi
    sleep 2
  done

  sleep 1
  cleanup

  echo "--- Results for Map ID=$map_id (gameId=$game_id) ---"
  curl "${CURL_OPTS[@]}" "$BASE/admin/game/$game_id/results" -H "X-Admin-Secret: $SECRET" | python3 -c "
import sys, json
roles = {
  'Team Alpha':   'playbot-exact #1',
  'Team Beta':    'playbot-exact #2',
  'Team Gamma':   'sapibot-default',
  'Team Delta':   'sapibot-greedy',
  'Team Epsilon': 'sapibot-longterm',
  'Team Zeta':    'sapibot-monopolist',
  'Team Eta':     'sapibot-shortterm',
  'Team Theta':   'sapibot-sniper',
}
data = json.load(sys.stdin)
rows = data.get('standings') or data.get('results') or (data if isinstance(data, list) else [])
for i, r in enumerate(rows):
    tn = r.get('teamName') or r.get('name') or '?'
    sc = r.get('finalScore', r.get('score', 0))
    bal = r.get('finalBalance', r.get('balance', 0))
    inv = r.get('inventoryValue', 0)
    ref = r.get('contractRefundValue', 0)
    rev = r.get('totalRevenue', 0)
    st = r.get('classificationStatus') or 'OK'
    print(f'  #{i+1} {tn:<13} [{roles.get(tn, \"?\"):<18}] score={sc:<9} bal={bal:<9} inv={inv:<6} ref={ref:<6} rev={rev:<9} status={st}')
"
}

for mid in $MAP_IDS; do
  run_one_map "$mid"
done
echo ""
echo "All live matches completed! Logs saved in $LOG_DIR"
