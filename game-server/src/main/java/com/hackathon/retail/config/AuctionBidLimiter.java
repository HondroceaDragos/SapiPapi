package com.hackathon.retail.config;

import com.hackathon.retail.domain.Game;
import com.hackathon.retail.service.GameStateService;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.stereotype.Component;
import java.util.HashMap;
import java.util.Map;
import java.util.function.LongSupplier;

/** Short atomic admission check; no database or request processing occurs under this monitor. */
@Component
public class AuctionBidLimiter {
    private final GameStateService gameStateService;
    private final GameProperties defaults;
    private final GameLifecycle lifecycle;
    private final LongSupplier nanoTime;
    private final Map<Long, Long> lastAttempt = new HashMap<>();
    private long generation = Long.MIN_VALUE;

    @Autowired
    public AuctionBidLimiter(GameStateService gameStateService, GameProperties defaults, GameLifecycle lifecycle) {
        this(gameStateService, defaults, lifecycle, System::nanoTime);
    }

    AuctionBidLimiter(GameStateService gameStateService, GameProperties defaults, GameLifecycle lifecycle, LongSupplier nanoTime) {
        this.gameStateService = gameStateService;
        this.defaults = defaults;
        this.lifecycle = lifecycle;
        this.nanoTime = nanoTime;
    }

    /** Zero admits the attempt; otherwise return the remaining wait rounded up to milliseconds. */
    public synchronized long retryAfterMs(Long teamId) {
        long currentGeneration = lifecycle.generation();
        if (generation != currentGeneration) {
            lastAttempt.clear();
            generation = currentGeneration;
        }
        long now = nanoTime.getAsLong();
        Game g = gameStateService.getActiveGame();
        long cooldownMs = g != null ? g.getAuctionBidCooldownMs() : defaults.getAuctionBidCooldownMs();
        long cooldownNanos = Math.multiplyExact(cooldownMs, 1_000_000L);
        Long previous = lastAttempt.get(teamId);
        if (previous != null) {
            long elapsed = now - previous;
            if (elapsed < cooldownNanos) {
                long remaining = elapsed < 0 ? cooldownNanos : cooldownNanos - elapsed;
                return Math.ceilDiv(remaining, 1_000_000L);
            }
        }
        lastAttempt.put(teamId, now);
        return 0;
    }
}
