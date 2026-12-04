package com.hackathon.retail.dto;
import java.util.List;
public record MarketEvent(List<StoreState> stores) {
    public record StoreState(long storeId, String storeName, double rating,
                             int shelfCapacity, int usedShelfSpace,
                             List<InventoryItem> inventory) {}
    public record InventoryItem(String productCategory, String qualityTier, int quantity) {}
}
