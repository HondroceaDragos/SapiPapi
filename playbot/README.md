# Playbot

One Go reference bot that bids in auctions, signs supplier contracts and sets prices automatically. Requires Go 1.22+.

1. Start the server and initialize/publish a game in **LOBBY**.
2. From the repository root, run:

   ```sh
   cd playbot
   go run ./cmd/bot --api-key alpha-key-0000000100000000000000
   ```

3. Wait until the team shows **connected (ready)** in the admin lobby, then start the auction.

The example uses the seeded local Team Alpha key and `http://localhost:8080`. For another server/team, use `--server https://YOUR_SERVER --api-key YOUR_TEAM_KEY`.

The bot exits when the game finishes. Press **Ctrl+C** to stop it early. To run several instances, use a separate terminal and team key for each.

Add `--log-level debug` for detailed logs. Adjust bidding with `--bid-multiplier` (default `0.3`) and pricing with `--price-margin` (default `1.2`). Show all options with:

```sh
go run ./cmd/bot --help
```
