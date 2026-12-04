package com.hackathon.retail.service;

import com.hackathon.retail.domain.*;
import com.hackathon.retail.repository.*;
import org.springframework.stereotype.Service;
import org.springframework.transaction.support.TransactionSynchronization;
import org.springframework.transaction.support.TransactionSynchronizationManager;
import java.util.*;
import java.util.stream.Collectors;

/** Immutable IDs pin the running game, including after cancellation/completion. */
@Service
@org.springframework.transaction.annotation.Transactional(readOnly = true)
public class GameScopeService {
    public record Scope(Long gameId, Long mapId, Set<Long> stores, Set<Long> suppliers,
                        Set<Long> zones, Set<Long> participants) {}
    private volatile Scope selected;
    private final GameMapRepository maps;
    private final ZoneRepository zones;
    private final StoreRepository stores;
    private final SupplierRepository suppliers;
    private final SupplierContractRepository contracts;
    private final TeamRepository teams;
    private final GameTeamStateRepository teamStates;
    private final GameRepository gameRepo;
    private static final class Pending { Scope value; }

    public GameScopeService(GameMapRepository maps, ZoneRepository zones, StoreRepository stores,
            SupplierRepository suppliers, SupplierContractRepository contracts, TeamRepository teams,
            GameTeamStateRepository teamStates, GameRepository gameRepo) {
        this.maps = maps; this.zones = zones; this.stores = stores; this.suppliers = suppliers;
        this.contracts = contracts; this.teams = teams;
        this.teamStates = teamStates; this.gameRepo = gameRepo;
    }
    public Scope current() {
        Pending pending = (Pending) TransactionSynchronizationManager.getResource(this);
        Scope scope = pending == null ? selected : pending.value;
        return scope == null ? build(null, maps.findByName("Default").orElse(null), Set.of()) : scope;
    }
    /** Diagnostic identity only: do not load the default map or a game entity. */
    @org.springframework.transaction.annotation.Transactional(readOnly = true,
        propagation = org.springframework.transaction.annotation.Propagation.SUPPORTS)
    public Long selectedGameId() {
        Pending pending = (Pending) TransactionSynchronizationManager.getResource(this);
        Scope selection = pending == null ? selected : pending.value;
        return selection == null ? null : selection.gameId();
    }
    public boolean hasSelection() {
        Pending pending = (Pending) TransactionSynchronizationManager.getResource(this);
        return (pending == null ? selected : pending.value) != null;
    }
    public void select(Game game, Set<Long> participants) { stage(build(game.getId(), game.getMap(), participants)); }
    public void clear() { stage(null); }
    private Scope build(Long gameId, GameMap map, Set<Long> participants) {
        List<Zone> mapZones = zones.findByMap(map);
        Set<Long> storeIds = mapZones.stream().flatMap(z -> z.getStores().stream())
            .map(Store::getId).collect(Collectors.toUnmodifiableSet());
        return new Scope(gameId, map == null ? null : map.getId(), storeIds,
            suppliers.findByMap(map).stream().map(Supplier::getId).collect(Collectors.toUnmodifiableSet()),
            mapZones.stream().map(Zone::getId).collect(Collectors.toUnmodifiableSet()), Set.copyOf(participants));
    }
    private void stage(Scope scope) {
        if (!TransactionSynchronizationManager.isSynchronizationActive()) { selected = scope; return; }
        Pending pending = (Pending) TransactionSynchronizationManager.getResource(this);
        if (pending == null) {
            pending = new Pending(); Pending captured = pending;
            TransactionSynchronizationManager.bindResource(this, captured);
            TransactionSynchronizationManager.registerSynchronization(new TransactionSynchronization() {
                @Override public void afterCommit() { selected = captured.value; }
                @Override public void afterCompletion(int status) { TransactionSynchronizationManager.unbindResourceIfPossible(GameScopeService.this); }
                @Override public void suspend() { TransactionSynchronizationManager.unbindResource(GameScopeService.this); }
                @Override public void resume() { TransactionSynchronizationManager.bindResource(GameScopeService.this, captured); }
            });
        }
        pending.value = scope;
    }
    public List<Store> stores() { return stores.findAllById(current().stores()); }
    public List<Supplier> suppliers() { return suppliers.findAllById(current().suppliers()); }
    public List<Zone> zones() {
        Set<Long> ids = current().zones();
        return ids.isEmpty() ? List.of() : zones.findWithStoresByIdIn(ids);
    }
    public List<Team> teams() {
        return hasSelection() ? teams.findAllById(current().participants()) : teams.findAll();
    }
    public List<Store> ownedStores(Long teamId) {
        Scope scope = current();
        if (hasSelection() && !scope.participants().contains(teamId)) return List.of();
        return stores.findByOwnerId(teamId).stream().filter(s -> scope.stores().contains(s.getId())).toList();
    }
    public void requireParticipant(Team team) {
        if (team == null || "Spectator".equals(team.getName()) || !hasSelection()
                || !current().participants().contains(team.getId()))
            throw new GameRuleException(org.springframework.http.HttpStatus.FORBIDDEN, "NOT_PARTICIPANT", "Team is not a game participant");
        // Reject DNS/DNQ/DSQ teams — they may not take game actions
        Long gameId = current().gameId();
        if (gameId != null) {
            gameRepo.findById(gameId).ifPresent(game ->
                teamStates.findByGameAndTeam(game, team).ifPresent(ts -> {
                    String status = ts.getClassificationStatus();
                    if (status != null) throw new GameRuleException(
                        org.springframework.http.HttpStatus.FORBIDDEN, "TEAM_CLASSIFIED",
                        "Team is classified as " + status + " and may not take game actions");
                })
            );
        }
    }
    public void requireStore(Long id) {
        if (!current().stores().contains(id)) throw GameRuleException.conflict("OUTSIDE_GAME_MAP", "Store is outside the selected game map");
    }
    public void requireSupplier(Long id) {
        if (!current().suppliers().contains(id)) throw GameRuleException.conflict("OUTSIDE_GAME_MAP", "Supplier is outside the selected game map");
    }
    public boolean contains(SupplierContract contract) {
        Scope scope = current();
        return Objects.equals(scope.gameId(), contract.getGame() == null ? null : contract.getGame().getId())
            && scope.stores().contains(contract.getStore().getId())
            && scope.suppliers().contains(contract.getSupplier().getId())
            && scope.participants().contains(contract.getTeam().getId());
    }
    public List<SupplierContract> contracts(Long teamId, List<ContractStatus> statuses) {
        Scope scope = current();
        if (scope.stores().isEmpty() || scope.suppliers().isEmpty() || scope.participants().isEmpty()) return List.of();
        return contracts.findScopedContracts(teamId, statuses, scope.gameId(), scope.stores(), scope.suppliers(), scope.participants());
    }
    public List<SupplierContract> contracts(ContractStatus status) { return contracts(null, List.of(status)); }
    public List<SupplierContractRepository.TerminalContract> terminalContracts(Long teamId, int limit) {
        Scope scope = current();
        if (scope.stores().isEmpty() || scope.suppliers().isEmpty() || !scope.participants().contains(teamId)) return List.of();
        return contracts.findScopedTerminalContracts(teamId, scope.gameId(), scope.stores(), scope.suppliers(),
            org.springframework.data.domain.PageRequest.of(0, limit));
    }
}
