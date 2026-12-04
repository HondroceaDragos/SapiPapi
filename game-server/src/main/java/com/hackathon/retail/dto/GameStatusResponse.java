package com.hackathon.retail.dto;

import com.hackathon.retail.domain.GameStatus;
import java.time.Instant;
import java.util.List;

public record GameStatusResponse(
        long gameId,
        String gameName,
        GameStatus status,
        long startingBalance,
        long tickIntervalMs,
        long playingTicks,
        int auctionRoundDurationSeconds,
        long currentTick,
        Instant createdAt,
        Instant startedAt,
        Instant finishedAt,
        Long mapId,
        String mapName,
        List<TeamInfo> participatingTeams,
        // auction params
        long auctionPollIntervalMs,
        long auctionBidCooldownMs,
        int auctionMaxStoresPerTeam,
        long auctionMinBid,
        long auctionMaxBid,
        // contract params
        int contractCancelPenaltyPercent,
        double maxContractDurationFraction,
        // rating / demand / simulation
        double initialRating,
        double minRating,
        double maxRating,
        double demandPerCustomer,
        double fulfillmentTarget,
        double fulfillmentRewardScale,
        double stockoutPenaltyScale,
        double ratingDeltaScale,
        double demandElasticityK,
        // visibility flags
        boolean publicStoreVisibility,
        boolean exposeQueuedDemand,
        boolean spectatorPriceVisibility,
        boolean playerStoreRevenueVisibility,
        boolean playerStoreRevenueSummaryVisibility,
        boolean playerSupplierAssociationsVisibility,
        String competitionLabel
) {
    public record TeamInfo(long teamId, String name, boolean active) {}
}
