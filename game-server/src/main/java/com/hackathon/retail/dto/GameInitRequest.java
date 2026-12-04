package com.hackathon.retail.dto;

import com.fasterxml.jackson.annotation.JsonSetter;
import com.fasterxml.jackson.annotation.Nulls;
import jakarta.validation.constraints.*;
import java.util.List;
import tools.jackson.databind.annotation.JsonDeserialize;

public record GameInitRequest(
        @NotBlank(message = "name is required")
        @Size(max = 200, message = "name must not exceed 200 characters")
        String name,

        @Size(max = 255, message = "competitionLabel must not exceed 255 characters")
        String competitionLabel,

        @Min(value = 500, message = "tickIntervalMs must be at least 500")
        @Max(value = 60000, message = "tickIntervalMs must not exceed 60000")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        long tickIntervalMs,

        @Min(value = 1, message = "playingTicks must be at least 1")
        @Max(value = 100_000, message = "playingTicks must not exceed 100000")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        long playingTicks,

        @Min(value = 1, message = "auctionRoundDurationSeconds must be at least 1")
        @Max(value = 600, message = "auctionRoundDurationSeconds must not exceed 600")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        int auctionRoundDurationSeconds,

        @Min(value = 1, message = "startingBalance must be at least 1")
        @Max(value = 10_000_000, message = "startingBalance must not exceed 10000000")
        @JsonDeserialize(using = StrictIntegerDeserializer.class)
        long startingBalance,

        @NotNull(message = "participatingTeamIds is required")
        @Size(min = 1, message = "at least one team must participate")
        @JsonDeserialize(contentUsing = StrictIdDeserializer.class)
        List<@NotNull @Positive Long> participatingTeamIds,

        @JsonDeserialize(using = StrictIdDeserializer.class) Long mapId,

        // --- auction params (optional; null = use server default) ---
        Long auctionPollIntervalMs,
        Long auctionBidCooldownMs,
        Integer auctionMaxStoresPerTeam,
        Long auctionMinBid,
        Long auctionMaxBid,

        // --- contract params ---
        Integer contractCancelPenaltyPercent,
        Double maxContractDurationFraction,

        // --- rating / demand / simulation ---
        Double initialRating,
        Double minRating,
        Double maxRating,
        Double demandPerCustomer,
        Double fulfillmentTarget,
        Double fulfillmentRewardScale,
        Double stockoutPenaltyScale,
        Double ratingDeltaScale,
        Double demandElasticityK,

        // --- visibility flags ---
        Boolean publicStoreVisibility,
        Boolean exposeQueuedDemand,
        Boolean spectatorPriceVisibility,
        Boolean playerStoreRevenueVisibility,
        Boolean playerStoreRevenueSummaryVisibility,
        Boolean playerSupplierAssociationsVisibility,

        // --- auction strategy ---
        String auctionStrategy
) {}
