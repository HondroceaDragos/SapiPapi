package com.hackathon.retail.dto;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.util.List;

/** Live contracts plus optional, team-private terminal contract IDs. */
public record ContractsEvent(List<ContractState> contracts,
                             @JsonInclude(JsonInclude.Include.NON_EMPTY) List<Long> expired,
                             @JsonInclude(JsonInclude.Include.NON_EMPTY) List<Long> cancelled) {
    public ContractsEvent {
        contracts = List.copyOf(contracts);
        expired = expired == null ? List.of() : List.copyOf(expired);
        cancelled = cancelled == null ? List.of() : List.copyOf(cancelled);
    }

    public ContractsEvent(List<ContractState> contracts) {
        this(contracts, List.of(), List.of());
    }

    public record ContractState(long contractId, long supplierId, String supplierName,
                                long storeId, int quantityPerTick, long offeredPrice,
                                int durationTicks, Long startTick, long endTick, String status) {}
}
