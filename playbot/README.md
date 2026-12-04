# Playbot

Go bot for SpiceRush supporting a configurable `expr-lang` profit-maximizing strategy (`--strategy expr`, default) and the legacy reference strategy (`--strategy naive`). Requires Go 1.22+.

1. Start the server and initialize/publish a game in **LOBBY**.
2. From `playbot/`, run:

   ```sh
   go run ./cmd/bot --api-key alpha-key-0000000100000000000000
   ```

3. Wait until the team shows **connected (ready)** in the admin lobby, then start the auction.

## Strategies & Configuration

- `--strategy expr` (default): Map-independent strategy driven by `expr-lang` formulas in [`strategy.yaml`](strategy.yaml) (hot-reloaded automatically when edited).
  - Pass `--config path/to/custom.yaml` to run different parameterizations side-by-side.
  - All world geometry, stores, shelf capacities, suppliers, and auction settings are discovered at runtime from `/game/state`, `/stores/{id}`, `/suppliers`, and SSE events.
  - Includes client-side rate limiting (request, mutation, and auction bid cooldowns) and SSE reconnect with exponential backoff and state resync.
- `--strategy naive`: Legacy fixed-rule reference bot controlled via `--bid-multiplier`, `--price-margin`, `--contract-qty`, `--contract-dur`, and `--max-contracts`.

Show all CLI flags with:

```sh
go run ./cmd/bot --help
```
