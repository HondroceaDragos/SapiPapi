package com.hackathon.retail.dto;

import java.util.List;

public record AuctionEvent(Long roundId, String storeName, int shelfCapacity,
                           long currentHighBid, String currentLeader,
                           long endsAtEpochMs, boolean restricted, String status,
                           List<String> zoneNames, String winOutcome) {
    public static AuctionEvent open(Long roundId, String storeName, int shelfCapacity,
                                    long currentHighBid, String currentLeader,
                                    long endsAtEpochMs, boolean restricted,
                                    List<String> zoneNames) {
        return new AuctionEvent(roundId, storeName, shelfCapacity, currentHighBid, currentLeader, endsAtEpochMs, restricted, "OPEN", zoneNames, null);
    }
    public static AuctionEvent closed(Long roundId, String storeName, int shelfCapacity,
                                      long currentHighBid, String currentLeader,
                                      long endsAtEpochMs, boolean restricted,
                                      List<String> zoneNames, String winOutcome) {
        return new AuctionEvent(roundId, storeName, shelfCapacity, currentHighBid, currentLeader, endsAtEpochMs, restricted, "CLOSED", zoneNames, winOutcome);
    }
}
