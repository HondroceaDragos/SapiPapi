#!/usr/bin/env bash
set -euo pipefail

BASE="${SERVER_URL:-http://localhost:8080}"
SECRET="${ADMIN_SECRET:-changeme-local}"
PLAYING_TICKS="${PLAYING_TICKS:-500}"
TICK_MS="${TICK_MS:-500}"
ROUND_SEC="${ROUND_SEC:-1}"
STARTING_BALANCE="${STARTING_BALANCE:-100000}"
EXP_LOG="${EXP_LOG:-training_data.jsonl}"
ML_MODEL="${ML_MODEL:-contract_forest.json}"
SAPIPAPI_DIR="${SAPIPAPI_DIR:-/tmp/SapiPapi/bot}"
LOBBY_TIMEOUT_SEC="${LOBBY_TIMEOUT_SEC:-20}"
# Default match timeout: enough for ~24 auction rounds + playingTicks + 60s buffer.
DEFAULT_MATCH_TIMEOUT=$(( (PLAYING_TICKS * TICK_MS) / 1000 + ROUND_SEC * 30 + 60 ))
MATCH_TIMEOUT_SEC="${MATCH_TIMEOUT_SEC:-$DEFAULT_MATCH_TIMEOUT}"

CURL_OPTS=(--silent --show-error --fail --connect-timeout 5 --max-time 15)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PLAYBOT_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"

if [ ! -d "$SAPIPAPI_DIR" ]; then
  echo "ERROR: SapiPapi bot directory not found at $SAPIPAPI_DIR" >&2
  exit 1
fi

echo "Building playbot, trainer, and SapiPapi bot..."
cd "$PLAYBOT_DIR"
go build -o /tmp/spicerush-bot ./cmd/bot
go build -o /tmp/spicerush-train ./cmd/train
(cd "$SAPIPAPI_DIR" && go build -o /tmp/sapipapi-bot ./cmd/bot)

# Clean up any leftover bots from previous runs.
pkill -f /tmp/spicerush-bot 2>/dev/null || true
pkill -f /tmp/sapipapi-bot 2>/dev/null || true
sleep 0.5

# Cancel active game if any, then reset live state.
ACTIVE_ID=$(curl "${CURL_OPTS[@]}" "$BASE/admin/status" -H "X-Admin-Secret: $SECRET" | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('gameId') or '')")
if [ -n "$ACTIVE_ID" ]; then
  curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/$ACTIVE_ID/cancel" -H "X-Admin-Secret: $SECRET" >/dev/null || true
  sleep 0.5
fi
curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/reset" -H "X-Admin-Secret: $SECRET" >/dev/null
sleep 0.5

# Discover participating team IDs (Alpha..Gamma = playbot, Delta/Epsilon/Eta = SapiPapi).
TEAM_IDS=$(curl "${CURL_OPTS[@]}" "$BASE/admin/teams" -H "X-Admin-Secret: $SECRET" | python3 -c "
import sys, json
wanted = {'Team Alpha', 'Team Beta', 'Team Gamma', 'Team Delta', 'Team Epsilon', 'Team Eta'}
teams = json.load(sys.stdin)
ids = [t['id'] for t in teams if t.get('name') in wanted]
print(json.dumps(ids))
")
EXPECTED_BOTS=$(echo "$TEAM_IDS" | python3 -c "import sys,json; print(len(json.load(sys.stdin)))")

echo "Initializing game: playingTicks=$PLAYING_TICKS tickIntervalMs=$TICK_MS roundSec=$ROUND_SEC teams=$TEAM_IDS"
INIT_RESP=$(curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/init" \
  -H "X-Admin-Secret: $SECRET" \
  -H "Content-Type: application/json" \
  -d "{
    \"name\": \"SpiceRush 3v3 ${PLAYING_TICKS}t\",
    \"tickIntervalMs\": $TICK_MS,
    \"playingTicks\": $PLAYING_TICKS,
    \"auctionRoundDurationSeconds\": $ROUND_SEC,
    \"startingBalance\": $STARTING_BALANCE,
    \"participatingTeamIds\": $TEAM_IDS
  }")
GAME_ID=$(echo "$INIT_RESP" | python3 -c "import sys,json; print(json.load(sys.stdin)['gameId'])")
echo "Created gameId=$GAME_ID; publishing..."
curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/$GAME_ID/publish" -H "X-Admin-Secret: $SECRET" >/dev/null
sleep 0.5

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
}
trap cleanup EXIT

ML_FLAG=()
if [ -n "$ML_MODEL" ] && [ -f "$ML_MODEL" ]; then
  echo "Using ML model: $ML_MODEL"
  ML_FLAG=(--ml-model "$ML_MODEL")
fi

echo "Connecting 3 playbot instances (Alpha logs to $EXP_LOG) and 3 SapiPapi bots..."
# 3x playbot (Alpha, Beta, Gamma) — only Alpha writes to EXP_LOG to avoid concurrent file writes.
/tmp/spicerush-bot --server "$BASE" --api-key alpha-key-0000000100000000000000 --experience-log "$EXP_LOG" ${ML_FLAG[@]+"${ML_FLAG[@]}"} &
PIDS+=($!)
/tmp/spicerush-bot --server "$BASE" --api-key beta-key-00000000200000000000000 ${ML_FLAG[@]+"${ML_FLAG[@]}"} &
PIDS+=($!)
/tmp/spicerush-bot --server "$BASE" --api-key gamma-key-0000000300000000000000 ${ML_FLAG[@]+"${ML_FLAG[@]}"} &
PIDS+=($!)

# 3x SapiPapi bot (Delta, Epsilon, Eta)
/tmp/sapipapi-bot --server "$BASE" --api-key delta-key-0000000400000000000000 --playing-ticks "$PLAYING_TICKS" --log-file none &
PIDS+=($!)
/tmp/sapipapi-bot --server "$BASE" --api-key epsilon-key-00000050000000000000 --playing-ticks "$PLAYING_TICKS" --log-file none &
PIDS+=($!)
/tmp/sapipapi-bot --server "$BASE" --api-key eta-key-000000007000000000000000 --playing-ticks "$PLAYING_TICKS" --log-file none &
PIDS+=($!)

# Wait up to LOBBY_TIMEOUT_SEC for bots to connect and become active.
CONN=0
DEADLINE=$(( $(date +%s) + LOBBY_TIMEOUT_SEC ))
while [ "$(date +%s)" -lt "$DEADLINE" ]; do
  CONN=$(curl "${CURL_OPTS[@]}" "$BASE/admin/lobby" -H "X-Admin-Secret: $SECRET" | python3 -c "
import sys, json
d = json.load(sys.stdin)
teams = d if isinstance(d, list) else d.get('teams', d.get('lobby', []))
print(sum(1 for t in teams if t.get('connected') and t.get('active')))
")
  if [ "$CONN" -ge "$EXPECTED_BOTS" ]; then
    break
  fi
  sleep 0.5
done

if [ "$CONN" -eq 0 ]; then
  echo "ERROR: No bots connected within ${LOBBY_TIMEOUT_SEC}s; aborting." >&2
  exit 1
fi

echo "Starting auction for gameId=$GAME_ID (connected=$CONN/$EXPECTED_BOTS)..."
curl "${CURL_OPTS[@]}" -X POST "$BASE/admin/game/$GAME_ID/start-auction" -H "X-Admin-Secret: $SECRET" >/dev/null
echo "Auction started! Waiting up to ${MATCH_TIMEOUT_SEC}s for game completion..."

MATCH_DEADLINE=$(( $(date +%s) + MATCH_TIMEOUT_SEC ))
while true; do
  STILL_RUNNING=0
  for pid in "${PIDS[@]}"; do
    if kill -0 "$pid" 2>/dev/null; then
      STILL_RUNNING=$((STILL_RUNNING + 1))
    fi
  done
  if [ "$STILL_RUNNING" -eq 0 ]; then
    break
  fi
  if [ "$(date +%s)" -ge "$MATCH_DEADLINE" ]; then
    echo "WARNING: Match timed out after ${MATCH_TIMEOUT_SEC}s; terminating remaining bots." >&2
    cleanup
    break
  fi
  sleep 1
done

for pid in "${PIDS[@]}"; do
  wait "$pid" 2>/dev/null || true
done
PIDS=()

echo "=== Final Leaderboard ==="
curl "${CURL_OPTS[@]}" "$BASE/leaderboard" -H "X-Api-Key: spectator00000000000000000000000" | python3 -c "
import sys, json
for i, r in enumerate(json.load(sys.stdin)):
    print(f\"  #{i+1} {r['teamName']}: score={r['score']} rev={r['totalRevenue']} bal={r['balance']} ({r.get('classificationStatus')})\")
"

if [ -f "$EXP_LOG" ]; then
  LINES=$(wc -l < "$EXP_LOG")
  echo "Experience samples logged in $EXP_LOG: $LINES"
fi
