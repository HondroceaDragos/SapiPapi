package com.hackathon.retail.domain;

import jakarta.persistence.*;
import java.time.Instant;

@Entity
@Table(name = "game")
public class Game {
    @Id @GeneratedValue(strategy = GenerationType.IDENTITY)
    private Long id;

    @Column(nullable = false)
    private String name = "";

    @Enumerated(EnumType.STRING)
    @Column(nullable = false)
    private GameStatus status;

    @ManyToOne(fetch = FetchType.LAZY)
    @JoinColumn(name = "map_id")
    private GameMap map;

    @Column(name = "starting_balance", nullable = false)
    private long startingBalance;

    @Column(name = "tick_interval_ms", nullable = false)
    private long tickIntervalMs;

    @Column(name = "playing_ticks", nullable = false)
    private long playingTicks;

    @Column(name = "auction_round_duration_seconds", nullable = false)
    private int auctionRoundDurationSeconds;

    @Column(name = "auction_poll_interval_ms", nullable = false)
    private long auctionPollIntervalMs;

    @Column(name = "auction_bid_cooldown_ms", nullable = false)
    private long auctionBidCooldownMs;

    @Column(name = "auction_max_stores_per_team", nullable = false)
    private int auctionMaxStoresPerTeam;

    @Column(name = "auction_min_bid", nullable = false)
    private long auctionMinBid;

    @Column(name = "auction_max_bid", nullable = false)
    private long auctionMaxBid;

    @Column(name = "contract_cancel_penalty_percent", nullable = false)
    private int contractCancelPenaltyPercent;

    @Column(name = "max_contract_duration_fraction", nullable = false)
    private double maxContractDurationFraction;

    @Column(name = "initial_rating", nullable = false)
    private double initialRating;

    @Column(name = "min_rating", nullable = false)
    private double minRating;

    @Column(name = "max_rating", nullable = false)
    private double maxRating;

    @Column(name = "demand_per_customer", nullable = false)
    private double demandPerCustomer;

    @Column(name = "fulfillment_target", nullable = false)
    private double fulfillmentTarget;

    @Column(name = "fulfillment_reward_scale", nullable = false)
    private double fulfillmentRewardScale;

    @Column(name = "stockout_penalty_scale", nullable = false)
    private double stockoutPenaltyScale;

    @Column(name = "rating_delta_scale", nullable = false)
    private double ratingDeltaScale;

    @Column(name = "demand_elasticity_k", nullable = false)
    private double demandElasticityK;

    @Column(name = "public_store_visibility", nullable = false)
    private boolean publicStoreVisibility;

    @Column(name = "expose_queued_demand", nullable = false)
    private boolean exposeQueuedDemand;

    @Column(name = "spectator_price_visibility", nullable = false)
    private boolean spectatorPriceVisibility;

    @Column(name = "player_store_revenue_visibility", nullable = false)
    private boolean playerStoreRevenueVisibility;

    @Column(name = "player_store_revenue_summary_visibility", nullable = false)
    private boolean playerStoreRevenueSummaryVisibility;

    @Column(name = "player_supplier_associations_visibility", nullable = false)
    private boolean playerSupplierAssociationsVisibility;

    @Column(name = "competition_label")
    private String competitionLabel;

    @Enumerated(EnumType.STRING)
    @Column(name = "auction_strategy", nullable = false)
    private AuctionStrategy auctionStrategy = AuctionStrategy.SEQUENTIAL;

    @Column(name = "current_tick", nullable = false)
    private long currentTick;

    @Column(name = "created_at", nullable = false)
    private Instant createdAt;

    @Column(name = "started_at")
    private Instant startedAt;

    @Column(name = "finished_at")
    private Instant finishedAt;

    public Long getId() { return id; }
    public String getCompetitionLabel() { return competitionLabel; }
    public void setCompetitionLabel(String v) { this.competitionLabel = v; }
    public AuctionStrategy getAuctionStrategy() { return auctionStrategy; }
    public void setAuctionStrategy(AuctionStrategy v) { this.auctionStrategy = v; }
    public String getName() { return name; }
    public void setName(String name) { this.name = name; }
    public GameStatus getStatus() { return status; }
    public void setStatus(GameStatus status) { this.status = status; }
    public GameMap getMap() { return map; }
    public void setMap(GameMap map) { this.map = map; }
    public long getStartingBalance() { return startingBalance; }
    public void setStartingBalance(long v) { this.startingBalance = v; }
    public long getTickIntervalMs() { return tickIntervalMs; }
    public void setTickIntervalMs(long v) { this.tickIntervalMs = v; }
    public long getPlayingTicks() { return playingTicks; }
    public void setPlayingTicks(long v) { this.playingTicks = v; }
    public int getAuctionRoundDurationSeconds() { return auctionRoundDurationSeconds; }
    public void setAuctionRoundDurationSeconds(int v) { this.auctionRoundDurationSeconds = v; }
    public long getAuctionPollIntervalMs() { return auctionPollIntervalMs; }
    public void setAuctionPollIntervalMs(long v) { this.auctionPollIntervalMs = v; }
    public long getAuctionBidCooldownMs() { return auctionBidCooldownMs; }
    public void setAuctionBidCooldownMs(long v) { this.auctionBidCooldownMs = v; }
    public int getAuctionMaxStoresPerTeam() { return auctionMaxStoresPerTeam; }
    public void setAuctionMaxStoresPerTeam(int v) { this.auctionMaxStoresPerTeam = v; }
    public long getAuctionMinBid() { return auctionMinBid; }
    public void setAuctionMinBid(long v) { this.auctionMinBid = v; }
    public long getAuctionMaxBid() { return auctionMaxBid; }
    public void setAuctionMaxBid(long v) { this.auctionMaxBid = v; }
    public int getContractCancelPenaltyPercent() { return contractCancelPenaltyPercent; }
    public void setContractCancelPenaltyPercent(int v) { this.contractCancelPenaltyPercent = v; }
    public double getMaxContractDurationFraction() { return maxContractDurationFraction; }
    public void setMaxContractDurationFraction(double v) { this.maxContractDurationFraction = v; }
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
    public boolean isSpectatorPriceVisibility() { return spectatorPriceVisibility; }
    public void setSpectatorPriceVisibility(boolean v) { this.spectatorPriceVisibility = v; }
    public boolean isPlayerStoreRevenueVisibility() { return playerStoreRevenueVisibility; }
    public void setPlayerStoreRevenueVisibility(boolean v) { this.playerStoreRevenueVisibility = v; }
    public boolean isPlayerStoreRevenueSummaryVisibility() { return playerStoreRevenueSummaryVisibility; }
    public void setPlayerStoreRevenueSummaryVisibility(boolean v) { this.playerStoreRevenueSummaryVisibility = v; }
    public boolean isPlayerSupplierAssociationsVisibility() { return playerSupplierAssociationsVisibility; }
    public void setPlayerSupplierAssociationsVisibility(boolean v) { this.playerSupplierAssociationsVisibility = v; }
    public long getCurrentTick() { return currentTick; }
    public void setCurrentTick(long v) { this.currentTick = v; }
    public Instant getCreatedAt() { return createdAt; }
    public void setCreatedAt(Instant v) { this.createdAt = v; }
    public Instant getStartedAt() { return startedAt; }
    public void setStartedAt(Instant v) { this.startedAt = v; }
    public Instant getFinishedAt() { return finishedAt; }
    public void setFinishedAt(Instant v) { this.finishedAt = v; }
}
