package com.hackathon.retail.dto;
import java.util.List;
public record TickEvent(long tick, String phase, List<LeaderboardEntry> leaderboard) {
    public record LeaderboardEntry(String teamName, long score, long balance, long totalRevenue,
                                   String classificationStatus, String dsqReason) {}
}
