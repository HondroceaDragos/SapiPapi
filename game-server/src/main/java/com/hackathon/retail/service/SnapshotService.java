package com.hackathon.retail.service;

import com.hackathon.retail.domain.*;
import com.hackathon.retail.dto.*;
import com.hackathon.retail.repository.*;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import java.util.List;
import java.util.Map;

/**
 * Builds and pushes the current game state to a single client the moment it
 * (re)connects to the SSE stream. Without this, a client that connects outside
 * the normal broadcast cadence — before the first tick, between auction-round
 * broadcasts, or after the game has FINISHED — would see nothing and could not
 * learn the true state. Snapshot-on-connect guarantees every client, including
 * one recovering from a network blip, is brought up to date immediately and
 * identically, so no competitor is disadvantaged by when they happen to connect.
 */
@Service
public class SnapshotService {
    @org.springframework.beans.factory.annotation.Autowired private GameScopeService scope;
    private final GameStateService gameStateService;
    private final ScoringService scoringService;
    private final AuctionService auctionService;
    private final TeamRepository teamRepo;
    private final StoreRepository storeRepo;
    private final ShelfInventoryRepository inventoryRepo;
    private final ContractEventFactory contractEvents;
    private final SseService sseService;
    private final ZoneRepository zoneRepo;

    public SnapshotService(GameStateService gameStateService, ScoringService scoringService,
                           AuctionService auctionService, TeamRepository teamRepo,
                           StoreRepository storeRepo, ShelfInventoryRepository inventoryRepo,
                           ContractEventFactory contractEvents, SseService sseService,
                           ZoneRepository zoneRepo) {
        this.gameStateService = gameStateService;
        this.scoringService = scoringService;
        this.auctionService = auctionService;
        this.teamRepo = teamRepo;
        this.storeRepo = storeRepo;
        this.inventoryRepo = inventoryRepo;
        this.contractEvents = contractEvents;
        this.sseService = sseService;
        this.zoneRepo = zoneRepo;
    }

    /** Push the current phase/leaderboard, open auction round, and the team's
     *  own market/contracts to just-registered client {@code teamName}. */
    @Transactional(readOnly = true)
    public void sendSnapshot(String teamName) {
        // Phase + leaderboard — always available, even in LOBBY/FINISHED when no
        // ticks are being broadcast. This is how a reconnecting client learns the
        // game is over.
        List<Team> teams = teamRepo.findAll();
        List<Map<String, Object>> leaderboard = scoringService.computeLeaderboard(teams);
        TickEvent tickEvent = new TickEvent(
            gameStateService.getCurrentTick(),
            gameStateService.getPhase().name(),
            leaderboard.stream().map(e -> new TickEvent.LeaderboardEntry(
                (String) e.get("teamName"),
                (long) e.get("score"),
                (long) e.get("balance"),
                (long) e.get("totalRevenue"),
                (String) e.get("classificationStatus"),
                (String) e.get("dsqReason")
            )).toList());
        sseService.sendTo(teamName, "tick", tickEvent);

        // Current open auction round(s), if any — so a client reconnecting mid-auction
        // immediately sees the rounds it can still bid on.
        if (gameStateService.getPhase() == GamePhase.AUCTION) {
            for (AuctionRound round : auctionService.getOpenRounds()) {
                var high = auctionService.currentHighBid(round.getId());
                long highBid = high.map(b -> b.getAmount()).orElse(0L);
                String leader = high.map(b -> b.getTeam().getName()).orElse(null);
                long endsAt = round.getEndTime() != null ? round.getEndTime().toEpochMilli() : 0L;
                List<String> zoneNames = zoneRepo.findByStoreId(round.getStore().getId()).stream()
                    .map(Zone::getName).sorted().toList();
                sseService.sendTo(teamName, "auction", AuctionEvent.open(
                    round.getId(), round.getStore().getName(), round.getStore().getShelfCapacity(),
                    highBid, leader, endsAt, round.isRestricted(), zoneNames));
            }
        }

        // The team's own stores/inventory and contracts, if the caller is a real team.
        teamRepo.findAll().stream()
            .filter(t -> t.getName().equals(teamName))
            .findFirst()
            .ifPresent(team -> {
                List<Store> teamStores = scope == null ? storeRepo.findByOwnerId(team.getId()) : scope.ownedStores(team.getId());
                MarketEvent marketEvent = new MarketEvent(teamStores.stream()
                    .map(s -> {
                        List<ShelfInventory> inv = inventoryRepo.findByStoreId(s.getId());
                        int used = inv.stream().mapToInt(ShelfInventory::getQuantity).sum();
                        return new MarketEvent.StoreState(s.getId(), s.getName(),
                            s.getCurrentRating(), s.getShelfCapacity(), used,
                            inv.stream().map(i -> new MarketEvent.InventoryItem(
                                i.getProductCategory(), i.getQualityTier(), i.getQuantity()
                            )).toList());
                    }).toList());
                sseService.sendTo(teamName, "market", marketEvent);

                sseService.sendContracts(teamName, () -> contractEvents.forTeamCommitted(team.getId()));
            });
    }
}
