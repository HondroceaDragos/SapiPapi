package com.hackathon.retail.config;

import org.springframework.stereotype.Component;
import java.util.HashMap;
import java.util.Map;

/** Bounded token buckets; keys come from socket addresses or authenticated identities. */
@Component
public class RequestRateLimiter {
    private record Bucket(double tokens, long updated) {}
    private final Map<String, Bucket> buckets = new HashMap<>();
    private final SecurityProperties properties;
    public RequestRateLimiter(SecurityProperties properties) { this.properties = properties; }

    public boolean allow(String key, int allowance, long periodMillis, int burst) {
        String reason;
        synchronized (this) { reason = check(key, allowance, periodMillis, burst); }
        if (reason == null) return true;
        String budget = key.startsWith("auth:") ? "authentication" : key.startsWith("failed:") ? "failed_authentication"
            : key.startsWith("mutation:") ? "mutations" : key.startsWith("stream:") ? "stream_reconnects"
            : key.startsWith("team:") || key.equals("admin") ? "requests" : "other";
        DiagnosticLog.rejection(budget, reason, key, allowance, periodMillis);
        return false;
    }
    private String check(String key, int allowance, long periodMillis, int burst) {
        long now = System.nanoTime();
        Bucket previous = buckets.get(key);
        if (previous == null && buckets.size() >= properties.getMaxTrackedClients()) {
            buckets.values().removeIf(b -> now - b.updated > 120_000_000_000L);
            if (buckets.size() >= properties.getMaxTrackedClients()) return "tracking_capacity";
        }
        double available = previous == null ? burst
            : Math.min(burst, previous.tokens + Math.max(0, now - previous.updated)
                * ((double) allowance / (periodMillis * 1_000_000.0)));
        buckets.put(key, new Bucket(available >= 1 ? available - 1 : available, now));
        return available >= 1 ? null : "depleted";
    }
}
