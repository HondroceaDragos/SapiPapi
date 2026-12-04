package com.hackathon.retail.dto;

import java.util.List;

/** Final values saved when a running game finishes or is cancelled. */
public record GameResultsResponse(
        GameStatusResponse game,
        boolean resultsAvailable,
        List<TeamResult> standings,
        List<StoreResult> stores,
        List<SupplierResult> suppliers
) {
    public record TeamResult(int rank, long teamId, String teamName, boolean active,
                             long finalScore, long balance, long totalRevenue,
                             long inventoryValue, long contractRefundValue, long ownedStores) {}
    public record StoreResult(long storeId, String storeName, Long ownerTeamId, String ownerTeamName,
                              double rating, List<InventoryResult> inventory, List<PriceResult> prices) {}
    public record InventoryResult(String productCategory, String qualityTier, int quantity) {}
    public record PriceResult(String productCategory, String qualityTier, long price) {}
    public record SupplierResult(long supplierId, String supplierName, String productCategory,
                                 String qualityTier, int capacityPerTick, int usedCapacity) {}
}
