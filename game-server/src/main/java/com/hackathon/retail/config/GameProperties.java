package com.hackathon.retail.config;

import org.springframework.boot.context.properties.ConfigurationProperties;
import org.springframework.stereotype.Component;
import org.springframework.validation.annotation.Validated;
import jakarta.validation.constraints.DecimalMax;
import jakarta.validation.constraints.DecimalMin;
import jakarta.validation.constraints.AssertTrue;
import jakarta.validation.constraints.Min;
import jakarta.validation.constraints.Max;

@Component
@Validated
@ConfigurationProperties(prefix = "game")
public class GameProperties {
    /** Cash each team starts the game with. */
    @Min(value = 0, message = "starting-balance must be non-negative")
    private long startingBalance = 100000;
    /** Real-world milliseconds between simulation ticks. */
    @Min(value = 1, message = "tick-interval-ms must be positive")
    private long tickIntervalMs = 2000;
    /** Seconds each auction round stays open for bids. */
    @Min(value = 1, message = "auction-round-duration-seconds must be positive")
    private int auctionRoundDurationSeconds = 10;
    @Min(value = 1, message = "auction-poll-interval-ms must be positive")
    @Max(value = Long.MAX_VALUE / 1_000_000, message = "auction-poll-interval-ms is too large")
    private long auctionPollIntervalMs = 250;
    @Min(value = 1, message = "auction-bid-cooldown-ms must be positive")
    @Max(value = Long.MAX_VALUE / 1_000_000, message = "auction-bid-cooldown-ms is too large")
    private long auctionBidCooldownMs = 500;
    @Min(value = 1, message = "auction-max-stores-per-team must be positive")
    private int auctionMaxStoresPerTeam = 2;
    @Min(value = 1, message = "auction-min-bid must be positive")
    private long auctionMinBid = 1;
    @Min(value = 1, message = "auction-max-bid must be positive")
    private long auctionMaxBid = 1_000_000;
    @Min(value = 1, message = "sse-queue-capacity must be positive")
    private int sseQueueCapacity = 32;
    @Min(value = 1, message = "sse-send-timeout-ms must be positive")
    @Max(value = Long.MAX_VALUE / 1_000_000, message = "sse-send-timeout-ms is too large")
    private long sseSendTimeoutMs = 2000;
    /** Penalty (% of the refund) kept by the house when a contract is cancelled early. */
    @Min(value = 0, message = "contract-cancel-penalty-percent must be between 0 and 100")
    @Max(value = 100, message = "contract-cancel-penalty-percent must be between 0 and 100")
    private int contractCancelPenaltyPercent = 20;
    /** Rating every store opens the game on. */
    private double initialRating = 3.0;
    /** Rating floor — a non-zero value keeps a struggling store alive (some customers, can recover). */
    @DecimalMin(value = "0", inclusive = false, message = "min-rating must be positive")
    private double minRating = 0.5;
    /** Rating ceiling. */
    private double maxRating = 5.0;
    /** Units each customer wants per tick; total demand = round(customers * this). The core scarcity dial. */
    @DecimalMin(value = "0", message = "demand-per-customer must be non-negative")
    private double demandPerCustomer = 1.5;
    /** Neutral fraction of demand served; above it earns rating, below it loses rating. */
    @DecimalMin(value = "0", message = "fulfillment-target must be between 0 and 1")
    @DecimalMax(value = "1", message = "fulfillment-target must be between 0 and 1")
    private double fulfillmentTarget = 0.8;
    /** How fast rating climbs when a store beats the fulfillment target (gentle, so recovery is gradual). */
    @DecimalMin(value = "0", message = "fulfillment-reward-scale must be non-negative")
    private double fulfillmentRewardScale = 0.02;
    /** Rating penalty per unit fraction of demand served below the fulfillment target. */
    @DecimalMin(value = "0", message = "stockout-penalty-scale must be non-negative")
    private double stockoutPenaltyScale = 0.05;
    /** How strongly being cheaper/pricier than the zone average moves rating each tick. */
    @DecimalMin(value = "0", message = "rating-delta-scale must be non-negative")
    private double ratingDeltaScale = 0.05;
    /** Demand elasticity: a SKU's reservation price (where demand hits 0) is this x its wholesale cost. */
    @DecimalMin(value = "0", inclusive = false, message = "demand-elasticity-k must be positive")
    private double demandElasticityK = 3;
    /** When false, players can read inventory/prices only for their own stores. */
    private boolean publicStoreVisibility = false;
    /** false = queued demand per supplier is hidden; true = GET /suppliers includes queuedQuantity (sum of QUEUED quantityPerTick). */
    private boolean exposeQueuedDemand = false;
    /**
     * Max contract length as a fraction of total configured game ticks. 1.0 preserves the
     * game-length limit. Smaller values shorten capacity reservations; expiry releases capacity
     * for queued contracts. Must be in (0, 1]; validated at startup.
     */
    @DecimalMin(value = "0.0", inclusive = false, message = "max-contract-duration-fraction must be greater than 0")
    @DecimalMax(value = "1.0", message = "max-contract-duration-fraction must not exceed 1.0")
    private double maxContractDurationFraction = 0.1;
    /** Allow spectators to read all store prices when public visibility is disabled. */
    private boolean spectatorPriceVisibility = true;
    /** Allow players to read store revenue totals; spectators/admins always can. */
    private boolean playerStoreRevenueVisibility = false;
    /** Allow players to read five-tick store revenue summaries; spectators/admins always can. */
    private boolean playerStoreRevenueSummaryVisibility = false;
    /** Allow players to read supplier/team associations; spectators/admins always can. */
    private boolean playerSupplierAssociationsVisibility = false;

    @AssertTrue(message = "rating, demand, fulfillment, and contract-fraction settings must be finite (no NaN or Infinity)")
    public boolean isNumericSettingsFinite() {
        return java.util.stream.DoubleStream.of(initialRating, minRating, maxRating, demandPerCustomer,
            fulfillmentTarget, fulfillmentRewardScale, stockoutPenaltyScale, ratingDeltaScale,
            demandElasticityK, maxContractDurationFraction).allMatch(Double::isFinite);
    }

    @AssertTrue(message = "ratings must satisfy 0 < min-rating <= initial-rating <= max-rating")
    public boolean isRatingRangeValid() {
        return minRating > 0 && minRating <= initialRating && initialRating <= maxRating;
    }

    @AssertTrue(message = "auction-max-bid must be at least auction-min-bid")
    public boolean isAuctionBidRangeValid() { return auctionMaxBid >= auctionMinBid; }

    public long getAuctionPollIntervalMs() { return auctionPollIntervalMs; }
    public void setAuctionPollIntervalMs(long value) { auctionPollIntervalMs = value; }
    public long getAuctionBidCooldownMs() { return auctionBidCooldownMs; }
    public void setAuctionBidCooldownMs(long value) { auctionBidCooldownMs = value; }
    public int getAuctionMaxStoresPerTeam() { return auctionMaxStoresPerTeam; }
    public void setAuctionMaxStoresPerTeam(int value) { auctionMaxStoresPerTeam = value; }
    public long getAuctionMinBid() { return auctionMinBid; }
    public void setAuctionMinBid(long value) { auctionMinBid = value; }
    public long getAuctionMaxBid() { return auctionMaxBid; }
    public void setAuctionMaxBid(long value) { auctionMaxBid = value; }
    public int getSseQueueCapacity() { return sseQueueCapacity; }
    public void setSseQueueCapacity(int value) { sseQueueCapacity = value; }
    public long getSseSendTimeoutMs() { return sseSendTimeoutMs; }
    public void setSseSendTimeoutMs(long value) { sseSendTimeoutMs = value; }

    public com.hackathon.retail.dto.AuctionSettings auctionSettings() {
        return new com.hackathon.retail.dto.AuctionSettings(startingBalance, auctionRoundDurationSeconds,
            auctionPollIntervalMs, auctionBidCooldownMs, auctionMaxStoresPerTeam, auctionMinBid, auctionMaxBid);
    }

    public long getStartingBalance() { return startingBalance; }
    public void setStartingBalance(long v) { this.startingBalance = v; }
    public long getTickIntervalMs() { return tickIntervalMs; }
    public void setTickIntervalMs(long v) { this.tickIntervalMs = v; }
    public int getAuctionRoundDurationSeconds() { return auctionRoundDurationSeconds; }
    public void setAuctionRoundDurationSeconds(int v) { this.auctionRoundDurationSeconds = v; }
    public int getContractCancelPenaltyPercent() { return contractCancelPenaltyPercent; }
    public void setContractCancelPenaltyPercent(int v) { this.contractCancelPenaltyPercent = v; }
    public double getInitialRating() { return initialRating; }
    public void setInitialRating(double v) { this.initialRating = v; }
    public double getMinRating() { return minRating; }
    public void setMinRating(double v) { this.minRating = v; }
    public double getMaxRating() { return maxRating; }
    public void setMaxRating(double v) { this.maxRating = v; }
    public double getDemandPerCustomer() { return demandPerCustomer; }
    public void setDemandPerCustomer(double v) { this.demandPerCustomer = v; }
    public double getFulfillmentTarget() { return fulfillmentTarget; }
    public void setFulfillmentTarget(double v) { this.fulfillmentTarget = v; }
    public double getFulfillmentRewardScale() { return fulfillmentRewardScale; }
    public void setFulfillmentRewardScale(double v) { this.fulfillmentRewardScale = v; }
    public double getStockoutPenaltyScale() { return stockoutPenaltyScale; }
    public void setStockoutPenaltyScale(double v) { this.stockoutPenaltyScale = v; }
    public double getRatingDeltaScale() { return ratingDeltaScale; }
    public void setRatingDeltaScale(double v) { this.ratingDeltaScale = v; }
    public double getDemandElasticityK() { return demandElasticityK; }
    public void setDemandElasticityK(double v) { this.demandElasticityK = v; }
    public boolean isPublicStoreVisibility() { return publicStoreVisibility; }
    public void setPublicStoreVisibility(boolean v) { this.publicStoreVisibility = v; }
    public boolean isExposeQueuedDemand() { return exposeQueuedDemand; }
    public void setExposeQueuedDemand(boolean v) { this.exposeQueuedDemand = v; }
    public double getMaxContractDurationFraction() { return maxContractDurationFraction; }
    public void setMaxContractDurationFraction(double v) { this.maxContractDurationFraction = v; }
    public boolean isSpectatorPriceVisibility() { return spectatorPriceVisibility; }
    public void setSpectatorPriceVisibility(boolean v) { this.spectatorPriceVisibility = v; }
    public boolean isPlayerStoreRevenueVisibility() { return playerStoreRevenueVisibility; }
    public void setPlayerStoreRevenueVisibility(boolean v) { this.playerStoreRevenueVisibility = v; }
    public boolean isPlayerStoreRevenueSummaryVisibility() { return playerStoreRevenueSummaryVisibility; }
    public void setPlayerStoreRevenueSummaryVisibility(boolean v) { this.playerStoreRevenueSummaryVisibility = v; }
    public boolean isPlayerSupplierAssociationsVisibility() { return playerSupplierAssociationsVisibility; }
    public void setPlayerSupplierAssociationsVisibility(boolean v) { this.playerSupplierAssociationsVisibility = v; }
}
