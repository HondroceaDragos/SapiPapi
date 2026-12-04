package com.hackathon.retail.service;

import com.hackathon.retail.config.GameProperties;
import com.hackathon.retail.config.GameLifecycle;
import com.hackathon.retail.config.GameMutation;
import com.hackathon.retail.config.DiagnosticLog;
import com.hackathon.retail.domain.*;
import com.hackathon.retail.repository.*;
import org.springframework.stereotype.Service;
import java.time.Clock;
import java.time.Instant;
import java.util.List;
import java.util.Set;
import java.util.Objects;
import org.springframework.transaction.annotation.Transactional;
import java.util.concurrent.atomic.AtomicLong;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;

@Service
public class GameStateService {
    private static final org.slf4j.Logger log = org.slf4j.LoggerFactory.getLogger(GameStateService.class);
    @org.springframework.beans.factory.annotation.Autowired
    private GameScopeService scope;
    @org.springframework.beans.factory.annotation.Autowired
    private GameRepository games;
    @org.springframework.beans.factory.annotation.Autowired
    private org.springframework.beans.factory.ObjectProvider<ScoringService> scoring;
    @org.springframework.beans.factory.annotation.Autowired
    private org.springframework.beans.factory.ObjectProvider<GameService> persistedGames;
    @org.springframework.beans.factory.annotation.Autowired
    private StorePricingHistoryRepository pricingHistory;
    private volatile GamePhase phase = GamePhase.LOBBY;
    private final AtomicLong tickCounter = new AtomicLong(0);
    private final AtomicLong completedTick = new AtomicLong(0);
    private volatile Instant gameStartTime;
    private volatile long playingTicks = 0;
    private volatile Set<Long> participantIds = Set.of();
    private final GameLifecycle lifecycle;
    private final GameProperties props;
    private final Clock clock;
    private final TeamRepository teamRepo;
    private final StoreRepository storeRepo;
    private final AuctionRoundRepository auctionRoundRepo;
    private final AuctionBidRepository auctionBidRepo;
    private final SupplierContractRepository contractRepo;
    private final SupplierRepository supplierRepo;
    private final ShelfInventoryRepository inventoryRepo;
    private final StorePricingRepository pricingRepo;
    private final TransactionRepository transactionRepo;
    private final SseService sseService;

    public GameStateService(GameProperties props, TeamRepository teamRepo,
                            StoreRepository storeRepo, AuctionRoundRepository auctionRoundRepo,
                            AuctionBidRepository auctionBidRepo, SupplierContractRepository contractRepo,
                            SupplierRepository supplierRepo, ShelfInventoryRepository inventoryRepo,
                            StorePricingRepository pricingRepo, TransactionRepository transactionRepo,
                            Clock clock, SseService sseService, GameLifecycle lifecycle) {
        this.lifecycle = lifecycle;
        this.clock = clock;
        this.props = props;
        this.teamRepo = teamRepo;
        this.storeRepo = storeRepo;
        this.auctionRoundRepo = auctionRoundRepo;
        this.auctionBidRepo = auctionBidRepo;
        this.contractRepo = contractRepo;
        this.supplierRepo = supplierRepo;
        this.inventoryRepo = inventoryRepo;
        this.pricingRepo = pricingRepo;
        this.transactionRepo = transactionRepo;
        this.sseService = sseService;
    }

    public GamePhase getPhase() {
        PendingState pending = pendingState();
        return pending == null ? phase : pending.phase;
    }
    public boolean isParticipant(Long teamId) {
        PendingState pending = pendingState();
        return teamId != null && (pending == null ? participantIds : pending.participants).contains(teamId);
    }
    public Set<Long> getParticipantIds() {
        PendingState pending = pendingState();
        return pending == null ? participantIds : pending.participants;
    }
    public long getCurrentTick() { return tickCounter.get(); }
    public long incrementTick() { return tickCounter.incrementAndGet(); }
    public long getCompletedTick() { return completedTick.get(); }

    // Financial windows advance only after the tick's sales are committed.
    public void markTickCompleted(long tick) {
        Runnable publish = () -> { if (tickCounter.get() >= tick) completedTick.accumulateAndGet(tick, Math::max); };
        if (TransactionSynchronizationManager.isSynchronizationActive()) {
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override public void afterCommit() { publish.run(); }
            });
        } else publish.run();
    }

    @GameMutation
    @Transactional
    public void startAuction() {
        if (getPhase() != GamePhase.LOBBY) {
            throw GameRuleException.conflict("WRONG_PHASE", "Can only start auction from LOBBY phase");
        }
        GameService service = persistedGames.getObject();
        Game game = service.findActiveGame().orElseThrow(() ->
            GameRuleException.conflict("GAME_NOT_CONFIGURED", "Configure and publish a game before starting an auction"));
        service.startAuctionForGame(game.getId());
    }

    @GameMutation
    @Transactional
    public void startGame() {
        if (getPhase() != GamePhase.AUCTION) {
            throw GameRuleException.conflict("WRONG_PHASE", "Can only start game from AUCTION phase");
        }
        Game game = getActiveGame();
        if (game == null) {
            throw GameRuleException.conflict("GAME_NOT_CONFIGURED", "Configure and publish a game before starting play");
        }
        var selected = scope.current();
        boolean unfinished = !auctionRoundRepo.findScopedRounds(AuctionRoundStatus.OPEN, game.getId(), selected.stores()).isEmpty()
            || !auctionRoundRepo.findScopedRounds(AuctionRoundStatus.PENDING, game.getId(), selected.stores()).isEmpty();
        if (unfinished) {
            throw GameRuleException.conflict("AUCTIONS_NOT_FINISHED", "All auction rounds must close before playing starts");
        }
        game.setStatus(GameStatus.PLAYING); game.setStartedAt(clock.instant()); games.save(game);
        stageState(GamePhase.PLAYING, clock.instant(), getParticipantIds(), false, game.getPlayingTicks());
    }

    @GameMutation
    @Transactional
    public void finishGame() {
        finishGame("finish_requested");
    }

    @GameMutation
    @Transactional
    public void finishGame(String reason) {
        if (getPhase() == GamePhase.FINISHED) return;
        GamePhase previousPhase = getPhase();
        Game game = getActiveGame();
        if (game != null) persistedGames.getObject().finishGame(game.getId());
        if (scoring != null) scoring.getObject().freezeLeaderboard(teamRepo.findAll());
        stageState(GamePhase.FINISHED, gameStartTime, getParticipantIds(), false, playingTicks);
        DiagnosticLog.committed(log,
            "game phase={} -> FINISHED id={} tick={} reason={}", previousPhase,
            game == null ? "none" : game.getId(), getCurrentTick(), reason);
    }

    /** The caller owns the persisted cancellation transaction and mutation lock. */
    @GameMutation
    @Transactional
    public void cancelRunningGame(Long gameId) {
        if (scope == null || !Objects.equals(scope.current().gameId(), gameId)
                || getPhase() != GamePhase.AUCTION && getPhase() != GamePhase.PLAYING) return;
        var leaderboard = scoring.getObject().computeLeaderboard(scope.teams()).stream()
            .map(e -> new com.hackathon.retail.dto.TickEvent.LeaderboardEntry((String) e.get("teamName"),
                (long) e.get("score"), (long) e.get("balance"), (long) e.get("totalRevenue"),
                (String) e.get("classificationStatus"), (String) e.get("dsqReason"))).toList();
        finishGame();
        PendingState pending = pendingState();
        if (pending == null) lifecycle.invalidate(); else pending.invalidate = true;
        var event = new com.hackathon.retail.dto.TickEvent(getCurrentTick(), GamePhase.FINISHED.name(), leaderboard);
        lifecycle.afterCommit(() -> sseService.broadcastTick(event));
    }

    /** Publish the auction phase after the configured game's setup. */
    @GameMutation
    @Transactional
    public void transitionToAuction(java.util.Set<Long> participantIds) {
        stageState(GamePhase.AUCTION, null, participantIds, false, 0);
    }

    /** Publish the playing phase with an explicit tick limit. */
    @GameMutation
    @Transactional
    public void transitionToPlaying(Instant startedAt, long playingTicks) {
        stageState(GamePhase.PLAYING, startedAt, getParticipantIds(), false, playingTicks);
    }

    public boolean isPlayingTimeExpired() {
        long ticks = playingTicks;
        return ticks > 0 && tickCounter.get() >= ticks;
    }

    public long getPlayingTicks() { return playingTicks; }

    public Long getActiveGameId() { return scope == null ? null : scope.selectedGameId(); }

    public Game getActiveGame() {
        if (scope == null || games == null) return null;
        Long gameId = scope.current().gameId();
        return gameId == null ? null : games.findById(gameId).orElse(null);
    }

    @GameMutation
    @Transactional
    public void reset() {
        // Wipe all per-game data back to the fresh, pre-auction state.
        // Delete children before parents to respect FK constraints.
        auctionBidRepo.deleteAll();
        auctionRoundRepo.deleteAll();
        contractRepo.deleteAll();
        inventoryRepo.deleteAll();
        pricingRepo.deleteAll();
        if (pricingHistory != null) pricingHistory.deleteAll();
        if (scoring != null) scoring.getObject().clearFinalLeaderboard();
        transactionRepo.deleteAll();

        storeRepo.findAll().forEach(store -> {
            store.setOwner(null);
            store.setCurrentRating(props.getInitialRating());
            storeRepo.save(store);
        });
        supplierRepo.findAll().forEach(supplier -> {
            supplier.setUsedCapacity(0);
            supplierRepo.save(supplier);
        });
        teamRepo.findAll().forEach(team -> {
            team.setBalance(0);
            team.setTotalRevenue(0);
            team.setActive(false);
            teamRepo.save(team);
        });
        sseService.resetContractHistory();
        if (scope != null) scope.clear();
        stageState(GamePhase.LOBBY, null, Set.of(), true, 0);
    }

    private static final class PendingState {
        GamePhase phase;
        Instant started;
        Set<Long> participants;
        boolean reset;
        boolean invalidate;
        long playingTicks;
    }

    private PendingState pendingState() {
        return (PendingState) TransactionSynchronizationManager.getResource(this);
    }

    // Transaction callers see the proposed phase; other threads see committed state only.
    private void stageState(GamePhase nextPhase, Instant started, Set<Long> participants, boolean reset, long ticks) {
        PendingState pending = pendingState();
        if (pending == null) {
            pending = new PendingState();
            if (TransactionSynchronizationManager.isSynchronizationActive()) {
                PendingState captured = pending;
                TransactionSynchronizationManager.bindResource(this, captured);
                TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                    @Override public void afterCommit() { applyState(captured); }
                    @Override public void afterCompletion(int status) {
                        TransactionSynchronizationManager.unbindResourceIfPossible(GameStateService.this);
                    }
                    @Override public void suspend() {
                        TransactionSynchronizationManager.unbindResource(GameStateService.this);
                    }
                    @Override public void resume() {
                        TransactionSynchronizationManager.bindResource(GameStateService.this, captured);
                    }
                });
            }
        }
        pending.phase = nextPhase;
        pending.started = started;
        pending.participants = participants;
        pending.reset |= reset;
        pending.playingTicks = ticks;
        if (!TransactionSynchronizationManager.isSynchronizationActive()) applyState(pending);
    }

    private void applyState(PendingState state) {
        if (state.reset) {
            tickCounter.set(0);
            completedTick.set(0);
        }
        if (state.reset || state.invalidate) lifecycle.invalidate();
        gameStartTime = state.started;
        participantIds = state.participants;
        playingTicks = state.playingTicks;
        phase = state.phase;
    }
}
