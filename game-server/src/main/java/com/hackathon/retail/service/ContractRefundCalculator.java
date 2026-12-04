package com.hackathon.retail.service;

import com.hackathon.retail.domain.SupplierContract;

final class ContractRefundCalculator {
    private ContractRefundCalculator() {}

    // Eligibility is checked by the caller: cancellation calculates after marking CANCELLED.
    static long calculate(SupplierContract contract, long currentTick, int penaltyPercent) {
        // A stale unstarted request must not retain value past its submission deadline.
        if (contract.getStartTick() == null && currentTick >= contract.getEndTick()) return 0;
        long costPerTick = Math.multiplyExact(contract.getOfferedPrice(), (long) contract.getQuantityPerTick());
        long originalCost = Math.multiplyExact(costPerTick, (long) contract.getDurationTicks());
        long remainingTicks = contract.getDurationTicks();
        if (contract.getStartTick() != null) {
            long elapsed = Math.subtractExact(currentTick, contract.getStartTick());
            remainingTicks = Math.max(0, Math.subtractExact((long) contract.getDurationTicks(), elapsed));
        }
        long remainingCost = Math.multiplyExact(costPerTick, remainingTicks);
        // Split before multiplying to preserve floor rounding without overflowing valid costs.
        long penalty = Math.addExact(
            Math.multiplyExact(remainingCost / 100, penaltyPercent),
            (remainingCost % 100) * penaltyPercent / 100);
        return Math.max(0, Math.min(originalCost, Math.subtractExact(remainingCost, penalty)));
    }
}
