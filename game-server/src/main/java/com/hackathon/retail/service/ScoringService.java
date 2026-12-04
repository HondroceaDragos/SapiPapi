package com.hackathon.retail.service;

import com.hackathon.retail.config.GameProperties;
import com.hackathon.retail.domain.*;
import com.hackathon.retail.repository.*;
import org.springframework.stereotype.Service;
import java.util.*;
import java.util.stream.Collectors;

@Service
public class ScoringService {
    @org.springframework.beans.factory.annotation.Autowired private GameScopeService scope;
    @org.springframework.beans.factory.annotation.Autowired private GameTeamStateRepository teamStateRepo;
    private volatile List<Map<String, Object>> finalLeaderboard;
    private final ShelfInventoryRepository inventoryRepo;
    private final SupplierContractRepository contractRepo;
    private final SupplierRepository supplierRepo;
    private final StoreRepository storeRepo;
    private final GameStateService gameStateService;
    private final GameProperties defaults;

    public ScoringService(ShelfInventoryRepository inventoryRepo,
                          SupplierContractRepository contractRepo,
                          SupplierRepository supplierRepo,
                          StoreRepository storeRepo, GameStateService gameStateService,
                          GameProperties defaults) {
        this.inventoryRepo = inventoryRepo;
        this.contractRepo = contractRepo;
        this.supplierRepo = supplierRepo;
        this.storeRepo = storeRepo;
        this.gameStateService = gameStateService;
        this.defaults = defaults;
    }

    public record ScoreBreakdown(long finalScore, long inventoryValue, long contractRefundValue) {}

    public long computeScore(Team team) {
        return computeScoreBreakdown(team).finalScore();
    }

    public ScoreBreakdown computeScoreBreakdown(Team team) {
        // Single-team entry point: build the shared lookups for just this team, so the
        // batched core path below is the only scoring implementation.
        long currentTick = gameStateService.getCurrentTick();
        Map<String, Long> supplierCosts = buildSupplierCostMap();
        List<Store> teamStores = scope == null ? storeRepo.findByOwnerId(team.getId()) : scope.ownedStores(team.getId());
        Map<Long, List<ShelfInventory>> invByStore = loadInventoryByStore(teamStores);
        return computeScoreBreakdown(team, currentTick, supplierCosts, teamStores, invByStore);
    }

    /**
     * Core scoring path. All DB lookups are supplied by the caller so a leaderboard over N teams
     * builds the supplier cost map once (not per team) and reads inventory in one batched query.
     */
    private ScoreBreakdown computeScoreBreakdown(Team team, long currentTick, Map<String, Long> supplierCosts,
                                               List<Store> teamStores, Map<Long, List<ShelfInventory>> invByStore) {
        try {
            long inventoryValue = 0;
            for (Store store : teamStores) {
                for (ShelfInventory inv : invByStore.getOrDefault(store.getId(), List.of())) {
                    String key = inv.getProductCategory() + ":" + inv.getQualityTier();
                    long costPerUnit = supplierCosts.getOrDefault(key, 0L);
                    inventoryValue = Math.addExact(inventoryValue, Math.multiplyExact(costPerUnit, (long) inv.getQuantity()));
                }
            }
            List<ContractStatus> statuses = List.of(ContractStatus.QUEUED, ContractStatus.ACTIVE);
            List<SupplierContract> contracts = scope == null ? contractRepo.findByTeamIdAndStatusIn(team.getId(), statuses)
                : scope.contracts(team.getId(), statuses);
            Game g = gameStateService.getActiveGame();
            int penalty = g != null ? g.getContractCancelPenaltyPercent() : defaults.getContractCancelPenaltyPercent();
            long contractRefundValue = 0;
            for (SupplierContract c : contracts) {
                contractRefundValue = Math.addExact(contractRefundValue, ContractRefundCalculator.calculate(c, currentTick, penalty));
            }
            long score = Math.addExact(Math.addExact(team.getBalance(), inventoryValue), contractRefundValue);
            return new ScoreBreakdown(score, inventoryValue, contractRefundValue);
        } catch (ArithmeticException e) {
            throw new IllegalArgumentException("Score exceeds the supported range", e);
        }
    }

    public List<Map<String, Object>> computeLeaderboard(List<Team> teams) {
        List<Map<String, Object>> frozen = finalLeaderboard;
        if (gameStateService.getPhase() == GamePhase.FINISHED && frozen != null) return frozen;
        // One tick read and one supplier-cost map for the whole leaderboard.
        long currentTick = gameStateService.getCurrentTick();
        Map<String, Long> supplierCosts = buildSupplierCostMap();

        List<Team> competitors = teams.stream()
            .filter(t -> scope == null || !scope.hasSelection() || scope.current().participants().contains(t.getId()))
            .filter(t -> !"Spectator".equals(t.getName())) // Spectator is a dashboard feed, not a competitor
            .toList();

        Game selectedGame = gameStateService.getActiveGame();
        Map<Long, GameTeamState> classificationByTeam = selectedGame == null ? Map.of()
            : teamStateRepo.findByGame(selectedGame).stream()
                .collect(Collectors.toMap(ts -> ts.getTeam().getId(), ts -> ts));

        // Batch every competitor's owned stores and inventory in two queries total, instead of
        // a findByOwnerId + per-store findByStoreId for each team.
        List<Long> teamIds = competitors.stream().map(Team::getId).filter(Objects::nonNull).toList();
        Map<Long, List<Store>> storesByTeam = teamIds.isEmpty()
            ? Map.of()
            : storeRepo.findByOwnerIdIn(teamIds).stream()
                .filter(s -> scope == null || scope.current().stores().contains(s.getId()))
                .filter(s -> s.getOwner() != null)
                .collect(Collectors.groupingBy(s -> s.getOwner().getId()));
        List<Store> allStores = storesByTeam.values().stream().flatMap(List::stream).toList();
        Map<Long, List<ShelfInventory>> invByStore = loadInventoryByStore(allStores);

        return competitors.stream()
            .map(t -> {
                Map<String, Object> entry = new LinkedHashMap<>();
                entry.put("teamName", t.getName());
                entry.put("score", computeScoreBreakdown(t, currentTick, supplierCosts,
                    storesByTeam.getOrDefault(t.getId(), List.of()), invByStore).finalScore());
                entry.put("balance", t.getBalance());
                entry.put("totalRevenue", t.getTotalRevenue());
                GameTeamState classification = classificationByTeam.get(t.getId());
                if (classification != null) {
                    // Keep nullable metadata absent so the final Map.copyOf snapshot stays valid.
                    if (classification.getClassificationStatus() != null)
                        entry.put("classificationStatus", classification.getClassificationStatus());
                    if (classification.getDsqReason() != null)
                        entry.put("dsqReason", classification.getDsqReason());
                }
                return entry;
            })
            .sorted((a, b) -> Long.compare((long) b.get("score"), (long) a.get("score")))
            .toList();
    }

    public void freezeLeaderboard(List<Team> teams) {
        var snapshot = computeLeaderboard(teams).stream().map(Map::copyOf).toList();
        afterCommit(() -> finalLeaderboard = snapshot);
    }

    public void clearFinalLeaderboard() { afterCommit(() -> finalLeaderboard = null); }

    private void afterCommit(Runnable publish) {
        if (org.springframework.transaction.support.TransactionSynchronizationManager.isSynchronizationActive()) {
            org.springframework.transaction.support.TransactionSynchronizationManager.registerSynchronization(
                new org.springframework.transaction.support.TransactionSynchronization() {
                    @Override public void afterCommit() { publish.run(); }
                });
        } else publish.run();
    }

    private Map<Long, List<ShelfInventory>> loadInventoryByStore(List<Store> stores) {
        List<Long> storeIds = stores.stream().map(Store::getId).filter(Objects::nonNull).toList();
        if (storeIds.isEmpty()) return Map.of();
        return inventoryRepo.findByStoreIdIn(storeIds).stream()
            .collect(Collectors.groupingBy(i -> i.getStore().getId()));
    }

    private Map<String, Long> buildSupplierCostMap() {
        Map<String, Long> map = new HashMap<>();
        for (Supplier s : scope == null ? supplierRepo.findAll() : scope.suppliers()) {
            String key = s.getProductCategory() + ":" + s.getQualityTier();
            map.merge(key, s.getPricePerUnit(), Math::min);
        }
        return map;
    }
}
