package com.hackathon.retail.service;

import com.hackathon.retail.domain.ContractStatus;
import com.hackathon.retail.dto.ContractsEvent;
import com.hackathon.retail.repository.SupplierContractRepository;
import java.util.List;
import java.util.Objects;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.transaction.annotation.Propagation;
import com.hackathon.retail.config.SecurityProperties;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.data.domain.PageRequest;

/** Builds a complete view; the stream filters terminal IDs already sent to its connection. */
@Service
public class ContractEventFactory {
    @Autowired private GameScopeService scope;
    private final SupplierContractRepository contractRepo;
    private final SecurityProperties security;

    public ContractEventFactory(SupplierContractRepository contractRepo) {
        this(contractRepo, new SecurityProperties());
    }

    @Autowired
    public ContractEventFactory(SupplierContractRepository contractRepo, SecurityProperties security) {
        this.contractRepo = contractRepo;
        this.security = security;
    }

    @Transactional(readOnly = true, propagation = Propagation.REQUIRES_NEW)
    public ContractsEvent forTeamCommitted(Long teamId) { return forTeam(teamId); }

    @Transactional(readOnly = true)
    public ContractsEvent forTeam(Long teamId) {
        Objects.requireNonNull(teamId, "teamId");
        var statuses = List.of(ContractStatus.QUEUED, ContractStatus.ACTIVE);
        var contracts = scope == null ? contractRepo.findByTeamIdAndStatusIn(teamId, statuses) : scope.contracts(teamId, statuses);
        List<ContractsEvent.ContractState> live = contracts.stream()
            .map(c -> new ContractsEvent.ContractState(
                c.getId(), c.getSupplier().getId(), c.getSupplier().getName(),
                c.getStore().getId(), c.getQuantityPerTick(), c.getOfferedPrice(),
                c.getDurationTicks(), c.getStartTick(), c.getEndTick(), c.getStatus().name()))
            .toList();
        List<SupplierContractRepository.TerminalContract> terminal =
            (scope == null ? contractRepo.findRecentTerminalContracts(teamId, PageRequest.of(0, security.getMaxContractsPerTeam()))
                : scope.terminalContracts(teamId, security.getMaxContractsPerTeam()))
                .stream().sorted(java.util.Comparator.comparing(SupplierContractRepository.TerminalContract::getContractId))
                .toList();
        List<Long> expired = terminal.stream()
            .filter(c -> c.getStatus() == ContractStatus.EXPIRED)
            .map(SupplierContractRepository.TerminalContract::getContractId).toList();
        List<Long> cancelled = terminal.stream()
            .filter(c -> c.getStatus() == ContractStatus.CANCELLED)
            .map(SupplierContractRepository.TerminalContract::getContractId).toList();
        return new ContractsEvent(live, expired, cancelled);
    }
}
