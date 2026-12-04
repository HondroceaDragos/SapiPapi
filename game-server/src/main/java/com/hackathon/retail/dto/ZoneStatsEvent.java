package com.hackathon.retail.dto;
import java.util.List;
public record ZoneStatsEvent(List<ZoneStat> zones) {
    public record ZoneStat(long zoneId, String zoneName, int population,
                           List<StoreStat> stores) {}
    public record StoreStat(long storeId, String storeName, double rating,
                            String ownerTeam) {}
}
