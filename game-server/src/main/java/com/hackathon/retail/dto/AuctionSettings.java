package com.hackathon.retail.dto;

/** Public rules, shared by every participant for the current deployment. */
public record AuctionSettings(long startingBalance, int roundDurationSeconds, long pollIntervalMs,
                              long bidCooldownMs, int maxStoresPerTeam, long minBid, long maxBid) {}
