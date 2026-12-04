package com.hackathon.retail.service;

import com.hackathon.retail.config.GameMutation;
import com.hackathon.retail.config.GameProperties;
import com.hackathon.retail.config.SecurityProperties;
import com.hackathon.retail.config.DiagnosticLog;
import org.springframework.beans.factory.annotation.Autowired;
import com.hackathon.retail.domain.*;
import com.hackathon.retail.repository.*;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import java.util.List;
import java.util.Objects;

@Service
public class ContractService {
    @org.springframework.beans.factory.annotation.Autowired private GameScopeService scope;
    @org.springframework.beans.factory.annotation.Autowired private GameRepository games;
    private static final Logger log = LoggerFactory.getLogger(ContractService.class);
    private final SupplierContractRepository contractRepo;
    private final SupplierRepository supplierRepo;
    private final StoreRepository storeRepo;
    private final TeamRepository teamRepo;
    private final GameStateService gameStateService;
    private final GameProperties defaults;
    private final ContractEventFactory contractEvents;
    private final SseService sseService;
    private final SecurityProperties security;

    public ContractService(SupplierContractRepository contractRepo, SupplierRepository supplierRepo,
                           StoreRepository storeRepo, TeamRepository teamRepo,
                           GameStateService gameStateService, GameProperties defaults,
                           ContractEventFactory contractEvents, SseService sseService) {
        this(contractRepo, supplierRepo, storeRepo, teamRepo, gameStateService, defaults, contractEvents,
            sseService, new SecurityProperties());
    }

    @Autowired
    public ContractService(SupplierContractRepository contractRepo, SupplierRepository supplierRepo,
            StoreRepository storeRepo, TeamRepository teamRepo, GameStateService gameStateService,
            GameProperties defaults, ContractEventFactory contractEvents, SseService sseService,
            SecurityProperties security) {
        this.contractRepo = contractRepo;
        this.supplierRepo = supplierRepo;
        this.storeRepo = storeRepo;
        this.teamRepo = teamRepo;
        this.gameStateService = gameStateService;
        this.defaults = defaults;
        this.contractEvents = contractEvents;
        this.sseService = sseService;
        this.security = security;
    }

    @GameMutation
    @Transactional
    public SupplierContract submitContract(Team team, long supplierId, long storeId,
                                           int quantityPerTick, long offeredPrice, int durationTicks) {
        requirePlaying();
        if (scope != null) { scope.requireParticipant(team); scope.requireSupplier(supplierId); scope.requireStore(storeId); }
        Supplier supplier = supplierRepo.findById(supplierId)
            .orElseThrow(() -> new IllegalArgumentException("Supplier not found: " + supplierId));
        Store store = storeRepo.findById(storeId)
            .orElseThrow(() -> new IllegalArgumentException("Store not found: " + storeId));
        if (store.getOwner() == null || !Objects.equals(store.getOwner().getId(), team.getId())) {
            throw new IllegalArgumentException("Team does not own store " + storeId);
        }
        if (offeredPrice <= 0 || quantityPerTick <= 0 || durationTicks <= 0) {
            throw new IllegalArgumentException("Price, quantity and duration must be positive");
        }
        if (offeredPrice < supplier.getPricePerUnit()) {
            throw new IllegalArgumentException("offeredPrice must be at least the supplier's listed price of "
                + supplier.getPricePerUnit());
        }
        if (quantityPerTick > supplier.getCapacityPerTick()) {
            throw new IllegalArgumentException("Quantity per tick must not exceed supplier capacity of "
                + supplier.getCapacityPerTick());
        }
        long gameLengthTicks = gameStateService.getPlayingTicks();
        // Cap contract length to a fraction of the game (default 1.0 = whole game).
        Game g = gameStateService.getActiveGame();
        double fraction = g != null ? g.getMaxContractDurationFraction() : defaults.getMaxContractDurationFraction();
        long fractionCap = (long) Math.floor(gameLengthTicks * fraction);
        long maxDurationTicks = Math.max(1, Math.min(gameLengthTicks, fractionCap));
        if (durationTicks > maxDurationTicks) {
            throw new IllegalArgumentException("Contract duration must not exceed the limit of "
                + maxDurationTicks + " ticks");
        }
        long totalCost;
        try {
            totalCost = Math.multiplyExact(
                Math.multiplyExact(offeredPrice, (long) quantityPerTick),
                (long) durationTicks);
        } catch (ArithmeticException e) {
            throw new IllegalArgumentException("Contract cost exceeds the supported range", e);
        }
        if (contractRepo.countByTeamId(team.getId()) >= security.getMaxContractsPerTeam()) {
            DiagnosticLog.rejection("contracts_stored", "capacity", String.valueOf(team.getId()), security.getMaxContractsPerTeam(), 0);
            throw new GameRuleException(org.springframework.http.HttpStatus.TOO_MANY_REQUESTS,
                "CONTRACT_LIMIT", "The team contract budget is exhausted");
        }
        if (contractRepo.countByTeamIdAndStatusIn(team.getId(),
                List.of(ContractStatus.QUEUED, ContractStatus.ACTIVE)) >= security.getMaxLiveContractsPerTeam()) {
            DiagnosticLog.rejection("contracts_live", "capacity", String.valueOf(team.getId()), security.getMaxLiveContractsPerTeam(), 0);
            throw new GameRuleException(org.springframework.http.HttpStatus.TOO_MANY_REQUESTS,
                "CONTRACT_LIMIT", "The team contract budget is exhausted");
        }
        if (teamRepo.debitIfAffordable(team.getId(), totalCost) != 1) {
            throw new IllegalArgumentException("Insufficient balance: need " + totalCost);
        }

        long currentTick = gameStateService.getCurrentTick();
        SupplierContract contract = new SupplierContract();
        contract.setTeam(team);
        contract.setSupplier(supplier);
        contract.setStore(store);
        if (scope != null && scope.current().gameId() != null)
            contract.setGame(games.getReferenceById(scope.current().gameId()));
        contract.setQuantityPerTick(quantityPerTick);
        contract.setOfferedPrice(offeredPrice);
        contract.setDurationTicks(durationTicks);
        contract.setEndTick(currentTick + durationTicks);
        contract.setSubmittedTick(currentTick);
        contract.setStatus(ContractStatus.QUEUED);
        SupplierContract saved = contractRepo.save(contract);
        DiagnosticLog.committed(log, "contract submitted: id={} store={} supplier={} qty={} price={} dur={}",
                saved != null ? saved.getId() : null, storeId, supplierId, quantityPerTick, offeredPrice, durationTicks);
        return saved;
    }

    @GameMutation
    @Transactional
    public void cancelContract(Team team, long contractId) {
        requirePlaying();
        if (scope != null) scope.requireParticipant(team);
        SupplierContract contract = contractRepo.findById(contractId)
            .orElseThrow(() -> new IllegalArgumentException("Contract not found: " + contractId));
        if (scope != null && !scope.contains(contract))
            throw GameRuleException.conflict("OUTSIDE_GAME", "Contract is outside the running game");
        if (!Objects.equals(contract.getTeam().getId(), team.getId())) {
            throw new IllegalArgumentException("Contract does not belong to this team");
        }
        if (contract.getStatus() == ContractStatus.CANCELLED
            || contract.getStatus() == ContractStatus.EXPIRED) {
            throw new IllegalStateException("Contract already " + contract.getStatus());
        }
        if (contractRepo.cancelIfCancellable(contractId, team.getId()) != 1) {
            throw new IllegalStateException("Contract already CANCELLED or EXPIRED");
        }
        // Reload after the bulk update so a concurrent activation's start tick is current.
        contract = contractRepo.findById(contractId)
            .orElseThrow(() -> new IllegalArgumentException("Contract not found: " + contractId));
        long currentTick = gameStateService.getCurrentTick();
        contract.setCancelledTick(currentTick);
        contractRepo.save(contract);
        try {
            Game g = gameStateService.getActiveGame();
            int penalty = g != null ? g.getContractCancelPenaltyPercent() : defaults.getContractCancelPenaltyPercent();
            long refund = ContractRefundCalculator.calculate(contract, currentTick, penalty);
            teamRepo.adjustBalance(team.getId(), refund);
        } catch (ArithmeticException e) {
            throw new IllegalArgumentException("Contract refund exceeds the supported range", e);
        }

        // A started contract reserved supplier capacity before it was cancelled.
        if (contract.getStartTick() != null) {
            Supplier supplier = contract.getSupplier();
            supplier.setUsedCapacity(supplier.getUsedCapacity() - contract.getQuantityPerTick());
            supplierRepo.save(supplier);
        }
        // Publish the full live snapshot plus terminal IDs even when no further tick will run.
        // SseService defers delivery until this transaction commits.
        DiagnosticLog.committed(log, "contract cancelled: id={} store={} supplier={}", contractId,
                contract.getStore() != null ? contract.getStore().getId() : null,
                contract.getSupplier() != null ? contract.getSupplier().getId() : null);
        sseService.sendContracts(team.getName(), () -> contractEvents.forTeamCommitted(team.getId()));
    }

    private void requirePlaying() {
        if (gameStateService.getPhase() != GamePhase.PLAYING) {
            throw GameRuleException.conflict("WRONG_PHASE", "Supplier contracts are only available during PLAYING");
        }
    }

    public List<SupplierContract> getTeamContracts(Team team) {
        return contractRepo.findByTeamIdAndStatusIn(team.getId(),
            List.of(ContractStatus.QUEUED, ContractStatus.ACTIVE));
    }
}
